package lark

import (
	"context"
	"strings"

	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

// filteredClient 包装飞书出站 Client，在最终发送出口做最后一次兜底检查：
// 任何外发文本或卡片显示文字若命中内容拦截，统一替换为占位符，防止绕过进入群聊或仅特定人可见消息。
type filteredClient struct {
	inner   Client
	checker func() filter.Checker
}

func newFilteredClient(inner Client, checker func() filter.Checker) Client {
	if inner == nil {
		return nil
	}
	if fc, ok := inner.(*filteredClient); ok {
		return fc
	}
	return &filteredClient{inner: inner, checker: checker}
}

func (c *filteredClient) activeChecker() filter.Checker {
	if c.checker == nil {
		return nil
	}
	chk := c.checker()
	if chk == nil || !chk.Enabled() {
		return nil
	}
	return chk
}

// preSanitizedKey 标记外部字段已在模板渲染前逐项过滤的消息/卡片，
// 避免出站包装器对整段模板再做跨字段拼接检查导致误伤或控制卡签名分裂。
type preSanitizedKey struct{}

func withPreSanitized(ctx context.Context) context.Context {
	return context.WithValue(ctx, preSanitizedKey{}, true)
}

func isPreSanitized(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(preSanitizedKey{}).(bool)
	return v
}

func (c *filteredClient) SendCard(ctx context.Context, chatID string, card map[string]any) (string, error) {
	if !isPreSanitized(ctx) {
		if chk := c.activeChecker(); chk != nil {
			card = sanitizeCardMap(ctx, chk, card)
		}
	}
	return c.inner.SendCard(ctx, chatID, card)
}

func (c *filteredClient) PatchCard(ctx context.Context, messageID string, card map[string]any) error {
	if !isPreSanitized(ctx) {
		if chk := c.activeChecker(); chk != nil {
			card = sanitizeCardMap(ctx, chk, card)
		}
	}
	return c.inner.PatchCard(ctx, messageID, card)
}

func (c *filteredClient) SendText(ctx context.Context, chatID, text string) error {
	if chk := c.activeChecker(); chk != nil {
		text = sanitizeOutboundText(ctx, chk, text)
	}
	return c.inner.SendText(ctx, chatID, text)
}

func (c *filteredClient) SendTextWithMention(ctx context.Context, chatID, text, mentionOpenID string) error {
	if chk := c.activeChecker(); chk != nil {
		text = sanitizeOutboundText(ctx, chk, text)
	}
	return c.inner.SendTextWithMention(ctx, chatID, text, mentionOpenID)
}

func (c *filteredClient) SendEphemeralCard(ctx context.Context, chatID, openID string, card map[string]any) error {
	if !isPreSanitized(ctx) {
		if chk := c.activeChecker(); chk != nil {
			card = sanitizeCardMap(ctx, chk, card)
		}
	}
	return c.inner.SendEphemeralCard(ctx, chatID, openID, card)
}

func (c *filteredClient) UploadImage(ctx context.Context, data []byte) (string, error) {
	return c.inner.UploadImage(ctx, data)
}

func (c *filteredClient) BotInfo(ctx context.Context) (string, string, error) {
	return c.inner.BotInfo(ctx)
}

func (c *filteredClient) BotNameByChat(ctx context.Context, chatID, openID string) (string, error) {
	return c.inner.BotNameByChat(ctx, chatID, openID)
}

func (c *filteredClient) ChatMemberName(ctx context.Context, chatID, openID string) (string, error) {
	return c.inner.ChatMemberName(ctx, chatID, openID)
}

// cardTextKeys 标记飞书卡片 JSON 中承载可见文案的键名；结构字段（tag/type/action/id 等）不做替换。
var cardTextKeys = map[string]bool{
	"content":     true,
	"text":        true,
	"placeholder": true,
	"alt":         true,
}

func sanitizeCardMap(ctx context.Context, chk filter.Checker, in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch val := v.(type) {
		case string:
			if cardTextKeys[k] {
				out[k] = sanitizeOutboundText(ctx, chk, val)
			} else {
				out[k] = val
			}
		case map[string]any:
			out[k] = sanitizeCardMap(ctx, chk, val)
		case []any:
			out[k] = sanitizeCardSlice(ctx, chk, val)
		case []map[string]any:
			cp := make([]map[string]any, len(val))
			for i, item := range val {
				cp[i] = sanitizeCardMap(ctx, chk, item)
			}
			out[k] = cp
		default:
			out[k] = v
		}
	}
	return out
}

func sanitizeCardSlice(ctx context.Context, chk filter.Checker, in []any) []any {
	out := make([]any, len(in))
	for i, v := range in {
		switch val := v.(type) {
		case map[string]any:
			out[i] = sanitizeCardMap(ctx, chk, val)
		case []any:
			out[i] = sanitizeCardSlice(ctx, chk, val)
		default:
			out[i] = v
		}
	}
	return out
}

// outboundLabelPrefixes 标记结构化消息与卡片中的模板标签前缀，
// 出站复检时按行、按段、按标签值分别检查，防止模板汉字与外部字段首尾拼接误伤整条消息。
var outboundLabelPrefixes = []string{
	"歌名：", "歌手：", "作者：", "点歌：", "点歌人：", "操作者：",
	"房间：", "关键词：", "当前：", "接下来：", "队列：",
	"状态：", "进度：", "投票：", "链接：", "下一步：",
	"原曲：", "上一首：", "下一首：", "曲目：", "正在播放：", "正在播：",
	"点歌搜索：", "搜索结果：", "操作未完成：",
	"正在播放 · ", "等待点歌 · ", "已暂停 · ", "网页大屏 · ",
}

func sanitizeOutboundText(ctx context.Context, chk filter.Checker, text string) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		san := sanitizeOutboundLine(ctx, chk, line)
		if san != line {
			lines[i] = san
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

func sanitizeOutboundLine(ctx context.Context, chk filter.Checker, line string) string {
	if line == "" {
		return line
	}
	// 纯链接行（如仅本人可见的大屏令牌 URL）不涉及展示文字，避免高熵令牌随机撞上短 ASCII 词表词。
	if isURL(strings.TrimSpace(line)) {
		return line
	}
	if strings.Contains(line, " | ") {
		parts := strings.Split(line, " | ")
		changed := false
		for i, part := range parts {
			san := sanitizeOutboundSegment(ctx, chk, part)
			if san != part {
				parts[i] = san
				changed = true
			}
		}
		if !changed {
			return line
		}
		return strings.Join(parts, " | ")
	}
	return sanitizeOutboundSegment(ctx, chk, line)
}

func sanitizeOutboundSegment(ctx context.Context, chk filter.Checker, seg string) string {
	if seg == "" {
		return seg
	}
	for _, prefix := range outboundLabelPrefixes {
		if strings.HasPrefix(seg, prefix) {
			val := strings.TrimPrefix(seg, prefix)
			sanVal := sanitizeDashSubfields(ctx, chk, val)
			if sanVal == val {
				return seg
			}
			return prefix + sanVal
		}
	}
	return sanitizeDashSubfields(ctx, chk, seg)
}

func sanitizeDashSubfields(ctx context.Context, chk filter.Checker, s string) string {
	if strings.Contains(s, " — ") {
		parts := strings.Split(s, " — ")
		changed := false
		for i, part := range parts {
			if chk.Check(ctx, "lark_outbound", part) {
				parts[i] = filter.Placeholder
				changed = true
			}
		}
		if !changed {
			return s
		}
		return strings.Join(parts, " — ")
	}
	if chk.Check(ctx, "lark_outbound", s) {
		return filter.Placeholder
	}
	return s
}

// sanitizeCardReply 对卡片回调直出的 Toast 执行出站兜底检查。
// reply.Card 均由 buildControlReply 在渲染前逐项过滤外部字段，不再二次跨模板检查，
// 以保证 replyDelivered 与 Syncer 计算的卡片签名完全一致且不误伤模板文字。
func sanitizeCardReply(ctx context.Context, chk filter.Checker, reply CardReply) CardReply {
	if chk == nil || !chk.Enabled() {
		return reply
	}
	if reply.Toast.Content != "" {
		reply.Toast.Content = sanitizeOutboundText(ctx, chk, reply.Toast.Content)
	}
	return reply
}

// safeCardActionLog 返回可安全写入日志的卡片动作名：未开启过滤时原样记录；
// 开启过滤且动作名命中词表时统一归类为 "unknown"。
func (b *Bot) safeCardActionLog(ctx context.Context, a CardActionInput) string {
	act := cardActionName(a)
	if act == "" {
		return "unknown"
	}
	if b.checker().Check(ctx, "card_action", act) {
		return "unknown"
	}
	return act
}

var _ Client = (*filteredClient)(nil)
