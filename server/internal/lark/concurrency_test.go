package lark

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	fakesrc "github.com/luckybot-dev/MusicGo/server/internal/source/fake"
)

// ===== 并发回归（原实现下 concurrent map write fatal） =====

// #2：RecordCardSync（回调 goroutine）与 worker patchChat 并发读写 lastSig/lastPatch
// 必须无数据竞争（加锁前 6 次内必现 fatal）。
func TestCardSyncConcurrentRecordAndPatch(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-race-sig"
	e.bindChat(chatID, "ou_owner_race1")
	e.bot.syncer.Ensure(e.roomID)

	// 有活跃卡片（PATCH 才有目标）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_owner_race1", Text: "正在播放", EventID: "race-0"})
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	if c == nil || c.CardMessageID == "" {
		t.Fatal("前置：活跃卡")
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	// 持续 RecordCardSync（模拟回调 goroutine 连续点击）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				e.bot.syncer.RecordCardSync(chatID, e.roomID, "sig-"+time.Now().String())
			}
		}
	}()
	// 持续入队驱动 worker patchChat（读写同一 map）
	for i := 0; i < 30; i++ {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 600.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{
				Source: "fake", SourceID: "race" + time.Now().String(), DurationSec: &d,
			}, "", time.Now())
			return evts, err
		})
		time.Sleep(10 * time.Millisecond)
	}
	// 再跑一小段窗口保证重叠
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return nil, nil
		})
		time.Sleep(20 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	// 进程未 fatal（concurrent map write）即通过；Go 探针在旧实现 6 次内必死
}

// #3：FallbackSend（指令 goroutine）与 worker deliver 并发写 chatSendAt。
func TestFallbackSendConcurrent(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-race-fb"
	e.bindChat(chatID, "ou_owner_race2")

	stop := make(chan struct{})
	var wg sync.WaitGroup
	// 持续 FallbackSend（模拟 @ 回复失败路径）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				e.bot.notifier.FallbackSend(chatID, e.roomID, "[MusicGo] 并发测试 "+time.Now().String(), int64(100+i))
			}
		}
	}()
	// 持续变更驱动 worker deliver（sendTo 同 map）
	for i := 0; i < 20; i++ {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 600.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{
				Source: "fake", SourceID: "fbrace" + time.Now().String(), DurationSec: &d,
			}, "", time.Now())
			return evts, err
		})
		time.Sleep(15 * time.Millisecond)
	}
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			return nil, nil
		})
		time.Sleep(15 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	// 进程未 fatal 即通过
}

// #4：搜索关闭时，旧搜索卡片上的点歌按钮统一提示未开启、不执行入队（音源零调用）。
func TestEnqueueTrackBlockedWhenSearchOff(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc-oldcard"
	e.bindChat(chatID, "ou_owner_035c")
	// 关闭搜索（模拟运维关掉重启后，群里还留着旧搜索卡）
	e.bot.cfg.SearchEnabled = false
	calls := e.useCountingSearch()

	before := e.queueCount()
	reply := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "old-1", ChatID: chatID, OpenID: "ou_owner_035c",
		Value: map[string]any{"action": "enqueue_track", "room_id": e.roomID,
			"source": "fake", "source_id": "oldpick"}, // 无 search_id（旧卡片）
	})
	if reply.Toast.Type != "warning" || !strings.Contains(reply.Toast.Content, "没有开启搜索") {
		t.Fatalf("旧搜索卡按钮应提示未开启: %+v", reply.Toast)
	}
	time.Sleep(200 * time.Millisecond)
	if e.queueCount() != before {
		t.Fatal("关闭时不得入队")
	}
	if n := calls(); n != 0 {
		t.Fatalf("关闭时音源调用必须为 0，实际 %d", n)
	}
}

// ===== 应答超时的操作：都从真实的回调入口进 =====

// clickForm 从真实入口提交一次卡片表单，返回应答正文。
func clickForm(t *testing.T, r *Runner, eventID, chatID, openID, msgID, query string) string {
	t.Helper()
	resp := r.Dispatcher().Handle(context.Background(),
		eventReq(cardFormSubmitJSON(eventID, chatID, openID, msgID, "btn_form_play", map[string]any{"query": query})))
	return respBody(resp)
}

// activeCard 让群里有一张活跃卡片，返回它的 message_id。
func activeCard(t *testing.T, e *larkEnv, chatID, owner string) string {
	t.Helper()
	e.bindChat(chatID, owner)
	e.bot.syncer.Ensure(e.roomID)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "card-" + chatID, ChatID: chatID, OpenID: owner, Text: "正在播放"})
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	if c == nil || c.CardMessageID == "" {
		t.Fatal("应有活跃卡片")
	}
	return c.CardMessageID
}

// waitPatch 等到某张卡片被更新成包含 text 的内容。
func waitPatch(e *larkEnv, msgID, text string, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		e.client.mu.Lock()
		for _, p := range e.client.patches {
			if p.msgID == msgID && strings.Contains(fmt.Sprint(p.card), text) {
				e.client.mu.Unlock()
				return true
			}
		}
		e.client.mu.Unlock()
	}
	return false
}

// 搜索比应答时限慢：先答“正在处理”，搜完后结果仍只发给本人，不在群里 @ 人。
func TestLateSearchIsPrivate(t *testing.T) {
	e := newFastNotifyEnv(t)
	msgID := activeCard(t, e, "oc-late-search", "ou_owner_ls")
	e.reg.Register(&slowSearchSrc{inner: fakesrc.New(), delay: 2200 * time.Millisecond})
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	if body := clickForm(t, runner, "ls-1", "oc-late-search", "ou_ls", msgID, "晚安曲"); !strings.Contains(body, "正在处理") {
		t.Fatalf("应先答正在处理: %s", body)
	}
	for end := time.Now().Add(5 * time.Second); len(e.client.searchCardsTo("oc-late-search", "ou_ls")) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("搜索者没有收到结果")
		}
	}
	if waitPatch(e, msgID, "晚安曲", 300*time.Millisecond) {
		t.Fatal("搜索结果出现在共享卡上")
	}
	if mt := e.client.textsMentionTo("oc-late-search", "ou_ls"); len(mt) != 0 {
		t.Fatalf("不应在群里 @ 搜索者: %+v", mt)
	}
}

// 点歌比应答时限慢：应答里没带上新卡片，活跃卡片仍要更新；成功不再另外 @ 人。
func TestLateSuccessUpdatesCard(t *testing.T) {
	e := newFastNotifyEnv(t)
	msgID := activeCard(t, e, "oc-late-ok", "ou_owner_lo")
	e.reg.Register(&slowSearchSrc{inner: fakesrc.New(), delay: 2200 * time.Millisecond})
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	if body := clickForm(t, runner, "lo-1", "oc-late-ok", "ou_lo", msgID, "fake://track/lateok?duration=60"); !strings.Contains(body, "正在处理") {
		t.Fatalf("应先答正在处理: %s", body)
	}
	if !waitPatch(e, msgID, "lateok", 5*time.Second) {
		t.Fatal("卡片停在旧内容")
	}
	if mt := e.client.textsMentionTo("oc-late-ok", "ou_lo"); len(mt) != 0 {
		t.Fatalf("成功已有群通知，不应再 @: %+v", mt)
	}
}

// 操作比应答时限慢并且失败：点击者收到恰好一条 @ 说明，不含内部错误。
func TestLateFailureTellsClicker(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bindChat("oc-late-fail", "ou_owner_lf")
	e.reg.Register(&slowSearchSrc{inner: fakesrc.New(), delay: 2200 * time.Millisecond, failAfter: true})
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	clickForm(t, runner, "lf-1", "oc-late-fail", "ou_lf", "om_x", "fake://track/latefail?duration=60")
	time.Sleep(1500 * time.Millisecond)
	mt := e.client.textsMentionTo("oc-late-fail", "ou_lf")
	if len(mt) != 1 || !strings.Contains(mt[0].text, "操作未完成") || strings.Contains(mt[0].text, "simulated") {
		t.Fatalf("应恰好一条失败说明: %+v", mt)
	}
}

// 很快做完的操作，结果必须在应答里，不能变成“正在处理”。
func TestQuickReplyIsNeverLost(t *testing.T) {
	e := newFastNotifyEnv(t)
	msgID := activeCard(t, e, "oc-quick", "ou_owner_q")
	runner := NewRunner(e.bot.cfg, e.bot)
	defer runner.Close()
	for i := range 100 {
		if body := clickForm(t, runner, fmt.Sprintf("q-%d", i), "oc-quick", "ou_q", msgID, " "); !strings.Contains(body, "请输入歌名") {
			t.Fatalf("第 %d 次丢了结果: %s", i, body)
		}
	}
}

// 旧卡片上的「收起搜索结果」：换成没有搜索区的新控制卡。
func TestOldCloseSearchButtonRefreshes(t *testing.T) {
	e := newFastNotifyEnv(t)
	msgID := activeCard(t, e, "oc-close", "ou_owner_c")
	a := ctlInput("close-1", "oc-close", "ou_c", ControlActionCloseSearch, e.roomID, nil)
	a.MessageID = msgID
	if reply := e.bot.OnCardAction(context.Background(), a); reply.Card == nil || reply.Toast.Type != "info" {
		t.Fatalf("应刷新卡片: %+v", reply)
	}
}

// 搜索结果发不出去要告诉搜索者；瞬时失败自动重试。
func TestSearchCardSendFailure(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bindChat("oc-sf", "ou_owner_sf")
	e.client.mu.Lock()
	e.client.dmErr = errFakeNet
	e.client.mu.Unlock()
	submit := func(id string) CardReply {
		return e.bot.OnCardAction(context.Background(), CardActionInput{EventID: id, ChatID: "oc-sf", OpenID: "ou_sf",
			ActionName: "btn_form_play", FormValue: map[string]any{"query": "晚安曲"}})
	}
	if r := submit("sf-1"); r.Toast.Type != "error" || !strings.Contains(r.Toast.Content, "发送失败") {
		t.Fatalf("应提示发送失败: %+v", r.Toast)
	}
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "sf-2", ChatID: "oc-sf", OpenID: "ou_sf", Text: "点歌 晚安曲"})
	if _, ok := e.waitChatText("oc-sf", "搜索卡片发送失败", time.Second); !ok {
		t.Fatal("文字点歌没有收到说明")
	}
	e.client.mu.Lock()
	e.client.dmErr, e.client.dmFail = nil, 1
	e.client.mu.Unlock()
	submit("sf-3")
	for end := time.Now().Add(5 * time.Second); len(e.client.searchCardsTo("oc-sf", "ou_sf")) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("瞬时失败后没有重试送达")
		}
	}
}

// 走动的进度和页脚时间不算内容变化；跳转和其他内容都算。
func TestCardSignature(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dur := 200.0
	data := func(at time.Time, base float64) ControlCardData {
		return ControlCardData{Now: at, Snapshot: server.Snapshot{Playback: domain.PlaybackView{
			EntryID: "e1", Entry: &domain.Entry{ID: "e1", Track: domain.Track{Title: "歌"}}, Status: domain.StatusPlaying,
			PositionSec: base + at.Sub(now).Seconds(), DurationSec: &dur, BasePosition: base, BaseAt: &now,
		}}}
	}
	first := cardSignature(data(now, 10))
	if first != cardSignature(data(now.Add(70*time.Second), 10)) {
		t.Error("只是时间过去了，签名应一样")
	}
	if first == cardSignature(data(now, 90)) {
		t.Error("跳转后签名应不同")
	}
	other := data(now, 10)
	other.SearchDisabled = true
	if first == cardSignature(other) {
		t.Error("内容不同，签名应不同")
	}
}

// 应答里的卡片生成之后房间又变了：被应答盖掉的新内容要补回来。
func TestStaleReplyIsRepaired(t *testing.T) {
	e := newFastNotifyEnv(t)
	msgID := activeCard(t, e, "oc-stale", "ou_owner_st")
	a := CardActionInput{ChatID: "oc-stale", OpenID: "ou_st", MessageID: msgID}
	old := e.bot.refreshReply(context.Background(), a, e.roomID, "已刷新", "info")
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "late", Title: "后来的歌", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	if !waitPatch(e, msgID, "后来的歌", 3*time.Second) {
		t.Fatal("前置：新内容应先写到卡片上")
	}
	n := e.client.patchCount()
	e.bot.replyDelivered(a, old) // 旧应答此时才盖到卡片上
	for end := time.Now().Add(3 * time.Second); e.client.patchCount() == n; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("卡片停在旧内容")
		}
	}
}

// 搜索结果卡点歌后保持原样，其余结果还能点。
func TestPickFromSearchCardKeepsIt(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bindChat("oc-pick", "ou_owner_pk")
	reply := e.bot.OnCardAction(context.Background(), ctlInput("pk-1", "oc-pick", "ou_pk", ControlActionEnqueueTrack, e.roomID,
		map[string]any{"source": "fake", "source_id": "picked"}))
	if reply.Toast.Type != "success" || reply.Card != nil {
		t.Fatalf("应只有成功提示: %+v", reply)
	}
}

// 卡片发不出去也要有回音。
func TestCardSendFailureIsAnswered(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bindChat("oc-cf", "ou_owner_cf")
	e.client.mu.Lock()
	e.client.cardErr = errFakeNet
	e.client.mu.Unlock()
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "cf-1", ChatID: "oc-cf", OpenID: "ou_cf", Text: ""})
	if _, ok := e.waitChatText("oc-cf", "卡片发送失败", time.Second); !ok {
		t.Error("已绑定的群没有收到说明")
	}
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "cf-2", ChatID: "oc-cf-unbound", OpenID: "ou_cf", Text: ""})
	if _, ok := e.waitChatText("oc-cf-unbound", "还没有绑定", time.Second); !ok {
		t.Error("未绑定的群没有收到说明")
	}
}

// 建议 #6：机器人「点歌 2」关闭态 → ERR search_disabled（与「选 N」一致）。
func TestBotPickNumDisabled(t *testing.T) {
	e := newFastNotifyEnv(t)
	e.bot.cfg.SearchEnabled = false
	chatID := "oc-r3-picknum"
	e.bindChat(chatID, "ou_owner_r3p")

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", ChatID: chatID, OpenID: "ou_bot_r3p", EventID: "pn1", Text: "点歌 2"})
	mt := e.client.textsMentionTo(chatID, "ou_bot_r3p")
	if len(mt) == 0 || !strings.Contains(mt[len(mt)-1].text, "ERR search_disabled") {
		t.Fatalf("机器人「点歌 N」关闭态应 ERR search_disabled: %+v", mt)
	}
}

func respBody(resp *larkevent.EventResp) string {
	if resp == nil {
		return ""
	}
	return string(resp.Body)
}
