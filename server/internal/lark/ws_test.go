package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// ---- 配置开关（无凭据关闭、有凭据启用）----

func TestConfigEnabledSwitch(t *testing.T) {
	t.Setenv("MUSICGO_LARK_APP_ID", "")
	t.Setenv("MUSICGO_LARK_APP_SECRET", "")
	if cfgOf().Enabled() {
		t.Fatal("无凭据应关闭")
	}
	t.Setenv("MUSICGO_LARK_APP_ID", "cli_x")
	if cfgOf().Enabled() {
		t.Fatal("只有 AppID 应关闭")
	}
	t.Setenv("MUSICGO_LARK_APP_SECRET", "s")
	if !cfgOf().Enabled() {
		t.Fatal("凭据齐全应启用")
	}
	t.Setenv("MUSICGO_LARK_APP_ID", "")
	t.Setenv("MUSICGO_LARK_APP_SECRET", "")
	t.Setenv("MUSICGO_LARK_DOMAIN", "http://127.0.0.1:9")
	if c := cfgOf(); c.BaseURL != "http://127.0.0.1:9" || c.Enabled() {
		t.Fatalf("自定义域名应透传: %+v", c)
	}
}

// ---- 消息过滤（normalizeMessage 纯函数）----

func sp(s string) *string { return &s }

func mkMsg(chatType, msgType, content, senderType string, mentions ...*larkim.MentionEvent) *larkim.P2MessageReceiveV1 {
	ev := &larkim.P2MessageReceiveV1{Event: &larkim.P2MessageReceiveV1Data{
		Sender: &larkim.EventSender{
			SenderId:   &larkim.UserId{OpenId: sp("ou_sender")},
			SenderType: sp(senderType),
		},
		Message: &larkim.EventMessage{
			ChatId:      sp("oc_chat"),
			ChatType:    sp(chatType),
			MessageType: sp(msgType),
			Content:     sp(content),
			Mentions:    mentions,
		},
	}}
	return ev
}

func botMention() *larkim.MentionEvent {
	return &larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot"), Name: sp("点歌机")}
}

func userMention() *larkim.MentionEvent {
	return &larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("user"), Name: sp("张三")}
}

func TestNormalizeMessageFilters(t *testing.T) {
	// 必须 @ 到机器人
	if _, _, ok, _ := normalizeMessage(mkMsg("group", "text", `{"text":"队列"}`, "user", userMention())); ok {
		t.Fatal("仅 @ 人类应忽略")
	}
	// p2p 忽略
	if _, _, ok, reason := normalizeMessage(mkMsg("p2p", "text", `{"text":"队列"}`, "user", botMention())); ok || reason != "p2p" {
		t.Fatalf("私聊应忽略: %v %v", ok, reason)
	}
	// 非 text/post：unsupported（上层回复说明）
	if _, mt, ok, reason := normalizeMessage(mkMsg("group", "image", `{"image_key":"x"}`, "user", botMention())); ok || reason != "unsupported" || mt != "image" {
		t.Fatalf("不支持类型: ok=%v reason=%s type=%s", ok, reason, mt)
	}
	// 空消息
	if _, _, ok, _ := normalizeMessage(nil); ok {
		t.Fatal("nil 事件应忽略")
	}
	// 合法：群文本 + @bot，@占位剥离、sender_type 透传
	m, mt, ok, reason := normalizeMessage(mkMsg("group", "text", `{"text":"@_user_1 点歌 晚安曲"}`, "user", botMention()))
	if !ok || reason != "" || mt != "text" {
		t.Fatalf("合法消息应通过: %v %v %v", ok, reason, mt)
	}
	if m.Text != "点歌 晚安曲" {
		t.Fatalf("应剥离 @ 占位并规范化空白: %q", m.Text)
	}
	if m.ChatID != "oc_chat" || m.OpenID != "ou_sender" || m.SenderType != "user" {
		t.Fatalf("chat/open_id/sender_type 解析: %+v", m)
	}
	// post 富文本：文字+链接、跳过 @、零宽清除
	post := `{"title":"今晚","content":[[{"tag":"text","text":"点歌\u200b"},{"tag":"a","text":"链接","href":"fake://track/p1?duration=600"},{"tag":"at","user_id":"ou_x"}]]}`
	m, mt, ok, reason = normalizeMessage(mkMsg("group", "post", post, "user", botMention()))
	if !ok || reason != "" || mt != "post" {
		t.Fatalf("post 应接受: %v %s %s", ok, reason, mt)
	}
	if m.Text != "今晚 点歌 fake://track/p1?duration=600" {
		t.Fatalf("post 提取错误: %q", m.Text)
	}
	// 机器人发言者：sender_type=bot 透传
	m, _, ok, _ = normalizeMessage(mkMsg("group", "text", `{"text":"@_user_1 帮助"}`, "bot", botMention()))
	if !ok || m.SenderType != "bot" {
		t.Fatalf("bot 发言者应接受并透传: %+v", m)
	}
	// 卡片回调规范化
	if _, ok := normalizeCardAction(nil); ok {
		t.Fatal("nil 回调应忽略")
	}
}

// ---- 必须通过 NewRunner 构造 + SDK dispatcher 真实入口 ----

// imMessageEventJSON 构造 im.message.receive_v1 的真实事件 JSON。
func imMessageEventJSON(eventID, chatID, openID, senderType, msgType, content string) []byte {
	ev := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"event_id": eventID, "event_type": "im.message.receive_v1",
			"create_time": "1700000000000", "token": "", "app_id": "cli_test", "tenant_key": "t",
		},
		"event": map[string]any{
			"sender": map[string]any{
				"sender_id":   map[string]any{"open_id": openID},
				"sender_type": senderType,
			},
			"message": map[string]any{
				"chat_id": chatID, "chat_type": "group", "message_type": msgType,
				"content": content,
				"mentions": []map[string]any{{
					"key": "@_user_1", "mentioned_type": "bot", "name": "点歌机",
					"id": map[string]any{"open_id": "ou_app_bot"}, "id_type": "open_id",
				}},
			},
		},
	}
	b, _ := json.Marshal(ev)
	return b
}

func cardActionEventJSON(eventID, chatID, openID string, value map[string]any) []byte {
	ev := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"event_id": eventID, "event_type": "card.action.trigger",
			"create_time": "1700000000000", "token": "", "app_id": "cli_test", "tenant_key": "t",
		},
		"event": map[string]any{
			"operator": map[string]any{"open_id": openID, "tenant_key": "t"},
			"action":   map[string]any{"value": value, "tag": "button"},
			"context":  map[string]any{"open_chat_id": chatID, "open_message_id": "om_c"},
		},
	}
	b, _ := json.Marshal(ev)
	return b
}

func eventReq(body []byte) *larkevent.EventReq {
	return &larkevent.EventReq{
		Header:     map[string][]string{"Content-Type": {"application/json"}},
		Body:       body,
		RequestURI: "/webhook/event",
	}
}

// waitText 轮询等待假客户端收到包含 sub 的群文本。
func waitText(e *larkEnv, chatID, sub string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if last := e.client.lastText(chatID); strings.Contains(last, sub) {
			return last, true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "", false
}

// TestRunnerRealEntryMessage 走 SDK dispatcher 喂真实格式事件，一直到 Bot 回复。
// 旧实现（NewRunner 未初始化 queues，nil map 写入 panic）下本测试无任何回复。
func TestRunnerRealEntryMessage(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_real"
	e.bindChat(chatID, "ou_owner_real")

	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()

	resp := runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-real-1", chatID, "ou_owner_real", "user", "text", `{"text":"@_user_1 帮助"}`)))
	if resp != nil && resp.StatusCode >= 500 {
		t.Fatalf("dispatcher 应正常应答: %+v", resp)
	}
	if text, ok := waitText(e, chatID, "MusicGo 点歌机器人", 3*time.Second); !ok {
		t.Fatalf("应通过真实入口收到帮助回复: %q", text)
	}
}

// TestRunnerRealEntryCardAction 卡片回调走 SDK dispatcher 真实入口并回 Toast。
func TestRunnerRealEntryCardAction(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_realcard"
	e.bindChat(chatID, "ou_owner_rc")
	// 先点一首歌让 vote_skip 有目标
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "rc0", ChatID: chatID, OpenID: "ou_owner_rc", Text: "点歌 fake://track/rc1?duration=600"})
	entryID := e.currentEntryID()

	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	resp := runner.Dispatcher().Handle(context.Background(), eventReq(cardActionEventJSON("ev-card-1", chatID, "ou_owner_rc",
		map[string]any{"action": "vote_skip", "room_id": e.roomID, "entry_id": entryID})))
	if resp == nil || resp.StatusCode != 200 {
		t.Fatalf("卡片回调应 200: %+v", resp)
	}
	if !strings.Contains(string(resp.Body), "toast") {
		t.Fatalf("响应应含 toast: %s", resp.Body)
	}
	// 在线 0 human → 门槛 1 → 一票切歌
	if got := e.currentEntryID(); got == entryID {
		t.Fatal("真实入口的卡片回调应触发切歌")
	}
}

// TestRunnerPanicRecovered 处理 goroutine panic 不打崩进程：后续消息照常处理。
func TestRunnerPanicRecovered(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_panic"
	e.bindChat(chatID, "ou_owner_panic")
	// 让客户端第一次 SendText panic
	e.client.mu.Lock()
	e.client.panicNextText = true
	e.client.mu.Unlock()

	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()

	// 第一条触发 panic（帮助回复时 SendText panic）
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-panic-1", chatID, "ou_owner_panic", "user", "text", `{"text":"@_user_1 帮助"}`)))
	// 第二条照常收到回复（进程未崩）
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-panic-2", chatID, "ou_owner_panic", "user", "text", `{"text":"@_user_1 队列"}`)))
	if _, ok := waitText(e, chatID, "队列", 3*time.Second); !ok {
		t.Fatal("panic 后进程应存活并继续处理消息")
	}
}

// TestRunnerQueueSerializes 同群任务按提交顺序执行。
func TestRunnerQueueSerializes(t *testing.T) {
	e := newLarkEnv(t)
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	var order []int
	var mu sync.Mutex
	done := make(chan struct{})
	runner.enqueueForChat("oc_a", func() { mu.Lock(); order = append(order, 1); mu.Unlock() })
	runner.enqueueForChat("oc_a", func() { mu.Lock(); order = append(order, 2); mu.Unlock(); close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("队列应执行")
	}
	mu.Lock()
	o1, o2 := order[0], order[1]
	mu.Unlock()
	if o1 != 1 || o2 != 2 {
		t.Fatalf("同群应按序: %v", order)
	}
	runner.closeQueues()
	// 关闭后入队直接丢弃，不 panic
	runner.enqueueForChat("oc_a", func() { t.Fatal("不应执行") })
}

var _ = fmt.Sprint

func cfgOf() Config { c, _ := LoadConfig(); return c }

// ===== 真实回调 JSON（按 SDK callback 字段）走 dispatcher =====

// cardFormSubmitJSON 按 SDK CardActionTriggerEvent 的真实字段构造表单提交回调。
func cardFormSubmitJSON(eventID, chatID, openID, messageID, btnName string, formValue map[string]any) []byte {
	ev := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"event_id": eventID, "event_type": "card.action.trigger",
			"create_time": "1700000000000", "token": "ct-xxx", "app_id": "cli_test", "tenant_key": "t",
		},
		"event": map[string]any{
			"operator": map[string]any{"open_id": openID, "user_id": "u_local", "tenant_key": "t"},
			"token":    "ct-xxx",
			"action": map[string]any{
				"tag": "button", "name": btnName,
				"value":      map[string]any{}, // 真机实测：表单提交 value 可能为空
				"form_value": formValue,
			},
			"host": "im_message",
			"context": map[string]any{
				"open_message_id": messageID,
				"open_chat_id":    chatID,
			},
		},
	}
	b, _ := json.Marshal(ev)
	return b
}

// 表单提交（value 为空 + form_value 带 query + name=btn_form_play）必须走通入队。
func Test036FormSubmitViaRealDispatcher(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-form"
	e.bindChat(chatID, "ou_owner036")
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()

	before := e.queueCount()
	resp := runner.Dispatcher().Handle(context.Background(),
		eventReq(cardFormSubmitJSON("ev-form-1", chatID, "ou_form_user", "om_card_x", "btn_form_play",
			map[string]any{"query": "fake://track/036link?duration=120"})))
	if resp == nil || resp.StatusCode != 200 {
		t.Fatalf("应答 200: %+v", resp)
	}
	if strings.Contains(string(resp.Body), "正在处理") {
		t.Fatalf("表单点歌（快路径）不应超时: %s", resp.Body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.queueCount() > before {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.queueCount() <= before {
		t.Fatal("真实表单回调必须让歌曲入队")
	}
}

// cardReq 构造带 value 的普通按钮回调（helper）。
func cardReq(chatID, openID, messageID, btnName string, formValue map[string]any) []byte {
	return cardFormSubmitJSON("ev-"+btnID(), chatID, openID, messageID, btnName, formValue)
}

var btnSeq int

func btnID() string { btnSeq++; return fmt.Sprint(btnSeq) }

// e.queueCount 统计房间待播+在播条目数。
func (e *larkEnv) queueCount() int {
	n := 0
	e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if r.Current != nil {
			n++
		}
		n += len(r.Queue)
	})
	return n
}

// 慢操作（@回复拖 300ms > 首窗 80ms）——应答先返回，操作不被取消。
func Test036SlowOpSurvivesDeadline(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-slow"
	e.bindChat(chatID, "ou_owner_s")
	e.client.slowMention = 300 * time.Millisecond

	before := e.queueCount()
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()

	resp := runner.Dispatcher().Handle(context.Background(),
		eventReq(cardReq(chatID, "ou_slow_bot", "om_s", "btn_form_play", map[string]any{"query": "fake://track/036slow?duration=60"})))
	if resp == nil {
		t.Fatal("no resp")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e.queueCount() <= before {
		time.Sleep(20 * time.Millisecond)
	}
	if e.queueCount() <= before {
		t.Fatal("操作未被应答超时取消")
	}
	if _, ok := e.waitNotify(chatID, "[MusicGo]", 3*time.Second); !ok {
		t.Fatal("操作完成后群通知照常")
	}
}
