package lark

// 收到的消息：机器人发言者（agent 身份、权限拒绝、忽略自己、互相触发限频），
// 以及 post 富文本、粘连指令、零宽字符和不支持类型的回复。真实入口的测试在 ws_test.go。

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

// ---- 机器人发言者按 agent 处理 ----

func botEvent(chatID, openID, text, eventID string) GroupMessage {
	return GroupMessage{SenderType: "bot", EventID: eventID, ChatID: chatID, OpenID: openID, Text: text}
}

func TestBotSenderAgent(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_bot_agent"
	e.bindChat(chatID, "ou_owner_ba")

	// 机器人点歌成功：@ 回复（本群仅此一条，即通知），且建成 agent 用户
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_x1", "点歌 fake://track/b1?duration=600", "b1"))
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_bot_x1")
	if u == nil || u.Kind != domain.KindAgent || !strings.HasPrefix(u.Name, "飞书机器人") {
		t.Fatalf("机器人应建成 agent 用户: %+v", u)
	}
	mentionTexts := e.client.textsMentionTo(chatID, "ou_bot_x1")
	if len(mentionTexts) != 1 || !strings.Contains(mentionTexts[0].text, "[MusicGo] 点歌开播") {
		t.Fatalf("机器人点歌成功应恰好一条 @ 通知: %+v", mentionTexts)
	}
	// agent 上限 2（pending）：b1 在播，b2/b3 入队（pending 2 达上限），b4 被拒
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_x1", "点歌 fake://track/b2?duration=600", "b2"))
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_x1", "点歌 fake://track/b3?duration=600", "b3"))
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_x1", "点歌 fake://track/b4?duration=600", "b4"))
	if last := e.client.lastText(chatID); !strings.Contains(last, "上限") {
		t.Fatalf("机器人超出 agent 上限应被拒: %q", last)
	}

	// 机器人投票不计入门槛（OK vote_skip 格式）
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_x1", "投票切歌", "b-vote"))
	mtv := e.client.textsMentionTo(chatID, "ou_bot_x1")
	if len(mtv) == 0 || !strings.Contains(mtv[len(mtv)-1].text, "计票：false（机器人投票不计入门槛）") {
		t.Fatalf("机器人投票应不计入: %+v", mtv)
	}
	// 真人投票：门槛 1 → 一票切歌（通知即回复）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "b5", ChatID: chatID, OpenID: "ou_owner_ba", Text: "投票切歌"})
	if last, ok := e.waitChatText(chatID, "[MusicGo] 投票切歌通过", 3*time.Second); !ok {
		t.Fatalf("真人投票应达门槛并通知切歌: %q", last)
	}
}

func TestBotCannotBindOrScreen(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_bot_nobind"
	e.bindChat(chatID, "ou_owner_nb")

	// 机器人绑定：拒绝（ERR 格式 + @）且不消耗绑定码
	code := e.newBindCode()
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_y", "绑定 "+code, "nb1"))
	mt := e.client.textsMentionTo(chatID, "ou_bot_y")
	if len(mt) != 1 || !strings.Contains(mt[0].text, "ERR forbidden | 机器人不能绑定或解绑房间") {
		t.Fatalf("机器人绑定应被 ERR @ 拒绝: %+v", mt)
	}
	// 同一码真人仍可用（证明没被消耗）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "nb2", ChatID: "oc_other", OpenID: "ou_owner_nb2", Text: "绑定 " + code})
	if c, _ := e.st.GetLarkChat(context.Background(), "oc_other"); c == nil {
		t.Fatal("绑定码不应被机器人消耗")
	}
	// 机器人解绑：拒绝
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_y", "解绑", "nb3"))
	mtu := e.client.textsMentionTo(chatID, "ou_bot_y")
	if len(mtu) == 0 || !strings.Contains(mtu[len(mtu)-1].text, "ERR forbidden | 机器人不能绑定或解绑房间") {
		t.Fatalf("机器人解绑应被 ERR @ 拒绝: %+v", mtu)
	}

	// 机器人不能收到私聊大屏令牌
	e.bot.OnMessage(context.Background(), botEvent(chatID, "ou_bot_y", "大屏", "nb4"))
	mt2 := e.client.textsMentionTo(chatID, "ou_bot_y")
	last := mt2[len(mt2)-1]
	if !strings.Contains(last.text, "仅限真人") || strings.Contains(last.text, "mgt_") {
		t.Fatalf("大屏应 ERR @ 拒绝机器人且无令牌: %+v", last)
	}
	e.client.mu.Lock()
	dms := len(e.client.dms)
	e.client.mu.Unlock()
	if dms != 0 {
		t.Fatal("机器人不应触发私聊")
	}
	// 卡片 open_screen 回调：agent 操作者 → toast 错误，不私聊
	toast := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "nb5", ChatID: chatID, OpenID: "ou_bot_y",
		Value: map[string]any{"action": "open_screen", "room_id": e.roomID},
	})
	if toast.Toast.Type != "error" || !strings.Contains(toast.Toast.Content, "仅限真人") {
		t.Fatalf("卡片大屏 toast: %+v", toast)
	}
	e.client.mu.Lock()
	dms = len(e.client.dms)
	e.client.mu.Unlock()
	if dms != 0 {
		t.Fatal("卡片 open_screen 也不得私聊机器人")
	}
}

func TestSelfMessagesIgnored(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_self"
	e.bindChat(chatID, "ou_owner_self")

	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	// 等异步自识别完成（fakeClient.BotInfo 返回 ou_self_bot）
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !runner.isSelf("ou_self_bot") {
		time.Sleep(10 * time.Millisecond)
	}
	if !runner.isSelf("ou_self_bot") {
		t.Fatal("应已完成自识别")
	}
	// 自己发的消息（sender_type=bot 且 open_id 为自己）→ 静默忽略
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-self-1", chatID, "ou_self_bot", "bot", "text", `{"text":"@_user_1 帮助"}`)))
	time.Sleep(300 * time.Millisecond)
	helpReplies := 0
	for _, x := range e.client.textsTo(chatID) {
		if strings.Contains(x, "MusicGo 点歌机器人") {
			helpReplies++
		}
	}
	if helpReplies != 0 {
		t.Fatalf("自己的消息应被忽略，不应有帮助回复: %d", helpReplies)
	}
	// 对照：其他机器人消息正常处理（机器人帮助是纯文本 OK help）
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-self-2", chatID, "ou_other_bot", "bot", "text", `{"text":"@_user_1 帮助"}`)))
	if _, ok := waitText(e, chatID, "OK help", 3*time.Second); !ok {
		t.Fatal("其他机器人的消息应正常处理")
	}
}

func TestBotRateLimited(t *testing.T) {
	e := newLarkEnv(t, func(c *Config) { c.BotPerMinute = 2 })
	chatID := "oc_botrate"
	e.bindChat(chatID, "ou_owner_br")

	// 机器人发言者：前 2 条处理，第 3 条被限频丢弃
	for i := 1; i <= 3; i++ {
		e.bot.OnMessage(context.Background(),
			botEvent(chatID, "ou_bot_chatty", "帮助", "chatty"+string(rune('0'+i))))
	}
	helpCount := func() int {
		n := 0
		for _, x := range e.client.textsTo(chatID) {
			if strings.Contains(x, "OK help") || strings.Contains(x, "MusicGo 点歌机器人") {
				n++
			}
		}
		return n
	}
	if n := helpCount(); n != 2 {
		t.Fatalf("机器人限频后应只回复 2 条帮助，得到 %d", n)
	}
	// 真人不受机器人限频影响
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "br-h", ChatID: chatID, OpenID: "ou_owner_br", Text: "帮助"})
	if n := helpCount(); n != 3 {
		t.Fatalf("真人不受限频影响: %d", n)
	}
}

// 未知 sender_type 按机器人处理（不给真人权限）。
func TestUnknownSenderTypeTreatedAsBot(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_unknown"
	e.bindChat(chatID, "ou_owner_unk")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "app", EventID: "unk1", ChatID: chatID, OpenID: "ou_unk_1", Text: "点歌 fake://track/unk?duration=600"})
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_unk_1")
	if u == nil || u.Kind != domain.KindAgent {
		t.Fatalf("未知 sender_type 应按机器人建 agent: %+v", u)
	}
}

// 已有 human 用户不受影响（机器人改动不得改动既有身份）。
func TestExistingHumanUnaffected(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_keep"
	e.bindChat(chatID, "ou_owner_keep")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "k1", ChatID: chatID, OpenID: "ou_owner_keep", Text: "点歌 fake://track/k1?duration=600"})
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_owner_keep")
	if u == nil || u.Kind != domain.KindHuman || u.ID != e.alice.ID {
		t.Fatalf("已有 human 不受影响: %+v", u)
	}
}

// ---- 输入清洗 / post / 粘连指令 / 不支持类型 ----

func TestGluedCommandsAndBindCodeCharset(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_glue"
	// “绑定CODE”无空格 → 认
	code := e.newBindCode()
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "g1", ChatID: chatID, OpenID: "ou_owner_gl", Text: "绑定" + code})
	if c, _ := e.st.GetLarkChat(context.Background(), chatID); c == nil {
		t.Fatal("“绑定CODE”应被识别")
	}
	// 绑定码带杂字符 → 只取 [A-Za-z0-9_-]+
	chatID2 := "oc_glue2"
	code2 := e.newBindCode()
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "g2", ChatID: chatID2, OpenID: "ou_owner_gl", Text: "绑定  " + code2 + "!!"})
	if c, _ := e.st.GetLarkChat(context.Background(), chatID2); c == nil {
		t.Fatal("绑定码应只取合法字符")
	}
	// “点歌链接”无空格 → 认（通知即回复）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "g3", ChatID: chatID, OpenID: "ou_owner_gl", Text: "点歌fake://track/g3?duration=600"})
	if last, ok := e.waitChatText(chatID, "Fake Track g3", 3*time.Second); !ok {
		t.Fatalf("“点歌链接”应被识别并通知: %q", last)
	}
	// 零宽字符 → 走真实入口验证 normalizeMessage 的清洗
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("g4-ev", chatID, "ou_owner_gl", "user", "text",
			`{"text":"@_user_1 点歌\u200bfake://track/g4?duration=600"}`)))
	if last, ok := waitText(e, chatID, "Fake Track g4", 3*time.Second); !ok {
		t.Fatalf("零宽字符应被清除后正常点歌: %q", last)
	}
	// play+字母不误拆：playlist 保持原样（进入指令未知的兜底文案）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "g5", ChatID: chatID, OpenID: "ou_owner_gl", Text: "playlist"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "指令看不懂") {
		t.Fatalf("playlist 不应被误拆: %q", last)
	}
}

func TestUnsupportedTypeReplies(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_unsup"
	e.bindChat(chatID, "ou_owner_us")

	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	// msg_type=image 且 @ 机器人 → 回复说明而非沉默
	runner.Dispatcher().Handle(context.Background(),
		eventReq(imMessageEventJSON("ev-unsup-1", chatID, "ou_owner_us", "user", "image", `{"image_key":"img_v2_x"}`)))
	if text, ok := waitText(e, chatID, "不支持", 3*time.Second); !ok {
		t.Fatalf("不支持类型应回复说明: %q", text)
	}
}
