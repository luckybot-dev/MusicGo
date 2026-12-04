package api

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// staticHandler 托管网页构建产物（web/dist），带 SPA 回退：
// /rooms/<room_id> 等前端路由回退到 index.html；/v1 交给 API。
// 目录不存在时跳过并打警告（服务照常运行）。
// StaticHandler 托管网页构建产物（如 web/dist），带 SPA 回退：
// /rooms/<room_id> 等前端路由回退到 index.html。目录不存在时跳过（服务照常）。
type StaticHandler struct {
	dir string
	log *slog.Logger
}

func NewStaticHandler(dir string, log *slog.Logger) *StaticHandler {
	return &StaticHandler{dir: dir, log: log}
}

func (h *StaticHandler) Enabled() bool {
	st, err := os.Stat(h.dir)
	return err == nil && st.IsDir()
}

func (h *StaticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1") {
		http.NotFound(w, r)
		return
	}
	// 清理路径，防止目录穿越
	rel := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "..") {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(h.dir, rel)
	if st, err := os.Stat(full); err == nil && !st.IsDir() {
		http.ServeFile(w, r, full)
		return
	}
	// SPA 回退：前端路由（如 /rooms/<room_id>）统一回 index.html
	indexPath := filepath.Join(h.dir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, indexPath)
}
