// 来源：github.com/aronnaxlin/mygoify internal/lyrics（提交 acaaa9447c092e5e924407f100f14d1c36fce3d9）。
// 许可：AGPL-3.0（原仓库 LICENSE）。网易云签名部分另来自 Lyricify Lyrics Helper
// （WXRIW/Lyricify-Lyrics-Helper，Apache-2.0）。
// MusicGo 改动：以 "MusicGo:" 开头的注释标出；User-Agent 改为 MusicGo。

package lyrics

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// missAgain is how long a track with no lyrics waits before it is
	// asked for again: someone may have added them.
	missAgain = 7 * 24 * time.Hour
	// grace is how long what a source found is shown after: the sources
	// still asked have that long to better it, with word times or a
	// translation. A song without a translation waits no longer, as
	// LRCLIB has none to give and may take a minute to say it is busy.
	grace = 1500 * time.Millisecond
)

// A Source finds a track's lyrics, somewhere.
type Source interface {
	// Name is how the source is known in the cache of its answers.
	Name() string
	// Find returns the lyrics of q, none if the source has none, and an
	// error only if it couldn't be asked: that is not kept as the track
	// having no lyrics, and asking again may find them.
	Find(ctx context.Context, q Query) (Found, error)
}

// Found is what a source has of a track's lyrics: its lines, word-timed in
// YRC where it has them, else timed in LRC, and the translation of the
// lines.
type Found struct {
	LRC, Translation, YRC string
}

// Lines returns the lines to show of what was found, or none. An
// instrumental has none: NetEase and QQ Music serve one a line saying it
// has no words, and at most who made it.
func (f Found) Lines() []Line {
	lines := Build(f.LRC, f.Translation, f.YRC)
	for _, l := range lines {
		if !IsCredit(l.Text) && !wordless(l.Text) {
			return lines
		}
	}
	return nil
}

// wordless reports whether a line says the song has no words, as
// NetEase's "纯音乐，请欣赏" and QQ Music's "此歌曲为没有填词的纯音乐，请您欣赏".
func wordless(text string) bool {
	return strings.Contains(text, "纯音乐") || strings.Contains(text, "純音樂")
}

// Sources asks all its sources at once for a track's lyrics: word-timed
// lines win over lines timed by line, with the translation of a source
// that has one. Once something shows, the others are waited for only
// grace longer. What it finds, and what
// it doesn't, it keeps in Cache, by track.
type Sources struct {
	All   []Source
	Cache string // the directory of what was found; none if empty

	// MusicGo: how long one source may take before it is treated as
	// unreachable, so a stuck source can't hold up the others. Zero
	// means sourceTimeout.
	SourceTimeout time.Duration

	now   func() time.Time
	after func(time.Duration) <-chan time.Time // how long a wait ends, time.After unless a test sets it

	breakerMu sync.Mutex
	breaker   map[string]*sourceBreaker
}

// sourceBreaker is one source's run of failures and the pause they earned.
type sourceBreaker struct {
	fails       int
	pausedUntil time.Time
}

// MusicGo: a source that takes longer than this is treated as unreachable.
const sourceTimeout = 4 * time.Second

// matchVersion is bumped when search or matching rules change, so a miss
// kept by older rules is asked again instead of hiding a match the new rules
// would find. 0 is a cache file from before versioning; found lyrics are
// still the same lyrics and stay valid across versions.
const matchVersion = 1

// MusicGo: after breakerAfter failures in a row a source is left alone for
// breakerPause, so a broken source (as NetEase can be from some servers) doesn't make
// every otherwise-fine track unavailable.
const (
	breakerAfter = 5
	breakerPause = 10 * time.Minute
)

// ErrAllPaused says every source is paused after repeated failures; asking
// again after the pause may work.
var ErrAllPaused = errors.New("lyrics: all sources are paused")

// A pick is a track a source may have the lyrics of, as it compares to
// the query.
type pick struct {
	Name      string
	Artist    string // MusicGo: the source's artist credit, to check against YouTube's title and channel
	Length    time.Duration
	Album     string
	HasLyrics bool
}

// nearestOf returns the index of the pick nearest q in length, within
// near, and of q's album if several are as near: soundtracks and singles
// carry the same song. Of as near ones, a cover, a sped-up or a live take
// comes after the song itself, or the song after one if q is one, and
// else the one found first, as a source ranks the song itself first. It returns -1 if none
// is near.
//
// Lengths are compared to the second: Spotify's queue gives them so. To
// the half second, a cover 0.2 seconds off the queue's 288 won over the
// song itself, 0.36 seconds off, and its lyrics didn't keep time.
func nearestOf(picks []pick, q Query, near time.Duration) int {
	best := -1
	var bestKey [3]int
	for i, p := range picks {
		if !p.HasLyrics {
			continue
		}
		// MusicGo: YouTube titles and channel names often aren't the
		// artist, so a candidate counts only when both its name and its
		// artist appear in the video's title and channel. Queries that
		// didn't come from YouTube (no Title) are left as they were.
		if q.Title != "" && !confirmed(p, q) {
			continue
		}
		g := p.Length - q.Duration
		if g < 0 {
			g = -g
		}
		g = g.Round(time.Second)
		if g > near {
			continue
		}
		key := [3]int{0, int(g / time.Second), 1}
		if otherTake(p.Name) != otherTake(q.Name) {
			key[0] = 1
		}
		// Of as near ones, the album's: only when asked with one, else
		// every pick without an album would win over the one before it.
		if q.Album != "" && strings.EqualFold(p.Album, q.Album) {
			key[2] = 0
		}
		if best < 0 || less(key, bestKey) {
			best, bestKey = i, key
		}
	}
	return best
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// takeMarks are what the names of covers, sped-up, live and other takes
// of a song carry, as "麦恩莉(1.2X)" or "麦恩莉 (Cover 方大同)".
var takeMarks = regexp.MustCompile(`(?i)\bcover\b|翻唱|翻自|\blive\b|伴奏|instrumental|karaoke|\bremix\b|\bdj\b|dj版|\d(\.\d+)?\s*x\b|倍速|加速|降调|升调|版[)）]`)

// otherTake says whether a name is that of another take of a song.
func otherTake(name string) bool { return takeMarks.MatchString(name) }

// kept is what the cache keeps of a track: its lyrics, empty when there
// are none, when they were asked for, the source that had them, and the
// sources asked then, so that turning one on asks again.
type kept struct {
	At          time.Time
	LRC         string
	Translation string
	YRC         string
	Source      string // a source's name; empty for lrclib, as the oldest kept
	Asked       string // their names, comma-separated; empty for lrclib
	Match       int    // matchVersion when kept; 0 before versioning
}

// Find returns the timed lines of q, or none if no source has them, and an
// error only if one couldn't be asked: that isn't kept, and asking again
// may find them.
func (s *Sources) Find(ctx context.Context, q Query) ([]Line, error) {
	lines, _, err := s.FindWithSource(ctx, q)
	return lines, err
}

// cached answers q from the cache when it can, without asking any source:
// lyrics found before, or a miss the same sources answered within missAgain.
// Service uses it to keep cache hits out of the rate limit.
func (s *Sources) cached(q Query) ([]Line, string, bool) {
	// A track not named yet, as Soloist's first of a context another
	// device plays, has nothing to look for, and the sources refuse it. It
	// isn't kept, as the name may come.
	if strings.TrimSpace(q.Name) == "" {
		return nil, "", false
	}
	k, ok := s.load(q.ID)
	if !ok {
		return nil, "", false
	}
	// ponytail: lyrics found once are kept for good, even if a source
	// turned on later has word times of them; ask again when a source
	// that has them is turned on, if that turns out to matter.
	if k.LRC != "" || k.YRC != "" {
		return k.found().Lines(), k.source(), true
	}
	// A miss from older matching rules is asked again: the rule change may
	// find what the old one couldn't. Found lyrics are kept as they are.
	if k.Match != matchVersion {
		return nil, "", false
	}
	// A miss kept when no source was on says nothing about the sources now
	// on: ask again. Files from before sources were recorded also have an
	// empty Asked, so they are asked once more, which is harmless.
	if k.Asked == "" && len(s.All) > 0 {
		return nil, "", false
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	at := now()
	if at.Sub(k.At) < missAgain && k.asked() == sourceNames(s.activeSources(at)) {
		return nil, "", true
	}
	return nil, "", false
}

// FindWithSource is Find, with the name of the source the lines came from,
// so the API can tell clients where its lyrics are from.
func (s *Sources) FindWithSource(ctx context.Context, q Query) ([]Line, string, error) {
	if lines, source, ok := s.cached(q); ok {
		return lines, source, nil
	}
	// A track not named yet has nothing to look for; cached refused it
	// above, and the sources would too.
	if strings.TrimSpace(q.Name) == "" {
		return nil, "", nil
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	active := s.activeSources(now())
	if len(active) == 0 {
		// No source is configured: there is nothing to ask, and the track
		// has no lyrics as far as this server is concerned.
		if len(s.All) == 0 {
			s.store(q.ID, kept{At: now(), Asked: "", Match: matchVersion})
			return nil, "", nil
		}
		// Every source is paused after repeated failures. That isn't the
		// track having no lyrics; asking again after the pause may work.
		return nil, "", ErrAllPaused
	}
	asked := sourceNames(active)

	// Asked at once: a source that has lyrics in a third of a second
	// isn't waited for while another times out for a minute.
	type answer struct {
		from  string
		found Found
		err   error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan answer, len(active))
	timeout := s.SourceTimeout
	if timeout <= 0 {
		timeout = sourceTimeout
	}
	for _, src := range active {
		go func(src Source) {
			sctx, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			f, err := src.Find(sctx, q)
			// The lookup ends early when another source found lyrics, which
			// cancels those still asking; being canceled then isn't a
			// failure of this source.
			if ctx.Err() == nil {
				s.note(src.Name(), err, now())
			}
			answers <- answer{src.Name(), f, err}
		}(src)
	}
	// keep stores what was found, and returns its lines.
	keep := func(f Found, from string) ([]Line, string, error) {
		s.store(q.ID, kept{At: now(), LRC: f.LRC, Translation: f.Translation, YRC: f.YRC, Source: from, Asked: asked, Match: matchVersion})
		return f.Lines(), from, nil
	}

	after := s.after
	if after == nil {
		after = time.After
	}
	var best Found
	var translation, from string
	var errs []error
	var betterWait <-chan time.Time // ends the wait for better, once there is something to show
	for range active {
		var a answer
		if betterWait == nil {
			a = <-answers
		} else {
			select {
			case a = <-answers:
			case <-betterWait:
				// Those still asked may have better, but what is there
				// shows now.
				cancel()
				return keep(best, from)
			}
		}
		if a.err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.from, a.err))
			continue
		}
		// A source that says the song has no words may have taken another
		// for it: a source with lyrics of it wins.
		if a.found.Lines() == nil {
			a.found = Found{}
		}
		// A source may have the translation of lines another has: of
		// whichever source has one of its own, the first, else the first
		// translation of any.
		if a.found.Translation != "" && translation == "" && (a.found.LRC != "" || a.found.YRC != "") {
			translation = a.found.Translation
		}
		switch {
		case a.found.YRC != "" && best.YRC == "":
			best, from = a.found, a.from
		case a.found.LRC != "" && best.LRC == "" && best.YRC == "":
			best, from = a.found, a.from
		}
		if best.Translation == "" {
			best.Translation = translation
		}
		// Word times and their translation can't be bettered: the sources
		// still asked aren't waited for.
		if best.YRC != "" && best.Translation != "" {
			cancel()
			return keep(best, from)
		}
		if betterWait == nil && (best.LRC != "" || best.YRC != "") {
			betterWait = after(grace)
		}
	}
	if best.Translation == "" {
		best.Translation = translation
	}
	if best.LRC != "" || best.YRC != "" {
		return keep(best, from)
	}
	// A source that couldn't be asked may have them: not kept as none.
	if len(errs) > 0 {
		return nil, "", errors.Join(errs...)
	}
	s.store(q.ID, kept{At: now(), Asked: asked, Match: matchVersion})
	return nil, "", nil
}

// paused reports whether a source is paused after repeated failures. A pause
// that has ended is cleared, so the source is tried again with a fresh count.
func (s *Sources) paused(name string, now time.Time) bool {
	s.breakerMu.Lock()
	defer s.breakerMu.Unlock()
	if s.breaker == nil {
		return false
	}
	st := s.breaker[name]
	if st == nil || st.pausedUntil.IsZero() {
		return false
	}
	if now.Before(st.pausedUntil) {
		return true
	}
	st.pausedUntil = time.Time{}
	st.fails = 0
	return false
}

// note records a source's answer for the breaker: a failure counts towards a
// pause, while a success clears both the count and any pause.
func (s *Sources) note(name string, err error, now time.Time) {
	s.breakerMu.Lock()
	defer s.breakerMu.Unlock()
	if s.breaker == nil {
		s.breaker = map[string]*sourceBreaker{}
	}
	st := s.breaker[name]
	if st == nil {
		st = &sourceBreaker{}
		s.breaker[name] = st
	}
	if err == nil {
		st.fails = 0
		st.pausedUntil = time.Time{}
		return
	}
	st.fails++
	if st.fails >= breakerAfter {
		st.pausedUntil = now.Add(breakerPause)
		st.fails = 0
	}
}

// activeSources is the sources not paused now, in the order they are asked.
func (s *Sources) activeSources(now time.Time) []Source {
	active := make([]Source, 0, len(s.All))
	for _, src := range s.All {
		if !s.paused(src.Name(), now) {
			active = append(active, src)
		}
	}
	return active
}

// sourceNames joins the names of the sources asked, as the cache keeps them.
func sourceNames(sources []Source) string {
	names := make([]string, len(sources))
	for i, src := range sources {
		names[i] = src.Name()
	}
	return strings.Join(names, ",")
}

func (k kept) found() Found {
	return Found{LRC: k.LRC, Translation: k.Translation, YRC: k.YRC}
}

// asked is the sources asked when kept, the only one there was before
// there were others.
func (k kept) asked() string {
	if k.Asked == "" {
		return "lrclib"
	}
	return k.Asked
}

// source is where the kept lyrics came from; older files were LRCLIB's.
func (k kept) source() string {
	if k.Source == "" {
		return "lrclib"
	}
	return k.Source
}

// file is where a track's lyrics are kept. The id is "source:track id",
// which may hold any character YouTube allows (uppercase, '-', '_'), so it
// is encoded URL-safe and without padding: the name is reversible and has
// nothing a filesystem treats specially.
func (s *Sources) file(id string) string {
	if s.Cache == "" || id == "" {
		return ""
	}
	return filepath.Join(s.Cache, base64.RawURLEncoding.EncodeToString([]byte(id))+".json")
}

func (s *Sources) load(id string) (kept, bool) {
	var k kept
	f := s.file(id)
	if f == "" {
		return k, false
	}
	b, err := os.ReadFile(f)
	if err != nil || json.Unmarshal(b, &k) != nil {
		return k, false
	}
	return k, true
}

func (s *Sources) store(id string, k kept) {
	f := s.file(id)
	if f == "" {
		return
	}
	b, err := json.Marshal(k)
	if err != nil {
		return
	}
	dir := filepath.Dir(f)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	// Written whole under a unique temporary name, then renamed: a crash
	// leaves the old file, and writers in other processes sharing the cache
	// don't overwrite each other's partial write.
	tmp, err := os.CreateTemp(dir, filepath.Base(f)+".tmp-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return
	}
	if err := os.Rename(name, f); err != nil {
		os.Remove(name)
	}
}
