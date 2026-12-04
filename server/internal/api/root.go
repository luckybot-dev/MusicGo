package api

import (
	"net/http"
	"strings"
)

// NewRootHandler 组装生产入口：/v1/* 交给 API，/mcp 交给 MCP 入口，其余交给静态托管
// （静态未启用或文件不存在时 SPA 回退 index.html；都不可用则 404）。
func NewRootHandler(apiH, mcpH http.Handler, static *StaticHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" {
			apiH.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/mcp" || r.URL.Path == "/mcp/" {
			mcpH.ServeHTTP(w, r)
			return
		}
		if static != nil && static.Enabled() {
			static.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}
