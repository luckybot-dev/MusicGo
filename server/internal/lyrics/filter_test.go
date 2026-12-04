package lyrics

import (
	"context"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

type stubLyricsSource struct {
	name  string
	found Found
	calls int
}

func (s *stubLyricsSource) Name() string { return s.name }
func (s *stubLyricsSource) Find(_ context.Context, _ Query) (Found, error) {
	s.calls++
	return s.found, nil
}

// 验证歌词过滤覆盖原文（LRC）、翻译（Translation）、逐字（YRC 与 Words）、以及磁盘缓存命中；
// 未配置过滤时行为与原有一致。
func TestServiceLyricsFilter_PlainTransWordsAndCache(t *testing.T) {
	ctx := context.Background()
	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "blockedword1"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		found Found
		want  string
	}{
		{
			name: "clean",
			found: Found{
				LRC:         "[00:01.00]海风吹过窗台\n[00:05.00]晴空万里",
				Translation: "[00:01.00]Sea breeze by the window\n[00:05.00]Clear sky",
			},
			want: StatusFound,
		},
		{
			name: "blocked_plain_lrc",
			found: Found{
				LRC: "[00:01.00]第一行正常\n[00:05.00]第二行含測試禁詞甲",
			},
			want: StatusNone,
		},
		{
			name: "blocked_translation",
			found: Found{
				LRC:         "[00:01.00]Clean original line",
				Translation: "[00:01.00]翻译里含测·试 禁-词 甲",
			},
			want: StatusNone,
		},
		{
			name: "blocked_yrc_word_timed_cjk",
			found: Found{
				YRC: "[1000,3000](1000,500,0)测(1500,500,0)试(2000,500,0)禁(2500,500,0)词(3000,500,0)甲",
			},
			want: StatusNone,
		},
		{
			name: "blocked_yrc_word_timed_ascii",
			found: Found{
				YRC: "[1000,3000](1000,1000,0)say (2000,1000,0)BLOCKEDWORD1(3000,500,0) now",
			},
			want: StatusNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubLyricsSource{name: "stub", found: tc.found}
			svc := NewService(&Sources{All: []Source{stub}, Cache: t.TempDir()}, Options{Filter: chk})
			res := svc.Lookup(ctx, Query{ID: "q_" + tc.name, Name: "Song", Artist: "Band", Duration: 180})
			if res.Status != tc.want {
				t.Fatalf("Lookup(%s) status = %q, want %q", tc.name, res.Status, tc.want)
			}
			if tc.want == StatusNone && len(res.Lines) != 0 {
				t.Fatalf("blocked lyrics must return empty lines, got %d", len(res.Lines))
			}
		})
	}

	// 直接单测 IsBlocked：即使 Line.Text 干净、仅 Words 逐字切片含命中词也必须拦截整首
	wordOnlyBlocked := []Line{
		{At: time.Second, End: 4 * time.Second, Text: "clean display", Timed: true,
			Words: []Word{{Text: "测"}, {Text: "试"}, {Text: "禁"}, {Text: "词"}, {Text: "甲"}}},
	}
	if !IsBlocked(ctx, chk, wordOnlyBlocked) {
		t.Fatal("expected IsBlocked to catch word-timed syllables even when Line.Text is clean")
	}

	// 缓存命中复检：开启过滤前已写入磁盘缓存的歌词，开启过滤后再查仍须返回 StatusNone（不触上游）；
	// 而未配置过滤时照常返回 StatusFound。
	cacheDir := t.TempDir()
	cachedStub := &stubLyricsSource{
		name: "stub",
		found: Found{
			LRC: "[00:01.00]缓存里的测试禁词甲歌词",
		},
	}
	q := Query{ID: "cached_song_1", Name: "CachedSong", Artist: "Band", Duration: 180}

	svcNoFilter := NewService(&Sources{All: []Source{cachedStub}, Cache: cacheDir}, Options{})
	resNoFilter := svcNoFilter.Lookup(ctx, q)
	if resNoFilter.Status != StatusFound || len(resNoFilter.Lines) != 1 {
		t.Fatalf("without filter, lyrics should be found: %+v", resNoFilter)
	}
	if cachedStub.calls != 1 {
		t.Fatalf("expected 1 upstream call, got %d", cachedStub.calls)
	}

	// 重建开启过滤的服务，指向同一缓存目录
	svcFiltered := NewService(&Sources{All: []Source{cachedStub}, Cache: cacheDir}, Options{Filter: chk})
	resFiltered := svcFiltered.Lookup(ctx, q)
	if resFiltered.Status != StatusNone || len(resFiltered.Lines) != 0 {
		t.Fatalf("cached blocked lyrics must return StatusNone when filter enabled, got %+v", resFiltered)
	}
	if cachedStub.calls != 1 {
		t.Fatalf("cached lookup should not re-query upstream, got %d calls", cachedStub.calls)
	}
}
