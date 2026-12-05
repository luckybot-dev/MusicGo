package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

// operation 标识工具操作类型，用于把 forbidden 等错误翻译成对应的下一步动作。
type operation string

const (
	opRead    operation = "read"
	opSearch  operation = "search"
	opEnqueue operation = "enqueue"
	opRetract operation = "retract"
	opVote    operation = "vote"
	opSkip    operation = "skip"
	opPause   operation = "pause"
	opResume  operation = "resume"
	opBatch   operation = "batch"
)

// errorFormatter 生成 AI 可读、可行动的错误文本。
//
// 统一格式：[错误码] 原因说明。下一步建议：...
type errorFormatter struct {
	serverURL string
	redact    func(string) string
}

type errorContext struct {
	Op      operation
	RoomID  string
	EntryID string
}

func (f errorFormatter) format(ec errorContext, err error) string {
	out := f.formatRaw(ec, err)
	if f.redact != nil {
		out = f.redact(out)
	}
	return out
}

// redactText 对自行拼出的错误文本做同样的脱敏。
func (f errorFormatter) redactText(s string) string {
	if f.redact != nil {
		return f.redact(s)
	}
	return s
}

func (f errorFormatter) formatRaw(ec errorContext, err error) string {
	ae, isAPI := client.AsAPIError(err)
	if isAPI {
		return f.formatAPI(ec, ae)
	}

	if isNetworkError(err) {
		reason := "连接失败"
		if isTimeout(err) {
			reason = "请求超时"
		}
		return fmt.Sprintf("[%s] 无法连接服务端 %s（%s：%v）。下一步建议：请确认 MusicGo 服务端正在运行、MUSICGO_SERVER 地址和端口正确；若服务端刚重启，稍等几秒后重试一次。不要反复盲目重试。",
			timeoutCode(err), f.serverURL, reason, err)
	}

	return fmt.Sprintf("[internal] 工具执行失败：%v。下一步建议：先重试一次；若仍失败，把这条错误告知用户并检查服务端日志。", err)
}

func (f errorFormatter) formatAPI(ec errorContext, ae *client.APIError) string {
	msg := strings.TrimSpace(ae.Message)
	if msg == "" {
		msg = "服务端拒绝了该请求"
	}

	switch ae.Code {
	case "unauthorized":
		return fmt.Sprintf("[unauthorized] 认证令牌无效或已吊销（服务端说明：%s）。下一步建议：停止重试，并告知用户检查 MCP 客户端配置中的 MUSICGO_TOKEN 是否正确、是否已被吊销。", msg)

	case "forbidden":
		return fmt.Sprintf("[forbidden] %s。下一步建议：%s", msg, forbiddenAction(ec))

	case "stale_entry":
		subject := "该条目"
		if ec.EntryID != "" {
			subject = "条目 " + ec.EntryID
		}
		if ec.Op == opRetract {
			// 撤回只对待播条目有效：条目正在播放时服务端返回 stale_entry，此分支文案仍然属实，不变。
			return fmt.Sprintf("[stale_entry] %s 已不是待播条目（可能正在播放或刚刚已被切走；服务端说明：%s）。下一步建议：撤回只适用于尚未播放的歌曲——若它正在播放，请改用 skip_track（自己是点歌人/管理员）或 vote_skip（投票）；若只是被切走，再调用 get_queue 获取最新待播 entry_id。不要空找“新 entry_id”重复撤回旧条目。", subject, msg)
		}
		// vote_skip / skip_track 只能对正在播放的条目操作；entry_id 还排在待播队列里时
		// 服务端同样返回 stale_entry，此时条目往往仍在队列中，不能说“已不是待播条目”。
		return fmt.Sprintf("[stale_entry] %s 不是当前正在播放的条目，本工具只能对正在播放的那首歌操作——它可能还排在待播队列里，也可能刚被切走、撤回，或 ID 本身有误（服务端说明：%s）。下一步建议：先调用 get_now_playing 拿到当前正在播放的 entry_id（playback.entry_id），用它重试；若想操作的其实是待播队列里的歌，先调用 get_queue 确认它的最新 entry_id，再改用对应的工具（例如撤回待播歌曲用 retract_track）。不要复用同一个旧 entry_id 连续重试。", subject, msg)

	case "stale_queue":
		v := ae.DetailString("queue_version")
		return fmt.Sprintf("[stale_queue] 你读取队列之后队列已经变了（有人点歌、撤回或切歌），整批没有执行。当前 queue_version=%s。下一步建议：重新调用 get_queue 看最新队列，按新情况调整 ops，再带上新的 if_queue_version 提交。", v)

	case "duplicate_track":
		existing := ae.ExistingEntryID()
		if existing == "" {
			return fmt.Sprintf("[duplicate_track] 该曲目已在待播队列中（服务端说明：%s）。下一步建议：无需重复点歌，调用 get_queue 查看它当前的位置。", msg)
		}
		return fmt.Sprintf("[duplicate_track] 该曲目已在待播队列中，existing_entry_id=%s（服务端说明：%s）。下一步建议：无需重复点歌，调用 get_queue 查看该条目的位置；若确实想再点，等它播完或先撤回。", existing, msg)

	case "queue_limit_exceeded":
		limit, ok := ae.DetailInt("limit")
		limitText := "该房间设置的上限"
		if ok {
			limitText = fmt.Sprintf("最多 %d 首", limit)
		}
		return fmt.Sprintf("[queue_limit_exceeded] 你在房间 %s 的待播歌曲已达上限（%s）。下一步建议：先调用 get_queue 查看自己点的待播歌曲，用 retract_track 撤回一首再点，或等待当前歌曲播放消耗后再点；不要继续重试本工具。", displayRoom(ec.RoomID), limitText)

	case "not_embeddable":
		return fmt.Sprintf("[not_embeddable] 该曲目禁止外站内嵌播放，无法加入队列（服务端说明：%s）。下一步建议：调用 search_tracks 另选其他版本，或换一个允许内嵌的链接。", msg)

	case "unsupported_url":
		u := ae.DetailString("url")
		if u == "" {
			u = "该链接"
		}
		return fmt.Sprintf("[unsupported_url] %s 的格式不被任何音源支持（服务端说明：%s）。下一步建议：改用受支持的链接（例如 YouTube 链接），或先调用 search_tracks 按关键词搜索，再把结果的 url 或 source+source_id 传给 enqueue_track。", u, msg)

	case "rate_limited":
		retry, ok := ae.DetailInt("retry_after_seconds")
		if !ok || retry <= 0 {
			retry = 60
		}
		return fmt.Sprintf("[rate_limited] 搜索接口触发每用户限流（服务端说明：%s）。下一步建议：等待 %d 秒后重试搜索；若用户已经提供了完整链接，可直接调用 enqueue_track 传 url（不消耗搜索额度）。", msg, retry)

	case "youtube_api_key_missing":
		return fmt.Sprintf("[youtube_api_key_missing] 服务端未配置 YOUTUBE_API_KEY，YouTube 搜索和链接解析暂不可用（服务端说明：%s）。下一步建议：改用其他可用音源（如 fake 用于测试），或提醒用户为服务端配置 YOUTUBE_API_KEY 后重启服务端。", msg)

	case "not_found":
		if ec.Op == opRetract {
			// 重复撤回（或条目已播完、ID 写错）时服务端同样返回 not_found；先说明最常见的原因，
			// 避免被“房间或条目不存在”误导后空找 ID 或反复重试。
			subject := "该条目"
			if ec.EntryID != "" {
				subject = "条目 " + ec.EntryID
			}
			return fmt.Sprintf("[not_found] 服务端没有找到 %s（房间 %s）：最常见的原因是它已经被撤回过、已经播完（或被切掉）移出队列，或 entry_id / room_id 有误（服务端说明：%s）。下一步建议：先调用 get_queue 核对它是否还在待播列表、entry_id 是否写对；若这首歌正在播放，retract_track 不适用（撤回只对待播歌曲有效），可改用 skip_track（自己是点歌人/管理员）或 vote_skip；若怀疑房间不对，再用 list_rooms 核对 room_id。不要用原 entry_id 连续重复撤回。", subject, displayRoom(ec.RoomID), msg)
		}
		return fmt.Sprintf("[not_found] 房间或条目不存在（服务端说明：%s）。下一步建议：调用 list_rooms 核对房间 ID；若房间正确，再调用 get_queue 核对条目 ID。不要使用猜测的 ID。", msg)

	case "invalid_request":
		if ec.Op == opPause || ec.Op == opResume {
			action := "暂停"
			if ec.Op == opResume {
				action = "继续"
			}
			return fmt.Sprintf("[invalid_request] 无法%s：服务端说明 %s。下一步建议：先调用 get_now_playing 确认 playback.status；只有存在正在播放/已暂停的曲目时才能%s，idle 时无需调用本工具。", action, msg, action)
		}
		return fmt.Sprintf("[invalid_request] 请求参数不合法（服务端说明：%s）。下一步建议：检查 room_id、entry_id、url 或 source+track_id 的格式与组合；需要最新 ID 时先调用 get_now_playing 或 get_queue。", msg)

	case "invite_invalid":
		return fmt.Sprintf("[invite_invalid] 邀请码错误（服务端说明：%s）。下一步建议：向房主索取最新邀请码；邀请码可能已被重置。", msg)

	case "already_member":
		return fmt.Sprintf("[already_member] 你已经是该房间成员（服务端说明：%s）。下一步建议：直接调用 get_now_playing 或 get_queue，不需要再次加入。", msg)

	case "idempotency_in_progress":
		return fmt.Sprintf("[idempotency_in_progress] 同一操作的上一个请求仍在处理中（服务端说明：%s）。下一步建议：稍等 1–2 秒后重试一次；不要同时发送多个相同操作。", msg)

	case "source_error":
		return fmt.Sprintf("[source_error] 音源上游返回错误（服务端说明：%s）。下一步建议：稍后重试；若持续失败，换一个音源或换一个链接，并告知用户上游服务异常。", msg)

	case "internal":
		return fmt.Sprintf("[internal] 服务端内部错误（服务端说明：%s）。下一步建议：稍等后重试一次；若仍失败，告知用户查看服务端日志，不要循环重试。", msg)

	case "http_error":
		return fmt.Sprintf("[http_error] %s。下一步建议：确认 MUSICGO_SERVER 指向 MusicGo 服务端根地址（默认 http://127.0.0.1:8870），并检查服务端是否正常运行。", msg)

	default:
		return fmt.Sprintf("[%s] 服务端返回错误：%s。下一步建议：根据错误信息调整参数后重试一次；若无法判断，告知用户并附上错误码。", ae.Code, msg)
	}
}

func forbiddenAction(ec errorContext) string {
	room := displayRoom(ec.RoomID)
	switch ec.Op {
	case opPause:
		return fmt.Sprintf("只有房间 %s 的 owner 或 admin 可以暂停播放，你的账号没有该权限。请勿重复尝试；告知用户需要管理员操作，或先调用 get_now_playing 确认当前状态。", room)
	case opResume:
		return fmt.Sprintf("只有房间 %s 的 owner 或 admin 可以继续播放，你的账号没有该权限。请勿重复尝试；告知用户需要管理员操作，或先调用 get_now_playing 确认当前状态。", room)
	case opSkip:
		return fmt.Sprintf("只有房间 %s 的 owner/admin，或当前曲目的点歌人本人，可以直接切歌。请改用 vote_skip 投票（agent 的票不计入人类门槛），或告知用户需要管理员操作；不要重复调用 skip_track。", room)
	case opRetract:
		return "普通成员只能撤回自己点的未播歌曲。请调用 get_queue 确认 is_mine=true 的条目再撤回；他人的点播需要 owner/admin 处理。"
	case opVote:
		return fmt.Sprintf("你不是房间 %s 的成员，无法投票。请先调用 list_rooms 查看已加入的房间，或请房主用邀请码邀请你加入。", room)
	case opSearch:
		return "当前账号无权执行该搜索。请调用 list_rooms 确认账号状态，或告知用户检查令牌权限。"
	default: // read / enqueue
		return fmt.Sprintf("你不是房间 %s 的成员（或没有该操作权限）。请先调用 list_rooms 查看已加入的房间，或请房主用邀请码邀请你加入；不要反复重试原请求。", room)
	}
}

func displayRoom(roomID string) string {
	if strings.TrimSpace(roomID) == "" {
		return "（未指定）"
	}
	return roomID
}

func timeoutCode(err error) string {
	if isTimeout(err) {
		return "timeout"
	}
	return "connection_failed"
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return false
}

func isNetworkError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	// 连接被拒绝等错误通常被 net/http 包在 *url.Error 中；
	// 这里再兜底匹配常见文本，避免自定义 Transport 包装后识别不到。
	text := strings.ToLower(err.Error())
	for _, needle := range []string{"connection refused", "no such host", "connection reset", "i/o timeout", "network is unreachable"} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// humanDuration 把秒数变成 AI 易读的时长。
func humanDuration(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	d := time.Duration(seconds * float64(time.Second))
	return d.Round(time.Second).String()
}
