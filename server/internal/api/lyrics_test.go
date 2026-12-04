// MusicGo: tests for GET /v1/rooms/{room_id}/lyrics: membership, current or
// queued entries only, found/none/unavailable, and prefetch on playback.
package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
	youtubesrc "github.com/luckybot-dev/MusicGo/server/internal/source/youtube"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

type stubLyricsSource struct {
	find func(lyrics.Query) (lyrics.Found, error)

	mu    sync.Mutex
	asked []string
}

func (s *stubLyricsSource) Name() string { return "stub" }

func (s *stubLyricsSource) Find(_ context.Context, q lyrics.Query) (lyrics.Found, error) {
	s.mu.Lock()
	s.asked = append(s.asked, q.ID)
	s.mu.Unlock()
	if s.find == nil {
		return lyrics.Found{}, nil
	}
	return s.find(q)
}

func (s *stubLyricsSource) askedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.asked))
	copy(out, s.asked)
	return out
}

func (s *stubLyricsSource) askedCount(id string) int {
	n := 0
	for _, got := range s.askedIDs() {
		if got == id {
			n++
		}
	}
	return n
}

// newLyricsEnv builds an app whose lyrics service asks one stub source. The
// app maps any track to a query, as production maps YouTube tracks.
func newLyricsEnv(t *testing.T, src *stubLyricsSource) *testEnv {
	t.Helper()
	return newLyricsEnvWithQuery(t, src, func(tr domain.Track) (lyrics.Query, bool) {
		d := 200.0
		if tr.DurationSec != nil && *tr.DurationSec > 0 {
			d = *tr.DurationSec
		}
		return lyrics.Query{
			ID: "fake:" + tr.SourceID, Name: tr.Title, Artist: tr.Artist, Title: tr.Title,
			Duration: time.Duration(d * float64(time.Second)),
		}, true
	})
}

// newLyricsEnvWithQuery is newLyricsEnv with a custom track-to-query mapping.
func newLyricsEnvWithQuery(t *testing.T, src *stubLyricsSource, query func(domain.Track) (lyrics.Query, bool)) *testEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "lyrics.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	reg := source.NewRegistry()
	reg.Register(fakesrc.New())
	reg.Register(youtubesrc.New("", "", nil, st))
	logger := newTestLogger(t)
	rt, err := server.New(server.Config{DBPath: dbPath, EventKeep: 2000, PruneEvery: 512}, st, domain.RealClock{}, reg, logger)
	if err != nil {
		t.Fatal(err)
	}
	svc := lyrics.NewService(&lyrics.Sources{All: []lyrics.Source{src}, Cache: t.TempDir()},
		lyrics.Options{Timeout: 2 * time.Second, SourceTimeout: time.Second, PerMinute: -1})
	app := New(rt, st, reg, domain.RealClock{}, logger, 10, svc)
	app.QueryForLyrics = query
	rt.SetPlaybackStarted(func(_ string, current, next *domain.Track) {
		for _, tr := range []*domain.Track{current, next} {
			if tr == nil {
				continue
			}
			if q, ok := query(*tr); ok {
				svc.PrefetchQuery(q)
			}
		}
	})
	srv := httptest.NewServer(app.Routes())
	env := &testEnv{t: t, srv: srv, st: st, rt: rt, dbPath: dbPath, tokens: map[string]string{}, users: map[string]*store.User{}}
	t.Cleanup(func() { env.rt.Close(); env.srv.Close() })
	return env
}

const lyricsFoundLRC = "[00:12.00]春日影\n[00:15.50]悴んだ心 ふるえる眼差し\n"

func foundStub() *stubLyricsSource {
	return &stubLyricsSource{find: func(lyrics.Query) (lyrics.Found, error) {
		return lyrics.Found{LRC: lyricsFoundLRC, Translation: "[00:12.00]春日之影\n"}, nil
	}}
}

func TestLyricsEndpointFound(t *testing.T) {
	env := newLyricsEnv(t, foundStub())
	env.newUser("alice", domain.KindHuman)
	c := env.client("alice")
	roomID, _ := c.createRoom("歌词房")
	code, out, raw := c.enqueue(roomID, "fake://track/s1?duration=257&title=Song&artist=Artist", nil)
	if code != 200 {
		t.Fatalf("enqueue: %d %s", code, raw)
	}
	entryID := out["entry"].(map[string]any)["id"].(string)

	code, body, raw := c.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+entryID, nil)
	if code != 200 {
		t.Fatalf("lyrics: %d %s", code, raw)
	}
	if body["entry_id"] != entryID || body["status"] != "found" || body["source"] != "stub" {
		t.Fatalf("response %s", raw)
	}
	lines := body["lines"].([]any)
	if len(lines) != 2 {
		t.Fatalf("lines %s", raw)
	}
	first := lines[0].(map[string]any)
	if first["at_ms"].(float64) != 12000 || first["text"] != "春日影" || first["translation"] != "春日之影" {
		t.Errorf("line 1 %v", first)
	}
	if words := first["words"].([]any); len(words) == 0 {
		t.Errorf("line 1 has no words: %v", first)
	}
}

func TestLyricsEndpointOnlyCurrentOrQueued(t *testing.T) {
	env := newLyricsEnv(t, foundStub())
	env.newUser("alice", domain.KindHuman)
	env.newUser("bob", domain.KindHuman)
	alice, bob := env.client("alice"), env.client("bob")
	roomID, _ := alice.createRoom("歌词房")

	// 队列里的条目也可以查。
	_, outA, _ := alice.enqueue(roomID, "fake://track/a?duration=100&title=A&artist=AA", nil)
	_, out2, _ := alice.enqueue(roomID, "fake://track/b?duration=100&title=B&artist=BB", nil)
	currentID := outA["entry"].(map[string]any)["id"].(string)
	queuedID := out2["entry"].(map[string]any)["id"].(string)
	if code, body, raw := alice.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+queuedID, nil); code != 200 || body["status"] != "found" {
		t.Fatalf("queued: %d %s", code, raw)
	}

	// 不是成员：403；不存在的条目：404；缺参数：400。
	if code, _, raw := bob.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+queuedID, nil); code != 403 {
		t.Errorf("non-member: %d %s", code, raw)
	}
	if code, _, raw := alice.do("GET", "/rooms/"+roomID+"/lyrics?entry_id=e_nope", nil); code != 404 {
		t.Errorf("unknown entry: %d %s", code, raw)
	}
	if code, _, raw := alice.do("GET", "/rooms/"+roomID+"/lyrics", nil); code != 400 {
		t.Errorf("missing entry_id: %d %s", code, raw)
	}

	// 播过、已进历史的条目：不再是当前或队列中的条目，404。
	if code, _, raw := alice.do("POST", "/rooms/"+roomID+"/playback/skip", map[string]any{"entry_id": currentID}); code != 200 {
		t.Fatalf("skip: %d %s", code, raw)
	}
	if code, _, raw := alice.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+currentID, nil); code != 404 {
		t.Errorf("history entry: %d %s", code, raw)
	}
}

func TestLyricsEndpointStatuses(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		env := newLyricsEnv(t, &stubLyricsSource{})
		env.newUser("alice", domain.KindHuman)
		c := env.client("alice")
		roomID, _ := c.createRoom("r")
		_, out, _ := c.enqueue(roomID, "fake://track/none?duration=100&title=N&artist=NN", nil)
		entryID := out["entry"].(map[string]any)["id"].(string)
		code, body, raw := c.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+entryID, nil)
		if code != 200 || body["status"] != "none" || body["source"] != "" {
			t.Fatalf("%d %s", code, raw)
		}
		if lines, ok := body["lines"].([]any); !ok || len(lines) != 0 {
			t.Errorf("lines %s", raw)
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		env := newLyricsEnv(t, &stubLyricsSource{find: func(lyrics.Query) (lyrics.Found, error) {
			return lyrics.Found{}, errors.New("source is down")
		}})
		env.newUser("alice", domain.KindHuman)
		c := env.client("alice")
		roomID, _ := c.createRoom("r")
		_, out, _ := c.enqueue(roomID, "fake://track/down?duration=100&title=D&artist=DD", nil)
		entryID := out["entry"].(map[string]any)["id"].(string)
		code, body, raw := c.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+entryID, nil)
		if code != 200 || body["status"] != "unavailable" {
			t.Fatalf("%d %s", code, raw)
		}
	})
}

// Starting a track prefetches it and the next one, so asking for the current
// track's lyrics doesn't go upstream again.
func TestLyricsPrefetchOnPlayback(t *testing.T) {
	src := foundStub()
	env := newLyricsEnv(t, src)
	env.newUser("alice", domain.KindHuman)
	c := env.client("alice")
	roomID, _ := c.createRoom("r")
	_, outA, _ := c.enqueue(roomID, "fake://track/a?duration=100&title=A&artist=AA", nil)
	c.enqueue(roomID, "fake://track/b?duration=100&title=B&artist=BB", nil)
	c.enqueue(roomID, "fake://track/c?duration=100&title=C&artist=CC", nil)
	entryA := outA["entry"].(map[string]any)["id"].(string)

	waitAsked(t, src, "fake:a")
	// A's lyrics are cached from the prefetch; asking for them is free.
	if code, body, raw := c.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+entryA, nil); code != 200 || body["status"] != "found" {
		t.Fatalf("lyrics A: %d %s", code, raw)
	}
	if n := src.askedCount("fake:a"); n != 1 {
		t.Errorf("A asked %d times after prefetch, want 1", n)
	}

	// A skip starts B, with C next: both are prefetched.
	if code, _, raw := c.do("POST", "/rooms/"+roomID+"/playback/skip", map[string]any{"entry_id": entryA}); code != 200 {
		t.Fatalf("skip: %d %s", code, raw)
	}
	waitAsked(t, src, "fake:b")
	waitAsked(t, src, "fake:c")
}

func waitAsked(t *testing.T, src *stubLyricsSource, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if src.askedCount(id) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was not prefetched; asked %v", id, src.askedIDs())
}

// A YouTube video whose duration isn't known yet isn't "no lyrics": it can be
// checked once the length arrives. A track type that is never checked is none.
func TestLyricsEndpointUnknownDuration(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"youtube", "youtube", "unavailable"},
		{"fake", "fake", "none"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLyricsEnvWithQuery(t, foundStub(), func(domain.Track) (lyrics.Query, bool) {
				return lyrics.Query{}, false
			})
			env.newUser("alice", domain.KindHuman)
			c := env.client("alice")
			roomID, _ := c.createRoom("r")
			_, out, raw := c.enqueue(roomID, "fake://track/nodur?duration=100&title=Song&artist=Artist", nil)
			if out == nil {
				t.Fatalf("enqueue: %s", raw)
			}
			entryID := out["entry"].(map[string]any)["id"].(string)
			if err := env.rt.Mutate(roomID, func(rd *domain.Room, _ server.Live) ([]domain.Event, error) {
				rd.Current.Track.Source = tc.source
				rd.Current.Track.SourceID = "vid"
				rd.Current.Track.DurationSec = nil
				return nil, nil
			}); err != nil {
				t.Fatal(err)
			}
			code, body, raw := c.do("GET", "/rooms/"+roomID+"/lyrics?entry_id="+entryID, nil)
			if code != 200 || body["status"] != tc.want {
				t.Fatalf("%d %s, want status %q", code, raw, tc.want)
			}
		})
	}
}
