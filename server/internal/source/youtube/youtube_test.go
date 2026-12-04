package youtubesrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

// memCache 测试用内存缓存。
type memCache struct {
	mu sync.Mutex
	m  map[string]any
}

func newMemCache() *memCache { return &memCache{m: map[string]any{}} }

func (c *memCache) Get(_ context.Context, key string, into any) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[key]
	if !ok {
		return false, nil
	}
	b, _ := jsonMarshal(v)
	return true, jsonUnmarshal(b, into)
}

func (c *memCache) Put(_ context.Context, key string, val any, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key] = val
	return nil
}

// fakeAPI 模拟 YouTube Data API v3，统计上游调用次数。
type fakeAPI struct {
	mu       sync.Mutex
	videos   map[string]map[string]any // id → 视频数据
	searches map[string][]string       // query → video ids
	calls    map[string]int            // path → 次数
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		videos: map[string]map[string]any{
			"dQw4w9WgXcQ": {
				"snippet": map[string]any{
					"title":        "Rick Astley - Never Gonna Give You Up",
					"channelTitle": "Rick Astley",
					"thumbnails":   map[string]any{"medium": map[string]any{"url": "https://img/1.jpg"}},
				},
				"contentDetails": map[string]any{"duration": "PT3M33S"},
				"status":         map[string]any{"embeddable": true},
			},
			"embedno": {
				"snippet":        map[string]any{"title": "不可内嵌", "channelTitle": "X", "thumbnails": map[string]any{"medium": map[string]any{"url": "https://img/2.jpg"}}},
				"contentDetails": map[string]any{"duration": "PT1M"},
				"status":         map[string]any{"embeddable": false},
			},
			"nodur": {
				"snippet":        map[string]any{"title": "直播回放", "channelTitle": "Y", "thumbnails": map[string]any{"medium": map[string]any{"url": "https://img/3.jpg"}}},
				"contentDetails": map[string]any{"duration": "P0D"},
				"status":         map[string]any{"embeddable": true},
			},
		},
		searches: map[string][]string{
			"rick roll": {"dQw4w9WgXcQ", "embedno"},
			"empty":     {},
		},
		calls: map[string]int{},
	}
}

func (f *fakeAPI) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

func (f *fakeAPI) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls[r.URL.Path]++
		f.mu.Unlock()
		q := r.URL.Query()
		if q.Get("key") == "" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"errors":[{"reason":"keyInvalid"}]}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/videos":
			ids := split(q.Get("id"))
			items := []map[string]any{}
			for _, id := range ids {
				if v, ok := f.videos[id]; ok {
					item := map[string]any{"id": id}
					for k, val := range v {
						item[k] = val
					}
					items = append(items, item)
				}
			}
			writeJSON(t, w, map[string]any{"items": items})
		case "/search":
			ids := f.searches[q.Get("q")]
			items := []map[string]any{}
			for _, id := range ids {
				items = append(items, map[string]any{"id": map[string]any{"videoId": id}})
			}
			writeJSON(t, w, map[string]any{"items": items})
		default:
			w.WriteHeader(404)
		}
	})
}

func newYT(t *testing.T, key string) (*YouTube, *fakeAPI) {
	t.Helper()
	api := newFakeAPI()
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)
	return New(key, srv.URL, srv.Client(), newMemCache()), api
}

func TestMissingAPIKey(t *testing.T) {
	y, api := newYT(t, "") // 无密钥
	ctx := context.Background()
	if _, err := y.Resolve(ctx, "https://www.youtube.com/watch?v=dQw4w9WgXcQ"); err == nil {
		t.Fatal("无密钥应报错")
	} else if e, ok := err.(*source.Error); !ok || e.Code != source.CodeAPIKeyMissing {
		t.Fatalf("期望 youtube_api_key_missing，得到 %v", err)
	}
	if _, err := y.Search(ctx, "q", 5); err == nil {
		t.Fatal("无密钥搜索应报错")
	}
	if api.count("/videos") != 0 {
		t.Fatal("无密钥时不应访问上游")
	}
}

func TestResolveAndCache(t *testing.T) {
	y, api := newYT(t, "KEY")
	ctx := context.Background()

	tr, err := y.Resolve(ctx, "https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Title != "Rick Astley - Never Gonna Give You Up" || tr.SourceID != "dQw4w9WgXcQ" {
		t.Fatalf("元数据错误: %+v", tr)
	}
	if tr.DurationSec == nil || *tr.DurationSec != 213 {
		t.Fatalf("时长解析错误: %v", tr.DurationSec)
	}
	if tr.Capabilities.BackgroundPlayback {
		t.Fatal("youtube 的 background_playback 必须是 false")
	}
	if api.count("/videos") != 1 {
		t.Fatalf("应调用一次 videos.list，得到 %d", api.count("/videos"))
	}
	if api.count("/search") != 0 {
		t.Fatal("贴链接不得走 search.list")
	}
	// 第二次：命中缓存，不再访问上游
	if _, err := y.Resolve(ctx, "https://youtu.be/dQw4w9WgXcQ"); err != nil {
		t.Fatal(err)
	}
	if api.count("/videos") != 1 {
		t.Fatalf("缓存命中后不应再调上游，得到 %d", api.count("/videos"))
	}
}

func TestURLForms(t *testing.T) {
	y, _ := newYT(t, "KEY")
	for _, u := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1s",
		"https://youtu.be/dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ",
		"https://www.youtube.com/embed/dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ",
	} {
		if _, err := y.Resolve(context.Background(), u); err != nil {
			t.Errorf("%s 应可解析: %v", u, err)
		}
	}
	for _, u := range []string{
		"https://vimeo.com/12345",
		"https://example.com/watch?v=abc",
		"not a url",
	} {
		if y.MatchURL(u) {
			t.Errorf("%s 不应被识别为 YouTube", u)
		}
	}
}

func TestNotEmbeddableRejected(t *testing.T) {
	y, _ := newYT(t, "KEY")
	_, err := y.Resolve(context.Background(), "https://www.youtube.com/watch?v=embedno")
	if err == nil {
		t.Fatal("不可内嵌的视频应拒绝")
	}
	if e, ok := err.(*source.Error); !ok || e.Code != source.CodeNotEmbeddable {
		t.Fatalf("期望 not_embeddable，得到 %v", err)
	}
}

func TestUnknownDuration(t *testing.T) {
	y, _ := newYT(t, "KEY")
	tr, err := y.ResolveID(context.Background(), "nodur")
	if err != nil {
		t.Fatal(err)
	}
	if tr.DurationSec != nil {
		t.Fatalf("P0D 应视为时长未知，得到 %v", *tr.DurationSec)
	}
}

func TestSearchCacheAndFilter(t *testing.T) {
	y, api := newYT(t, "KEY")
	ctx := context.Background()
	tracks, err := y.Search(ctx, "rick roll", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 1 {
		t.Fatalf("应剔除不可内嵌结果，得到 %d 条", len(tracks))
	}
	if tracks[0].SourceID != "dQw4w9WgXcQ" {
		t.Fatalf("结果错误: %+v", tracks[0])
	}
	calls := api.count("/search")
	if _, err := y.Search(ctx, "Rick Roll", 10); err != nil { // 大小写不同 → 同一缓存键
		t.Fatal(err)
	}
	if api.count("/search") != calls {
		t.Fatalf("相同查询应命中缓存，search 次数 %d → %d", calls, api.count("/search"))
	}
	// 空结果
	if ts, err := y.Search(ctx, "empty", 10); err != nil || len(ts) != 0 {
		t.Fatalf("空结果: %v %v", ts, err)
	}
	// 上游密钥错误 → source_error
	y2 := New("bad", "", &http.Client{Transport: errTransport{}}, newMemCache())
	if _, err := y2.Search(ctx, "x", 5); err == nil {
		t.Fatal("上游 401 应报 source_error")
	}
}

func TestTrackCarriesCapabilities(t *testing.T) {
	y, _ := newYT(t, "KEY")
	tr, err := y.ResolveID(context.Background(), "dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	var _ domain.Track = tr
	if tr.Capabilities != (domain.Capabilities{BackgroundPlayback: false}) {
		t.Fatalf("能力必须随曲目返回: %+v", tr.Capabilities)
	}
}

type errTransport struct{}

func (errTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

// 上游不可达时的错误信息不得泄漏 API key（url.Error 含完整 URL）。
func TestTransportErrorDoesNotLeakKey(t *testing.T) {
	const secret = "AIzaSY_SUPER_SECRET"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // 立即关闭 → dial 失败，http.Client 错误文本含完整 URL
	y := New(secret, srv.URL, srv.Client(), newMemCache())
	_, err := y.ResolveID(context.Background(), "dQw4w9WgXcQ")
	if err == nil {
		t.Fatal("上游不可达应报错")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "key=") {
		t.Fatalf("错误信息泄漏密钥: %v", err)
	}
	se, ok := err.(*source.Error)
	if !ok || se.Code != source.CodeSourceError {
		t.Fatalf("应为 source_error: %v", err)
	}
	_, err = y.Search(context.Background(), "q", 5)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("搜索错误也不得泄漏密钥: %v", err)
	}
}
