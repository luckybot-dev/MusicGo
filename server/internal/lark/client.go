package lark

import (
	"context"
	"errors"
	"net"
	"time"
)

// Client 是飞书机器人需要的全部出站能力（生产实现封装官方 SDK，测试注入假实现）。
type Client interface {
	// SendCard 给群发卡片消息，返回 message_id。
	SendCard(ctx context.Context, chatID string, card map[string]any) (string, error)
	// SendText 发纯文本（群通知、真人回复）。正文由调用方负责 atEscape。
	SendText(ctx context.Context, chatID, text string) error
	// PatchCard 原地更新卡片消息。
	PatchCard(ctx context.Context, messageID string, card map[string]any) error
	// SendEphemeralCard 在群内发一条仅指定用户可见的临时卡片（POST /open-apis/ephemeral/v1/send）。
	// 仅需 im:message:send_as_bot，不要求用户先私聊机器人；仅目标用户在线客户端可见且不可转发。
	SendEphemeralCard(ctx context.Context, chatID, openID string, card map[string]any) error
	// UploadImage 上传图片换取 img_key（im/v1/images, image_type=message）。
	UploadImage(ctx context.Context, data []byte) (string, error)
	// BotInfo 拉取自己（本应用）的 open_id 与名字（GET /open-apis/bot/v3/info，
	// 顶层 {"code,"bot":{"open_id,"app_name"}}），用于忽略自己发的消息。
	BotInfo(ctx context.Context) (openID, name string, err error)
	// BotNameByChat 由群机器人名单解析其他机器人的显示名。
	// 官方接口 GET /open-apis/im/v1/chats/:chat_id/members/bots（应用身份，
	// 需 im:chat.members:read）；返回 items[].bot_id/bot_name，bot_id 即发言机器人的
	// open_id。没权限（99991672）或失败时返回错误，调用方用兜底名并冷却后重试。
	BotNameByChat(ctx context.Context, chatID, openID string) (string, error)
	// ChatMemberName 由群成员名单解析真人显示名。
	// GET /open-apis/im/v1/chats/:chat_id/members?member_id_type=open_id（需
	// im:chat.members:read，has_more/page_token 翻页），items[].member_id/name。
	// 失败语义同上。
	ChatMemberName(ctx context.Context, chatID, openID string) (string, error)
	// SendTextWithMention 发送开头 @ mentionOpenID 的文本（真实飞书语法
	// <at user_id="...">；正文由调用方先 atEscape）。
	SendTextWithMention(ctx context.Context, chatID, text, mentionOpenID string) error
}

// ErrCardMessageGone 表示目标卡片消息已被撤回/删除，应清空活跃卡片记录。
var ErrCardMessageGone = errors.New("card message gone")

// IsRetryableErr 判断是否值得按限频策略退避重试（429 / 99991400 / 网络瞬态）。
func IsRetryableErr(err error) bool {
	var re *RetryableError
	return errors.As(err, &re)
}

// RetryableError 带建议等待时长的可重试错误。
type RetryableError struct {
	Err        error
	RetryAfter time.Duration
}

func (e *RetryableError) Error() string { return "retryable: " + e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

// IsPrivateIP 判断是否私网/回环/保留段等不可外联地址（SSRF 防护）。
// 覆盖：回环、RFC1918、链路本地、CGNAT 100.64/10、TEST-NET 1/2/3、
// 192.0.0.0/24、198.18/15、组播、240/4（含受限广播）、IPv6 ULA/链路本地/文档段。
func IsPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 100 && v4[1]&0xc0 == 64: // 100.64.0.0/10 CGNAT
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2: // TEST-NET-1
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // 198.18.0.0/15
			return true
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100: // TEST-NET-2
			return true
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113: // TEST-NET-3
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // IETF 协议分配
			return true
		case v4[0] >= 240: // 240.0.0.0/4 保留（含 255.255.255.255）
			return true
		}
		return false
	}
	if (ip[0] & 0xfe) == 0xfc { // IPv6 ULA fc00::/7
		return true
	}
	if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 { // 2001:db8::/32
		return true
	}
	return false
}
