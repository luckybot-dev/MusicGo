package source

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

type spySource struct {
	name          string
	searchCalled  int
	resolveCalled int
	searchTracks  []domain.Track
	resolveTrack  domain.Track
}

func (s *spySource) Name() string                      { return s.name }
func (s *spySource) Capabilities() domain.Capabilities { return domain.Capabilities{} }
func (s *spySource) MatchURL(raw string) bool          { return strings.HasPrefix(raw, "spy://") }
func (s *spySource) Resolve(_ context.Context, _ string) (domain.Track, error) {
	s.resolveCalled++
	return s.resolveTrack, nil
}
func (s *spySource) ResolveID(_ context.Context, _ string) (domain.Track, error) {
	s.resolveCalled++
	return s.resolveTrack, nil
}
func (s *spySource) Search(_ context.Context, _ string, _ int) ([]domain.Track, error) {
	s.searchCalled++
	return s.searchTracks, nil
}

func TestRegistryFilter_QueryResultsAndResolve(t *testing.T) {
	ctx := context.Background()
	chk, err := filter.NewWordlistChecker(
		[]string{"测试禁词甲", "blockedword1"},
		[]string{"测试禁词甲白名单版"},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	spy := &spySource{
		name: "youtube",
		searchTracks: []domain.Track{
			{Source: "youtube", SourceID: "ok1", Title: "晴天", Artist: "歌手甲"},
			{Source: "youtube", SourceID: "bad1", Title: "一首测试禁词甲的歌", Artist: "歌手乙"},
			{Source: "youtube", SourceID: "bad2", Title: "普通歌名", Artist: "测·试 禁-词 甲"},
			{Source: "youtube", SourceID: "ok2", Title: "测试禁词甲白名单版", Artist: "歌手丙"},
			{Source: "youtube", SourceID: "ok3", Title: "myblockedword1 remix", Artist: "歌手丁"},
		},
		resolveTrack: domain.Track{
			Source: "youtube", SourceID: "bad_url", Title: "測試禁詞甲 Live", Artist: "上传者",
		},
	}

	reg := NewRegistry()
	reg.Register(spy)
	reg.SetFilter(chk)

	src, ok := reg.ByName("youtube")
	if !ok {
		t.Fatal("missing youtube source")
	}

	// 1. 搜索词命中（繁体、夹符号、整词）直接拦截，绝不请求上游 YouTube
	for _, q := range []string{"測試禁詞甲", "测 试·禁-词 甲", "BLOCKEDWORD1"} {
		if _, err := src.Search(ctx, q, 5); err == nil {
			t.Fatalf("expected search query %q to be blocked", q)
		} else {
			var se *Error
			if !errors.As(err, &se) || se.Code != CodeContentBlocked || se.Message != filter.BlockedMessage {
				t.Fatalf("unexpected error for %q: %v", q, err)
			}
		}
	}
	if spy.searchCalled != 0 {
		t.Fatalf("upstream Search must NOT be called when query is blocked, got %d calls", spy.searchCalled)
	}

	// 2. 放行词与非整词边界可正常搜索；结果里命中条被移除且剩余连续
	got, err := src.Search(ctx, "myblockedword1", 10)
	if err != nil {
		t.Fatalf("expected safe query to pass, got %v", err)
	}
	if spy.searchCalled != 1 {
		t.Fatalf("expected 1 upstream search call, got %d", spy.searchCalled)
	}
	if len(got) != 3 || got[0].SourceID != "ok1" || got[1].SourceID != "ok2" || got[2].SourceID != "ok3" {
		t.Fatalf("unexpected filtered results: %+v", got)
	}

	// 3. 链接与 ID 解析拿到标题后查，命中返回 content_blocked 且不回显标题
	urlSrc, ok := reg.ForURL("spy://track/bad_url")
	if !ok {
		t.Fatal("missing spy url source")
	}
	if _, err := urlSrc.Resolve(ctx, "spy://track/bad_url"); err == nil {
		t.Fatal("expected Resolve to block")
	} else {
		var se *Error
		if !errors.As(err, &se) || se.Code != CodeContentBlocked || strings.Contains(se.Message, "測試禁詞甲") {
			t.Fatalf("unexpected Resolve error: %v", err)
		}
	}
	if _, err := src.ResolveID(ctx, "bad_url"); err == nil {
		t.Fatal("expected ResolveID to block")
	} else {
		var se *Error
		if !errors.As(err, &se) || se.Code != CodeContentBlocked {
			t.Fatalf("unexpected ResolveID error: %v", err)
		}
	}
}

type spyPluginSource struct {
	spySource
	urlPrefixes []string
	audioMap    map[string]Audio
	lyricsMap   map[string]*Lyrics
}

func (p *spyPluginSource) MatchURL(raw string) bool {
	for _, pref := range p.urlPrefixes {
		if strings.HasPrefix(raw, pref) {
			return true
		}
	}
	return false
}
func (p *spyPluginSource) Audio(_ context.Context, id string) (Audio, error) {
	return p.audioMap[id], nil
}
func (p *spyPluginSource) Lyrics(_ context.Context, id string) (*Lyrics, error) {
	return p.lyricsMap[id], nil
}

// 验证插件音源的 ForURL、Audio、Label、RegisterAudio 既不能绕过内容过滤，
// 也不因外层过滤包装丢失音频播放、音源展示名与自带歌词能力。
func TestRegistryFilter_PluginAudioAndURLPriority(t *testing.T) {
	ctx := context.Background()
	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "blockedword1"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	builtin := &spySource{
		name:         "youtube",
		resolveTrack: domain.Track{Source: "youtube", SourceID: "yt1", Title: "自带音源合规曲", Artist: "歌手"},
	}
	plugin := &spyPluginSource{
		spySource: spySource{
			name: "demo_plugin",
			searchTracks: []domain.Track{
				{Source: "demo_plugin", SourceID: "p_ok", Title: "插件合规歌", Artist: "乐队"},
				{Source: "demo_plugin", SourceID: "p_bad", Title: "插件测试禁词甲歌", Artist: "乐队"},
			},
			resolveTrack: domain.Track{Source: "demo_plugin", SourceID: "p_bad", Title: "插件測試禁詞甲", Artist: "歌手"},
		},
		// 同时声明匹配自带音源的 spy:// 与插件自有前缀，真正检验 ForURL 自带优先于插件的顺序
		urlPrefixes: []string{"spy://", "https://plugin.example/"},
		audioMap: map[string]Audio{
			"p_ok": {URL: "https://cdn.example/p_ok.mp3", Type: "mp3", Headers: map[string]string{"X-Test": "1"}},
		},
		lyricsMap: map[string]*Lyrics{
			"p_ok":              {Lines: []LyricLine{{StartMS: 0, EndMS: 3000, Text: "正常的歌词第一行"}}},
			"p_bad_lrc":         {LRC: "[00:01.00]这行包含测试禁词甲"},
			"p_bad_enhancedlrc": {LRC: "[00:01.00]<00:01.00>测<00:01.20>试<00:01.40>禁<00:01.60>词<00:01.80>甲"},
			"p_bad_trans":       {Lines: []LyricLine{{StartMS: 0, EndMS: 3000, Text: "normal line", Translation: "翻译包含測試禁詞甲"}}},
			"p_bad_words":       {Lines: []LyricLine{{StartMS: 0, EndMS: 3000, Text: "normal", Words: []LyricWord{{Text: "测"}, {Text: "试"}, {Text: "禁"}, {Text: "词"}, {Text: "甲"}}}}},
			"p_bad_enword":      {Lines: []LyricLine{{StartMS: 0, EndMS: 3000, Text: "clean", Words: []LyricWord{{Text: "hello "}, {Text: "blockedword1"}}}}},
		},
	}

	reg := NewRegistry()
	reg.Register(plugin)
	reg.RegisterAudio(plugin.Name(), "演示插件源", plugin)
	reg.Register(builtin)
	reg.SetFilter(chk)

	// 1. Label 保持原值
	if got := reg.Label("demo_plugin"); got != "演示插件源" {
		t.Fatalf("Label = %q, want 演示插件源", got)
	}

	// 2. ForURL 自带音源优先，且插件链接走过滤层
	if s, ok := reg.ForURL("spy://track/1"); !ok || s.Name() != "youtube" {
		t.Fatalf("ForURL builtin priority failed: ok=%v src=%v", ok, s)
	}
	pURLSrc, ok := reg.ForURL("https://plugin.example/song/p_bad")
	if !ok || pURLSrc.Name() != "demo_plugin" {
		t.Fatalf("ForURL plugin match failed: ok=%v src=%v", ok, pURLSrc)
	}
	if _, err := pURLSrc.Resolve(ctx, "https://plugin.example/song/p_bad"); err == nil {
		t.Fatal("expected plugin ForURL Resolve to be blocked")
	} else {
		var se *Error
		if !errors.As(err, &se) || se.Code != CodeContentBlocked {
			t.Fatalf("unexpected plugin Resolve error: %v", err)
		}
	}

	// 3. 插件 Search 命中关键词不调上游；正常词剔除命中条
	pSrc, ok := reg.ByName("demo_plugin")
	if !ok {
		t.Fatal("missing demo_plugin")
	}
	if _, err := pSrc.Search(ctx, "测试禁词甲", 5); err == nil {
		t.Fatal("expected blocked plugin search query to fail")
	}
	if plugin.searchCalled != 0 {
		t.Fatalf("plugin Search must not be called on blocked query, got %d", plugin.searchCalled)
	}
	res, err := pSrc.Search(ctx, "合规", 5)
	if err != nil || len(res) != 1 || res[0].SourceID != "p_ok" {
		t.Fatalf("unexpected filtered plugin search results: err=%v res=%+v", err, res)
	}
	if _, err := pSrc.ResolveID(ctx, "p_bad"); err == nil {
		t.Fatal("expected plugin ResolveID to be blocked")
	}

	// 4. AudioSource 能力未丢失：Audio 地址照常工作，合规歌词照常返回，命中歌词（原文/LRC/翻译/逐字）拦截
	audioSrc, ok := reg.Audio("demo_plugin")
	if !ok {
		t.Fatal("Registry.Audio lost plugin capability after SetFilter")
	}
	aud, err := audioSrc.Audio(ctx, "p_ok")
	if err != nil || aud.URL != "https://cdn.example/p_ok.mp3" || aud.Headers["X-Test"] != "1" {
		t.Fatalf("Audio playback capability broken: err=%v aud=%+v", err, aud)
	}
	okLyr, err := audioSrc.Lyrics(ctx, "p_ok")
	if err != nil || okLyr == nil || len(okLyr.Lines) != 1 {
		t.Fatalf("clean plugin lyrics broken: err=%v lyr=%+v", err, okLyr)
	}
	for _, id := range []string{"p_bad_lrc", "p_bad_enhancedlrc", "p_bad_trans", "p_bad_words", "p_bad_enword"} {
		if lyr, err := audioSrc.Lyrics(ctx, id); err == nil || lyr != nil {
			t.Fatalf("expected blocked plugin lyrics %q to return content_blocked, got lyr=%+v err=%v", id, lyr, err)
		} else {
			var se *Error
			if !errors.As(err, &se) || se.Code != CodeContentBlocked {
				t.Fatalf("unexpected error for %q: %v", id, err)
			}
		}
	}
}
