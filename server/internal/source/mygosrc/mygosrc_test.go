package mygosrc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/mygo/music"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/plugin"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

type memCache map[string][]byte

func (m memCache) Get(_ context.Context, k string, out any) (bool, error) {
	b, ok := m[k]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (m memCache) Put(_ context.Context, k string, v any, _ time.Duration) error {
	b, err := json.Marshal(v)
	m[k] = b
	return err
}

const manifest = `{"id":"t","name":"测试","version":"1.0.0","main":"index.js","playback":"stream",
"permissions":{"network":["api.example.com","*"]},
"settings":[{"key":"server","label":"服务器","type":"text"}],
"requestHeaders":[{"hosts":["img.example.com"],"kinds":["image"],"headers":{"cookie":"a=1"}}]}`

const script = `
const songs = [
 {id:"song12345",name:"甲",artists:[{name:"A"},{name:"B"}],album:{imageUrl:"http://cdn.example.com/{size}.jpg"},duration:61500,url:"https://www.example.com/s/song12345"},
 {id:"gone",name:"没有了",unavailable:true},
 {id:"own",name:"乙",album:{imageUrl:"http://nas.example.org/c?token=x"},url:"http://192.168.1.2/x"},
 {id:"hdr",name:"丙",album:{imageUrl:"https://img.example.com/c.jpg"}},
]
export function search({query}) { return {tracks: query === "none" ? [] : songs, more:false} }
export function stream({id}) {
  if (id === "file") return {url:"file:///etc/hostname",type:"mp3"}
  if (id === "own") return {url:"http://nas.example.org/a?token=x",type:"flac"}
  return {url:"https://cdn.example.com/a.mp3",type:"mp3"}
}
export function lyrics() { return {lines:[{start:1000,end:2000,words:[{start:1000,end:1500,text:"你"},{start:1500,end:2000,text:"好"}]}]} }
`

func load(t *testing.T, cache source.Cache) *Source {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "t")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"plugin.json": manifest, "index.js": script} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := plugin.Load(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.SetSetting("server", "nas.example.org:4533"); err != nil {
		t.Fatal(err)
	}
	s, err := New(p, cache)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSearchAndResolveID(t *testing.T) {
	ctx, s := context.Background(), load(t, memCache{})
	got, err := s.Search(ctx, "x", 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %+v %v", got, err)
	}
	a := got[0]
	if a.Source != "t" || a.Artist != "A / B" || *a.DurationSec != 61.5 || a.CoverURL != "https://cdn.example.com/480.jpg" || !a.Capabilities.AudioStream {
		t.Errorf("first: %+v", a)
	}
	// 自建服务器、内网和要请求头的地址都不外传。
	if got[1].CoverURL != "" || got[1].URL != "" || got[2].CoverURL != "" {
		t.Errorf("leaks an address: %+v %+v", got[1], got[2])
	}
	if b, err := s.ResolveID(ctx, "song12345"); err != nil || b.Title != "甲" {
		t.Errorf("by ID: %+v %v", b, err)
	}
	if _, err := s.ResolveID(ctx, "never"); code(err) != source.CodeNotFound {
		t.Errorf("unknown ID: %v", err)
	}
}

func TestLinks(t *testing.T) {
	ctx, s := context.Background(), load(t, memCache{})
	for link, want := range map[string]bool{
		"https://www.example.com/s/song12345": true,
		"https://example.com/":                true,
		"https://example.org/s/song12345":     false, // 权限里的 * 不算
		"https://evilexample.com/":            false,
		"ftp://example.com/":                  false,
	} {
		if s.MatchURL(link) != want {
			t.Errorf("MatchURL(%s) != %v", link, want)
		}
	}
	if tr, err := s.Resolve(ctx, "https://www.example.com/s/song12345?from=x"); err != nil || tr.Title != "甲" {
		t.Errorf("link: %+v %v", tr, err)
	}
	if sameTrack("https://www.example.com/s/other999", songLike()) {
		t.Error("another song's link must not match")
	}
	dated := music.Track{ID: "x", URL: "https://www.example.com/20261203/song12345"}
	if sameTrack("https://www.example.com/20261203/other999", dated) {
		t.Error("a shared part of the path must not match")
	}
	// 插件排在前面也抢不走自带音源的链接。
	reg := source.NewRegistry()
	reg.Register(s)
	reg.RegisterAudio(s.Name(), s.Label(), s)
	reg.Register(builtin{s})
	if got, ok := reg.ForURL("https://www.example.com/s/song12345"); !ok || got.Name() != "builtin" {
		t.Errorf("ForURL gave %v", got)
	}
}

func TestAudioAndLyrics(t *testing.T) {
	ctx, s := context.Background(), load(t, nil)
	if a, err := s.Audio(ctx, "x"); err != nil || a.AllowPrivate || a.Type != "mp3" {
		t.Errorf("audio: %+v %v", a, err)
	}
	if a, err := s.Audio(ctx, "own"); err != nil || !a.AllowPrivate {
		t.Errorf("own server: %+v %v", a, err)
	}
	if _, err := s.Audio(ctx, "file"); code(err) != source.CodeNotEmbeddable {
		t.Errorf("a file outside the plugin must be refused: %v", err)
	}
	l, err := s.Lyrics(ctx, "x")
	if err != nil || l == nil || len(l.Lines) != 1 || l.Lines[0].Text != "你好" {
		t.Errorf("lyrics: %+v %v", l, err)
	}
}

func code(err error) string {
	var e *source.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type builtin struct{ *Source }

func (builtin) Name() string { return "builtin" }

func songLike() music.Track {
	return music.Track{ID: "song12345", URL: "https://www.example.com/s/song12345"}
}
