package remote

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeAPI 有两个用户，各在自己的房间里；token-panic 的房间列表会崩溃。
func fakeAPI() http.Handler {
	mux := http.NewServeMux()
	who := func(r *http.Request) string {
		return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer token-")
	}
	mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		switch who(r) {
		case "a", "b", "panic":
			_, _ = io.WriteString(w, `{"id":"u_`+who(r)+`","kind":"agent","name":"x"}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"no"}}`)
		}
	})
	mux.HandleFunc("GET /v1/rooms", func(w http.ResponseWriter, r *http.Request) {
		if who(r) == "panic" {
			panic("boom")
		}
		_, _ = io.WriteString(w, `{"rooms":[{"id":"r_`+who(r)+`","name":"房间"}]}`)
	})
	return mux
}

type withHeaders struct{ token, host string }

func (h withHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+h.token)
	r.Host = h.host
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	// Host 用外部域名，等同于反向代理从本机转发
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: withHeaders{token, "musicgo.example.com"}}}, nil)
	if err != nil {
		t.Fatalf("连接: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func newServer(t *testing.T) *httptest.Server {
	ts := httptest.NewServer(Handler(fakeAPI(), slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(ts.Close)
	return ts
}

// 每个请求按自己的令牌识别身份，交替使用也不串。
func TestEachTokenIsItsOwnUser(t *testing.T) {
	ts := newServer(t)
	a, b := connect(t, ts.URL, "token-a"), connect(t, ts.URL, "token-b")
	for range 3 {
		for want, cs := range map[string]*mcp.ClientSession{"r_a": a, "r_b": b} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_rooms"})
			if err != nil || res.IsError {
				t.Fatalf("list_rooms: %v %+v", err, res)
			}
			if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, want) {
				t.Fatalf("应看到 %s: %s", want, text)
			}
		}
	}
}

func TestRejectsMissingOrBadToken(t *testing.T) {
	ts := newServer(t)
	for _, c := range []struct{ auth, query string }{
		{"", ""}, {"Bearer ", ""}, {"Basic token-a", ""}, {"Bearer token-nobody", ""},
		{"", "?token=token-a"}, // 令牌不能放在地址里
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+c.query, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%+v: HTTP %d", c, resp.StatusCode)
		}
	}
}

// 工具崩溃只让这一次调用出错，服务照常。
func TestPanicIsContained(t *testing.T) {
	ts := newServer(t)
	res, err := connect(t, ts.URL, "token-panic").CallTool(context.Background(), &mcp.CallToolParams{Name: "list_rooms"})
	if err == nil && !res.IsError {
		t.Fatalf("应当出错: %+v", res)
	}
	if err != nil && strings.Contains(err.Error(), "boom") {
		t.Fatalf("不应泄露内部细节: %v", err)
	}
	if _, err := connect(t, ts.URL, "token-a").ListTools(context.Background(), nil); err != nil {
		t.Fatalf("崩溃后应照常服务: %v", err)
	}
}

// 每个请求都新建 server，用完不能留下东西：工具的 schema 曾按请求重新生成，
// 又被全局缓存永久留住，每个请求漏约 320 KiB。
func TestRequestsDoNotAccumulateMemory(t *testing.T) {
	h := Handler(fakeAPI(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	send := func(n int) {
		t.Helper()
		for range n {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			req.Header.Set("Authorization", "Bearer token-a")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
			}
		}
	}
	live := func() int64 {
		runtime.GC()
		runtime.GC() // 第二次清掉 sync.Pool 里剩下的
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}

	const requests, limit = 200, 10 << 10
	send(20) // 预热：只生成一次的缓存不算
	before := live()
	send(requests)
	if per := (live() - before) / requests; per > limit {
		t.Fatalf("每个请求留下 %d 字节，上限 %d", per, limit)
	}
	runtime.KeepAlive(h)
}
