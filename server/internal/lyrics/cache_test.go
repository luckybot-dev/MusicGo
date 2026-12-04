// MusicGo: cache regressions from review r1: a miss kept with no source on
// must not hide a source turned on later, Cached must answer without asking,
// and cache stores must use unique temporary names.
package lyrics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A miss recorded while all sources were off says nothing about the sources
// now on: only-LRCLIB must ask LRCLIB, not return the stale none for a week.
func TestSourcesAskAgainWhenNoSourcesWereOn(t *testing.T) {
	cache := t.TempDir()
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }
	s := &Sources{Cache: cache, now: now}
	if lines, err := s.Find(context.Background(), spring); err != nil || len(lines) != 0 {
		t.Fatalf("no sources: %+v, %v", lines, err)
	}
	l := &fakeSource{name: "lrclib", found: Found{LRC: timeless}}
	lines, err := (&Sources{All: []Source{l}, Cache: cache, now: now}).Find(context.Background(), spring)
	if err != nil || len(lines) != 1 {
		t.Fatalf("only LRCLIB: %+v, %v", lines, err)
	}
	if l.asked != 1 {
		t.Fatalf("LRCLIB asked %d times, want 1: the empty-source miss was trusted", l.asked)
	}
}

// Cached answers a found track from the file without asking the source, and
// reports a fresh miss without asking too. That is what lets Service keep
// cache hits out of the rate limit.
func TestSourcesCached(t *testing.T) {
	cache := t.TempDir()
	l := &fakeSource{name: "lrclib", found: Found{LRC: timeless}}
	s := &Sources{All: []Source{l}, Cache: cache}
	if _, _, ok := s.cached(spring); ok {
		t.Fatal("cached answered with no file")
	}
	if lines, err := s.Find(context.Background(), spring); err != nil || len(lines) != 1 {
		t.Fatalf("find: %+v, %v", lines, err)
	}
	lines, source, ok := s.cached(spring)
	if !ok || len(lines) != 1 || source != "lrclib" || l.asked != 1 {
		t.Fatalf("cached: %+v, %q, %v, source asked %d times", lines, source, ok, l.asked)
	}

	// A fresh miss is a cache hit too.
	l2 := &fakeSource{name: "lrclib"}
	s2 := &Sources{All: []Source{l2}, Cache: t.TempDir()}
	if _, _, ok := s2.cached(spring); ok {
		t.Fatal("miss answered with no file")
	}
	if lines, err := s2.Find(context.Background(), spring); err != nil || len(lines) != 0 {
		t.Fatalf("find none: %+v, %v", lines, err)
	}
	if lines, _, ok := s2.cached(spring); !ok || len(lines) != 0 || l2.asked != 1 {
		t.Fatalf("cached miss: %+v, %v, source asked %d times", lines, ok, l2.asked)
	}
}

// A none cached by older matching rules (Match 0) is asked again: the new
// split-title rules may find what the old ones couldn't.
func TestSourcesOldNoneInvalidated(t *testing.T) {
	cache := t.TempDir()
	clock := time.Unix(1000, 0)
	now := func() time.Time { return clock }
	s := &Sources{Cache: cache, now: now}
	f := s.file(spring.ID)
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(kept{At: clock, Asked: "lrclib"}) // Match is 0
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l := &fakeSource{name: "lrclib", found: Found{LRC: timeless}}
	s.All = []Source{l}
	lines, err := s.Find(context.Background(), spring)
	if err != nil || len(lines) != 1 {
		t.Fatalf("find: %+v, %v", lines, err)
	}
	if l.asked != 1 {
		t.Fatalf("source asked %d times, want 1: the old none was trusted", l.asked)
	}
}

// Concurrent stores use unique temporary names and leave one valid file and
// no temporary leftovers.
func TestCacheStoreUniqueTempFiles(t *testing.T) {
	dir := t.TempDir()
	s := &Sources{Cache: dir}
	k := kept{At: time.Unix(1000, 0), LRC: timeless, Source: "lrclib", Asked: "lrclib"}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.store("youtube:dQw4w9WgXcQ", k)
		}()
	}
	wg.Wait()

	got, ok := s.load("youtube:dQw4w9WgXcQ")
	if !ok || got.LRC != k.LRC || got.Source != k.Source {
		t.Fatalf("loaded %+v, %v", got, ok)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", filepath.Join(dir, e.Name()))
		}
	}
}
