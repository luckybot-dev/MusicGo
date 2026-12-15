package lark

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ===== 接线测试：真人空 @、控制卡回调、表单点歌、撤回/刷新 =====

func ctlInput(eventID, chatID, openID, action, roomID string, extra map[string]any) CardActionInput {
	v := map[string]any{"action": action}
	if roomID != "" {
		v["room_id"] = roomID
	}
	for k, val := range extra {
		v[k] = val
	}
	return CardActionInput{EventID: eventID, ChatID: chatID, OpenID: openID, Value: v}
}

// 真人空 @：已绑定群发控制卡（含 form），并记录活跃卡。
func TestEmptyAtSendsControlCard(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-ctl-a"
	e.bindChat(chatID, "ou_owner_ctl")

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_user_ctl", EventID: "ctl-1"})

	cards := e.client.cardsTo(chatID)
	if len(cards) == 0 {
		t.Fatal("真人空 @ 应发控制卡")
	}
	card := cards[len(cards)-1].card
	if card["schema"] != "2.0" {
		t.Fatal("控制卡应为 JSON 2.0")
	}
	body := card["body"].(map[string]any)
	els := body["elements"].([]any)
	hasForm := false
	for _, el := range els {
		if m, ok := el.(map[string]any); ok && m["tag"] == "form" {
			hasForm = true
		}
	}
	if !hasForm {
		t.Fatal("控制卡应含 form（输入框 + 点歌按钮）")
	}
	if c, _ := e.st.GetLarkChat(context.Background(), chatID); c == nil || c.CardMessageID == "" {
		t.Fatal("控制卡应记为该群活跃卡")
	}
}

// 未绑定群空 @ → 引导卡（不记活跃卡）。
func TestControlCardUnboundGuideCard(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-guide"
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_someone", EventID: "ug-1"})

	cards := e.client.cardsTo(chatID)
	if len(cards) == 0 {
		t.Fatal("未绑定群空 @ 应发引导卡")
	}
	header := cards[len(cards)-1].card["header"].(map[string]any)
	title := header["title"].(map[string]any)["content"].(string)
	if !strings.Contains(title, "尚未绑定") {
		t.Fatalf("引导卡标题错误: %q", title)
	}
	if c, _ := e.st.GetLarkChat(context.Background(), chatID); c != nil && c.CardMessageID != "" {
		t.Fatal("引导卡不应记为活跃卡")
	}
}

// 表单点歌：链接直接入队；关键词的结果只发给搜索者，不进共享卡；候选按钮入队。
func TestControlCardFormPlay(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-form"
	e.bindChat(chatID, "ou_owner_form")
	roomID := roomOfChat(e, chatID)

	// 链接：直接入队（返回卡 + success）
	r1 := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "f1", ChatID: chatID, OpenID: "ou_form_user",
		ActionName: "btn_form_play",
		FormValue:  map[string]any{"query": "fake://track/formlink?duration=120"},
	})
	if r1.Toast.Type != "success" || r1.Card == nil {
		t.Fatalf("链接表单点歌: %+v", r1.Toast)
	}

	// 两个人先后搜索：各收各的结果，共享卡上什么都不出现
	for i, q := range []string{"晚安曲", "海风"} {
		who := fmt.Sprintf("ou_form_user%d", i)
		r2 := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "f2" + who, ChatID: chatID, OpenID: who,
			ActionName: "btn_form_play", FormValue: map[string]any{"query": q},
		})
		if r2.Toast.Type != "info" || !strings.Contains(r2.Toast.Content, "仅你可见") {
			t.Fatalf("关键词表单应提示结果仅本人可见: %+v", r2.Toast)
		}
		if shared := fmt.Sprint(r2.Card); r2.Card == nil || strings.Contains(shared, q) {
			t.Fatalf("搜索结果不应进共享卡: %s", shared)
		}
	}
	for i, q := range []string{"晚安曲", "海风"} {
		cards := e.client.searchCardsTo(chatID, fmt.Sprintf("ou_form_user%d", i))
		if len(cards) != 1 || !strings.Contains(fmt.Sprint(cards[0]), q) {
			t.Fatalf("每人应恰好收到自己的结果 %s: %v", q, cards)
		}
	}

	// 候选按钮入队，只给提示、不把搜索卡换掉
	t0 := e.bot.validSelection(chatID, "ou_form_user0").tracks[0]
	r3 := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "f3", ChatID: chatID, OpenID: "ou_form_user0",
		Value: map[string]any{"action": "enqueue_track", "room_id": roomID,
			"source": t0.Source, "source_id": t0.SourceID},
	})
	if r3.Toast.Type != "success" || r3.Card != nil {
		t.Fatalf("候选点歌: %+v", r3)
	}

	// 空表单提交
	r5 := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "f5", ChatID: chatID, OpenID: "ou_form_user",
		ActionName: "btn_form_play", FormValue: map[string]any{"query": "  "},
	})
	if r5.Toast.Type != "warning" {
		t.Fatalf("空提交应 warn: %+v", r5.Toast)
	}
}

// 撤回我的 + 刷新。
func TestControlCardRetractMineAndRefresh(t *testing.T) {

	e := newFastNotifyEnv(t)
	chatID := "oc-retract"
	e.bindChat(chatID, "ou_owner_retract")
	roomID := roomOfChatAfterBind(t, e, chatID)

	// 点击者入房建用户
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_ret", Text: "帮助", EventID: "warm"})

	// 占位在播 + 点击者两首 pending
	_ = e.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 600.0
		_, evts, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{Source: "fake", SourceID: "fill", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_ret", Text: "点歌 fake://track/mine1?duration=600", EventID: "m1"})
	e.waitNotify(chatID, "点歌入队", 3*time.Second)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_ret", Text: "点歌 fake://track/mine2?duration=600", EventID: "m2"})
	time.Sleep(300 * time.Millisecond)

	r1 := e.bot.OnCardAction(context.Background(), ctlInput("rm1", chatID, "ou_ret", "retract_mine", roomID, nil))
	if r1.Toast.Type != "success" || !strings.Contains(r1.Toast.Content, "已撤回") {
		t.Fatalf("撤回我的: %+v", r1.Toast)
	}
	if r1.Card == nil {
		t.Fatal("撤回后应返回刷新卡")
	}

	// 撤到没有为止
	e.bot.OnCardAction(context.Background(), ctlInput("rm2", chatID, "ou_ret", "retract_mine", roomID, nil))
	r3 := e.bot.OnCardAction(context.Background(), ctlInput("rm3", chatID, "ou_ret", "retract_mine", roomID, nil))
	if r3.Toast.Type != "info" || !strings.Contains(r3.Toast.Content, "没有") {
		t.Fatalf("没有可撤: %+v", r3.Toast)
	}

	// refresh
	r4 := e.bot.OnCardAction(ctlCtx(), ctlInput("rm4", chatID, "ou_ret", "refresh", roomID, nil))
	if r4.Toast.Content != "已刷新" || r4.Card == nil {
		t.Fatalf("refresh: %+v", r4)
	}
}

// 权限裁决：普通成员 skip 被 warn，owner 成功；共享卡与操作者无关。
func TestControlCardPermissions(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-perm"
	e.bindChat(chatID, "ou_owner_perm")
	roomID := roomOfChat(e, chatID)

	_ = e.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 600.0
		_, evts, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{Source: "fake", SourceID: "p1", DurationSec: &d}, "", time.Now())
		return evts, err
	})

	// 普通成员（非点歌人）skip → warn
	r1 := e.bot.OnCardAction(context.Background(), ctlInput("p1", chatID, "ou_nobody", "skip", roomID,
		map[string]any{"entry_id": currentEntryOf(e, roomID)}))
	if r1.Toast.Type != "warning" {
		t.Fatalf("普通成员 skip 应 warn: %+v", r1.Toast)
	}
	// 点歌人本人（alice 绑定 open_id）→ 成功
	e.st.AddIdentity(context.Background(), e.alice.ID, "feishu", "ou_owner_perm")
	r2 := e.bot.OnCardAction(context.Background(), ctlInput("p2", chatID, "ou_owner_perm", "skip", roomID,
		map[string]any{"entry_id": currentEntryOf(e, roomID)}))
	if r2.Toast.Type != "success" {
		t.Fatalf("点歌人本人 skip 应成功: %+v", r2.Toast)
	}
}

// MUSICGO_URL：快照与 /v1/about 暴露源码地址。
func TestSourceURLExposure(t *testing.T) {
	e := newLarkEnv(t)
	_ = e
	// api 层测试在 api 包做；这里验证 Runtime 方法透传
	if e.rt.SourceURL() != "" {
		t.Fatal("未配置时为空")
	}
}

func ctlCtx() context.Context { return context.Background() }

func roomOfChat(e *larkEnv, chatID string) string {
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	if c == nil {
		return ""
	}
	return c.RoomID
}

func roomOfChatAfterBind(t *testing.T, e *larkEnv, chatID string) string {
	t.Helper()
	id := roomOfChat(e, chatID)
	if id == "" {
		t.Fatal("群未绑定")
	}
	return id
}

func currentEntryOf(e *larkEnv, roomID string) string {
	id := ""
	e.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		if r.Current != nil {
			id = r.Current.ID
		}
	})
	return id
}

// 卡片点击日志——每次回调一行（动作、结果码、耗时），不含链接/关键词/令牌/完整 open_id。
func TestControlCardActionLogging(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-log"
	e.bindChat(chatID, "ou_owner_036log")

	var buf strings.Builder
	b2 := NewBot(e.bot.cfg, e.st, e.rt, e.reg, e.bot.clock, e.client, slog.New(slog.NewJSONHandler(&testWriter2{w: &buf}, nil)))
	b2.OnCardAction(context.Background(), ctlInput("log1", chatID, "ou_logger", "refresh", roomOfChat(e, chatID), nil))

	out := buf.String()
	if !strings.Contains(out, "card action") {
		t.Fatalf("缺少 card action 日志: %s", out)
	}
	if !strings.Contains(out, `"action":"refresh"`) || !strings.Contains(out, "elapsed_ms") {
		t.Fatalf("缺动作名或耗时: %s", out)
	}
	if strings.Contains(out, "fake://") || strings.Contains(out, "ou_logger") {
		t.Fatalf("日志不得含链接或完整 open_id: %s", out)
	}

	// 无效动作也记日志
	buf.Reset()
	b2.OnCardAction(context.Background(), CardActionInput{EventID: "log2", ChatID: chatID, OpenID: "x", Value: map[string]any{"action": "no_such"}})
	if !strings.Contains(buf.String(), `"action":"no_such"`) {
		t.Fatalf("未识别动作也要记日志: %s", buf.String())
	}
}

type testWriter2 struct{ w *strings.Builder }

func (w *testWriter2) Write(p []byte) (int, error) { return w.w.Write(p) }

func TestControlCardFavoriteCurrent(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-fav"
	e.bindChat(chatID, "ou_owner_fav")
	roomID := roomOfChatAfterBind(t, e, chatID)

	// Idle room returns warning toast without card
	idleReply := e.bot.OnCardAction(context.Background(), ctlInput("f0", chatID, "ou_fav_user", ControlActionFavoriteCurrent, roomID, nil))
	if idleReply.Toast.Type != "warning" || idleReply.Card != nil {
		t.Fatalf("expected warning toast when idle, got %+v", idleReply)
	}

	// Play a track
	_ = e.rt.Mutate(roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 300.0
		_, evts, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "fav1", Title: "青花瓷 (Official MV)", Artist: "周杰伦", DurationSec: &d,
		}, "", time.Now())
		return evts, err
	})
	entryID := currentEntryOf(e, roomID)

	// First click adds to personal favorites with private success toast (no shared card returned)
	r1 := e.bot.OnCardAction(context.Background(), ctlInput("f1", chatID, "ou_fav_user", ControlActionFavoriteCurrent, roomID, map[string]any{"entry_id": entryID}))
	if r1.Toast.Type != "success" || !strings.Contains(r1.Toast.Content, "已收藏") || r1.Card != nil {
		t.Fatalf("expected private success toast, got %+v", r1)
	}

	// Verify persisted in user's favorites
	u, err := e.st.UserByIdentity(context.Background(), "feishu", "ou_fav_user")
	if err != nil || u == nil {
		t.Fatalf("expected user created, err=%v", err)
	}
	keys, err := e.st.CheckFavoritedTracks(context.Background(), u.ID, []store.TrackRef{{Source: "fake", SourceID: "fav1"}})
	if err != nil || len(keys) != 1 {
		t.Fatalf("expected track in favorites, keys=%v err=%v", keys, err)
	}

	// Second click is idempotent info toast
	r2 := e.bot.OnCardAction(context.Background(), ctlInput("f2", chatID, "ou_fav_user", ControlActionFavoriteCurrent, roomID, map[string]any{"entry_id": entryID}))
	if r2.Toast.Type != "info" || !strings.Contains(r2.Toast.Content, "已在你的收藏中") || r2.Card != nil {
		t.Fatalf("expected private info toast on duplicate, got %+v", r2)
	}
}
