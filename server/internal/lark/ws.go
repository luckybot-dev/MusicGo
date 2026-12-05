package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// Runner 用官方 SDK 的长连接接收群消息事件与卡片回调，全部转发给 Bot 核心处理。
// 不手写长连接/签名/事件解析。同一群的消息按到达顺序串行处理（每群一个队列），
// 避免"暂停→继续"等指令乱序到达房间 actor。
type Runner struct {
	cfg Config
	bot *Bot
	ws  *larkws.Client
	d   *dispatcher.EventDispatcher // 供测试走 SDK 真实分发入口

	selfMu     sync.Mutex
	selfOpenID string // 自己（本机器人）的 open_id，用于忽略自己的消息

	mu     sync.Mutex
	queues map[string]chan func() // chatID → 串行队列
	closed bool
}

func NewRunner(cfg Config, bot *Bot) *Runner {
	r := &Runner{
		cfg:    cfg,
		bot:    bot,
		queues: map[string]chan func(){}, // 必须在此初始化（nil map 写入会 panic）
	}
	d := dispatcher.NewEventDispatcher("", "")

	d.OnP2MessageReceiveV1(func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
		msg, msgType, accepted, reason := normalizeMessage(event)
		// 忽略自己发的消息：自己通过 API 发的消息也会回流成事件
		if accepted && msg.SenderType == "bot" && r.isSelf(msg.OpenID) {
			accepted, reason = false, "self"
		}
		msg.Mentions, msg.mentionIDs = r.dropSelfMentions(msg)
		switch {
		case !accepted && reason == "unsupported":
			// @ 到机器人但消息类型不支持 → 回一句说明，不能没反应；
			// 机器人发言者按同一逻辑要 @ 回，并写诊断日志
			r.recoverCall("unsupported-reply", func() {
				actx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				r.bot.cmdUnsupported(actx, msg)
			})
		case !accepted:
			// 静默忽略：非群聊/没 @ 到机器人/自己的消息/畸形事件
			r.bot.logCmd(GroupMessage{ChatID: msg.ChatID, MsgType: msgType}, "ignore", reason)
		default:
			// 快速应答：SDK 收到即返回；业务按群串行在后台执行（自带超时、去重与 panic 恢复）
			r.enqueueForChat(msg.ChatID, func() {
				r.recoverCall("message", func() {
					actx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					r.bot.OnMessage(actx, msg)
				})
			})
		}
		return nil
	})

	d.OnP2CardActionTrigger(func(ctx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
		act, ok := normalizeCardAction(event)
		if !ok {
			// 仅 value/name/form 全空才忽略（表单提交可能不带 value）
			return &callback.CardActionTriggerResponse{}, nil
		}
		// 飞书只等 3 秒。超过 replyWithin 就先答“正在处理”，操作在后台用自己的
		// 期限做完，结果再由 replyLate 交代。claimed 决定结果归哪一边，只归一边。
		var claimed atomic.Bool
		done := make(chan CardReply, 1)
		go func() {
			reply := r.runCardAction(act)
			if claimed.CompareAndSwap(false, true) {
				done <- reply
				return
			}
			r.recoverCall("late card reply", func() { r.bot.replyLate(act, reply) })
		}()
		var reply CardReply
		timer := time.NewTimer(replyWithin)
		defer timer.Stop()
		select {
		case reply = <-done:
		case <-timer.C:
			if claimed.CompareAndSwap(false, true) {
				return &callback.CardActionTriggerResponse{
					Toast: &callback.Toast{Type: "info", Content: "正在处理，稍等"},
				}, nil
			}
			reply = <-done // 同一刻刚好做完
		}
		resp := &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: reply.Toast.Type, Content: reply.Toast.Content},
		}
		if reply.Card != nil {
			resp.Card = &callback.Card{Type: "raw", Data: reply.Card}
			r.bot.replyDelivered(act, reply)
		}
		return resp, nil
	})

	r.d = d
	r.ws = larkws.NewClient(cfg.AppID, cfg.AppSecret,
		larkws.WithEventHandler(d),
		larkws.WithDomain(cfg.WsDomain()),
	)
	// 后台拉取自己的 open_id（/open-apis/bot/v3/info），用于忽略自己发的消息
	go r.learnSelf()
	return r
}

// replyWithin 是卡片回调最多等多久就应答（飞书硬限 3 秒）。
const replyWithin = 1800 * time.Millisecond

// runCardAction 执行一次卡片操作，崩溃也给出结果。
func (r *Runner) runCardAction(act CardActionInput) (reply CardReply) {
	ctx, cancel := context.WithTimeout(r.bot.baseCtx, 15*time.Second)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			r.bot.log.Error("lark card action panicked", "action", r.bot.safeCardActionLog(context.Background(), act), "stack", string(debug.Stack()))
			reply = toastErr("处理失败，请稍后再试")
		}
	}()
	return r.bot.OnCardAction(ctx, act)
}

// Dispatcher 暴露 SDK 事件分发器（测试走真实入口喂事件）。
func (r *Runner) Dispatcher() *dispatcher.EventDispatcher { return r.d }

// Start 阻塞运行长连接（随服务生命周期）。
func (r *Runner) Start(ctx context.Context) error { return r.ws.Start(ctx) }

// Close 优雅关闭长连接与各群串行队列。
func (r *Runner) Close() {
	r.ws.Close()
	r.closeQueues()
	r.bot.Stop()
}

// learnSelf 拉取自己的 bot 信息；失败只告警（拿不到时无法精确区分自己与其他机器人）。
func (r *Runner) learnSelf() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	openID, name, err := r.bot.client.BotInfo(ctx)
	if err != nil {
		r.bot.log.Warn("lark self identify failed; own messages can't be filtered precisely", "err", err)
		return
	}
	r.selfMu.Lock()
	r.selfOpenID = openID
	r.selfMu.Unlock()
	r.bot.log.Info("lark self identified", "open_id", openIDSuffix(openID), "bot_name", name)
}

// dropSelfMentions 去掉 @ 本机器人的那一项（名字与 open_id 两个切片保持对齐）。
func (r *Runner) dropSelfMentions(msg GroupMessage) ([]string, []string) {
	var names, ids []string
	for i, name := range msg.Mentions {
		id := ""
		if i < len(msg.mentionIDs) {
			id = msg.mentionIDs[i]
		}
		if r.isSelf(id) {
			continue
		}
		names = append(names, name)
		ids = append(ids, id)
	}
	return names, ids
}

func (r *Runner) isSelf(openID string) bool {
	r.selfMu.Lock()
	defer r.selfMu.Unlock()
	return r.selfOpenID != "" && r.selfOpenID == openID
}

// enqueueForChat 把任务放进该群的串行队列（群级 happens-before）。
func (r *Runner) enqueueForChat(chatID string, task func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	q, ok := r.queues[chatID]
	if !ok {
		q = make(chan func(), 256)
		r.queues[chatID] = q
		go func() {
			for f := range q {
				f() // 任务内部自带 recoverCall
			}
		}()
	}
	select {
	case q <- task:
	default: // 队列满（异常洪泛）：丢弃并记录，绝不阻塞事件应答
		r.bot.log.Error("lark chat queue overflow; message dropped", "chat", chatIDSafe(chatID))
	}
}

func (r *Runner) closeQueues() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	for _, q := range r.queues {
		close(q)
	}
}

// recoverCall 执行任务并捕获 panic：带堆栈写日志（不含密钥与消息正文），不让 goroutine 打崩进程。
func (r *Runner) recoverCall(what string, f func()) {
	defer func() {
		if p := recover(); p != nil {
			r.bot.log.Error("lark handler panicked", "what", what, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
		}
	}()
	f()
}

var mentionPlaceholderRe = regexp.MustCompile(`@_user_\d+`)

// 零宽/不可见字符（BOM、词连接符等）
var invisibleRe = regexp.MustCompile("[\u200b-\u200f\u2060\ufeff]")

// normalizeMessage 把 SDK 事件规范化为 GroupMessage。
// 返回 (msg, msgType, accepted, reason)：reason ∈ {"" | "p2p" | "not_at_bot" | "self" | "unsupported" | "malformed"}。
// 过滤规则：仅群聊、必须 @ 到机器人（mentioned_type=bot）、忽略自己发的消息；
// 文本与 post 富文本接受，其余类型返回 unsupported 供上层回复说明。
func normalizeMessage(event *larkim.P2MessageReceiveV1) (GroupMessage, string, bool, string) {
	if event == nil || event.Event == nil || event.Event.Message == nil || event.Event.Sender == nil {
		return GroupMessage{}, "", false, "malformed"
	}
	msg := event.Event.Message
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	chatType, msgType, chatID := deref(msg.ChatType), deref(msg.MessageType), deref(msg.ChatId)
	openID, senderType := "", ""
	if event.Event.Sender.SenderId != nil {
		openID = deref(event.Event.Sender.SenderId.OpenId)
	}
	senderType = deref(event.Event.Sender.SenderType)

	out := GroupMessage{ChatID: chatID, OpenID: openID, SenderType: senderType, MsgType: msgType}
	if event.EventV2Base != nil && event.EventV2Base.Header != nil {
		out.EventID = event.EventV2Base.Header.EventID
	}

	if chatType != "group" {
		return out, msgType, false, "p2p" // 只处理群消息
	}
	// 必须 @ 到机器人
	mentionedBot := false
	for _, m := range msg.Mentions {
		if m != nil && m.MentionedType != nil && *m.MentionedType == "bot" {
			mentionedBot = true
			break
		}
	}
	if !mentionedBot {
		return out, msgType, false, "not_at_bot"
	}
	// 类型分支：text / post 接受，其余 unsupported（上层回复说明）
	var text string
	switch msgType {
	case "text":
		var content struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(deref(msg.Content)), &content); err != nil {
			return out, msgType, false, "malformed"
		}
		text = content.Text
	case "post":
		text = postText(deref(msg.Content))
	default:
		return out, msgType, false, "unsupported"
	}
	for _, mt := range msg.Mentions {
		if mt != nil && mt.Name != nil && strings.TrimSpace(*mt.Name) != "" {
			id := ""
			if mt.Id != nil {
				id = deref(mt.Id.OpenId)
			}
			out.Mentions = append(out.Mentions, strings.TrimSpace(*mt.Name))
			out.mentionIDs = append(out.mentionIDs, id)
		}
	}
	// 清洗：去零宽字符、剥离 @_user_N 占位、规范化空白
	text = invisibleRe.ReplaceAllString(text, "")
	text = strings.Join(strings.Fields(mentionPlaceholderRe.ReplaceAllString(text, "")), " ")
	out.Text = text
	return out, msgType, true, ""
}

// postText 取富文本（msg_type=post）里的文字与链接，跳过 @。
func postText(raw string) string {
	type postElem struct {
		Tag  string `json:"tag"`
		Text string `json:"text"`
		Href string `json:"href"`
	}
	var p struct {
		Title   string       `json:"title"`
		Content [][]postElem `json:"content"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return ""
	}
	parts := []string{}
	if strings.TrimSpace(p.Title) != "" {
		parts = append(parts, p.Title)
	}
	for _, line := range p.Content {
		for _, e := range line {
			switch {
			case e.Tag == "a" && e.Href != "":
				parts = append(parts, e.Href)
			case e.Tag != "at" && e.Tag != "img" && e.Tag != "media" && e.Tag != "emotion" && e.Text != "":
				parts = append(parts, e.Text)
			}
		}
	}
	return strings.Join(parts, " ")
}

// normalizeCardAction 把卡片回调规范化为 CardActionInput。
func normalizeCardAction(event *callback.CardActionTriggerEvent) (CardActionInput, bool) {
	if event == nil || event.Event == nil || event.Event.Operator == nil {
		return CardActionInput{}, false
	}
	in := CardActionInput{OpenID: event.Event.Operator.OpenID}
	if act := event.Event.Action; act != nil {
		in.Value = act.Value
		in.ActionName = act.Name
		in.FormValue = act.FormValue
	}
	if event.Event.Context != nil {
		in.ChatID = event.Event.Context.OpenChatID
		in.MessageID = event.Event.Context.OpenMessageID
	}
	if event.EventV2Base != nil && event.EventV2Base.Header != nil {
		in.EventID = event.EventV2Base.Header.EventID
	}
	// 表单提交的 Value 可能为空（数据在 FormValue），只有三者全空才是无效回调
	if in.Value == nil && in.FormValue == nil && in.ActionName == "" {
		return CardActionInput{}, false
	}
	return in, true
}

// safeActionName 从回调取动作名用于日志（value.action 优先，表单按钮名兜底；不含其他内容）。
func safeActionName(a CardActionInput) string {
	if v, ok := a.Value["action"].(string); ok && v != "" {
		return v
	}
	if a.ActionName != "" {
		return a.ActionName
	}
	return "unknown"
}
