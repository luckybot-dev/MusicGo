// MusicGo: the service layer around the ported sources: one lookup at a
// time per track, a cache directory, source timeouts and a limit so a room
// full of clients can't hammer the upstream sources.
package lyrics

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

// Status values of the lyrics endpoint.
const (
	StatusFound       = "found"
	StatusNone        = "none"
	StatusUnavailable = "unavailable"
)

// ErrRateLimited says too many new lookups were asked for this minute;
// asking again later may work.
var ErrRateLimited = errors.New("lyrics: too many lookups")

// Result is what a lookup found.
type Result struct {
	Status string
	Source string // the source that had the lines; empty unless StatusFound
	Lines  []Line
	Err    error // why a lookup was unavailable; not sent to clients
}

// Options tune a Service; zero fields take the defaults.
type Options struct {
	Timeout       time.Duration  // one lookup, all sources included (8s)
	SourceTimeout time.Duration  // one source (4s)
	MaxConcurrent int            // lookups at once (4)
	PerMinute     int            // lookups a minute, cache hits included (120); 0 default, negative no limit
	Filter        filter.Checker // optional content filter; nil disables lyrics filtering
}

// Service looks up lyrics for API handlers and prefetches the next track.
type Service struct {
	sources   *Sources
	timeout   time.Duration
	sem       chan struct{}
	perMinute int

	filterMu sync.RWMutex
	filter   filter.Checker

	mu          sync.Mutex
	inflight    map[string]*flight
	windowStart time.Time
	windowCount int

	prefetchMu sync.Mutex
	prefetched map[string]time.Time
}

type flight struct {
	done   chan struct{}
	lines  []Line
	source string
	err    error
}

// NewService wraps sources. It doesn't start anything.
func NewService(sources *Sources, opt Options) *Service {
	if sources == nil {
		sources = &Sources{}
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 8 * time.Second
	}
	if opt.SourceTimeout <= 0 {
		opt.SourceTimeout = sourceTimeout
	}
	if sources.SourceTimeout <= 0 {
		sources.SourceTimeout = opt.SourceTimeout
	}
	if opt.MaxConcurrent <= 0 {
		opt.MaxConcurrent = 4
	}
	if opt.PerMinute == 0 {
		opt.PerMinute = 120
	}
	return &Service{
		sources:    sources,
		timeout:    opt.Timeout,
		sem:        make(chan struct{}, opt.MaxConcurrent),
		perMinute:  opt.PerMinute,
		filter:     opt.Filter,
		inflight:   map[string]*flight{},
		prefetched: map[string]time.Time{},
	}
}

// SetFilter updates the content filter used for lyrics checks (including cached hits).
func (s *Service) SetFilter(c filter.Checker) {
	s.filterMu.Lock()
	s.filter = c
	s.filterMu.Unlock()
}

func (s *Service) checker() filter.Checker {
	s.filterMu.RLock()
	c := s.filter
	s.filterMu.RUnlock()
	return c
}

// IsBlocked reports whether any line, translation, or word-timed text in lines
// hits the content filter. When true, callers must treat the whole song as having no lyrics.
func IsBlocked(ctx context.Context, chk filter.Checker, lines []Line) bool {
	if chk == nil || !chk.Enabled() || len(lines) == 0 {
		return false
	}
	for _, l := range lines {
		if chk.Check(ctx, "lyrics", l.Text, l.Translation) {
			return true
		}
		if len(l.Words) > 0 {
			var joined strings.Builder
			for _, w := range l.Words {
				joined.WriteString(w.Text)
				// 对中文单字词元（SpreadWords 拆分产物）由 joined 整行覆盖，
				// 仅对含 ASCII 字母数字的词元补充单独检查，大幅减少逐字扫描开销。
				if hasASCIIAlnum(w.Text) && chk.Check(ctx, "lyrics", w.Text) {
					return true
				}
			}
			if s := joined.String(); s != "" && s != l.Text && chk.Check(ctx, "lyrics", s) {
				return true
			}
		}
	}
	return false
}

func hasASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

// Lookup returns q's lyrics, sharing one upstream lookup with every other
// caller asking for the same track at the same time. It answers
// StatusUnavailable rather than an error: the endpoint reports that the
// sources couldn't be asked and clients may retry.
func (s *Service) Lookup(ctx context.Context, q Query) Result {
	if strings.TrimSpace(q.Name) == "" {
		return Result{Status: StatusNone}
	}
	// A cached answer is not a new upstream lookup: it doesn't wait for
	// another caller's flight, and it doesn't count against the minute's
	// limit (so many rooms asking for the same cached lyrics can't make
	// them unavailable).
	if lines, source, ok := s.sources.cached(q); ok {
		if len(lines) == 0 || IsBlocked(ctx, s.checker(), lines) {
			return Result{Status: StatusNone}
		}
		return Result{Status: StatusFound, Source: source, Lines: lines}
	}
	key := q.ID
	if key == "" {
		key = q.Name + "\x00" + q.Artist
	}

	s.mu.Lock()
	if f := s.inflight[key]; f != nil {
		s.mu.Unlock()
		return waitFor(ctx, f)
	}
	if !s.allowLocked(time.Now()) {
		s.mu.Unlock()
		return Result{Status: StatusUnavailable, Err: ErrRateLimited}
	}
	f := &flight{done: make(chan struct{})}
	s.inflight[key] = f
	s.mu.Unlock()

	res := s.do(ctx, q)
	f.lines, f.source, f.err = res.Lines, res.Source, res.Err

	// Close first, then remove: a caller arriving in between joins this
	// finished flight instead of starting another.
	close(f.done)
	s.mu.Lock()
	delete(s.inflight, key)
	s.mu.Unlock()
	return res
}

func waitFor(ctx context.Context, f *flight) Result {
	select {
	case <-f.done:
		if f.err != nil {
			return Result{Status: StatusUnavailable, Err: f.err}
		}
		if len(f.lines) == 0 {
			return Result{Status: StatusNone}
		}
		return Result{Status: StatusFound, Source: f.source, Lines: f.lines}
	case <-ctx.Done():
		return Result{Status: StatusUnavailable, Err: ctx.Err()}
	}
}

func (s *Service) do(ctx context.Context, q Query) Result {
	if err := ctx.Err(); err != nil {
		return Result{Status: StatusUnavailable, Err: err}
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return Result{Status: StatusUnavailable, Err: ctx.Err()}
	}
	// The shared lookup isn't tied to one client's request context: if it
	// disconnects, the others waiting for it still get the answer.
	lctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	lines, source, err := s.sources.FindWithSource(lctx, q)
	if err != nil {
		return Result{Status: StatusUnavailable, Err: err}
	}
	if len(lines) == 0 || IsBlocked(lctx, s.checker(), lines) {
		return Result{Status: StatusNone}
	}
	return Result{Status: StatusFound, Source: source, Lines: lines}
}

// allowLocked counts a new lookup against the minute's limit. A negative
// PerMinute disables the limit.
func (s *Service) allowLocked(now time.Time) bool {
	if s.perMinute < 0 {
		return true
	}
	if now.Sub(s.windowStart) >= time.Minute {
		s.windowStart, s.windowCount = now, 0
	}
	if s.windowCount >= s.perMinute {
		return false
	}
	s.windowCount++
	return true
}

// Prefetch looks up a track's lyrics in the background, as when a new song
// starts, so the endpoint has them ready. A track prefetched recently isn't
// asked for again; the cache would answer it cheaply anyway, but the file
// needn't be read and parsed on every event.
func (s *Service) Prefetch(track domain.Track) {
	if q, ok := QueryForTrack(track); ok {
		s.PrefetchQuery(q)
	}
}

// PrefetchQuery is Prefetch for a query already built.
func (s *Service) PrefetchQuery(q Query) {
	now := time.Now()
	s.prefetchMu.Lock()
	if until, ok := s.prefetched[q.ID]; ok && now.Before(until) {
		s.prefetchMu.Unlock()
		return
	}
	// The map is capped at 1024; expired entries are dropped when it fills.
	// There is no background sweeper, so memory stays bounded and no
	// goroutine is left running.
	if len(s.prefetched) >= 1024 {
		for id, until := range s.prefetched {
			if now.After(until) {
				delete(s.prefetched, id)
			}
		}
	}
	s.prefetched[q.ID] = now.Add(10 * time.Minute)
	s.prefetchMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.timeout+2*time.Second)
		defer cancel()
		_ = s.Lookup(ctx, q) // prefetch is best effort
	}()
}

// CanLookUp reports whether a track's lyrics can be looked up: a video, or a
// song of a plugin.
func CanLookUp(track domain.Track) bool {
	return track.Source == "youtube" || track.Capabilities.AudioStream
}

// QueryForTrack makes a lyrics query of a track. Songs of plugins
// go by the same rules as YouTube videos: some plugins are of video sites.
func QueryForTrack(track domain.Track) (Query, bool) {
	if !CanLookUp(track) || strings.TrimSpace(track.SourceID) == "" || track.DurationSec == nil {
		return Query{}, false
	}
	secs := *track.DurationSec
	if secs <= 0 {
		return Query{}, false
	}
	title := strings.TrimSpace(track.Title)
	if title == "" {
		return Query{}, false
	}
	name := CleanTitle(title)
	if strings.TrimSpace(name) == "" {
		name = title
	}
	return Query{
		ID:       track.Source + ":" + track.SourceID,
		Name:     name,
		Artist:   strings.TrimSpace(track.Artist),
		Title:    title,
		Duration: time.Duration(secs * float64(time.Second)),
	}, true
}

// SourcesFromEnv builds the three sources, all on unless their environment
// variable is off/0/false/no:
//
//	MUSICGO_LYRICS_LRCLIB, MUSICGO_LYRICS_NETEASE, MUSICGO_LYRICS_QQ
//
// NetEase comes first, as it has word times and translations.
func SourcesFromEnv(getenv func(string) string, cacheDir string, client *http.Client) *Sources {
	if getenv == nil {
		getenv = os.Getenv
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	s := &Sources{Cache: cacheDir}
	if sourceOn(getenv, "MUSICGO_LYRICS_NETEASE") {
		s.All = append(s.All, &NetEase{HTTP: client})
	}
	if sourceOn(getenv, "MUSICGO_LYRICS_LRCLIB") {
		s.All = append(s.All, &LRCLIB{HTTP: client})
	}
	if sourceOn(getenv, "MUSICGO_LYRICS_QQ") {
		s.All = append(s.All, &QQ{HTTP: client})
	}
	return s
}

// OptionsFromEnv reads MUSICGO_LYRICS_RATE_PER_MIN into Options. An absent
// or unparsable value keeps the default (120 lookups a minute); a negative
// value means no limit.
func OptionsFromEnv(getenv func(string) string) Options {
	if getenv == nil {
		getenv = os.Getenv
	}
	var opt Options
	if v := strings.TrimSpace(getenv("MUSICGO_LYRICS_RATE_PER_MIN")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			opt.PerMinute = n
		}
	}
	return opt
}

func sourceOn(getenv func(string) string, key string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(key))) {
	case "", "1", "on", "true", "yes":
		return true
	default:
		return false
	}
}
