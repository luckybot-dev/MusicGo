// Package api 实现 /v1 JSON HTTP API：认证、错误码、幂等、房间与播放操作。
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ---- 错误码 → HTTP 状态 ----

func statusFor(code string) int {
	switch code {
	case "unauthorized":
		return http.StatusUnauthorized
	case "forbidden", "invite_invalid":
		return http.StatusForbidden
	case "not_found":
		return http.StatusNotFound
	case "invalid_request":
		return http.StatusBadRequest
	case "stale_entry", "stale_queue", "duplicate_track", "idempotency_in_progress":
		return http.StatusConflict
	case "queue_limit_exceeded", "playlist_limit_exceeded", "unsupported_url", "not_embeddable", "content_blocked", "batch_rejected":
		return http.StatusUnprocessableEntity
	case "rate_limited":
		return http.StatusTooManyRequests
	case "source_error":
		return http.StatusBadGateway
	case "youtube_api_key_missing":
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func errorBody(code, message string, details map[string]any) map[string]any {
	e := map[string]any{"code": code, "message": message}
	if details != nil {
		e["details"] = details
	}
	return map[string]any{"error": e}
}

// domainErrCode / errObj 供幂等包装内把领域错误转为统一错误响应。
func domainErrCode(err error) string {
	var code string
	var de *domain.Error
	var se *source.Error
	switch {
	case errors.As(err, &de):
		code = de.Code
	case errors.As(err, &se):
		code = se.Code
	default:
		code = "internal"
	}
	return code
}

func errObj(err error) map[string]any {
	var de *domain.Error
	var se *source.Error
	switch {
	case errors.As(err, &de):
		return errorBody(de.Code, de.Message, de.Details)
	case errors.As(err, &se):
		return errorBody(se.Code, se.Message, nil)
	default:
		return errorBody("internal", "服务端内部错误", nil)
	}
}

func writeDomainError(w http.ResponseWriter, err error) {
	var code, msg string
	details := map[string]any{}
	var de *domain.Error
	var se *source.Error
	switch {
	case errors.As(err, &de):
		code, msg, details = de.Code, de.Message, de.Details
	case errors.As(err, &se):
		code, msg = se.Code, se.Message
	default:
		code, msg = "internal", "服务端内部错误"
	}
	writeJSON(w, statusFor(code), errorBody(code, msg, details))
}

func writeError(w http.ResponseWriter, code, message string, details map[string]any) {
	writeJSON(w, statusFor(code), errorBody(code, message, details))
}

// ---- App ----

type App struct {
	rt      *server.Runtime
	st      *store.Store
	reg     *source.Registry
	clock   domain.Clock
	logger  *slog.Logger
	limiter *userLimiter

	streams   *streamer
	lyricsSvc *lyrics.Service
	// QueryForLyrics maps an entry's track to a lyrics query; tests replace
	// it to exercise the endpoint with the fake source.
	QueryForLyrics func(domain.Track) (lyrics.Query, bool)
}

func New(rt *server.Runtime, st *store.Store, reg *source.Registry, clock domain.Clock, logger *slog.Logger, searchPerMinute int, lyricsSvc *lyrics.Service) *App {
	if searchPerMinute <= 0 {
		searchPerMinute = 10
	}
	return &App{
		rt: rt, st: st, reg: reg, clock: clock, logger: logger,
		limiter:   newUserLimiter(searchPerMinute),
		streams:   newStreamer(reg),
		lyricsSvc: lyricsSvc, QueryForLyrics: lyrics.QueryForTrack,
	}
}

// Routes 构建全部 /v1 路由。
func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /v1/time", a.handleTime)
	mux.HandleFunc("GET /v1/about", a.handleAbout)

	mux.HandleFunc("GET /v1/me", a.auth(a.handleMe))
	mux.HandleFunc("POST /v1/me/identities", a.auth(a.handleAddIdentity))
	mux.HandleFunc("DELETE /v1/me/identities/{provider}/{external_id}", a.auth(a.handleRemoveIdentity))

	mux.HandleFunc("GET /v1/me/favorites", a.auth(a.handleListFavorites))
	mux.HandleFunc("PUT /v1/me/favorites", a.auth(a.handleAddFavorite))
	mux.HandleFunc("DELETE /v1/me/favorites", a.auth(a.handleRemoveFavorite))
	mux.HandleFunc("DELETE /v1/me/favorites/{source}/{source_id}", a.auth(a.handleRemoveFavorite))
	mux.HandleFunc("POST /v1/me/favorites/check", a.auth(a.handleCheckFavorites))
	mux.HandleFunc("GET /v1/me/favorites/export", a.auth(a.handleExportFavorites))

	mux.HandleFunc("GET /v1/me/playlists", a.auth(a.handleListPlaylists))
	mux.HandleFunc("POST /v1/me/playlists", a.auth(a.handleCreatePlaylist))
	mux.HandleFunc("GET /v1/me/playlists/{playlist_id}", a.auth(a.handleGetPlaylist))
	mux.HandleFunc("PATCH /v1/me/playlists/{playlist_id}", a.auth(a.handleUpdatePlaylist))
	mux.HandleFunc("DELETE /v1/me/playlists/{playlist_id}", a.auth(a.handleDeletePlaylist))
	mux.HandleFunc("POST /v1/me/playlists/{playlist_id}/items", a.auth(a.handleAddPlaylistItems))
	mux.HandleFunc("DELETE /v1/me/playlists/{playlist_id}/items/{item_id}", a.auth(a.handleRemovePlaylistItem))
	mux.HandleFunc("GET /v1/me/playlists/{playlist_id}/export", a.auth(a.handleExportPlaylist))

	mux.HandleFunc("POST /v1/rooms", a.auth(a.handleCreateRoom))
	mux.HandleFunc("GET /v1/rooms", a.auth(a.handleListRooms))
	mux.HandleFunc("GET /v1/rooms/{room_id}", a.auth(a.handleRoomSnapshot))
	mux.HandleFunc("POST /v1/rooms/{room_id}/join", a.auth(a.handleJoin))
	mux.HandleFunc("POST /v1/rooms/{room_id}/invite/reset", a.auth(a.handleInviteReset))
	mux.HandleFunc("POST /v1/rooms/{room_id}/owner/transfer", a.auth(a.handleTransferOwner))
	mux.HandleFunc("POST /v1/rooms/{room_id}/members/{user_id}/role", a.auth(a.handleSetRole))
	mux.HandleFunc("POST /v1/rooms/{room_id}/members/{user_id}/kick", a.auth(a.handleKick))
	mux.HandleFunc("PATCH /v1/rooms/{room_id}/settings", a.auth(a.handleSettings))

	mux.HandleFunc("GET /v1/rooms/{room_id}/bindings", a.auth(a.handleListBindings))
	mux.HandleFunc("POST /v1/rooms/{room_id}/bindings", a.auth(a.handleAddBinding))
	mux.HandleFunc("DELETE /v1/rooms/{room_id}/bindings/{provider}/{external_id}", a.auth(a.handleRemoveBinding))
	mux.HandleFunc("POST /v1/rooms/{room_id}/lark-bind-code", a.auth(a.handleLarkBindCode))

	mux.HandleFunc("POST /v1/rooms/{room_id}/queue", a.auth(a.handleEnqueue))
	mux.HandleFunc("GET /v1/rooms/{room_id}/queue", a.auth(a.handleQueue))
	mux.HandleFunc("POST /v1/rooms/{room_id}/queue/batch", a.auth(a.handleQueueBatch))
	mux.HandleFunc("DELETE /v1/rooms/{room_id}/queue/{entry_id}", a.auth(a.handleRetract))
	mux.HandleFunc("POST /v1/rooms/{room_id}/queue/{entry_id}/move", a.auth(a.handleMove))
	mux.HandleFunc("GET /v1/rooms/{room_id}/history", a.auth(a.handleHistory))
	mux.HandleFunc("GET /v1/rooms/{room_id}/history/sessions", a.auth(a.handleHistorySessions))
	mux.HandleFunc("GET /v1/rooms/{room_id}/history/export", a.auth(a.handleHistoryExport))
	mux.HandleFunc("POST /v1/rooms/{room_id}/djs", a.auth(a.handleGrantDJ))
	mux.HandleFunc("DELETE /v1/rooms/{room_id}/djs/{user_id}", a.auth(a.handleEndDJ))

	mux.HandleFunc("GET /v1/rooms/{room_id}/lyrics", a.auth(a.handleLyrics))
	mux.HandleFunc("GET /v1/rooms/{room_id}/playback", a.auth(a.handlePlayback))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/skip", a.auth(a.handleSkip))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/vote-skip", a.auth(a.handleVoteSkip))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/unplayable", a.auth(a.handleUnplayable))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/pause", a.auth(a.handlePause))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/resume", a.auth(a.handleResume))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/seek", a.auth(a.handleSeek))
	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/completed", a.auth(a.handleCompleted))

	mux.HandleFunc("POST /v1/rooms/{room_id}/playback/stream", a.auth(a.handleStreamTicket))
	mux.HandleFunc("GET /v1/stream/{ticket}", a.handleStream)

	mux.HandleFunc("GET /v1/sources", a.auth(a.handleSources))
	mux.HandleFunc("POST /v1/tracks/resolve", a.auth(a.handleResolveTrack))
	mux.HandleFunc("GET /v1/tracks/search", a.auth(a.handleSearch))
	mux.HandleFunc("POST /v1/tracks/search/batch", a.auth(a.handleSearchBatch))

	mux.HandleFunc("GET /v1/rooms/{room_id}/ws", a.auth(a.handleWS))

	return mux
}

// ---- 中间件 ----

type ctxKey string

const userKey ctxKey = "user"

func (a *App) auth(next func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		token = strings.TrimPrefix(token, "Bearer ")
		if token == "" {
			token = r.URL.Query().Get("token") // 浏览器 WebSocket 无法带 Header
		}
		if token == "" {
			writeError(w, "unauthorized", "缺少 Bearer 令牌", nil)
			return
		}
		u, err := a.st.UserByToken(r.Context(), token)
		if err != nil {
			writeError(w, "internal", "认证失败", nil)
			return
		}
		if u == nil {
			writeError(w, "unauthorized", "令牌无效或已吊销", nil)
			return
		}
		next(w, r, u)
	}
}

func decodeBody(r *http.Request, into any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(into); err != nil {
		return domain.Errf(domain.CodeInvalidRequest, "请求体不是合法 JSON：%v", err)
	}
	return nil
}

func roomID(r *http.Request) string { return r.PathValue("room_id") }

// actorOf 从房间状态解析执行者（在房间 actor 内调用）。
func actorOf(r *domain.Room, u *store.User) domain.Actor {
	return r.Actor(u.ID)
}

// idempotent 包一层 Idempotency-Key 处理：同键重放返回缓存响应。
func (a *App) idempotent(w http.ResponseWriter, r *http.Request, u *store.User, roomID, key string, fn func() (int, any)) {
	if key == "" {
		status, body := fn()
		writeJSON(w, status, body)
		return
	}
	st, rec, err := a.st.IdempotencyClaim(r.Context(), u.ID, roomID, key, r.Method, r.URL.Path, a.clock.Now())
	if err != nil {
		writeError(w, "internal", "幂等记录读写失败", nil)
		return
	}
	switch st {
	case store.IdemReplay:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Idempotent-Replay", "true")
		w.WriteHeader(rec.Status)
		w.Write(rec.Response)
	case store.IdemInProgress:
		writeError(w, "idempotency_in_progress", "同一 Idempotency-Key 的请求仍在处理中", nil)
	default: // IdemClaimed
		status, body := fn()
		// 写回响应不用 r.Context()（响应发出后可能已取消）
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if status >= 200 && status < 300 {
			data, err := json.Marshal(body)
			if err != nil {
				// R1：响应体无法序列化（不可达的防御分支）也要释放占位，避免同键卡死
				a.logger.Error("marshal idempotency response", "err", err)
				a.st.DeleteIdempotencyClaim(bgCtx, u.ID, roomID, key)
			} else if err := a.st.SaveIdempotencyResponse(bgCtx, u.ID, roomID, key, status, data); err != nil {
				a.logger.Error("save idempotency response", "err", err)
				// 写回失败也释放占位，避免同键永久 in_progress
				a.st.DeleteIdempotencyClaim(bgCtx, u.ID, roomID, key)
			}
		} else {
			// 失败不缓存：释放占位，同键重试可正常执行（API.md 契约）
			if err := a.st.DeleteIdempotencyClaim(bgCtx, u.ID, roomID, key); err != nil {
				a.logger.Error("release idempotency claim", "err", err)
			}
		}
		writeJSON(w, status, body)
	}
}

func idemKey(r *http.Request) string { return r.Header.Get("Idempotency-Key") }

// ---- 简单端点 ----

func (a *App) handleTime(w http.ResponseWriter, r *http.Request) {
	now := a.clock.Now()
	writeJSON(w, http.StatusOK, map[string]any{
		"unix_ms": now.UnixMilli(), "iso": now.Format(time.RFC3339Nano),
	})
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request, u *store.User) {
	ids, err := a.st.ListIdentities(r.Context(), u.ID)
	if err != nil {
		writeError(w, "internal", "读取身份失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": u.ID, "kind": u.Kind, "name": u.Name, "identities": ids,
	})
}

func (a *App) handleAddIdentity(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Provider   string `json:"provider"`
		ExternalID string `json:"external_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.Provider == "" || req.ExternalID == "" {
		writeError(w, "invalid_request", "provider 和 external_id 不能为空", nil)
		return
	}
	if err := a.st.AddIdentity(r.Context(), u.ID, req.Provider, req.ExternalID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, "invalid_request", "该外部身份已被绑定", nil)
			return
		}
		writeError(w, "internal", "绑定失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": req.Provider, "external_id": req.ExternalID})
}

func (a *App) handleRemoveIdentity(w http.ResponseWriter, r *http.Request, u *store.User) {
	ok, err := a.st.RemoveIdentity(r.Context(), u.ID, r.PathValue("provider"), r.PathValue("external_id"))
	if err != nil {
		writeError(w, "internal", "解绑失败", nil)
		return
	}
	if !ok {
		writeError(w, "not_found", "该绑定不存在", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 每用户限流（YouTube 搜索）----

type window struct {
	start time.Time
	count int
}

type userLimiter struct {
	perMinute int
	mu        sync.Mutex
	m         map[string]*window
}

func newUserLimiter(perMinute int) *userLimiter {
	return &userLimiter{perMinute: perMinute, m: map[string]*window{}}
}

func (l *userLimiter) Allow(userID string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	w := l.m[userID]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.m[userID] = &window{start: now, count: 1}
		return true, 0
	}
	w.count++
	if w.count > l.perMinute {
		retry := int(time.Until(w.start.Add(time.Minute)).Seconds()) + 1
		return false, retry
	}
	return true, 0
}

func parseLimit(r *http.Request, def, max int) int {
	s := r.URL.Query().Get("limit")
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// handleAbout 服务自身信息（含 AGPL 13 要求的源码地址，未配置则为空）。
func (a *App) handleAbout(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name":       "musicgo-server",
		"source_url": a.rt.SourceURL(),
		"license":    "AGPL-3.0",
	})
}
