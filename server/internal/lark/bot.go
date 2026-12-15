package lark

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// Toast 是卡片回调的即时反馈。
type Toast struct {
	Type    string `json:"type"` // info | success | warning | error
	Content string `json:"content"`
}

// GroupMessage 是规范化后的群消息事件。
type GroupMessage struct {
	EventID    string
	ChatID     string
	OpenID     string
	SenderType string   // "user" | "bot" | 其他未知（一律按机器人处理）
	MsgType    string   // text | post | ...
	Text       string   // 已剥离 @占位、去零宽并规范化空白
	Mentions   []string // 消息里 @ 到的名字（已去掉本机器人），供「DJ @某人」使用
	mentionIDs []string // 与 Mentions 一一对应的 open_id
}

// CardActionInput 是规范化后的卡片回调事件。
// CardActionInput 是规范化后的卡片回调输入（含表单）。
type CardActionInput struct {
	EventID    string
	ChatID     string
	OpenID     string
	MessageID  string
	ActionName string
	Value      map[string]any
	FormValue  map[string]any
}

// CardReply 是卡片回调的响应：Toast + 可选的立即刷新卡（type raw）。
type CardReply struct {
	Toast Toast
	Card  map[string]any
	sig   string // Card 的内容签名（cardSignature）
}

// selKey 编号选歌缓存键：(chat, open_id)——列表只对发起者有效。
type selKey struct{ chatID, openID string }

type selection struct {
	roomID    string
	query     string
	tracks    []domain.Track
	expiresAt time.Time
}

// Bot 是飞书机器人的核心逻辑（不依赖 SDK 类型，可全离线测试）。
type Bot struct {
	cfg      Config
	st       *store.Store
	rt       *server.Runtime
	reg      *source.Registry
	clock    domain.Clock
	client   Client
	log      *slog.Logger
	syncer   *Syncer
	notifier *Notifier

	// baseCtx 是后台操作的根 context，Stop 时取消。
	baseCtx context.Context
	stop    context.CancelFunc
	lim     *userLimiter // 每用户搜索限流
	botLim  *userLimiter // 每个机器人发言者的动作限频（防互相触发没完没了）

	coverMu       sync.Mutex
	coverInflight map[string]struct{} // 封面预取 in-flight 合并（同 URL 只取一次）

	selMu      sync.Mutex
	selections map[selKey]*selection // 关键词编号列表（5 分钟有效，仅发起者可选）

	hintMu  sync.Mutex
	usageAt map[string]time.Time // 机器人无效内容：每个机器人用法提示的最小间隔
	rateAt  map[string]time.Time // 机器人超限：每个窗口只提示一次

	botNameMu   sync.Mutex
	botNames    map[string]string    // 其他机器人名字缓存：key = chatID|openID
	botNameFail map[string]time.Time // 解析失败的冷却（下次到期才再试）
}

func NewBot(cfg Config, st *store.Store, rt *server.Runtime, reg *source.Registry,
	clock domain.Clock, client Client, logger *slog.Logger) *Bot {
	if cfg.UsageHintTTL <= 0 {
		cfg.UsageHintTTL = 10 * time.Minute
	}
	if cfg.SelectionTTL <= 0 {
		cfg.SelectionTTL = 5 * time.Minute
	}
	if cfg.BotNameCooldown <= 0 {
		cfg.BotNameCooldown = botNameCooldown
	}
	b := &Bot{
		cfg: cfg, st: st, rt: rt, reg: reg, clock: clock,
		log:           logger,
		lim:           newUserLimiter(cfg.SearchPerMinute),
		botLim:        newUserLimiter(cfg.BotPerMinute),
		coverInflight: map[string]struct{}{},
		selections:    map[selKey]*selection{},
		usageAt:       map[string]time.Time{},
		rateAt:        map[string]time.Time{},
		botNames:      map[string]string{},
		botNameFail:   map[string]time.Time{},
	}
	b.client = newFilteredClient(client, b.checker)
	b.baseCtx, b.stop = context.WithCancel(context.Background())
	b.syncer = NewSyncer(b)
	b.notifier = NewNotifier(b)
	return b
}

func (b *Bot) checker() filter.Checker {
	if b == nil || b.rt == nil {
		return filter.NopChecker{}
	}
	return b.rt.Filter()
}

func (b *Bot) safeExternal(ctx context.Context, text string) string {
	return filter.SanitizeText(ctx, b.checker(), "lark_outbound", text)
}

// Stop 取消还在进行的后台操作（服务关闭时调用）。
func (b *Bot) Stop() { b.stop() }

func (b *Bot) Syncer() *Syncer     { return b.syncer }
func (b *Bot) Notifier() *Notifier { return b.notifier }

// ---- 事件去重 ----

func (b *Bot) claimEvent(ctx context.Context, key string) bool {
	ok, err := b.st.ClaimLarkEvent(ctx, key, b.clock.Now())
	if err != nil {
		b.log.Error("claim lark event", "err", err)
		return false // 数据库故障时保守执行不下去
	}
	return ok
}

// ---- 诊断日志（不含正文与密钥）----

var allowedLogCmds = map[string]bool{
	"": true, "帮助": true, "help": true,
	"绑定": true, "bind": true, "解绑": true, "unbind": true,
	"点歌": true, "play": true, "选": true, "pick": true, "select": true,
	"队列": true, "queue": true, "正在播放": true, "now": true, "np": true,
	"切歌": true, "skip": true, "投票切歌": true, "投票": true, "vote": true,
	"暂停": true, "pause": true, "继续": true, "resume": true,
	"撤回": true, "retract": true, "undo": true, "大屏": true, "screen": true,
	"收藏": true, "喜欢": true, "fav": true, "like": true,
	"控制卡": true, "表单搜索": true, "ignore": true,
	"(rate-limited)": true, "(unsupported)": true, "(url)": true, "(unknown)": true,
}

func safeLogCmd(cmd string) string {
	if allowedLogCmds[cmd] {
		return cmd
	}
	if isURL(cmd) {
		return "(url)"
	}
	return "(unknown)"
}

func (b *Bot) logCmd(m GroupMessage, cmd, result string) {
	b.log.Info("lark message",
		"chat", chatIDSafe(m.ChatID), "type", m.MsgType, "kind", senderKindLabel(m.SenderType),
		"cmd", safeLogCmd(cmd), "result", result)
}

func senderKindLabel(senderType string) string {
	if isHuman(senderType) {
		return "human"
	}
	return "bot"
}

// ---- 机器人纯文本协议 ----

func botOK(op string, fields ...string) string {
	return "OK " + op + " | " + strings.Join(fields, " | ")
}

// botERR 固定失败格式；回复正文不以指令动词开头（自身不可被解析成有效指令）。
func botERR(code, reason, next string) string {
	return "ERR " + code + " | " + reason + " | 下一步：" + next
}

// replyBot 以 @ 该机器人开头的纯文本回复（只 @ 它一个）。
// 正文在出口统一经 atEscape（歌名/用户名里的 at 标签不得存活；
// 只在卡片 markdown 里做 markdown 转义，纯文本不做 HTML 实体转义）。
func (b *Bot) replyBot(ctx context.Context, m GroupMessage, text string) {
	if err := b.client.SendTextWithMention(ctx, m.ChatID, atEscape(text), m.OpenID); err != nil {
		b.log.Error("bot mention reply failed", "chat", chatIDSafe(m.ChatID), "err", err)
	}
}

// reply 真人回复与普通群通知（SendText）：正文出口统一 atEscape。
func (b *Bot) reply(ctx context.Context, chatID, text string) {
	if err := b.client.SendText(ctx, chatID, atEscape(text)); err != nil {
		b.log.Error("send group text", "chat", chatIDSafe(chatID), "err", err)
	}
}

// notifyMutating 变更指令成功后的统一处理：
//   - 真人：不直接回复，由 Notifier 向所有绑定群广播（本群含在内，即“通知即回复”；
//     失败/查询/未达门槛仍只回发起者，不广播）；
//   - 机器人：立即 @ 回复通知文本（即本群的状态通知，不合并、本群仅此一条），
//     并抑制 Notifier 对本群这一区间的普通通知；同房间其他群照常收普通通知。
func (b *Bot) notifyMutating(ctx context.Context, m GroupMessage, roomID string, events []domain.Event) {
	if len(events) == 0 {
		return
	}
	if isHuman(m.SenderType) {
		return // Notifier 广播即回复
	}
	msg, _, ok := b.notifier.RenderEvents(roomID, events)
	if !ok {
		return
	}
	toRev := events[len(events)-1].Revision
	// 先抑制再发送。若发送在 worker 首窗内快速失败 → ReleaseChat 撤销抑制，worker 正常兜底；
	// 若"慢失败"（阻塞超过首窗，worker 已把抑制消费掉并跳过本批该群）→ ReleaseChat 无效，
	// 由 FallbackSend 幂等兜底发送（内部 ClaimLarkEvent；worker 对该批已跳过，不会并发重复）。
	// 两个方向都保证：本群 @ 回复或普通通知恰好一条，不会 0 条也不会双发。
	b.notifier.SuppressChat(m.ChatID, roomID, toRev)
	if err := b.client.SendTextWithMention(ctx, m.ChatID, atEscape(msg), m.OpenID); err != nil {
		b.log.Error("bot mention reply failed; falling back to group notify",
			"chat", chatIDSafe(m.ChatID), "err", err)
		b.notifier.ReleaseChat(m.ChatID, roomID, toRev)
		b.notifier.FallbackSend(m.ChatID, roomID, msg, toRev)
	}
}

// domainErrCodeOf 提取领域/音源错误码（日志与 ERR 格式共用）。
func domainErrCode(err error) string {
	var de *domain.Error
	var se *source.Error
	switch {
	case errors.As(err, &de):
		return de.Code
	case errors.As(err, &se):
		return se.Code
	}
	return "internal"
}

// ---- 群消息入口 ----

var bindCodeRe = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// glueCommands 归一无空格写法：“绑定CODE”→“绑定 CODE”，“点歌<链接>”→“点歌 <链接>”。
func glueCommands(text string) string {
	for _, kw := range []string{"绑定", "bind"} {
		if strings.HasPrefix(text, kw) && len(text) > len(kw) {
			rest := text[len(kw):]
			if !strings.HasPrefix(rest, " ") {
				if code := bindCodeRe.FindString(rest); code != "" {
					return kw + " " + code
				}
			}
			return text
		}
	}
	for _, kw := range []string{"点歌", "play"} {
		if strings.HasPrefix(text, kw) && len(text) > len(kw) {
			rest := text[len(kw):]
			if !strings.HasPrefix(rest, " ") {
				if kw == "play" && len(rest) > 0 && isASCIILetter(rest[0]) {
					return text // play+字母（如 playlist）不拆
				}
				return kw + " " + rest
			}
			return text
		}
	}
	// “选1”/“pick2”/“select3” 无空格归一（序号是纯数字，无词头歧义）
	for _, kw := range []string{"选", "pick", "select"} {
		if strings.HasPrefix(text, kw) && len(text) > len(kw) {
			rest := text[len(kw):]
			if rest[0] >= '0' && rest[0] <= '9' {
				return "选 " + rest
			}
		}
	}
	return text
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// isHuman 发言者是否按真人处理：只有明确的 "user" 才是真人，
// "bot" 与未知 sender_type 一律按机器人处理（不给真人权限）。
func isHuman(senderType string) bool { return senderType == "user" }

func (b *Bot) OnMessage(ctx context.Context, m GroupMessage) {
	// 去重：优先 EventID；缺失时回退组合键（同群同人同文本视为重复投递）
	eventKey := "msg:" + m.EventID
	if m.EventID == "" {
		eventKey = "msgc:" + m.ChatID + "|" + m.OpenID + "|" + m.Text
	}
	if !b.claimEvent(ctx, eventKey) {
		return
	}
	human := isHuman(m.SenderType)
	if human {
		b.correctKind(ctx, m.ChatID, m.OpenID, true)
	}
	if !human {
		// 每机器人限频；超限每个窗口只提示一次，之后静默（防互相触发）
		if ok, _ := b.botLim.Allow(m.OpenID); !ok {
			if b.hintOnce(&b.rateAt, m.OpenID, time.Minute) {
				b.replyBot(ctx, m, botERR("rate_limited", "请求过于频繁",
					"请降低频率稍后再试；如需完整用法请 @我 发送「帮助」"))
			} else {
				b.logCmd(m, "(rate-limited)", "dropped")
			}
			return
		}
	}

	text := glueCommands(strings.TrimSpace(m.Text))
	fields := strings.Fields(text)
	cmd := ""
	rest := ""
	if len(fields) > 0 {
		cmd = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	}
	b.logCmd(m, cmd, "accepted")

	bound, _ := b.st.GetLarkChat(ctx, m.ChatID)

	switch {
	case cmd == "" && !human:
		// 机器人空 @：纯文本帮助（不发卡片）
		b.cmdHelp(ctx, m)
	case cmd == "" || cmd == "正在播放" || cmd == "now" || cmd == "np":
		// 真人空 @ / 正在播放：控制卡（未绑定群发引导卡）；机器人显式查正在播走文本
		if cmd == "" || human {
			var roomID string
			if bound != nil {
				roomID = bound.RoomID
			}
			b.cmdControlCard(ctx, m, roomID)
			return
		}
		if bound == nil {
			b.replyBot(ctx, m, botERR("unbound_chat", "当前群未绑定点歌房间", "请联系真人房主完成绑定"))
			return
		}
		b.cmdNowPlaying(ctx, m, bound.RoomID, bound.ChatID)
	case cmd == "帮助" || cmd == "help":
		b.cmdHelp(ctx, m)
	case cmd == "绑定" || cmd == "bind":
		b.cmdBind(ctx, m, rest)
	case cmd == "解绑" || cmd == "unbind":
		b.cmdUnbind(ctx, m, bound)
	default:
		if bound == nil {
			if human {
				b.reply(ctx, m.ChatID,
					"当前群未绑定点歌房间。请房主在网页或 CLI 生成绑定码后，@我 发送「绑定 <绑定码>」。")
			} else {
				b.replyBot(ctx, m, botERR("unbound_chat", "当前群未绑定点歌房间",
					"请联系真人房主 @MusicGo 发送「绑定 <绑定码>」"))
			}
			b.logCmd(m, cmd, "unbound")
			return
		}
		switch cmd {
		case "点歌", "play":
			b.cmdPlay(ctx, m, bound.RoomID, rest)
		case "选", "pick", "select":
			b.cmdPick(ctx, m, bound.RoomID, rest)
		case "队列", "queue":
			b.cmdQueue(ctx, m, bound.RoomID)
		case "切歌", "skip":
			b.cmdSkip(ctx, m, bound.RoomID)
		case "投票切歌", "投票", "vote":
			b.cmdVote(ctx, m, bound.RoomID)
		case "暂停", "pause":
			b.cmdPauseResume(ctx, m, bound.RoomID, "pause")
		case "继续", "resume":
			b.cmdPauseResume(ctx, m, bound.RoomID, "resume")
		case "撤回", "retract", "undo":
			b.cmdRetract(ctx, m, bound.RoomID)
		case "收藏", "喜欢", "fav", "like":
			b.cmdFavorite(ctx, m, bound.RoomID)
		case "大屏", "screen":
			b.cmdScreen(ctx, m, bound.RoomID)
		case "dj":
			b.cmdDJ(ctx, m, bound.RoomID, rest)
		case "踢", "踢出", "kick":
			b.cmdKick(ctx, m, bound.RoomID, rest)
		default:
			// 纯链接也视作点歌
			if isURL(text) {
				b.cmdPlay(ctx, m, bound.RoomID, text)
				return
			}
			if human {
				b.reply(ctx, m.ChatID, "指令看不懂。@我 发送「帮助」查看用法。")
			} else if b.hintOnce(&b.usageAt, m.OpenID, b.cfg.UsageHintTTL) {
				// 机器人发来的内容不是有效指令：每个机器人 10 分钟最多回一次用法，其余静默
				b.replyBot(ctx, m, "提示：这不是我能识别的指令。@我 发送「帮助」查看纯文本指令清单。")
			}
			b.logCmd(m, cmd, "not-a-command")
		}
	}
}

// hintOnce 带 TTL 的一次性提示闸（返回 true 表示本次应提示）。
func (b *Bot) hintOnce(store *map[string]time.Time, key string, ttl time.Duration) bool {
	b.hintMu.Lock()
	defer b.hintMu.Unlock()
	now := time.Now()
	if last, ok := (*store)[key]; ok && now.Sub(last) < ttl {
		return false
	}
	(*store)[key] = now
	return true
}

func isURL(s string) bool {
	return strings.Contains(s, "://") || strings.HasPrefix(s, "www.") ||
		strings.HasPrefix(s, "fake://") || strings.HasPrefix(s, "http")
}

// cmdUnsupported @ 到机器人但消息类型不支持时回复说明；
// 机器人发言者按同一逻辑 @ 回，并写诊断日志。
func (b *Bot) cmdUnsupported(ctx context.Context, m GroupMessage) {
	text := fmt.Sprintf(
		"收到，但暂时不支持「%s」类型的消息，请直接发文字消息（可带链接）。\n@我 发送「帮助」查看指令。",
		m.MsgType)
	if isHuman(m.SenderType) {
		b.reply(ctx, m.ChatID, text)
	} else {
		b.replyBot(ctx, m, text)
	}
	b.logCmd(m, "(unsupported)", "replied-unsupported-type")
}

// helpTextFor 按搜索开关返回真人帮助文字（关闭时不介绍关键词搜索）。

func helpTextFor(enabled bool) string {

	t := helpTextBase

	if !enabled {

		t = strings.Replace(t,
			"点歌 <歌曲链接 或 关键词>\n选 <序号>（关键词搜索后 5 分钟内有效）| ",
			"点歌 <歌曲链接>（群内搜索未开启；网页大屏可搜索）\n", 1)

	}
	return t
}

const helpTextBase = `
MusicGo 点歌机器人 · 指令：
绑定 <绑定码> | 解绑
点歌 <歌曲链接 或 关键词>
选 <序号>（关键词搜索后 5 分钟内有效）| 队列 | 正在播放 | 切歌 | 投票切歌
暂停 | 继续（仅房主/管理员）
撤回（撤回自己最近一条待播）| 收藏（收藏当前播放到个人收藏）| 大屏 | 帮助
DJ <名字/@/u_id> [2小时]（房主/管理员指定 DJ，有人值班时是交接）| DJ 加 <名字>（同时值班）| DJ 下台 | DJ（查看当前 DJ）
踢 <名字/@/u_id>（仅房主，移出房间并撤下其待播）
卡片按钮：切歌投票 / 暂停继续 / 打开大屏（群内发你个人链接，仅你可见）`

// botHelpFor：按搜索开关返回机器人的纯文本帮助（关闭时不介绍关键词搜索）。
func (b *Bot) botHelpFor() string {
	if b.cfg.SearchEnabled {
		return botHelpTextBase
	}
	return strings.Replace(botHelpTextBase,
		"· 点歌 <链接|关键词> ：链接直接入队；关键词返回 1-5 号列表（5 分钟内仅自己可选）\n· 选 <序号> / 点歌 <序号> ：选择上次搜索列表中的第 N 首（仅发起者有效）",
		"· 点歌 <链接> ：链接直接入队（群内搜索未开启，关键词请在网页大屏搜）",
		1)
}

const botHelpTextBase = `OK help | MusicGo 机器人纯文本指令（全部需 @MusicGo，结果会 @ 回给你）:
· 点歌 <链接|关键词> ：链接直接入队；关键词返回 1-5 号列表（5 分钟内仅自己可选）
· 选 <序号> / 点歌 <序号> ：选择上次搜索列表中的第 N 首（仅发起者有效）
· 队列 ：查看正在播放与待播列表
· 正在播放 ：查看当前曲目、点歌人、进度与投票数
· 切歌 ：跳过自己点的正在播放曲目（管理员可切任意）
· 投票切歌 ：查询投票（注：机器人投票不计入门槛）
· 暂停 / 继续 ：暂停或恢复播放（需管理员权限）
· 撤回 ：撤回自己最近一条待播歌曲
· 收藏 ：收藏当前正在播放的歌曲
· 帮助 ：输出本纯文本指令清单
· 限制：机器人最多待播 2 首；不能绑定/解绑房间，不支持大屏令牌
· 错误格式：ERR <错误码> | <原因> | 下一步：<建议操作>`

func (b *Bot) cmdHelp(ctx context.Context, m GroupMessage) {
	if bound, _ := b.st.GetLarkChat(ctx, m.ChatID); bound != nil {
		// 帮助也是有效指令：真人与机器人都建立/更新身份（真名在 resolveMember 里取）
		b.resolveMember(ctx, m.ChatID, bound.RoomID, m.OpenID, isHuman(m.SenderType), true)
	}
	if isHuman(m.SenderType) {
		b.reply(ctx, m.ChatID, helpTextFor(b.cfg.SearchEnabled))
		return
	}
	b.replyBot(ctx, m, b.botHelpFor())
}

// ---- 绑定 / 解绑 ----

func (b *Bot) cmdBind(ctx context.Context, m GroupMessage, code string) {
	if !isHuman(m.SenderType) {
		b.replyBot(ctx, m, botERR("forbidden", "机器人不能绑定或解绑房间",
			"请由真人房主 @MusicGo 发送「绑定 <绑定码>」"))
		b.logCmd(m, "绑定", "rejected-bot-sender")
		return
	}
	if code == "" {
		b.reply(ctx, m.ChatID, "用法：绑定 <绑定码>（绑定码由房主在网页或 CLI 生成，10 分钟内有效）")
		return
	}
	code = bindCodeRe.FindString(code) // 只取 [A-Za-z0-9_-]+
	roomID, createdBy, ok, err := b.st.ConsumeBindCode(ctx, domain.HashToken(code), b.clock.Now())
	if err != nil || !ok {
		b.reply(ctx, m.ChatID, "绑定码无效或已过期，请房主重新生成。")
		b.logCmd(m, "绑定", "code-invalid-or-expired")
		return
	}
	// 校验房间存在且签发者仍是房主
	valid := false
	roomExists := false
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		roomExists = true
		if mm := r.Member(createdBy); mm != nil && mm.Role == domain.RoleOwner {
			valid = true
		}
	})
	if !roomExists || !valid {
		b.reply(ctx, m.ChatID, "房间不存在，或绑定码签发者已不是房主。")
		b.logCmd(m, "绑定", "issuer-not-owner-or-room-gone")
		return
	}
	// 身份衔接：open_id 未绑定 → 绑定到签发者；已绑定其他人 → 拒绝
	user, _ := b.st.UserByIdentity(ctx, "feishu", m.OpenID)
	if user == nil {
		if err := b.st.AddIdentity(ctx, createdBy, "feishu", m.OpenID); err != nil {
			b.reply(ctx, m.ChatID, "绑定失败（身份关联出错），请稍后再试。")
			return
		}
		user, _ = b.st.GetUser(ctx, createdBy)
	} else if user.ID != createdBy {
		b.reply(ctx, m.ChatID, "请由房间房主本人使用此绑定码（若你已是房主但飞书账号已关联其他 MusicGo 用户，请先解绑身份）。")
		b.logCmd(m, "绑定", "identity-bound-to-other-user")
		return
	}
	// 若该群此前绑定了别的房间，先解旧（用旧房间的实际房主执行，避免错误 Actor 被
	// 静默吞掉后留下指向该群的脏绑定）
	if old, _ := b.st.GetLarkChat(ctx, m.ChatID); old != nil && old.RoomID != roomID {
		if err := b.rt.Mutate(old.RoomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			ownerID := ""
			for _, uid := range r.MemberOrder {
				if mm := r.Members[uid]; mm != nil && mm.Role == domain.RoleOwner {
					ownerID = uid
					break
				}
			}
			if ownerID == "" {
				return nil, domain.Errf(domain.CodeForbidden, "旧房间没有房主")
			}
			return r.RemoveBinding(r.Actor(ownerID), "feishu", m.ChatID, b.clock.Now())
		}); err != nil {
			b.log.Warn("清理旧房间的群绑定失败（可能残留脏绑定）",
				"old_room", old.RoomID, "chat", chatIDSafe(m.ChatID), "err", err)
		}
	}
	// 写入房间绑定（领域层权限：owner/admin）
	err = b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.AddBinding(r.Actor(user.ID), "feishu", m.ChatID, b.clock.Now())
	})
	if err != nil {
		b.reply(ctx, m.ChatID, "绑定失败："+err.Error())
		b.logCmd(m, "绑定", "mutate-failed")
		return
	}
	if err := b.st.SetLarkChat(ctx, m.ChatID, roomID, ""); err != nil {
		b.log.Error("set lark chat", "err", err)
	}
	// 新绑定群：游标初始化为当前 revision（绑定前的事件不补刷），并启动同步与通知
	curRev := int64(0)
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) { curRev = r.Revision })
	_ = b.st.UpdateLarkNotifiedRev(ctx, m.ChatID, curRev)
	b.syncer.Ensure(roomID)
	b.notifier.Ensure(roomID)
	b.reply(ctx, m.ChatID, "已绑定房间「"+ptTruncate(b.safeExternal(ctx, b.roomName(ctx, roomID)), 40)+"」。@我 发送「帮助」查看指令。")
	b.logCmd(m, "绑定", "ok")
}

func (b *Bot) cmdUnbind(ctx context.Context, m GroupMessage, bound *store.LarkChat) {
	if !isHuman(m.SenderType) {
		b.replyBot(ctx, m, botERR("forbidden", "机器人不能绑定或解绑房间",
			"请由真人房主 @MusicGo 发送「解绑」"))
		return
	}
	if bound == nil {
		b.reply(ctx, m.ChatID, "当前群没有绑定任何房间。")
		return
	}
	user := b.resolveMember(ctx, m.ChatID, bound.RoomID, m.OpenID, isHuman(m.SenderType), false)
	if user == nil {
		b.reply(ctx, m.ChatID, "当前群未绑定有效的点歌房间。")
		return
	}
	err := b.rt.Mutate(bound.RoomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.RemoveBinding(r.Actor(user.ID), "feishu", m.ChatID, b.clock.Now())
	})
	if err != nil {
		b.reply(ctx, m.ChatID, domainErrText(err, "只有房主或管理员可以解绑。"))
		b.logCmd(m, "解绑", domainErrCode(err))
		return
	}
	_ = b.st.DeleteLarkChat(ctx, m.ChatID)
	b.reply(ctx, m.ChatID, "已解绑房间「"+ptTruncate(b.safeExternal(ctx, b.roomName(ctx, bound.RoomID)), 40)+"」。")
	b.logCmd(m, "解绑", "ok")
}

func (b *Bot) roomName(ctx context.Context, roomID string) string {
	name := ""
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) { name = r.Name })
	return name
}

// ---- 身份解析：open_id 自动建用户并入房（绝不授予 owner/admin）----

// resolveMember 查找/创建用户并确保其已加入房间（join=false 时只解析不自动加入）。
// human：新建用户时的身份。机器人发言者（sender_type=bot 或未知）一律建 agent；
// 机器人名字先查 BotName，取不到用"飞书机器人+ID 后几位"兜底；
// 已建用户在下次发言时若取得真实名字则更新（store.UpdateUserName）。
func (b *Bot) resolveMember(ctx context.Context, chatID, roomID, openID string, human bool, join bool) *store.User {
	user, _ := b.st.UserByIdentity(ctx, "feishu", openID)
	if user == nil {
		id := domain.NewID("u_")
		kind := domain.KindAgent
		name := "飞书机器人" + openIDSuffix(openID)
		if human {
			kind = domain.KindHuman
			name = "feishu_" + openIDSuffix(openID)
		}
		if n := b.chatMemberName(ctx, chatID, openID, human); n != "" && !b.checker().Check(ctx, "username", n) {
			name = n
		}
		u := store.User{ID: id, Kind: kind, Name: name, CreatedAt: b.clock.Now()}
		if err := b.st.CreateUser(ctx, u); err != nil {
			// 并发冲突：回查已有用户（同一成员连续两条消息）
			again, _ := b.st.UserByIdentity(ctx, "feishu", openID)
			if again != nil {
				user = again
			} else {
				b.log.Error("create lark user", "err", err)
				return nil
			}
		} else {
			if err := b.st.AddIdentity(ctx, id, "feishu", openID); err != nil {
				// 并发：同一 open_id 已被先注册 → 弃用刚建的孤儿用户，回查复用
				again, _ := b.st.UserByIdentity(ctx, "feishu", openID)
				if again != nil {
					_ = b.st.DeleteUser(ctx, id)
					user = again
				} else {
					b.log.Error("bind lark identity", "err", err)
					return nil
				}
			} else {
				user = &u
			}
		}
	} else {
		// 已有用户：仅兑底名（agent“飞书机器人”前缀 / human“feishu_”前缀）才更新
		// 为名单真名（管理员手工名不覆盖），并同步到所在房间。
		fallback := (user.Kind == domain.KindAgent && strings.HasPrefix(user.Name, "飞书机器人")) ||
			(user.Kind == domain.KindHuman && strings.HasPrefix(user.Name, "feishu_"))
		if fallback {
			if n := b.chatMemberName(ctx, chatID, openID, human); n != "" && n != user.Name && !b.checker().Check(ctx, "username", n) {
				if err := b.st.UpdateUserName(ctx, user.ID, n); err == nil {
					user.Name = n
					b.rt.SyncUserName(user.ID, n)
				}
			}
		}
	}
	// 已有用户（如拦截开启前经 CLI 创建的自定义名）入房前同样检查用户名，命中则回退安全兜底名
	if b.checker().Check(ctx, "username", user.Name) {
		safeName := "飞书机器人" + openIDSuffix(openID)
		if user.Kind == domain.KindHuman {
			safeName = "feishu_" + openIDSuffix(openID)
		}
		uCopy := *user
		uCopy.Name = safeName
		user = &uCopy
	}
	if !join {
		return user
	}
	isMember := false
	kindDiffers := false
	invite := ""
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		if m := r.Member(user.ID); m != nil {
			isMember = true
			kindDiffers = m.Kind != user.Kind
		}
		invite = r.InviteCode
	})
	if kindDiffers { // 更正身份时同步失败，或恰好并发入房：按 users 表补齐
		if fresh, _ := b.st.GetUser(ctx, user.ID); fresh != nil {
			user.Kind = fresh.Kind
			b.rt.SyncUserKind(user.ID, fresh.Kind)
		}
	}
	if !isMember && invite != "" {
		_ = b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			_, evts, err := r.Join(domain.Actor{UserID: user.ID, Name: user.Name, Kind: user.Kind}, invite, b.clock.Now())
			return evts, err
		})
	}
	return user
}

// kindConfirmTimeout 卡片点击时查真人名单的上限（回调须在 3 秒内应答）。
const kindConfirmTimeout = 700 * time.Millisecond

// correctKind 把误建成机器人的真人更正为 human，并同步到所在房间。
//   - 群消息：sender_type=user 是飞书给的明确结论，trusted=true 直接更正；
//   - 卡片点击：事件里没有发言者类型，trusted=false，须在群的真人名单里查到才更正。
//
// 只朝这一个方向改：未知 sender_type 也按机器人处理，不能据此把真人降级。
// 管理员创建的 AI 账号（有令牌）不更正，见 store.CorrectToHuman。
func (b *Bot) correctKind(ctx context.Context, chatID, openID string, trusted bool) {
	user, _ := b.st.UserByIdentity(ctx, "feishu", openID)
	if user == nil || user.Kind != domain.KindAgent {
		return
	}
	// 名单查不到或不该更正时，冷却期内的点击不再重复查
	failKey := "human|" + chatID + "|" + openID
	coolDown := func() {
		b.botNameMu.Lock()
		b.botNameFail[failKey] = time.Now()
		b.botNameMu.Unlock()
	}
	listed := ""
	if !trusted {
		b.botNameMu.Lock()
		failAt, failed := b.botNameFail[failKey]
		b.botNameMu.Unlock()
		if failed && time.Since(failAt) < b.cfg.BotNameCooldown {
			return
		}
		// 直接问真人名单：chatMemberName 的缓存与机器人名单共用，不能当证据
		qctx, cancel := context.WithTimeout(ctx, kindConfirmTimeout)
		defer cancel()
		n, err := b.client.ChatMemberName(qctx, chatID, openID)
		if err != nil || n == "" {
			coolDown()
			return
		}
		listed = n
	}
	name := "" // 空 = 不改名（管理员手工名不覆盖）
	if strings.HasPrefix(user.Name, "飞书机器人") {
		name = "feishu_" + openIDSuffix(openID) // resolveMember 随后取真名
		if listed != "" && !b.checker().Check(ctx, "username", listed) {
			name = listed
		}
	}
	changed, err := b.st.CorrectToHuman(ctx, user.ID, name)
	if err != nil {
		b.log.Error("correct lark user kind", "user", user.ID, "err", err)
		return
	}
	if !changed {
		coolDown()
		return
	}
	// 查机器人名单失败留下的冷却作废，好让 resolveMember 马上去查真人名单
	b.botNameMu.Lock()
	delete(b.botNameFail, chatID+"|"+openID)
	b.botNameMu.Unlock()
	b.rt.SyncUserKind(user.ID, domain.KindHuman)
	if name != "" {
		b.rt.SyncUserName(user.ID, name)
	}
	b.log.Info("lark user kind corrected", "user", user.ID, "kind", domain.KindHuman)
}

// botNameCooldown 失败后的冷却（没权限/群列表拉不到时不要每条消息都打接口）。
const botNameCooldown = 5 * time.Minute

// chatMemberName 按群名单解析显示名，缓存与失败冷却真人与机器人共用：
//   - 机器人/未知 sender（agent 用户）：GET /open-apis/im/v1/chats/:id/members/bots
//   - 真人（human 用户）：GET /open-apis/im/v1/chats/:id/members（翻页）
//
// 缓存 key=chat|openID；失败（含 99991672 无权限）写冷却，冷却期内直接用兑底名，
// 不拖慢不挡操作。
func (b *Bot) chatMemberName(ctx context.Context, chatID, openID string, human bool) string {
	key := chatID + "|" + openID
	b.botNameMu.Lock()
	if n, ok := b.botNames[key]; ok {
		b.botNameMu.Unlock()
		return n
	}
	if failAt, ok := b.botNameFail[key]; ok && time.Since(failAt) < b.cfg.BotNameCooldown {
		b.botNameMu.Unlock()
		return ""
	}
	b.botNameMu.Unlock()
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var n string
	var err error
	if human { // 新建用户时 DB 还没有记录，必须按调用方给定的身份查名单
		n, err = b.client.ChatMemberName(qctx, chatID, openID)
	} else {
		n, err = b.client.BotNameByChat(qctx, chatID, openID)
	}
	b.botNameMu.Lock()
	defer b.botNameMu.Unlock()
	if err != nil || n == "" {
		b.botNameFail[key] = time.Now()
		return ""
	}
	b.botNames[key] = n
	delete(b.botNameFail, key)
	return n
}

func openIDSuffix(openID string) string {
	if len(openID) > 6 {
		return openID[len(openID)-6:]
	}
	return openID
}

// ---- 点歌（链接 / 关键词 / 序号）----

func (b *Bot) cmdPlay(ctx context.Context, m GroupMessage, roomID, rest string) {
	human := isHuman(m.SenderType)
	if rest == "" {
		if human {
			b.reply(ctx, m.ChatID, "用法：点歌 <歌曲链接 或 关键词>")
		} else {
			b.replyBot(ctx, m, botERR("invalid_request", "缺少参数",
				"发送「点歌 <歌曲链接或关键词>」"))
		}
		return
	}
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		if human {
			b.reply(ctx, m.ChatID, "身份创建失败，请稍后再试。")
		} else {
			b.replyBot(ctx, m, botERR("internal", "身份创建失败", "请稍后再试"))
		}
		return
	}
	// “点歌 <纯数字>”：先按编号选歌处理
	if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil && n >= 1 && n <= 999 {
		if !human {
			if !b.cfg.SearchEnabled {
				b.replySearchDisabled(ctx, m) // 关闭时与「选 N」一致
				b.logCmd(m, "点歌", "search_disabled")
				return
			}
			b.cmdPickNum(ctx, m, roomID, user, n, true)
			return
		}
		// 真人：有未过期列表才当作选择，否则按歌名搜索
		if b.validSelection(m.ChatID, m.OpenID) != nil {
			b.cmdPickNum(ctx, m, roomID, user, n, false)
			return
		}
	}
	if isURL(rest) {
		b.enqueueURL(ctx, m, roomID, user, rest)
		return
	}
	if !b.cfg.SearchEnabled {
		// 群内搜索模块关闭——不请求音源、不存编号列表
		b.replySearchDisabled(ctx, m)
		b.logCmd(m, "点歌", "search_disabled")
		return
	}
	// 关键词搜索
	if ok, retry := b.lim.Allow(user.ID); !ok {
		if human {
			b.reply(ctx, m.ChatID, fmt.Sprintf("搜索太频繁，请在 %d 秒后再试，或直接贴歌曲链接点歌。", retry))
		} else {
			b.replyBot(ctx, m, botERR("rate_limited", fmt.Sprintf("搜索太频繁（请在 %d 秒后再试）", retry),
				"等待冷却，或直接发送歌曲链接"))
		}
		b.logCmd(m, "点歌", "rate_limited")
		return
	}
	found, err := b.search(ctx, rest)
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, searchErrText(err))
		} else {
			b.replyBot(ctx, m, botSearchErr(err))
		}
		b.logCmd(m, "点歌", domainErrCode(err))
		return
	}
	if len(found) == 0 {
		safeQ := ptTruncate(b.safeExternal(ctx, rest), 30)
		if human {
			b.reply(ctx, m.ChatID, fmt.Sprintf("关键词“%s”未找到可内嵌播放的曲目，请更换关键词或直接发送歌曲链接。", safeQ))
		} else {
			b.replyBot(ctx, m, botERR("not_found",
				fmt.Sprintf("关键词“%s”未找到可播放曲目", safeQ),
				"更换关键词，或发送「点歌 <歌曲链接>」"))
		}
		b.logCmd(m, "点歌", "no-result")
		return
	}
	// 编号列表和显示出来的是同一份结果
	b.saveSelection(m.ChatID, m.OpenID, roomID, rest, found)

	if human {
		// 真人：仅本人可见的搜索结果卡片
		if err := b.sendSearchCard(ctx, m.ChatID, m.OpenID, roomID, rest, found); err != nil {
			b.reply(ctx, m.ChatID, "搜索卡片发送失败，请稍后再试。")
		}
	} else {
		// 机器人：纯文本编号列表（5 分钟内仅发起者可选）
		lines := []string{botOK("search",
			"关键词："+ptTruncate(b.safeExternal(ctx, rest), 30),
			fmt.Sprintf("有效：%d 分钟（仅发起者有效）", int(b.cfg.SelectionTTL.Minutes())))}
		for i, t := range found {
			lines = append(lines, fmt.Sprintf("%d. %s — %s | %s | %s",
				i+1, ptTruncate(b.safeExternal(ctx, t.Title), 40), ptArtistOrUnknown(b.safeExternal(ctx, t.Artist)),
				fmtDuration(t.DurationSec), ptTruncate(b.safeExternal(ctx, b.reg.Label(t.Source)), 20)))
		}
		lines = append(lines, fmt.Sprintf("下一步：发送「选 1」到「选 %d」", len(found)))
		b.replyBot(ctx, m, strings.Join(lines, "\n"))
	}
	b.logCmd(m, "点歌", "search-ok")
}

// sendSearchCard 把搜索结果发成仅搜索者可见的临时卡片：结果不进群共享的卡片，
// 几个人同时搜索也互不影响。瞬时失败转后台重试，返回错误表示发不出去。
func (b *Bot) sendSearchCard(ctx context.Context, chatID, openID, roomID, query string, found []domain.Track) error {
	tracks := make([]TrackRef, 0, len(found))
	for _, t := range found {
		tracks = append(tracks, TrackRef{
			Source: t.Source, Label: b.safeExternal(ctx, b.reg.Label(t.Source)), SourceID: t.SourceID,
			Title: b.safeExternal(ctx, t.Title), Artist: b.safeExternal(ctx, t.Artist), Duration: t.DurationSec,
		})
	}
	card := BuildSearchCard(roomID, b.safeExternal(ctx, query), tracks)
	sendCtx, cancel := context.WithTimeout(withPreSanitized(ctx), 5*time.Second)
	defer cancel()
	err := b.client.SendEphemeralCard(sendCtx, chatID, openID, card)
	if err == nil {
		return nil
	}
	if IsRetryableErr(err) {
		go b.retrySendEphemeral(chatID, openID, card)
		return nil
	}
	b.log.Error("send search card", "chat", chatIDSafe(chatID), "err", err)
	return err
}

func botSearchErr(err error) string {
	var se *source.Error
	if errors.As(err, &se) {
		switch se.Code {
		case source.CodeContentBlocked:
			return botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目")
		case source.CodeAPIKeyMissing:
			return botERR("youtube_api_key_missing", "未配置 YOUTUBE_API_KEY 无法搜索",
				"改用其他音源，或直接发送歌曲链接")
		case source.CodeNotEmbeddable:
			return botERR("not_embeddable", "该曲目不支持内嵌播放或时长超出限制", "请换一首曲目重新点歌")
		}
	}
	var de *domain.Error
	if errors.As(err, &de) && de.Code == domain.CodeContentBlocked {
		return botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目")
	}
	return botERR("source_error", "曲库搜索暂时出错", "请稍后再试，或直接发送歌曲链接")
}

// ---- 编号选歌 ----

func (b *Bot) saveSelection(chatID, openID, roomID, query string, tracks []domain.Track) {
	if len(tracks) == 0 {
		return
	}
	b.selMu.Lock()
	b.selections[selKey{chatID, openID}] = &selection{
		roomID: roomID, query: query, tracks: tracks,
		expiresAt: b.clock.Now().Add(b.cfg.SelectionTTL),
	}
	b.selMu.Unlock()
}

// validSelection 返回发起者未过期的列表（无或过期返回 nil）。
func (b *Bot) validSelection(chatID, openID string) *selection {
	b.selMu.Lock()
	defer b.selMu.Unlock()
	sel, ok := b.selections[selKey{chatID, openID}]
	if !ok || b.clock.Now().After(sel.expiresAt) {
		return nil
	}
	return sel
}

func (b *Bot) hadSelection(chatID, openID string) bool {
	b.selMu.Lock()
	defer b.selMu.Unlock()
	_, ok := b.selections[selKey{chatID, openID}]
	return ok
}

// cmdPick 「选 <N>」指令入口。
func (b *Bot) cmdPick(ctx context.Context, m GroupMessage, roomID, rest string) {
	if !b.cfg.SearchEnabled {
		b.replySearchDisabled(ctx, m)
		b.logCmd(m, "选", "search_disabled")
		return
	}
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || n < 1 || n > 999 {
		if human {
			b.reply(ctx, m.ChatID, "用法：选 <序号>（序号是关键词搜索结果里的编号）")
		} else {
			b.replyBot(ctx, m, botERR("invalid_request", "序号无效",
				"发送「选 1」到「选 5」，编号来自「点歌 <关键词>」的搜索结果"))
		}
		return
	}
	b.cmdPickNum(ctx, m, roomID, user, n, !human)
}

// cmdPickNum 按编号选择（fromPlay=true 表示来自「点歌 <数字>」：机器人必须走选择协议，
// 真人在无有效列表时由调用方兜底为关键词搜索）。
func (b *Bot) cmdPickNum(ctx context.Context, m GroupMessage, roomID string, user *store.User, n int, botStrict bool) {
	human := isHuman(m.SenderType)
	botReplyErr := func(code, reason, next string) {
		if human {
			b.reply(ctx, m.ChatID, pickErrHuman(code, reason))
		} else {
			b.replyBot(ctx, m, botERR(code, reason, next))
		}
		b.logCmd(m, "选", code)
	}
	sel := b.validSelection(m.ChatID, m.OpenID)
	if sel == nil {
		if b.hadSelection(m.ChatID, m.OpenID) {
			botReplyErr("selection_expired", "搜索编号列表已过期（超过 5 分钟）",
				"重新发送「点歌 <关键词>」获取新列表")
			return
		}
		botReplyErr("no_pending_selection", "你当前没有可用的搜索编号列表（他人列表不可共用）",
			"请先发送「点歌 <关键词>」")
		return
	}
	if n > len(sel.tracks) {
		botReplyErr("invalid_selection",
			fmt.Sprintf("编号 %d 超出范围（可选 1-%d）", n, len(sel.tracks)),
			fmt.Sprintf("发送「选 1」到「选 %d」", len(sel.tracks)))
		return
	}
	track := sel.tracks[n-1]
	if b.checker().Check(ctx, "pick", track.Title, track.Artist) {
		if human {
			b.reply(ctx, m.ChatID, filter.BlockedMessage)
		} else {
			b.replyBot(ctx, m, botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目"))
		}
		b.logCmd(m, "选", filter.CodeContentBlocked)
		return
	}
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Enqueue(r.Actor(user.ID), track, "", b.clock.Now())
		events = evts
		return evts, err
	})
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, enqueueErrText(err))
		} else {
			b.replyBot(ctx, m, botEnqueueErr(err, track.Title))
		}
		b.logCmd(m, "选", domainErrCode(err))
		return
	}
	// 成功：真人由通知广播回复；机器人由 @ 通知回复（notifyMutating）
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "选", "ok")
}

func pickErrHuman(code, reason string) string {
	switch code {
	case "selection_expired":
		return "搜索结果已过期，请重新发送「点歌 <关键词>」搜索。"
	case "no_pending_selection":
		return "你还没有可用的搜索结果。请先发送「点歌 <关键词>」搜索。"
	case "invalid_selection":
		return reason + "。"
	}
	return reason
}

func botEnqueueErr(err error, title string) string {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeContentBlocked:
			return botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目")
		case domain.CodeDuplicateTrack:
			return botERR("duplicate_track",
				fmt.Sprintf("《%s》已在待播队列中", ptTruncate(title, 40)),
				"发送「队列」查看位置，或更换其他曲目")
		case domain.CodeQueueLimitExceeded:
			if limit, ok := de.Details["limit"].(int); ok {
				return botERR("queue_limit_exceeded",
					fmt.Sprintf("待播歌曲已达上限（%d 首）", limit),
					"等待队列播放，或发送「撤回」腾出名额")
			}
			return botERR("queue_limit_exceeded", "待播歌曲已达上限", "等待队列播放，或发送「撤回」腾出名额")
		case domain.CodeInvalidRequest:
			return botERR("not_embeddable", "该曲目不支持内嵌播放或时长超出限制", "请换一首曲目重新点歌")
		case domain.CodeStaleEntry:
			return botERR("stale_entry", "当前歌曲已切换", "请重试")
		case domain.CodeForbidden:
			return botERR("forbidden", "你不是该房间成员", "请联系管理员处理")
		}
	}
	return botERR("internal", "点歌失败", "请稍后再试")
}

func searchErrText(err error) string {
	var se *source.Error
	if errors.As(err, &se) {
		switch se.Code {
		case source.CodeContentBlocked:
			return filter.BlockedMessage
		case source.CodeAPIKeyMissing:
			return "未配置 YOUTUBE_API_KEY，暂无法搜索 YouTube 曲库，可尝试其他已配置音源或联系管理员。"
		case source.CodeNotEmbeddable:
			return "该曲目不支持内嵌播放或时长超出限制。"
		}
	}
	var de *domain.Error
	if errors.As(err, &de) && de.Code == domain.CodeContentBlocked {
		return filter.BlockedMessage
	}
	return "曲库搜索暂时出错，请稍后再试或直接粘贴歌曲链接。"
}

func (b *Bot) enqueueURL(ctx context.Context, m GroupMessage, roomID string, user *store.User, rawURL string) {
	human := isHuman(m.SenderType)
	src, ok := b.reg.ForURL(rawURL)
	if !ok {
		if human {
			b.reply(ctx, m.ChatID, "没有音源能识别该链接，请检查后重试。")
		} else {
			b.replyBot(ctx, m, botERR("unsupported_url", "没有音源能识别该链接",
				"改用支持的链接，或发送「点歌 <关键词>」搜索"))
		}
		b.logCmd(m, "点歌", "unsupported_url")
		return
	}
	track, err := src.Resolve(ctx, rawURL)
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, resolveErrText(err))
		} else {
			b.replyBot(ctx, m, botResolveErr(err))
		}
		b.logCmd(m, "点歌", domainErrCode(err))
		return
	}
	if b.checker().Check(ctx, "enqueue", track.Title, track.Artist) {
		if human {
			b.reply(ctx, m.ChatID, filter.BlockedMessage)
		} else {
			b.replyBot(ctx, m, botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目"))
		}
		b.logCmd(m, "点歌", filter.CodeContentBlocked)
		return
	}
	var events []domain.Event
	err = b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err2 := r.Enqueue(r.Actor(user.ID), track, "", b.clock.Now())
		events = evts
		return evts, err2
	})
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, enqueueErrText(err))
		} else {
			b.replyBot(ctx, m, botEnqueueErr(err, track.Title))
		}
		b.logCmd(m, "点歌", domainErrCode(err))
		return
	}
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "点歌", "ok")
}

func botResolveErr(err error) string {
	var se *source.Error
	if errors.As(err, &se) {
		switch se.Code {
		case source.CodeContentBlocked:
			return botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目")
		case source.CodeNotEmbeddable:
			return botERR("not_embeddable", "该曲目不支持内嵌播放或时长超出限制", "请换一首曲目重新点歌")
		case source.CodeNotFound:
			return botERR("not_found", "曲目不存在或已删除", "请检查链接后重试")
		case source.CodeAPIKeyMissing:
			return botERR("youtube_api_key_missing", "未配置 YOUTUBE_API_KEY 无法解析该链接", "改用其他音源链接")
		case source.CodeUnsupportedURL:
			return botERR("unsupported_url", "没有音源能识别该链接", "改用支持的链接，或发送「点歌 <关键词>」")
		}
	}
	var de *domain.Error
	if errors.As(err, &de) && de.Code == domain.CodeContentBlocked {
		return botERR(filter.CodeContentBlocked, filter.BlockedMessage, "请更换其他曲目")
	}
	return botERR("source_error", "解析曲目失败", "请稍后再试")
}

func enqueueErrText(err error) string {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeContentBlocked:
			return filter.BlockedMessage
		case domain.CodeDuplicateTrack:
			return "这首歌已在队列中，无需重复点歌。"
		case domain.CodeQueueLimitExceeded:
			if limit, ok := de.Details["limit"].(int); ok {
				return fmt.Sprintf("你的待播歌曲已达上限（%d 首），请稍后再点。", limit)
			}
			return "你的待播歌曲已达上限，请稍后再点。"
		case domain.CodeForbidden:
			return "你不是该房间成员，无法点歌。"
		case domain.CodeInvalidRequest:
			return "该曲目不支持内嵌播放或时长超出限制。"
		case domain.CodeStaleEntry:
			return "当前歌曲已切换，请重试。"
		}
	}
	return "点歌失败，请稍后再试。"
}

func resolveErrText(err error) string {
	var se *source.Error
	if errors.As(err, &se) {
		switch se.Code {
		case source.CodeContentBlocked:
			return filter.BlockedMessage
		case source.CodeNotEmbeddable:
			return "该曲目不支持内嵌播放或时长超出限制。"
		case source.CodeNotFound:
			return "曲目不存在或已删除。"
		case source.CodeAPIKeyMissing:
			return "未配置 YOUTUBE_API_KEY，暂无法解析该链接。"
		case source.CodeUnsupportedURL:
			return "没有音源能识别该链接。"
		}
	}
	var de *domain.Error
	if errors.As(err, &de) && de.Code == domain.CodeContentBlocked {
		return filter.BlockedMessage
	}
	return "解析曲目失败，请稍后再试。"
}

func domainErrText(err error, forbiddenMsg string) string {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeForbidden:
			return forbiddenMsg
		case domain.CodeStaleEntry:
			return "当前歌曲已切换，请重试。"
		case domain.CodeNotFound:
			return "房间不存在。"
		}
	}
	return "操作失败：" + err.Error()
}

// ---- 队列 / 正在播放 ----

func (b *Bot) cmdQueue(ctx context.Context, m GroupMessage, roomID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	var snap *server.Snapshot
	_ = b.rt.Read(roomID, func(r *domain.Room, live server.Live) {
		s := server.BuildSnapshot(r, live, b.clock.Now(), false)
		snap = &s
	})
	if snap == nil {
		if human {
			b.reply(ctx, m.ChatID, "当前群未绑定有效的点歌房间。")
		} else {
			b.replyBot(ctx, m, botERR("unbound_chat", "当前群未绑定点歌房间", "请联系真人房主完成绑定"))
		}
		return
	}
	if !human {
		san := sanitizeSnapshotForLark(ctx, b.checker(), *snap)
		lines := []string{botOK("queue",
			"房间："+ptTruncate(san.Name, 30),
			fmt.Sprintf("正在播：%s", playingLabel(san)),
			fmt.Sprintf("待播：%d 首", len(san.Queue)))}
		for i, e := range san.Queue {
			if i >= 10 {
				lines = append(lines, fmt.Sprintf("……共 %d 首", len(san.Queue)))
				break
			}
			name, kind := displayNameOf(san, e.RequestedBy)
			mark := ""
			if kind == "agent" {
				mark = " [AI]"
			}
			lines = append(lines, fmt.Sprintf("%d. %s — %s | 点歌人：%s%s", i+1,
				ptTruncate(e.Track.Title, 40), ptTruncate(e.Track.Artist, 40),
				ptTruncate(name, 30), mark))
		}
		b.replyBot(ctx, m, strings.Join(lines, "\n"))
		b.logCmd(m, "队列", "ok")
		return
	}
	san := sanitizeSnapshotForLark(ctx, b.checker(), *snap)
	lines := []string{"**队列**"}
	if san.Playback.Entry != nil {
		who, kind := displayNameOf(san, san.Playback.Entry.RequestedBy)
		mark := ""
		if kind == "agent" {
			mark = " [AI]"
		}
		lines = append(lines, "正在播："+ptTruncate(san.Playback.Entry.Track.Title, 60)+"（"+ptTruncate(who, 30)+mark+"）")
	}
	if len(san.Queue) == 0 {
		lines = append(lines, "待播队列：空")
	} else {
		for i, e := range san.Queue {
			if i >= 10 {
				lines = append(lines, fmt.Sprintf("……共 %d 首", len(san.Queue)))
				break
			}
			name, kind := displayNameOf(san, e.RequestedBy)
			mark := ""
			if kind == "agent" {
				mark = " [AI]"
			}
			lines = append(lines, fmt.Sprintf("%d. %s — %s（%s%s）", i+1,
				ptTruncate(e.Track.Title, 60), ptArtistOrUnknown(e.Track.Artist), ptTruncate(name, 40), mark))
		}
	}
	b.reply(ctx, m.ChatID, joinLines(lines))
}

func playingLabel(snap server.Snapshot) string {
	if snap.Playback.Entry == nil {
		return "无（idle）"
	}
	return ptTruncate(snap.Playback.Entry.Track.Title, 40) + " — " + ptTruncate(snap.Playback.Entry.Track.Artist, 30)
}

// cmdNowPlaying 发送新的正在播放卡片并记为活跃卡片（真人）；
// 机器人回纯文本 OK now（真人空 @ 出控制卡）。
func (b *Bot) cmdNowPlaying(ctx context.Context, m GroupMessage, roomID, chatID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	var snap *server.Snapshot
	_ = b.rt.Read(roomID, func(r *domain.Room, live server.Live) {
		s := server.BuildSnapshot(r, live, b.clock.Now(), false)
		snap = &s
	})
	if snap == nil {
		if human {
			b.reply(ctx, chatID, "当前群未绑定有效的点歌房间。")
		} else {
			b.replyBot(ctx, m, botERR("unbound_chat", "当前群未绑定点歌房间", "请联系真人房主完成绑定"))
		}
		return
	}
	if !human {
		san := sanitizeSnapshotForLark(ctx, b.checker(), *snap)
		pb := san.Playback
		if pb.Entry == nil {
			b.replyBot(ctx, m, botOK("now", "状态：idle", "歌名：无", "歌手：无", "点歌人：无",
				"进度：00:00", fmt.Sprintf("投票：%d/%d", san.Votes.Count, san.Votes.Threshold),
				"发送「点歌 <关键词或链接>」开始播放"))
			return
		}
		name, kind := displayNameOf(san, pb.Entry.RequestedBy)
		label := ptTruncate(name, 30)
		if kind == "agent" {
			label += " [AI]"
		}
		if pb.Entry.OnBehalfOf != "" {
			t, _ := displayNameOf(san, pb.Entry.OnBehalfOf)
			label += "（代 " + ptTruncate(t, 30) + " 点）"
		}
		b.replyBot(ctx, m, botOK("now",
			"状态："+pb.Status,
			"歌名："+ptTruncate(pb.Entry.Track.Title, 40),
			"歌手："+ptTruncate(pb.Entry.Track.Artist, 30),
			"点歌人："+label,
			"进度："+fmtPosDur(pb.PositionSec, pb.DurationSec),
			fmt.Sprintf("投票：%d/%d", san.Votes.Count, san.Votes.Threshold)))
		return
	}
	// 真人的「正在播放」/空 @ 已在外层路由到 cmdControlCard（控制卡）；此函数只服务机器人。
	return
}

// ---- 切歌 / 投票 / 暂停 / 撤回 ----

func (b *Bot) cmdSkip(ctx context.Context, m GroupMessage, roomID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	entryID := b.currentEntryID(roomID)
	if entryID == "" {
		if human {
			b.reply(ctx, m.ChatID, "当前没有正在播放的歌曲。")
		} else {
			b.replyBot(ctx, m, botERR("stale_entry", "当前没有正在播放的歌曲",
				"发送「正在播放」确认状态，或先点歌"))
		}
		b.logCmd(m, "切歌", "stale_entry")
		return
	}
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		evts, err := r.Skip(r.Actor(user.ID), entryID, b.clock.Now())
		events = evts
		return evts, err
	})
	if err != nil {
		var de *domain.Error
		if errors.As(err, &de) && de.Code == domain.CodeForbidden {
			if human {
				b.reply(ctx, m.ChatID, "只有管理员或当前点歌人可直接切歌，普通成员请使用「投票切歌」或点击卡片上的切歌投票按钮。")
			} else {
				b.replyBot(ctx, m, botERR("forbidden", "只有房主、管理员或当前点歌人可直接切歌",
					"请由点歌人/管理员切歌，或由真人成员「投票切歌」"))
			}
		} else {
			if human {
				b.reply(ctx, m.ChatID, domainErrText(err, "无权限"))
			} else {
				b.replyBot(ctx, m, botERR(domainErrCode(err), domainErrText(err, "无权限"), "发送「正在播放」确认状态"))
			}
		}
		b.logCmd(m, "切歌", domainErrCode(err))
		return
	}
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "切歌", "ok")
}

func (b *Bot) cmdVote(ctx context.Context, m GroupMessage, roomID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	entryID := b.currentEntryID(roomID)
	if entryID == "" {
		if human {
			b.reply(ctx, m.ChatID, "当前没有正在播放的歌曲。")
		} else {
			b.replyBot(ctx, m, botERR("stale_entry", "当前没有正在播放的歌曲",
				"发送「正在播放」确认状态，或先点歌"))
		}
		b.logCmd(m, "投票切歌", "stale_entry")
		return
	}
	var events []domain.Event
	res, err := b.voteSkip(roomID, user, entryID, &events)
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, voteErrText(err))
		} else {
			b.replyBot(ctx, m, botERR(domainErrCode(err), voteErrText(err), "发送「正在播放」确认状态"))
		}
		b.logCmd(m, "投票切歌", domainErrCode(err))
		return
	}
	if res.Skipped {
		// 达到门槛：变更类，通知即回复
		b.notifyMutating(ctx, m, roomID, events)
		b.logCmd(m, "投票切歌", "threshold-reached")
		return
	}
	if !res.Counted {
		// 机器人投票不计入门槛：查询类直接回复
		if !human {
			b.replyBot(ctx, m, botOK("vote_skip",
				"歌名："+ptTruncate(b.safeExternal(ctx, b.currentTrackTitle(roomID)), 40),
				"计票：false（机器人投票不计入门槛）",
				fmt.Sprintf("当前票数：%d/%d", res.Count, res.Threshold),
				"若你是点歌人请发送「切歌」，否则需真人成员投票"))
		} else {
			b.reply(ctx, m.ChatID, "当前歌曲已切换。")
		}
		return
	}
	if !human {
		b.replyBot(ctx, m, botOK("vote_skip",
			fmt.Sprintf("计票：true | 当前票数：%d/%d", res.Count, res.Threshold),
			"再差 "+fmt.Sprint(res.Threshold-res.Count)+" 票切歌"))
	} else {
		b.reply(ctx, m.ChatID, fmt.Sprintf("已投票切歌（当前 %d/%d）", res.Count, res.Threshold))
	}
}

func (b *Bot) voteSkip(roomID string, user *store.User, entryID string, eventsOut *[]domain.Event) (domain.VoteResult, error) {
	var res domain.VoteResult
	err := b.rt.Mutate(roomID, func(r *domain.Room, live server.Live) ([]domain.Event, error) {
		v, evts, err := r.CastVote(r.Actor(user.ID), entryID, domain.VoteKindSkip, live.OnlineHumans(), b.clock.Now())
		res = v
		if eventsOut != nil {
			*eventsOut = evts
		}
		return evts, err
	})
	return res, err
}

func voteErrText(err error) string {
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeStaleEntry:
			return "当前歌曲已切换，请重新查看。"
		case domain.CodeForbidden:
			return "你不是该房间成员。"
		case domain.CodeInvalidRequest:
			return "当前没有正在播放的歌曲。"
		}
	}
	return "投票失败，请稍后再试。"
}

func (b *Bot) cmdPauseResume(ctx context.Context, m GroupMessage, roomID, op string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		if op == "pause" {
			return r.Pause(r.Actor(user.ID), b.clock.Now())
		}
		return r.Resume(r.Actor(user.ID), b.clock.Now())
	})
	if err != nil {
		var de *domain.Error
		code := domainErrCode(err)
		if errors.As(err, &de) && de.Code == domain.CodeForbidden {
			if human {
				b.reply(ctx, m.ChatID, "只有房主或管理员可以暂停或继续播放。")
			} else {
				verb := "暂停"
				if op == "resume" {
					verb = "继续"
				}
				b.replyBot(ctx, m, botERR("forbidden",
					"只有房主或管理员可以"+verb+"播放", "请联系房间房主或管理员操作"))
			}
		} else if errors.As(err, &de) && de.Code == domain.CodeInvalidRequest {
			reason := "当前没有正在播放的歌曲"
			if op != "pause" {
				reason = "当前未处于暂停状态"
			}
			if human {
				b.reply(ctx, m.ChatID, reason+"。")
			} else {
				b.replyBot(ctx, m, botERR("invalid_request", reason, "发送「正在播放」确认状态"))
			}
		} else {
			if human {
				b.reply(ctx, m.ChatID, domainErrText(err, "只有房主或管理员可以暂停或继续播放。"))
			} else {
				b.replyBot(ctx, m, botERR(code, domainErrText(err, "无权限"), "发送「正在播放」确认状态"))
			}
		}
		b.logCmd(m, op, code)
		return
	}
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, op, "ok")
}

// cmdRetract 撤回自己最近一条待播。
func (b *Bot) cmdRetract(ctx context.Context, m GroupMessage, roomID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	// 从队尾向前找自己最近一条待播
	entryID := ""
	title := ""
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		for i := len(r.Queue) - 1; i >= 0; i-- {
			if r.Queue[i].RequestedBy == user.ID {
				entryID = r.Queue[i].ID
				title = r.Queue[i].Track.Title
				break
			}
		}
	})
	if entryID == "" {
		// 没有待播：正在播的是自己点的 → 提示用切歌；否则没有可撤的
		minePlaying := false
		curTitle := ""
		_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
			if r.Current != nil && r.Current.RequestedBy == user.ID {
				minePlaying = true
				curTitle = r.Current.Track.Title
			}
		})
		if minePlaying {
			safeCur := ptTruncate(b.safeExternal(ctx, curTitle), 40)
			if human {
				b.reply(ctx, m.ChatID, "你点的《"+safeCur+"》正在播放中，不能撤回，请点「切歌」。")
			} else {
				b.replyBot(ctx, m, botERR("stale_entry",
					"你点的《"+safeCur+"》正在播放中，不能撤回",
					"如需跳过请发送「切歌」"))
			}
			b.logCmd(m, "撤回", "stale_entry")
		} else {
			if human {
				b.reply(ctx, m.ChatID, "你当前没有可撤回的待播歌曲。")
			} else {
				b.replyBot(ctx, m, botERR("not_found", "你当前没有可撤回的待播歌曲",
					"发送「队列」查看待播列表"))
			}
			b.logCmd(m, "撤回", "not_found")
		}
		return
	}
	var events []domain.Event
	err := b.rt.Mutate(roomID, func(r *domain.Room, live server.Live) ([]domain.Event, error) {
		evts, err := r.Retract(r.Actor(user.ID), entryID, b.clock.Now())
		events = evts
		return evts, err
	})
	if err != nil {
		if human {
			b.reply(ctx, m.ChatID, domainErrText(err, "无权限"))
		} else {
			b.replyBot(ctx, m, botERR(domainErrCode(err), domainErrText(err, "无权限"), "发送「队列」查看待播列表"))
		}
		b.logCmd(m, "撤回", domainErrCode(err))
		return
	}
	_ = title
	b.notifyMutating(ctx, m, roomID, events)
	b.logCmd(m, "撤回", "ok")
}

func (b *Bot) cmdFavorite(ctx context.Context, m GroupMessage, roomID string) {
	human := isHuman(m.SenderType)
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, human, true)
	if user == nil {
		return
	}
	added, title, errCode := b.favoriteRoomEntry(ctx, roomID, "", user)
	if errCode != "" {
		var msg, code string
		switch errCode {
		case "idle":
			msg, code = "当前没有正在播放的歌曲。", "invalid_request"
		case "blocked":
			msg, code = filter.BlockedMessage, filter.CodeContentBlocked
		case "limit":
			msg, code = "你的收藏曲目已达上限。", "playlist_limit_exceeded"
		default:
			msg, code = "收藏失败，请稍后再试。", "internal"
		}
		if human {
			b.reply(ctx, m.ChatID, msg)
		} else {
			b.replyBot(ctx, m, botERR(code, strings.TrimSuffix(msg, "。"), "稍后再试或检查当前播放状态"))
		}
		b.logCmd(m, "收藏", code)
		return
	}
	safeTitle := ptTruncate(b.safeExternal(ctx, title), 40)
	if human {
		if added {
			b.reply(ctx, m.ChatID, "已收藏《"+safeTitle+"》到你的喜欢。")
		} else {
			b.reply(ctx, m.ChatID, "《"+safeTitle+"》已在你的收藏中。")
		}
	} else {
		b.replyBot(ctx, m, botOK("favorite", "title="+safeTitle, fmt.Sprintf("added=%v", added)))
	}
	b.logCmd(m, "收藏", "ok")
}

func (b *Bot) currentEntryID(roomID string) string {
	id := ""
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) { id = r.CurrentID() })
	return id
}

func (b *Bot) currentTrackTitle(roomID string) string {
	t := ""
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		if r.Current != nil {
			t = r.Current.Track.Title
		}
	})
	return t
}

// ---- 打开大屏：群内发一条仅本人可见的临时卡片（令牌绝不进群可见消息/日志）----

func (b *Bot) cmdScreen(ctx context.Context, m GroupMessage, roomID string) {
	ok, msg := b.openScreen(ctx, m, roomID)
	if !ok {
		if isHuman(m.SenderType) {
			b.reply(ctx, m.ChatID, msg)
		} else {
			// 机器人在 OnCardAction/指令里都不给大屏令牌；这里给 ERR
			b.replyBot(ctx, m, botERR("forbidden", "打开大屏仅限真人使用", "请改用真人账号，或通过 API/WS 接入"))
		}
	}
}

// buildScreenCard 构建仅本人可见的大屏链接卡片（JSON 2.0）：按钮直接打开，代码块供复制。
// 飞书按钮没有「复制到剪贴板」行为（只有 open_url / callback），所以借用代码块自带的复制。
func buildScreenCard(roomName, link string) map[string]any {
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "网页大屏 · " + controlPlainText(roomName, 30)},
			"template": "blue",
		},
		"body": map[string]any{"elements": []any{
			map[string]any{
				"tag":     "markdown",
				"content": "这是你的个人大屏链接，仅你可见，请勿转发。",
			},
			map[string]any{
				"tag":        "button",
				"element_id": "btn_open_screen_url",
				"text":       map[string]any{"tag": "plain_text", "content": "打开网页大屏"},
				"type":       "primary",
				"behaviors": []any{map[string]any{
					"type":        "open_url",
					"default_url": link,
				}},
			},
			map[string]any{
				"tag":        "markdown",
				"element_id": "md_copy_screen_url",
				"content":    "**复制链接**，到别的浏览器或设备打开：\n```\n" + link + "\n```",
			},
		}},
	}
}

func (b *Bot) openScreen(ctx context.Context, m GroupMessage, roomID string) (bool, string) {
	user := b.resolveMember(ctx, m.ChatID, roomID, m.OpenID, isHuman(m.SenderType), true)
	if user == nil {
		return false, "当前群未绑定有效的点歌房间。"
	}
	if user.Kind == domain.KindAgent {
		// 机器人不能收到大屏令牌链接
		return false, "打开大屏仅限真人使用。"
	}
	roomName := b.safeExternal(ctx, b.roomName(ctx, roomID))
	token := domain.NewToken()
	tokenName := fmt.Sprintf("lark_screen_%s_%d", openIDSuffix(m.OpenID), b.clock.Now().Unix())
	if err := b.st.CreateToken(context.Background(), store.Token{
		ID: domain.NewID("tk_"), UserID: user.ID, Hash: domain.HashToken(token),
		Name: tokenName, CreatedAt: b.clock.Now(),
	}); err != nil {
		return false, "生成大屏链接失败，请稍后再试。"
	}
	link := b.cfg.ScreenURL(roomID, token)
	card := buildScreenCard(roomName, link)
	sendCtx, cancel := context.WithTimeout(withPreSanitized(ctx), 1800*time.Millisecond)
	defer cancel()
	if err := b.client.SendEphemeralCard(sendCtx, m.ChatID, m.OpenID, card); err == nil {
		return true, "大屏链接已发到群里（仅你可见），请查看"
	}
	// 1.8s 内未完成 → 移交后台有界重试，立即反馈
	go b.retrySendEphemeral(m.ChatID, m.OpenID, card)
	return true, "正在发送仅你可见的大屏链接，请稍候查看"
}

// retrySendEphemeral 后台有界重试（默认 2s→4s→8s，最多 3 次）。
func (b *Bot) retrySendEphemeral(chatID, openID string, card map[string]any) {
	backoffs := b.cfg.RetryBackoffs
	if len(backoffs) == 0 {
		backoffs = DefaultBackoffs()
	}
	for _, d := range backoffs {
		time.Sleep(d)
		ctx, cancel := context.WithTimeout(withPreSanitized(context.Background()), 5*time.Second)
		err := b.client.SendEphemeralCard(ctx, chatID, openID, card)
		cancel()
		if err == nil {
			return
		}
		if !IsRetryableErr(err) {
			b.log.Error("send ephemeral card failed", "open_id", openIDSuffix(openID), "err", err)
			return
		}
	}
	b.log.Error("send ephemeral card retries exhausted", "open_id", openIDSuffix(openID))
}

// ---- 限流（每用户每分钟搜索次数）----

type dmWindow struct {
	start time.Time
	count int
}

type userLimiter struct {
	perMinute int
	mu        sync.Mutex
	m         map[string]*dmWindow
}

func newUserLimiter(perMinute int) *userLimiter {
	if perMinute <= 0 {
		perMinute = 10
	}
	return &userLimiter{perMinute: perMinute, m: map[string]*dmWindow{}}
}

func (l *userLimiter) Allow(userID string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	w := l.m[userID]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.m[userID] = &dmWindow{start: now, count: 1}
		return true, 0
	}
	w.count++
	if w.count > l.perMinute {
		wait := time.Until(w.start.Add(time.Minute))
		if wait < 0 {
			wait = 0
		}
		return false, int(wait.Seconds()) + 1
	}
	return true, 0
}

func toastInfo(s string) CardReply { return CardReply{Toast: Toast{Type: "info", Content: s}} }
func toastWarn(s string) CardReply { return CardReply{Toast: Toast{Type: "warning", Content: s}} }
func toastErr(s string) CardReply  { return CardReply{Toast: Toast{Type: "error", Content: s}} }

// replySearchDisabled：群内搜索关闭时对关键词点歌/选号的统一答复。
func (b *Bot) replySearchDisabled(ctx context.Context, m GroupMessage) {
	if isHuman(m.SenderType) {
		b.reply(ctx, m.ChatID, "群里没有开启搜索。请发歌曲链接，或发送「大屏」在网页里搜索。")
		return
	}
	b.replyBot(ctx, m, botERR("search_disabled", "群里没有开启搜索", "发歌曲链接点歌，或用 MCP / 插件搜索"))
}
