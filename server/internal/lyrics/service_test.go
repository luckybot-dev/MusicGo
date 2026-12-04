// MusicGo: tests for the service layer: one lookup per track, timeouts,
// the rate limit, cache file names and prefetch.
package lyrics

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

type countSource struct {
	name    string
	delay   time.Duration
	block   bool
	found   Found
	err     error
	started chan struct{} // closed when the first Find starts, when set

	once sync.Once

	mu      sync.Mutex
	asked   int
	active  int
	maxSeen int
}

func (s *countSource) Name() string { return s.name }

func (s *countSource) Find(ctx context.Context, q Query) (Found, error) {
	if s.started != nil {
		s.once.Do(func() { close(s.started) })
	}
	s.mu.Lock()
	s.asked++
	s.active++
	if s.active > s.maxSeen {
		s.maxSeen = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if s.block {
		<-ctx.Done()
		return Found{}, ctx.Err()
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return Found{}, ctx.Err()
		}
	}
	return s.found, s.err
}

func (s *countSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

func (s *countSource) peak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxSeen
}

func testQuery(id string) Query {
	return Query{ID: "youtube:" + id, Name: "春日影", Artist: "MyGO!!!!!", Title: "MyGO!!!!! - 春日影", Duration: 257 * time.Second}
}

// Eight clients asking for the same song at once share one upstream lookup.
func TestServiceSingleFlight(t *testing.T) {
	src := &countSource{name: "one", delay: 50 * time.Millisecond, found: Found{LRC: "[00:01.00]春日影\n"}}
	svc := NewService(&Sources{All: []Source{src}, Cache: t.TempDir()}, Options{PerMinute: -1})
	q := testQuery("dQw4w9WgXcQ")

	var wg sync.WaitGroup
	results := make([]Result, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = svc.Lookup(context.Background(), q)
		}(i)
	}
	wg.Wait()
	if got := src.count(); got != 1 {
		t.Errorf("upstream asked %d times, want 1", got)
	}
	for i, r := range results {
		if r.Status != StatusFound || len(r.Lines) != 1 {
			t.Errorf("caller %d: %+v", i, r)
		}
	}
}

// A source that doesn't answer becomes unavailable, not a hung request.
func TestServiceUnavailableOnSourceTimeout(t *testing.T) {
	src := &countSource{name: "stuck", block: true}
	svc := NewService(&Sources{All: []Source{src}},
		Options{Timeout: 300 * time.Millisecond, SourceTimeout: 80 * time.Millisecond, PerMinute: -1})
	start := time.Now()
	r := svc.Lookup(context.Background(), testQuery("stuck"))
	if r.Status != StatusUnavailable || r.Err == nil {
		t.Fatalf("result %+v", r)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("waited %v for one stuck source", took)
	}
}

// A caller that gives up waiting doesn't cancel the shared lookup.
func TestServiceWaiterCancelsAlone(t *testing.T) {
	src := &countSource{name: "slow", delay: 120 * time.Millisecond, found: Found{LRC: "[00:01.00]春日影\n"}, started: make(chan struct{})}
	svc := NewService(&Sources{All: []Source{src}}, Options{PerMinute: -1})
	q := testQuery("slow")

	first := make(chan Result, 1)
	go func() { first <- svc.Lookup(context.Background(), q) }()
	// Wait until the first call is inside the source, so it is the leader.
	<-src.started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if r := svc.Lookup(ctx, q); r.Status != StatusUnavailable {
		t.Fatalf("waiter with a short deadline: %+v", r)
	}
	if r := <-first; r.Status != StatusFound {
		t.Fatalf("leader lost its answer: %+v", r)
	}
}

func TestServiceRateLimit(t *testing.T) {
	src := &countSource{name: "one"}
	svc := NewService(&Sources{All: []Source{src}}, Options{PerMinute: 1})
	if r := svc.Lookup(context.Background(), testQuery("a")); r.Status != StatusNone {
		t.Fatalf("first: %+v", r)
	}
	r := svc.Lookup(context.Background(), testQuery("b"))
	if r.Status != StatusUnavailable || !errors.Is(r.Err, ErrRateLimited) {
		t.Fatalf("second: %+v", r)
	}
}

func TestServiceConcurrencyLimit(t *testing.T) {
	src := &countSource{name: "one", delay: 40 * time.Millisecond}
	svc := NewService(&Sources{All: []Source{src}}, Options{MaxConcurrent: 1, PerMinute: -1})
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			svc.Lookup(context.Background(), testQuery(string(rune('a'+i))))
		}(i)
	}
	wg.Wait()
	if peak := src.peak(); peak != 1 {
		t.Errorf("upstream saw %d lookups at once, want 1", peak)
	}
}

// The cache key is "source:track id", URL-safe base64: case, '-' and '_'
// survive, and no name can escape the cache directory.
func TestCacheKeySafe(t *testing.T) {
	dir := t.TempDir()
	s := &Sources{Cache: dir}
	ids := []string{"youtube:dQw4w9WgXcQ", "youtube:dqw4w9wgxcq", "youtube:a-b_c", "youtube:../../etc/passwd"}
	seen := map[string]bool{}
	for _, id := range ids {
		f := s.file(id)
		if f == "" {
			t.Fatalf("%q: no file", id)
		}
		if filepath.Dir(f) != dir {
			t.Errorf("%q: file %q is not directly in %q", id, f, dir)
		}
		base := strings.TrimSuffix(filepath.Base(f), ".json")
		if strings.ContainsAny(base, `/\`) {
			t.Errorf("%q: unsafe name %q", id, base)
		}
		got, err := base64.RawURLEncoding.DecodeString(base)
		if err != nil || string(got) != id {
			t.Errorf("%q: name %q decodes to %q, %v", id, base, got, err)
		}
		if seen[f] {
			t.Errorf("%q: same file as another id", id)
		}
		seen[f] = true
	}
	if s.file("") != "" {
		t.Error("empty id got a file")
	}
	// An id with a slash or a dot must still be kept inside the directory.
	if f := s.file("youtube:a/b.c"); filepath.Dir(f) != dir {
		t.Errorf("id with a slash went to %q", f)
	}
}

func TestQueryForTrack(t *testing.T) {
	sec := 257.5
	q, ok := QueryForTrack(domain.Track{
		Source: "youtube", SourceID: "dQw4w9WgXcQ",
		Title: "MyGO!!!!! - 春日影 (Official Music Video)", Artist: "MyGO!!!!! Official",
		DurationSec: &sec,
	})
	if !ok {
		t.Fatal("no query")
	}
	if q.ID != "youtube:dQw4w9WgXcQ" || q.Name != "MyGO!!!!! - 春日影" ||
		q.Artist != "MyGO!!!!! Official" || q.Title != "MyGO!!!!! - 春日影 (Official Music Video)" ||
		q.Duration != 257500*time.Millisecond {
		t.Fatalf("query %+v", q)
	}
	if _, ok := QueryForTrack(domain.Track{Source: "fake", SourceID: "x", Title: "t", DurationSec: &sec}); ok {
		t.Error("a non-YouTube track was queried")
	}
	if _, ok := QueryForTrack(domain.Track{Source: "youtube", SourceID: "x", Title: "t"}); ok {
		t.Error("a track without a duration was queried")
	}
}

func TestSourcesFromEnv(t *testing.T) {
	names := func(env map[string]string, cache string) []string {
		get := func(k string) string { return env[k] }
		s := SourcesFromEnv(get, cache, nil)
		out := make([]string, len(s.All))
		for i, src := range s.All {
			out[i] = src.Name()
		}
		return out
	}
	all := names(nil, "cache")
	want := []string{"netease", "lrclib", "qq"}
	if strings.Join(all, ",") != strings.Join(want, ",") {
		t.Errorf("default sources %v, want %v", all, want)
	}
	onlyLRCLIB := names(map[string]string{
		"MUSICGO_LYRICS_NETEASE": "off",
		"MUSICGO_LYRICS_QQ":      "0",
	}, "cache")
	if strings.Join(onlyLRCLIB, ",") != "lrclib" {
		t.Errorf("with NetEase/QQ off: %v", onlyLRCLIB)
	}
	none := names(map[string]string{
		"MUSICGO_LYRICS_NETEASE": "false",
		"MUSICGO_LYRICS_LRCLIB":  "no",
		"MUSICGO_LYRICS_QQ":      "OFF",
	}, "cache")
	if len(none) != 0 {
		t.Errorf("all off: %v", none)
	}
	if got := names(map[string]string{"MUSICGO_LYRICS_QQ": "true"}, "d"); len(got) != 3 {
		t.Errorf("true didn't keep a source on: %v", got)
	}
}

func TestServicePrefetch(t *testing.T) {
	src := &countSource{name: "one", found: Found{LRC: "[00:01.00]春日影\n"}}
	dir := t.TempDir()
	svc := NewService(&Sources{All: []Source{src}, Cache: dir}, Options{PerMinute: -1})
	sec := 257.0
	track := domain.Track{Source: "youtube", SourceID: "dQw4w9WgXcQ", Title: "MyGO!!!!! - 春日影", Artist: "MyGO!!!!!", DurationSec: &sec}
	svc.Prefetch(track)
	waitCount(t, src, 1)
	q, _ := QueryForTrack(track)
	waitCached(t, svc.sources, q.ID)
	// Prefetching the same track again within ten minutes is a no-op.
	svc.Prefetch(track)
	time.Sleep(50 * time.Millisecond)
	if got := src.count(); got != 1 {
		t.Errorf("prefetched the same track %d times", got)
	}
	// Its lyrics are now in the cache, so a real lookup doesn't ask again.
	svc2 := NewService(&Sources{All: []Source{src}, Cache: dir}, Options{PerMinute: -1})
	if r := svc2.Lookup(context.Background(), q); r.Status != StatusFound {
		t.Fatalf("lookup: %+v", r)
	}
	if got := src.count(); got != 1 {
		t.Errorf("upstream asked %d times, want 1", got)
	}
	if _, err := os.Stat(svc2.sources.file(q.ID)); err != nil {
		t.Errorf("nothing cached: %v", err)
	}
}

func waitCached(t *testing.T, s *Sources, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(s.file(id)); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was not cached", id)
}

func waitCount(t *testing.T, src *countSource, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if src.count() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("source asked %d times, want %d", src.count(), want)
}

func TestServicePrefetchOnceEvenConcurrently(t *testing.T) {
	src := &countSource{name: "one", delay: 30 * time.Millisecond, found: Found{LRC: "[00:01.00]春日影\n"}}
	svc := NewService(&Sources{All: []Source{src}}, Options{PerMinute: -1})
	sec := 257.0
	track := domain.Track{Source: "youtube", SourceID: "dQw4w9WgXcQ", Title: "MyGO!!!!! - 春日影", Artist: "MyGO!!!!!", DurationSec: &sec}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); svc.Prefetch(track) }()
	}
	wg.Wait()
	waitCount(t, src, 1)
	time.Sleep(100 * time.Millisecond)
	if got := src.count(); got != 1 {
		t.Errorf("prefetched %d times", got)
	}
}

// A cache hit is free: it neither waits for a flight nor spends the minute's
// budget, so many rooms asking for already-fetched lyrics aren't rate limited.
func TestServiceCacheHitsExemptFromRate(t *testing.T) {
	src := &countSource{name: "one", found: Found{LRC: timeless}}
	svc := NewService(&Sources{All: []Source{src}, Cache: t.TempDir()}, Options{PerMinute: 1})
	q := testQuery("cached")
	if r := svc.Lookup(context.Background(), q); r.Status != StatusFound {
		t.Fatalf("first: %+v", r)
	}
	if src.count() != 1 {
		t.Fatalf("upstream asked %d times", src.count())
	}
	for i := range 5 {
		if r := svc.Lookup(context.Background(), q); r.Status != StatusFound {
			t.Fatalf("cache hit %d: %+v", i, r)
		}
	}
	if src.count() != 1 {
		t.Fatalf("cache hits asked upstream: %d", src.count())
	}
	// The first lookup used the minute's one new-query slot.
	r := svc.Lookup(context.Background(), testQuery("other"))
	if r.Status != StatusUnavailable || !errors.Is(r.Err, ErrRateLimited) {
		t.Fatalf("other track: %+v", r)
	}
}

func TestOptionsFromEnv(t *testing.T) {
	get := func(values map[string]string) func(string) string {
		return func(k string) string { return values[k] }
	}
	if got := OptionsFromEnv(get(nil)).PerMinute; got != 0 {
		t.Errorf("unset = %d, want 0 (default later)", got)
	}
	if got := OptionsFromEnv(get(map[string]string{"MUSICGO_LYRICS_RATE_PER_MIN": "30"})).PerMinute; got != 30 {
		t.Errorf("30 = %d", got)
	}
	if got := OptionsFromEnv(get(map[string]string{"MUSICGO_LYRICS_RATE_PER_MIN": "-1"})).PerMinute; got != -1 {
		t.Errorf("-1 = %d", got)
	}
	if got := OptionsFromEnv(get(map[string]string{"MUSICGO_LYRICS_RATE_PER_MIN": "fast"})).PerMinute; got != 0 {
		t.Errorf("invalid = %d, want 0", got)
	}
}
