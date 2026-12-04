package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

// audioStub 是一个由服务端取音频的音源。
type audioStub struct {
	audio  func() (source.Audio, error)
	lyrics *source.Lyrics
	asked  atomic.Int32
}

func (s *audioStub) Name() string { return "stub" }
func (s *audioStub) Capabilities() domain.Capabilities {
	return domain.Capabilities{BackgroundPlayback: true, AudioStream: true}
}
func (s *audioStub) MatchURL(string) bool { return false }
func (s *audioStub) Resolve(context.Context, string) (domain.Track, error) {
	return domain.Track{}, source.Err(source.CodeUnsupportedURL, "no")
}
func (s *audioStub) ResolveID(_ context.Context, id string) (domain.Track, error) {
	d := 100.0
	return domain.Track{Source: "stub", SourceID: id, Title: "歌 " + id, DurationSec: &d, Capabilities: s.Capabilities()}, nil
}
func (s *audioStub) Search(context.Context, string, int) ([]domain.Track, error) { return nil, nil }
func (s *audioStub) Audio(context.Context, string) (source.Audio, error) {
	s.asked.Add(1)
	return s.audio()
}
func (s *audioStub) Lyrics(context.Context, string) (*source.Lyrics, error) { return s.lyrics, nil }

// playStub 建一个正在放 stub 歌曲的房间，返回房主、房间和当前条目。
func playStub(t *testing.T, stub *audioStub) (*testEnv, *testClient, string, string) {
	t.Helper()
	env := newEnv(t)
	env.reg.Register(stub)
	env.reg.RegisterAudio("stub", "测试插件", stub)
	env.newUser("owner", domain.KindHuman)
	c := env.client("owner")
	room, _ := c.createRoom("r")
	if code, _, raw := c.do("POST", "/rooms/"+room+"/queue", map[string]any{"source": "stub", "track_id": "1"}); code != 200 {
		t.Fatalf("enqueue: %d %s", code, raw)
	}
	return env, c, room, c.playback(room)["entry_id"].(string)
}

func ticket(t *testing.T, c *testClient, room, entry string) string {
	t.Helper()
	code, out, raw := c.do("POST", "/rooms/"+room+"/playback/stream", map[string]any{"entry_id": entry})
	if code != 200 {
		t.Fatalf("ticket: %d %s", code, raw)
	}
	return out["url"].(string)
}

func fetch(t *testing.T, env *testEnv, path string, header ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", env.srv.URL+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestStreamRelay(t *testing.T) {
	var refuse atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://example.com/" || r.Header.Get("Authorization") != "" {
			t.Errorf("upstream headers: %v", r.Header)
		}
		if refuse.Swap(false) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Set-Cookie", "secret=1")
		http.ServeContent(w, r, "a.mp3", time.Time{}, strings.NewReader("0123456789"))
	}))
	defer up.Close()
	stub := &audioStub{audio: func() (source.Audio, error) {
		return source.Audio{URL: up.URL + "/a?key=secret", Type: "mp3", Headers: map[string]string{"Referer": "https://example.com/"}, AllowPrivate: true}, nil
	}}
	env, c, room, entry := playStub(t, stub)
	u := ticket(t, c, room, entry)

	res, body := fetch(t, env, u, "Range", "bytes=2-4")
	if res.StatusCode != 206 || body != "234" || res.Header.Get("Content-Range") != "bytes 2-4/10" || res.Header.Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("range: %d %q %v", res.StatusCode, body, res.Header)
	}
	if res.Header.Get("Set-Cookie") != "" {
		t.Error("upstream cookies must not reach the client")
	}
	if _, body = fetch(t, env, u); body != "0123456789" {
		t.Fatalf("whole: %q", body)
	}
	if n := stub.asked.Load(); n != 1 {
		t.Errorf("asked the plugin %d times, want once", n)
	}
	// 地址过期：自动重新要一次。
	refuse.Store(true)
	if res, _ = fetch(t, env, u); res.StatusCode != 200 || stub.asked.Load() != 2 {
		t.Errorf("expired: %d, asked %d", res.StatusCode, stub.asked.Load())
	}

	// 外人和旧条目都换不到地址；随便猜的地址无效。
	env.newUser("other", domain.KindHuman)
	if code, _, _ := env.client("other").do("POST", "/rooms/"+room+"/playback/stream", map[string]any{"entry_id": entry}); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _, _ := c.do("POST", "/rooms/"+room+"/playback/stream", map[string]any{"entry_id": "e_old"}); code != 409 {
		t.Errorf("stale entry: %d", code)
	}
	if res, _ = fetch(t, env, "/v1/stream/guess"); res.StatusCode != 404 {
		t.Errorf("guess: %d", res.StatusCode)
	}
	// 被移出房间后，已经换到的地址也失效。
	env.newUser("kicked", domain.KindHuman)
	k := env.client("kicked")
	if code := k.join(room, c.snapshot(room)["invite_code"].(string)); code != 200 {
		t.Fatalf("join: %d", code)
	}
	ku := ticket(t, k, room, entry)
	if res, _ = fetch(t, env, ku); res.StatusCode != 200 {
		t.Fatalf("member: %d", res.StatusCode)
	}
	if code, _, raw := c.do("POST", "/rooms/"+room+"/members/"+env.users["kicked"].ID+"/kick", nil); code >= 300 {
		t.Fatalf("kick: %d %s", code, raw)
	}
	if res, _ = fetch(t, env, ku); res.StatusCode != http.StatusGone {
		t.Errorf("after kick: %d", res.StatusCode)
	}
	// 切歌后失效。
	if code, _, raw := c.do("POST", "/rooms/"+room+"/playback/skip", map[string]any{"entry_id": entry}); code != 200 {
		t.Fatalf("skip: %d %s", code, raw)
	}
	if res, _ = fetch(t, env, u); res.StatusCode != http.StatusGone {
		t.Errorf("after skip: %d", res.StatusCode)
	}
}

func TestStreamRefusesPrivateAddress(t *testing.T) {
	var hit atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer up.Close()
	env, c, room, entry := playStub(t, &audioStub{audio: func() (source.Audio, error) {
		return source.Audio{URL: up.URL, Type: "mp3"}, nil
	}})
	res, body := fetch(t, env, ticket(t, c, room, entry))
	if res.StatusCode != 502 || hit.Load() || strings.Contains(body, "127.0.0.1") {
		t.Fatalf("private address: %d %q, reached %v", res.StatusCode, body, hit.Load())
	}
}

func TestStreamFileAndLyrics(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.wav")
	if err := os.WriteFile(file, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := &audioStub{
		audio: func() (source.Audio, error) {
			return source.Audio{URL: "file://" + filepath.ToSlash(file), Type: "wav"}, nil
		},
		lyrics: &source.Lyrics{LRC: "[00:01.00]第一句\n[00:03.00]第二句", Translation: "[00:01.00]first"},
	}
	env, c, room, entry := playStub(t, stub)
	res, body := fetch(t, env, ticket(t, c, room, entry), "Range", "bytes=8-")
	if res.StatusCode != 206 || body != "89" || res.Header.Get("Content-Type") != "audio/wav" {
		t.Fatalf("file: %d %q %v", res.StatusCode, body, res.Header)
	}
	_, out, raw := c.do("GET", "/rooms/"+room+"/lyrics?entry_id="+entry, nil)
	lines, _ := out["lines"].([]any)
	if out["source"] != "stub" || len(lines) != 2 || lines[0].(map[string]any)["translation"] != "first" {
		t.Fatalf("lyrics: %s", raw)
	}
}

func TestStreamUnavailable(t *testing.T) {
	_, c, room, entry := playStub(t, &audioStub{audio: func() (source.Audio, error) {
		return source.Audio{}, source.Err(source.CodeNotEmbeddable, "放不了这首歌")
	}})
	code, _, raw := c.do("POST", "/rooms/"+room+"/playback/stream", map[string]any{"entry_id": entry})
	if code < 400 || !strings.Contains(raw, "not_embeddable") {
		t.Fatalf("unavailable: %d %s", code, raw)
	}
}

// 反复要地址不会越积越多，也不会让别人要不到。
func TestTicketsStayBounded(t *testing.T) {
	s := newStreamer(source.NewRegistry())
	now := time.Now()
	ticket := func(user, entry string) string {
		now = now.Add(time.Second)
		id, err := s.issue(streamTicket{roomID: "r", userID: user, entryID: entry}, now)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := ticket("a", "e0")
	if ticket("a", "e0") != first {
		t.Error("同一个人要同一首，应是同一个地址")
	}
	other := ticket("b", "e0")
	if other == first {
		t.Error("不同的人不能共用地址")
	}
	for i := 1; i <= 100; i++ {
		ticket("a", "e"+strings.Repeat("x", i))
	}
	if n := len(s.tickets); n != maxPerUser+1 {
		t.Errorf("留着 %d 个地址，应为 %d", n, maxPerUser+1)
	}
	if _, status := s.acquire(other, now); status != 0 {
		t.Errorf("别人的地址被作废了: %d", status)
	}
}
