// Package tools 注册 MusicGo 的 MCP 工具，并把服务端错误翻译成 AI 可读的下一步建议。
package tools

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

// Version 是 MCP server 的实现版本。
const Version = "0.1.0"

// Options 配置工具集。
type Options struct {
	// DefaultRoomID 来自 MUSICGO_ROOM_ID；配置后需要 room_id 的工具可省略该参数。
	// 没有配置时，只在一个房间里的用户也可以省略。
	DefaultRoomID string
	Logger        *slog.Logger
}

// schemaCache 让远程入口每个请求新建 server 时不必重新生成工具的参数结构。
var schemaCache = mcp.NewSchemaCache()

// toolset 持有客户端、默认房间与当前用户缓存。
type toolset struct {
	client        *client.Client
	defaultRoomID string
	logger        *slog.Logger
	formatter     errorFormatter

	meMu sync.Mutex
	me   *client.User
}

// NewServer 注册全部 MCP 工具并返回 server。
func NewServer(c *client.Client, opts Options) *mcp.Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	ts := &toolset{
		client:        c,
		defaultRoomID: strings.TrimSpace(opts.DefaultRoomID),
		logger:        logger,
		formatter: errorFormatter{
			serverURL: c.BaseURL(),
			redact:    c.Redact,
		},
	}
	s := mcp.NewServer(&mcp.Implementation{
		Name:    "musicgo-mcp",
		Version: Version,
	}, &mcp.ServerOptions{
		Logger:      logger,
		SchemaCache: schemaCache,
		Instructions: "MusicGo 共享点歌房间的 MCP 工具。先 list_rooms 找房间；用 get_now_playing / get_queue 拿最新 entry_id；" +
			"点歌用 search_tracks 找曲目后 enqueue_track；一次点多首或调整自己的歌用 edit_queue；撤回、投票、切歌都必须显式传 entry_id。",
	})
	ts.register(s)
	return s
}

// register 注册 11 个聚焦工具；不增加踢人、改设置、建房等管理类工具。
func (t *toolset) register(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_rooms",
		Description: "列出当前令牌所在的所有 MusicGo 房间，含房间 ID、名称、你的角色和播放状态。" +
			"任何其他工具缺少 room_id 时，先调用本工具获取房间 ID。",
	}, t.listRooms)

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_now_playing",
		Description: "查看房间和正在播放：房间名称、你的角色/用户类型/待播上限、当前播放状态与推算进度、" +
			"点歌人和 on_behalf_of、是否本人所点，以及切歌票数与门槛。空闲时返回 idle。",
	}, t.getNowPlaying)

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_queue",
		Description: "查看房间的待播队列（按播放顺序，不含正在播放的曲目）。返回每首的 entry_id、位置、" +
			"点歌人、on_behalf_of 与 is_mine，以及你自己的待播数量和上限。撤回前先调用本工具确认 entry_id。",
	}, t.getQueue)

	mcp.AddTool(s, &mcp.Tool{
		Name: "search_tracks",
		Description: "按关键词搜索曲目。source 省略时用服务端的默认音源，结果里的 sources 列出所有可选音源；limit 默认 5、上限 25。" +
			"选好结果后，把 source 和 source_id 作为 source+track_id 传给 enqueue_track。",
	}, t.searchTracks)

	mcp.AddTool(s, &mcp.Tool{
		Name: "edit_queue",
		Description: "批量编辑队列：一次提交多条 add / remove / reorder / move，全部成功才生效，任何一条失败整批都不生效并返回每条的原因。" +
			"每条仍按单条规则执行：不能删或挪别人的歌，查重和待播上限照常。推荐流程：get_queue 拿 queue_version → dry_run 预演 → 带 if_queue_version 正式提交。" +
			"DJ（get_now_playing 的 me.dj 非空）可以给 add 写 set，把几首歌编成段落：段落中间不会被别人插队，别人的歌排在段落之间。",
	}, t.editQueue)

	mcp.AddTool(s, &mcp.Tool{
		Name: "enqueue_track",
		Description: "点歌入队。用 url 或 source+track_id 指定曲目（二选一）；on_behalf_of 可选，" +
			"用于标注“代某位用户点”，仅展示、不带来权限。房间空闲时立即开播，否则进入待播队列。" +
			"重复点同一首会返回 duplicate_track；超过待播上限会返回 queue_limit_exceeded。",
	}, t.enqueueTrack)

	mcp.AddTool(s, &mcp.Tool{
		Name: "retract_track",
		Description: "撤回自己点的、尚未播放的歌曲。必须显式传 entry_id：先调用 get_queue，确认 is_mine=true 的条目，" +
			"再把它的 entry_id 传进来。不能撤回正在播放的歌（请用 skip_track 或 vote_skip）。",
	}, t.retractTrack)

	mcp.AddTool(s, &mcp.Tool{
		Name: "vote_skip",
		Description: "对当前正在播放的曲目投切歌票。必须显式传 entry_id：先调用 get_now_playing 获取 playback.entry_id。" +
			"达到门槛时服务端自动切歌。注意：agent 的票会被记录但不计入人类切歌门槛（counted=false）。",
	}, t.voteSkip)

	mcp.AddTool(s, &mcp.Tool{
		Name: "skip_track",
		Description: "直接切歌（不投票）。必须显式传 entry_id：先调用 get_now_playing 获取 playback.entry_id。" +
			"受服务端权限约束：只有房间 owner/admin 或当前曲目的点歌人本人可以直接切；其他人请改用 vote_skip。",
	}, t.skipTrack)

	mcp.AddTool(s, &mcp.Tool{
		Name: "pause_playback",
		Description: "暂停房间播放。受服务端权限约束：只有房间 owner 或 admin 可以暂停；普通 member/agent 会被拒绝。" +
			"调用前可用 get_now_playing 确认当前状态。",
	}, t.pausePlayback)

	mcp.AddTool(s, &mcp.Tool{
		Name: "resume_playback",
		Description: "继续房间播放。受服务端权限约束：只有房间 owner 或 admin 可以继续；普通 member/agent 会被拒绝。" +
			"调用前可用 get_now_playing 确认当前状态。",
	}, t.resumePlayback)
}

// ---- 输入参数 ----
//
// 所有字段都带 omitempty：schema 中不是 required，但描述里明确标注“必填”，
// handler 自己校验并返回带“下一步建议”的错误（SDK 的 required 校验错误无法定制文案）。

type listRoomsIn struct{}

type getNowPlayingIn struct {
	RoomID string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
}

type getQueueIn struct {
	RoomID string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
}

type searchTracksIn struct {
	Query   string   `json:"query,omitempty" jsonschema:"搜索关键词，例如歌名或歌手。与 queries 二选一。"`
	Queries []string `json:"queries,omitempty" jsonschema:"可选。一次搜多个关键词（最多 10 个），结果按关键词分组在 results 里。选歌单时用它，比逐个搜索快。"`
	Source  string   `json:"source,omitempty" jsonschema:"可选。音源 ID，见搜索结果里的 sources；省略时用默认音源。"`
	Limit   int      `json:"limit,omitempty" jsonschema:"可选。返回数量，默认 5，范围 1–25。"`
}

type enqueueTrackIn struct {
	RoomID     string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
	URL        string `json:"url,omitempty" jsonschema:"可选（与 source+track_id 二选一）。曲目链接，例如 YouTube 链接或 fake://track/<id>。"`
	Source     string `json:"source,omitempty" jsonschema:"可选（与 track_id 搭配使用）。音源 ID，用 search_tracks 结果里的 source。"`
	TrackID    string `json:"track_id,omitempty" jsonschema:"可选（与 source 搭配使用）。search_tracks 返回的 source_id。"`
	OnBehalfOf string `json:"on_behalf_of,omitempty" jsonschema:"可选。被代点的用户 ID（建议 u_ 开头），仅用于展示，不带来任何权限。"`
}

type retractTrackIn struct {
	RoomID  string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
	EntryID string `json:"entry_id,omitempty" jsonschema:"必填。要撤回的待播条目 ID（e_ 开头）。先调用 get_queue 获取；不要撤回正在播放的条目。"`
}

type voteSkipIn struct {
	RoomID  string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
	EntryID string `json:"entry_id,omitempty" jsonschema:"必填。当前正在播放条目的 ID（e_ 开头）。先调用 get_now_playing 获取 playback.entry_id。"`
}

type skipTrackIn struct {
	RoomID  string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
	EntryID string `json:"entry_id,omitempty" jsonschema:"必填。当前正在播放条目的 ID（e_ 开头）。先调用 get_now_playing 获取 playback.entry_id。"`
}

type pausePlaybackIn struct {
	RoomID string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
}

type resumePlaybackIn struct {
	RoomID string `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略；在多个房间里且没有配置默认房间时必填，先调用 list_rooms。"`
}

// ---- 公共工具方法 ----

func (t *toolset) currentUser(ctx context.Context) (*client.User, error) {
	t.meMu.Lock()
	defer t.meMu.Unlock()
	if t.me != nil {
		return t.me, nil
	}
	u, err := t.client.Me(ctx)
	if err != nil {
		return nil, err
	}
	t.me = u
	return u, nil
}

// resolveRoomID 依次取：参数、配置的默认房间、用户所在的唯一一个房间。
func (t *toolset) resolveRoomID(ctx context.Context, raw string) (string, error) {
	if v := strings.TrimSpace(raw); v != "" {
		return v, nil
	}
	if t.defaultRoomID != "" {
		return t.defaultRoomID, nil
	}
	rooms, err := t.client.ListRooms(ctx)
	if err != nil {
		return "", errors.New(t.formatError(opRead, "", "", err))
	}
	switch len(rooms) {
	case 0:
		return "", errors.New("[forbidden] 你还没有加入任何房间。下一步建议：告知用户向房主索取房间 ID 和邀请码，用同一个令牌加入房间后再试；不要反复重试。")
	case 1:
		return rooms[0].ID, nil
	}
	return "", errors.New("[invalid_request] 缺少必填参数 room_id：你在多个房间里，且未配置默认房间 MUSICGO_ROOM_ID。下一步建议：先调用 list_rooms 获取房间 ID，再在参数中传 room_id；也可以在 MCP 客户端环境变量中设置 MUSICGO_ROOM_ID。")
}

func missingEntryID(tool string) string {
	switch tool {
	case "retract_track":
		return "[invalid_request] 缺少必填参数 entry_id。下一步建议：先调用 get_queue，找到 is_mine=true 的待播条目，把它的 entry_id 传给 retract_track；不要凭空猜测或复用旧 ID。"
	case "vote_skip":
		return "[invalid_request] 缺少必填参数 entry_id。下一步建议：先调用 get_now_playing，把 playback.entry_id 传给 vote_skip；若当前是 idle，则没有可投票的曲目。"
	case "skip_track":
		return "[invalid_request] 缺少必填参数 entry_id。下一步建议：先调用 get_now_playing，把 playback.entry_id 传给 skip_track；若当前是 idle，则没有可切的曲目。"
	default:
		return "[invalid_request] 缺少必填参数 entry_id。下一步建议：先调用 get_now_playing 或 get_queue 获取最新 entry_id。"
	}
}

func (t *toolset) formatError(op operation, roomID, entryID string, err error) string {
	msg := t.formatter.format(errorContext{Op: op, RoomID: roomID, EntryID: entryID}, err)
	// 只记录已脱敏的文本，避免服务端回显的令牌进入日志。
	t.logger.Debug("tool error", "op", string(op), "room_id", roomID, "entry_id", entryID, "message", msg)
	return msg
}

// failed 生成 IsError=true 的工具结果，文本是 AI 可读的 [错误码] 原因 + 下一步建议。
func failed[Out any](message string) (*mcp.CallToolResult, Out, error) {
	var zero Out
	res := &mcp.CallToolResult{}
	res.SetError(errors.New(message))
	return res, zero, nil
}

// callFailed 统一记录并格式化服务端/网络错误。
func (t *toolset) callFailed[Out any](op operation, roomID, entryID string, err error) (*mcp.CallToolResult, Out, error) {
	return failed[Out](t.formatError(op, roomID, entryID, err))
}

func (t *toolset) requireQuery(raw string) (string, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", errors.New("[invalid_request] 缺少必填参数 query。下一步建议：传入歌名、歌手或关键词再调用 search_tracks；不要用空字符串搜索。")
	}
	return q, nil
}

func (t *toolset) normalizedSearchLimit(limit int) int {
	if limit <= 0 {
		return 5
	}
	if limit > 25 {
		return 25
	}
	return limit
}

func (t *toolset) requireRoomMembership(ctx context.Context, roomID string) (*client.Snapshot, *client.User, error) {
	me, err := t.currentUser(ctx)
	if err != nil {
		return nil, nil, err
	}
	snap, err := t.client.GetRoomSnapshot(ctx, roomID)
	if err != nil {
		return nil, nil, err
	}
	return snap, me, nil
}

func (t *toolset) roomState(snap *client.Snapshot) roomStateOut {
	return roomStateOut{
		RoomID:       snap.ID,
		Name:         snap.Name,
		Revision:     snap.Revision,
		Online:       snap.Online,
		OnlineHumans: onlineHumans(snap),
	}
}

var errEnqueueChoice = errors.New("[invalid_request] 需要指定曲目：传 url，或同时传 source 和 track_id（二选一）。下一步建议：先调用 search_tracks 搜索，再把结果中的 url 传给 enqueue_track，或把 source 和 source_id 作为 source+track_id 传入；不要同时传 url 和 source/track_id。")

func validateEnqueueInput(in enqueueTrackIn) error {
	hasURL := strings.TrimSpace(in.URL) != ""
	hasSource := strings.TrimSpace(in.Source) != ""
	hasTrackID := strings.TrimSpace(in.TrackID) != ""
	if hasURL && (hasSource || hasTrackID) {
		return errEnqueueChoice
	}
	if !hasURL && (!hasSource || !hasTrackID) {
		return errEnqueueChoice
	}
	return nil
}

func trimIn(in enqueueTrackIn) enqueueTrackIn {
	in.URL = strings.TrimSpace(in.URL)
	in.Source = strings.TrimSpace(in.Source)
	in.TrackID = strings.TrimSpace(in.TrackID)
	in.OnBehalfOf = strings.TrimSpace(in.OnBehalfOf)
	return in
}
