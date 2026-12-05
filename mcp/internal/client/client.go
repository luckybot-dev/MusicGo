// Package client 是 MusicGo 服务端 /v1 HTTP API 的最小客户端封装。
//
// 它只通过 HTTP 访问服务端，不读取数据库、也不引用服务端内部代码。
// 所有需要认证的请求统一带 Bearer 令牌；所有会改变队列/播放状态的写请求
// 自动生成唯一的 Idempotency-Key，避免网络重试造成重复操作。
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultTimeout 是单次工具调用的 HTTP 超时，避免 MCP 客户端长时间挂起。
const DefaultTimeout = 10 * time.Second

// UserAgent 标识 MCP 客户端。
const UserAgent = "musicgo-mcp/0.1.0"

const maxResponseBytes = 4 << 20

// Options 构造客户端。
type Options struct {
	BaseURL    string
	Token      string
	Timeout    time.Duration
	HTTPClient *http.Client
	// Rand 仅供测试注入，默认 crypto/rand.Reader。
	Rand io.Reader
}

// Client 是 MusicGo /v1 API 客户端。
type Client struct {
	baseURL   string
	token     string
	http      *http.Client
	rand      io.Reader
	userAgent string
}

// New 创建一个客户端。令牌为空时拒绝构造，避免无认证静默启动。
func New(opts Options) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("服务端地址不能为空")
	}
	if strings.TrimSpace(opts.Token) == "" {
		return nil, fmt.Errorf("令牌不能为空")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	r := opts.Rand
	if r == nil {
		r = rand.Reader
	}
	return &Client{
		baseURL:   base,
		token:     opts.Token,
		http:      hc,
		rand:      r,
		userAgent: UserAgent,
	}, nil
}

// BaseURL 返回服务端根地址，供错误提示使用（不含令牌）。
func (c *Client) BaseURL() string { return c.baseURL }

// Redact 把文本中可能出现的令牌替换掉，保证日志/错误里绝不出现令牌原文。
func (c *Client) Redact(s string) string {
	if c.token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.token, "mgt_[REDACTED]")
}

// Me 读取当前令牌对应的用户。
func (c *Client) Me(ctx context.Context) (*User, error) {
	var u User
	if err := c.do(ctx, http.MethodGet, "/v1/me", nil, nil, false, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// ListRooms 列出当前用户所在的房间。
func (c *Client) ListRooms(ctx context.Context) ([]RoomSummary, error) {
	var out struct {
		Rooms []RoomSummary `json:"rooms"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/rooms", nil, nil, false, &out); err != nil {
		return nil, err
	}
	if out.Rooms == nil {
		out.Rooms = []RoomSummary{}
	}
	return out.Rooms, nil
}

// GetRoomSnapshot 读取房间完整快照。仅成员可访问。
func (c *Client) GetRoomSnapshot(ctx context.Context, roomID string) (*Snapshot, error) {
	var out struct {
		Room *Snapshot `json:"room"`
	}
	path := "/v1/rooms/" + url.PathEscape(roomID)
	if err := c.do(ctx, http.MethodGet, path, nil, nil, false, &out); err != nil {
		return nil, err
	}
	if out.Room == nil {
		return nil, fmt.Errorf("服务端返回的房间快照为空")
	}
	return out.Room, nil
}

// GetQueue 读取房间待播队列（不含正在播放的条目）。
func (c *Client) GetQueue(ctx context.Context, roomID string) ([]*Entry, error) {
	var out struct {
		Entries []*Entry `json:"entries"`
	}
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/queue"
	if err := c.do(ctx, http.MethodGet, path, nil, nil, false, &out); err != nil {
		return nil, err
	}
	if out.Entries == nil {
		out.Entries = []*Entry{}
	}
	return out.Entries, nil
}

// Sources 列出服务端开启的音源。
func (c *Client) Sources(ctx context.Context) ([]Source, error) {
	var out struct {
		Sources []Source `json:"sources"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/sources", nil, nil, false, &out); err != nil {
		return nil, err
	}
	return out.Sources, nil
}

// SearchTracks 搜索曲目。
func (c *Client) SearchTracks(ctx context.Context, source, query string, limit int) ([]Track, error) {
	q := url.Values{}
	q.Set("source", source)
	q.Set("q", query)
	q.Set("limit", fmt.Sprintf("%d", limit))
	var out struct {
		Tracks []Track `json:"tracks"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/tracks/search", q, nil, false, &out); err != nil {
		return nil, err
	}
	if out.Tracks == nil {
		out.Tracks = []Track{}
	}
	return out.Tracks, nil
}

// Enqueue 点歌，自动附带 Idempotency-Key。
func (c *Client) Enqueue(ctx context.Context, roomID string, req EnqueueRequest) (*EnqueueResult, error) {
	var out EnqueueResult
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/queue"
	if err := c.do(ctx, http.MethodPost, path, nil, req, true, &out); err != nil {
		return nil, err
	}
	if out.Entry == nil {
		return nil, fmt.Errorf("服务端返回的入队条目为空")
	}
	return &out, nil
}

// QueueBatch 批量编辑队列。整批被拒（batch_rejected）时返回 Applied=false 的结果和 *APIError，
// 调用方可从结果里看到每条操作的失败原因。dry_run 不带 Idempotency-Key。
func (c *Client) QueueBatch(ctx context.Context, roomID string, req BatchRequest) (*BatchResult, error) {
	var out BatchResult
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/queue/batch"
	err := c.do(ctx, http.MethodPost, path, nil, req, !req.DryRun, &out)
	if err != nil {
		if ae, ok := AsAPIError(err); ok && ae.Code == "batch_rejected" {
			res := &BatchResult{}
			if raw, mErr := json.Marshal(ae.Details); mErr == nil {
				_ = json.Unmarshal(raw, res)
			}
			return res, err
		}
		return nil, err
	}
	return &out, nil
}

// SearchBatch 一次搜索多个关键词。
func (c *Client) SearchBatch(ctx context.Context, source string, queries []string, limit int) ([]SearchBatchResult, error) {
	body := map[string]any{"source": source, "queries": queries, "limit": limit}
	var out struct {
		Results []SearchBatchResult `json:"results"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/tracks/search/batch", nil, body, false, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// QueueVersioned 返回待播队列和队列指纹（旧版服务端指纹为空）。
func (c *Client) QueueVersioned(ctx context.Context, roomID string) ([]*Entry, string, error) {
	var out struct {
		Entries      []*Entry `json:"entries"`
		QueueVersion string   `json:"queue_version"`
	}
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/queue"
	if err := c.do(ctx, http.MethodGet, path, nil, nil, false, &out); err != nil {
		return nil, "", err
	}
	if out.Entries == nil {
		out.Entries = []*Entry{}
	}
	return out.Entries, out.QueueVersion, nil
}

// Retract 撤回尚未播放的条目，自动附带 Idempotency-Key。
func (c *Client) Retract(ctx context.Context, roomID, entryID string) error {
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/queue/" + url.PathEscape(entryID)
	return c.do(ctx, http.MethodDelete, path, nil, nil, true, nil)
}

// VoteSkip 投切歌票。
func (c *Client) VoteSkip(ctx context.Context, roomID, entryID string) (*VoteResult, error) {
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/playback/vote-skip"
	body := map[string]string{"entry_id": entryID}
	var out VoteResult
	if err := c.do(ctx, http.MethodPost, path, nil, body, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Skip 直接切歌。
func (c *Client) Skip(ctx context.Context, roomID, entryID string) (*SkipResult, error) {
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/playback/skip"
	body := map[string]string{"entry_id": entryID}
	var out SkipResult
	if err := c.do(ctx, http.MethodPost, path, nil, body, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Pause 暂停播放。
func (c *Client) Pause(ctx context.Context, roomID string) (*PlaybackResult, error) {
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/playback/pause"
	var out PlaybackResult
	if err := c.do(ctx, http.MethodPost, path, nil, struct{}{}, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Resume 继续播放。
func (c *Client) Resume(ctx context.Context, roomID string) (*PlaybackResult, error) {
	path := "/v1/rooms/" + url.PathEscape(roomID) + "/playback/resume"
	var out PlaybackResult
	if err := c.do(ctx, http.MethodPost, path, nil, struct{}{}, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// do 执行一次 JSON 请求。idempotent=true 时自动生成 Idempotency-Key。
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, idempotent bool, out any) error {
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("序列化请求体失败：%w", err)
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return fmt.Errorf("构造请求失败：%w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotent {
		key, err := c.newIdempotencyKey()
		if err != nil {
			return fmt.Errorf("生成 Idempotency-Key 失败：%w", err)
		}
		req.Header.Set("Idempotency-Key", key)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// 令牌在 Header 中，不随 URL 或错误文本外泄。
		return fmt.Errorf("请求 %s %s 失败：%w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("读取服务端响应失败：%w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseAPIError(resp.StatusCode, raw)
	}

	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析服务端响应失败（HTTP %d）：%w", resp.StatusCode, err)
	}
	return nil
}

func parseAPIError(status int, raw []byte) error {
	var envelope struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Error.Code != "" {
		return &APIError{
			Status:  status,
			Code:    envelope.Error.Code,
			Message: envelope.Error.Message,
			Details: envelope.Error.Details,
		}
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 500 {
		text = text[:500] + "…"
	}
	if text == "" {
		text = http.StatusText(status)
	}
	return &APIError{
		Status:  status,
		Code:    "http_error",
		Message: fmt.Sprintf("服务端返回 HTTP %d：%s", status, text),
	}
}

func (c *Client) newIdempotencyKey() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(c.rand, b); err != nil {
		return "", err
	}
	return "mcp-" + hex.EncodeToString(b), nil
}
