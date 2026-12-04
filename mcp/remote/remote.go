// Package remote 把 MCP 工具做成远程入口（Streamable HTTP），由服务端挂在 /mcp。
//
// 每个请求用自己的 Bearer 令牌识别身份，工具仍然只调用 /v1 接口，权限和本地
// （stdio）方式完全一样；只是接口就在同一进程里，不走网络。
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
	"github.com/luckybot-dev/MusicGo/mcp/internal/tools"
)

// maxBody 是一次请求正文的上限；工具参数都很小。
const maxBody = 1 << 20

type clientKey struct{}

// Handler 返回 MCP 入口。api 是处理 /v1/* 的服务端接口。
//
// 入口不保存会话：请求之间没有状态，服务端重启不影响客户端。令牌只从
// Authorization 头读取，不接受查询参数，以免进入代理的访问日志。
func Handler(api http.Handler, logger *slog.Logger) http.Handler {
	hc := &http.Client{Transport: inProcess{api}, Timeout: client.DefaultTimeout}
	streamable := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		c, _ := r.Context().Value(clientKey{}).(*client.Client)
		if c == nil {
			return nil
		}
		s := tools.NewServer(c, tools.Options{})
		s.AddReceivingMiddleware(recoverPanics(logger))
		return s
	}, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxBody,
		// 反向代理从本机转发外部域名的请求，SDK 会当成 DNS 重绑定拦下。这里每个请求都
		// 必须自带令牌，浏览器不会替别的网站带上，不需要这层保护。
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearer(r)
		if token == "" {
			deny(w, http.StatusUnauthorized, "unauthorized", "缺少令牌：请在请求头里带上 Authorization: Bearer <MusicGo 令牌>")
			return
		}
		c, err := client.New(client.Options{BaseURL: "http://musicgo", Token: token, HTTPClient: hc})
		if err == nil {
			_, err = c.Me(r.Context())
		}
		if err != nil {
			if ae, ok := client.AsAPIError(err); ok && ae.Status == http.StatusUnauthorized {
				deny(w, http.StatusUnauthorized, "unauthorized", "令牌无效或已吊销")
				return
			}
			deny(w, http.StatusInternalServerError, "internal", "认证失败")
			return
		}
		streamable.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
	})
}

func bearer(r *http.Request) string {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func deny(w http.ResponseWriter, status int, code, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
}

// recoverPanics 让一次工具调用崩溃只影响它自己：工具不在 net/http 的 goroutine 里
// 执行，没有别人兜底，不拦住会带倒整个服务端。
func recoverPanics(logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
			defer func() {
				if p := recover(); p != nil {
					logger.Error("mcp request panicked", "method", method, "stack", string(debug.Stack()))
					res, err = nil, fmt.Errorf("服务端内部错误")
				}
			}()
			return next(ctx, method, req)
		}
	}
}

// inProcess 是直接调用 handler 的 http.RoundTripper。
type inProcess struct{ handler http.Handler }

func (t inProcess) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	in := r.Clone(r.Context())
	if in.Body == nil {
		in.Body = http.NoBody // 服务端 handler 可以认定 Body 不为空
	}
	defer in.Body.Close()
	in.RequestURI = r.URL.RequestURI()
	in.Host = r.URL.Host
	rec := &response{header: http.Header{}}
	t.handler.ServeHTTP(rec, in)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", rec.status, http.StatusText(rec.status)),
		StatusCode: rec.status,
		Proto:      "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        rec.header,
		Body:          io.NopCloser(&rec.body),
		ContentLength: int64(rec.body.Len()),
		Request:       r,
	}, nil
}

// response 把 handler 的应答收在内存里。
type response struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *response) Header() http.Header { return r.header }

func (r *response) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *response) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(p)
}
