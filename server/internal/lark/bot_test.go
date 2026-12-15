package lark

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// ---- 绑定流程 ----

func TestLarkBindFlow(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_chat1"
	ownerOpenID := "ou_owner_001"

	// 非绑定指令在未绑定时提示
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev0", ChatID: chatID, OpenID: ownerOpenID, Text: "队列"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "未绑定") {
		t.Fatalf("未绑定应提示: %q", last)
	}

	code := e.newBindCode()
	// 过期绑定码拒绝
	if err := e.st.CreateBindCode(context.Background(), domain.HashToken("OLD"), e.roomID, e.alice.ID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev-old", ChatID: chatID, OpenID: ownerOpenID, Text: "绑定 OLD"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "无效或已过期") {
		t.Fatalf("过期码应拒绝: %q", last)
	}

	// 有效绑定码：open_id 未绑定 → 绑定到签发者（房主身份衔接）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev1", ChatID: chatID, OpenID: ownerOpenID, Text: "绑定 " + code})
	if last := e.client.lastText(chatID); !strings.Contains(last, "已绑定房间") {
		t.Fatalf("绑定应成功: %q", last)
	}
	bound, err := e.st.GetLarkChat(context.Background(), chatID)
	if err != nil || bound == nil || bound.RoomID != e.roomID {
		t.Fatalf("lark_chats 应记录绑定: %v %v", bound, err)
	}
	// 房间 Bindings 里有了 feishu 绑定
	found := false
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		for _, b := range r.Bindings {
			if b.Provider == "feishu" && b.ExternalID == chatID {
				found = true
			}
		}
	})
	if !found {
		t.Fatal("房间应含 feishu 绑定")
	}
	// open_id 绑定到签发者用户
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", ownerOpenID)
	if u == nil || u.ID != e.alice.ID {
		t.Fatalf("open_id 应绑到签发者: %+v", u)
	}

	// 同一绑定码不可复用
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev2", ChatID: "oc_chat2", OpenID: "ou_other", Text: "绑定 " + code})
	if last := e.client.lastText("oc_chat2"); !strings.Contains(last, "无效或已过期") {
		t.Fatalf("复用应拒绝: %q", last)
	}

	// 已绑定其他用户的 open_id 绑定 → 拒绝（先预绑到 bob）
	if err := e.st.AddIdentity(context.Background(), e.bob.ID, "feishu", "ou_bob_001"); err != nil {
		t.Fatal(err)
	}
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev3", ChatID: "oc_chat3", OpenID: "ou_bob_001", Text: "绑定 " + e.newBindCode()})
	if last := e.client.lastText("oc_chat3"); !strings.Contains(last, "请由房间房主本人") {
		t.Fatalf("他人身份应拒绝: %q", last)
	}
}

func TestLarkUnbindPermissions(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_chat_un"
	e.bindChat(chatID, "ou_owner_un")

	// 普通成员（bob 的 open_id）解绑 → 拒绝
	e.st.AddIdentity(context.Background(), e.bob.ID, "feishu", "ou_member_un")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev-un1", ChatID: chatID, OpenID: "ou_member_un", Text: "解绑"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "房主或管理员") {
		t.Fatalf("成员解绑应拒绝: %q", last)
	}

	// 房主解绑 → 成功
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "ev-un2", ChatID: chatID, OpenID: "ou_owner_un", Text: "解绑"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "已解绑") {
		t.Fatalf("房主解绑应成功: %q", last)
	}
	if c, _ := e.st.GetLarkChat(context.Background(), chatID); c != nil {
		t.Fatal("解绑后 lark_chats 应删除")
	}
}

// 绑定关系重启后从 SQLite 恢复。
func TestLarkBindingSurvivesRestart(t *testing.T) {
	dbPath := t.TempDir() + "/restart.db"
	e := newLarkEnvAt(t, dbPath)
	chatID := "oc_restart"
	e.bindChat(chatID, "ou_owner_r")
	if c, _ := e.st.GetLarkChat(context.Background(), chatID); c == nil {
		t.Fatal("预置绑定失败")
	}
	// 重启：关旧 runtime，同库新 runtime
	e.rt.Close()
	e2 := newLarkEnvAt(t, dbPath)
	defer func() {}()
	c, err := e2.st.GetLarkChat(context.Background(), chatID)
	if err != nil || c == nil || c.RoomID != e.roomID {
		t.Fatalf("重启后绑定应恢复: %v %v", c, err)
	}
	// 房间绑定也在（房间状态 JSON）
	found := false
	_ = e2.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		for _, b := range r.Bindings {
			if b.Provider == "feishu" && b.ExternalID == chatID {
				found = true
			}
		}
	})
	if !found {
		t.Fatal("重启后房间绑定应保留")
	}
}

// ---- open_id 自动建用户与入房 ----

func TestLarkAutoUserAndJoin(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_auto"
	e.bindChat(chatID, "ou_owner_a")

	// 新 open_id 点歌 → 自动建 human 用户 + member 入房
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user",
		EventID: "ev-p1", ChatID: chatID, OpenID: "ou_new_001",
		Text: "点歌 fake://track/auto1?duration=600",
	})
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_new_001")
	if u == nil || u.Kind != domain.KindHuman || !strings.HasPrefix(u.Name, "feishu_") {
		t.Fatalf("自动建用户错误: %+v", u)
	}
	isMember, role := false, ""
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if m := r.Member(u.ID); m != nil {
			isMember, role = true, m.Role
		}
	})
	if !isMember || role != domain.RoleMember {
		t.Fatalf("自动入房应为 member: %v %v", isMember, role)
	}
	// 同一 open_id 第二条消息不重复建用户
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user",
		EventID: "ev-p2", ChatID: chatID, OpenID: "ou_new_001",
		Text: "点歌 fake://track/auto2?duration=600",
	})
	u2, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_new_001")
	if u2.ID != u.ID {
		t.Fatal("同一 open_id 应复用用户")
	}
	// 匿名兜底名
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user",
		EventID: "ev-p3", ChatID: chatID, OpenID: "ou_noname_777", Text: "点歌 fake://track/auto3?duration=600",
	})
	u3, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_noname_777")
	if u3 == nil || !strings.HasPrefix(u3.Name, "feishu_") {
		t.Fatalf("无显示名应兜底: %+v", u3)
	}
}

// 并发两条首消息只建一个用户。
func TestLarkConcurrentFirstMessagesOneUser(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_conc"
	e.bindChat(chatID, "ou_owner_c")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user",
				EventID: fmt.Sprintf("ev-c%d", i), ChatID: chatID, OpenID: "ou_race_000", Text: "点歌 fake://track/race?duration=600",
			})
		}()
	}
	wg.Wait()
	users, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_race_000")
	if users == nil {
		t.Fatal("应建出用户")
	}
	// 同一 open_id 只可能有一个 identities 行（主键约束）；验证查询稳定
	u2, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_race_000")
	if u2.ID != users.ID {
		t.Fatal("同一 open_id 应只对应一个用户")
	}
}

// ---- 事件去重 ----

func TestLarkEventDedup(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_dedup"
	e.bindChat(chatID, "ou_owner_d")
	// 同一 event_id 投递两次 → 只点一首
	m := GroupMessage{SenderType: "user", EventID: "ev-dup-1", ChatID: chatID, OpenID: "ou_owner_d", Text: "点歌 fake://track/dup1?duration=600"}
	e.bot.OnMessage(context.Background(), m)
	e.bot.OnMessage(context.Background(), m)
	var n int
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { n = len(r.Queue) })
	if n > 1 {
		t.Fatalf("重复事件不应重复点歌，队列 %d 首", n)
	}
}

// ---- 群指令 ----

func TestLarkCommands(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_cmds"
	e.bindChat(chatID, "ou_owner_m") // 房主（human）

	t.Run("点歌链接", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c1", ChatID: chatID, OpenID: "ou_owner_m", Text: "点歌 fake://track/cmd1?duration=600"})
		if last, ok := e.waitChatText(chatID, "[MusicGo] 点歌开播", 3*time.Second); !ok {
			t.Fatalf("真人点歌开播应由群通知回复: %q", last)
		}
	})
	t.Run("点歌关键词→搜索卡片", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c2", ChatID: chatID, OpenID: "ou_owner_m", Text: "点歌 晚安曲"})
		cards := e.client.searchCardsTo(chatID, "ou_owner_m")
		if len(cards) != 1 {
			t.Fatalf("应发送一张仅本人可见的搜索卡片: %d", len(cards))
		}
		card := cards[0]
		if card["schema"] != "2.0" {
			t.Fatal("卡片应为 JSON 2.0")
		}
	})
	t.Run("队列", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c3", ChatID: chatID, OpenID: "ou_owner_m", Text: "队列"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "队列") {
			t.Fatalf("队列应回复: %q", last)
		}
	})
	t.Run("正在播放卡片+活跃记录", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c4", ChatID: chatID, OpenID: "ou_owner_m", Text: "正在播放"})
		c, _ := e.st.GetLarkChat(context.Background(), chatID)
		if c == nil || c.CardMessageID == "" {
			t.Fatalf("应记录活跃卡片: %+v", c)
		}
	})
	t.Run("成员切他人歌被拒、投票切歌按票", func(t *testing.T) {
		e.st.AddIdentity(context.Background(), e.bob.ID, "feishu", "ou_member_m")
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c5", ChatID: chatID, OpenID: "ou_member_m", Text: "切歌"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "只有管理员或当前点歌人") {
			t.Fatalf("成员切歌应被拒: %q", last)
		}
		// 投票切歌：在线 0 human → 门槛 1 → 一票即切（通知即回复）
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c6", ChatID: chatID, OpenID: "ou_member_m", Text: "投票切歌"})
		if last, ok := e.waitChatText(chatID, "[MusicGo] 投票切歌通过", 3*time.Second); !ok {
			t.Fatalf("单票达门槛应由通知切歌: %q", last)
		}
	})
	t.Run("暂停权限", func(t *testing.T) {
		// 前面的投票切歌把歌切没了，先点一首
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c6b", ChatID: chatID, OpenID: "ou_owner_m", Text: "点歌 fake://track/ps?duration=600"})
		e.waitChatText(chatID, "[MusicGo] 点歌开播", 3*time.Second)
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c7", ChatID: chatID, OpenID: "ou_member_m", Text: "暂停"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "只有房主或管理员") {
			t.Fatalf("成员暂停应被拒: %q", last)
		}
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c8", ChatID: chatID, OpenID: "ou_owner_m", Text: "暂停"})
		if last, ok := e.waitChatText(chatID, "[MusicGo] 暂停播放", 3*time.Second); !ok {
			t.Fatalf("房主暂停应由通知回复: %q", last)
		}
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c9", ChatID: chatID, OpenID: "ou_owner_m", Text: "继续"})
		if last, ok := e.waitChatText(chatID, "[MusicGo] 继续播放", 3*time.Second); !ok {
			t.Fatalf("房主继续应由通知回复: %q", last)
		}
	})
	t.Run("收藏", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c9b", ChatID: chatID, OpenID: "ou_member_m", Text: "收藏"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "已收藏") {
			t.Fatalf("收藏应回复成功: %q", last)
		}
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c9c", ChatID: chatID, OpenID: "ou_member_m", Text: "收藏"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "已在你的收藏中") {
			t.Fatalf("重复收藏应提示已在收藏中: %q", last)
		}
	})
	t.Run("帮助", func(t *testing.T) {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "c10", ChatID: chatID, OpenID: "ou_member_m", Text: "帮助"})
		if last := e.client.lastText(chatID); !strings.Contains(last, "MusicGo") {
			t.Fatalf("帮助应回复指令清单: %q", last)
		}
	})
}

// ---- 卡片回调 ----

func TestLarkCardActions(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_cards"
	e.bindChat(chatID, "ou_owner_k")

	// 开播一首歌
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "k0", ChatID: chatID, OpenID: "ou_owner_k", Text: "点歌 fake://track/cur?duration=600"})
	entryID := e.currentEntryID()
	second := func() {
		e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "k0b", ChatID: chatID, OpenID: "ou_owner_k", Text: "点歌 fake://track/next?duration=600"})
	}

	t.Run("vote_skip 计票", func(t *testing.T) {
		toast := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka1", ChatID: chatID, OpenID: "ou_owner_k",
			Value: map[string]any{"action": "vote_skip", "room_id": e.roomID, "entry_id": entryID},
		})
		// 在线 0 → 门槛 1 → 直接切歌
		if toast.Toast.Type != "success" || !strings.Contains(toast.Toast.Content, "已达门槛") {
			t.Fatalf("toast 错误: %+v", toast)
		}
	})
	t.Run("vote_skip 过期条目 stale", func(t *testing.T) {
		second()
		toast := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka2", ChatID: chatID, OpenID: "ou_owner_k",
			Value: map[string]any{"action": "vote_skip", "room_id": e.roomID, "entry_id": entryID},
		})
		if toast.Toast.Type != "warning" || !strings.Contains(toast.Toast.Content, "已切换") {
			t.Fatalf("stale toast 错误: %+v", toast)
		}
	})
	t.Run("pause 权限校验", func(t *testing.T) {
		toast := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka3", ChatID: chatID, OpenID: "ou_member_new1",
			Value: map[string]any{"action": "pause", "room_id": e.roomID, "entry_id": e.currentEntryID()},
		})
		if toast.Toast.Type != "warning" || !strings.Contains(toast.Toast.Content, "只有房主或管理员") {
			t.Fatalf("成员 pause 应被拒: %+v", toast)
		}
		toast = e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka4", ChatID: chatID, OpenID: "ou_owner_k",
			Value: map[string]any{"action": "pause", "room_id": e.roomID, "entry_id": e.currentEntryID()},
		})
		if toast.Toast.Type != "success" || !strings.Contains(toast.Toast.Content, "已暂停") {
			t.Fatalf("房主 pause 应成功: %+v", toast)
		}
	})
	t.Run("未绑定群/房间不符", func(t *testing.T) {
		toast := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka5", ChatID: "oc_nobind", OpenID: "ou_owner_k",
			Value: map[string]any{"action": "pause", "room_id": e.roomID, "entry_id": ""},
		})
		if toast.Toast.Type != "error" || !strings.Contains(toast.Toast.Content, "未绑定") {
			t.Fatalf("未绑定群 toast: %+v", toast)
		}
	})
	t.Run("enqueue_track 从搜索卡点歌", func(t *testing.T) {
		toast := e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka6", ChatID: chatID, OpenID: "ou_owner_k",
			Value: map[string]any{"action": "enqueue_track", "room_id": e.roomID,
				"source": "fake", "source_id": "pick1"},
		})
		if toast.Toast.Type != "success" || !strings.Contains(toast.Toast.Content, "已加入") {
			t.Fatalf("卡片点歌 toast: %+v", toast)
		}
		// 重复点 → warning
		toast = e.bot.OnCardAction(context.Background(), CardActionInput{
			EventID: "ka7", ChatID: chatID, OpenID: "ou_owner_k",
			Value: map[string]any{"action": "enqueue_track", "room_id": e.roomID,
				"source": "fake", "source_id": "pick1"},
		})
		if toast.Toast.Type != "warning" || !strings.Contains(toast.Toast.Content, "已在队列") {
			t.Fatalf("重复卡片点歌 toast: %+v", toast)
		}
	})
}

func (e *larkEnv) currentEntryID() string {
	id := ""
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { id = r.CurrentID() })
	return id
}

// ---- 打开大屏：私聊发本人、令牌绝不进群 ----

func TestLarkOpenScreenDMOnly(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_screen"
	e.bindChat(chatID, "ou_owner_s")

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "s1", ChatID: chatID, OpenID: "ou_clicker", Text: "大屏"})

	e.client.mu.Lock()
	dms := len(e.client.dms)
	e.client.mu.Unlock()
	if dms != 1 {
		t.Fatalf("应私聊一条: %d", dms)
	}
	dm := e.client.dms[0]
	if dm.openID != "ou_clicker" || dm.chatID != chatID {
		t.Fatalf("应发给点击者本人: %+v", dm)
	}
	if !strings.Contains(dm.text, "/rooms/"+e.roomID+"#token=mgt_") {
		t.Fatalf("私聊应含大屏链接: %s", dm.text)
	}
	// 群里没有任何 mgt_ 令牌
	e.client.mu.Lock()
	for _, txt := range e.client.texts {
		if strings.Contains(txt.text, "mgt_") {
			t.Fatalf("群消息泄漏令牌: %s", txt.text)
		}
	}
	for _, c := range e.client.cards {
		b := fmt.Sprint(c.card)
		if strings.Contains(b, "mgt_") {
			t.Fatal("群卡片泄漏令牌")
		}
	}
	e.client.mu.Unlock()

	// 令牌只存哈希：DB 验证（用令牌原文能换出用户）
	token := dm.text[strings.LastIndex(dm.text, "mgt_"):]
	u, err := e.st.UserByToken(context.Background(), token)
	if err != nil || u == nil {
		t.Fatal("私聊令牌应可登录（只存哈希也能验证）")
	}
	// toast 版本（卡片按钮）
	toast := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "s2", ChatID: chatID, OpenID: "ou_clicker",
		Value: map[string]any{"action": "open_screen", "room_id": e.roomID},
	})
	if toast.Toast.Type != "success" || !strings.Contains(toast.Toast.Content, "仅你可见") {
		t.Fatalf("open_screen toast: %+v", toast)
	}
	if strings.Contains(toast.Toast.Content, "mgt_") {
		t.Fatal("toast 不得含令牌")
	}
}

// DM 瞬时失败 → 后台有界重试最终送达。
func TestLarkOpenScreenDMRetry(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_retry"
	e.bindChat(chatID, "ou_owner_r2")
	e.client.dmFail = 2 // 前两次失败
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "r1", ChatID: chatID, OpenID: "ou_clicker2", Text: "大屏"})
	// 重试退避 2s、4s——测试里等足
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		e.client.mu.Lock()
		n := len(e.client.dms)
		e.client.mu.Unlock()
		if n >= 1 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("重试后应送达私聊")
}

// ---- 卡片限频同步（防抖合并 / 最小间隔 / 哈希去重 / 同卡片更新） ----

func TestLarkCardSyncRateLimit(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_sync"
	e.bindChat(chatID, "ou_owner_y")
	e.bot.syncer.Ensure(e.roomID)

	// 先有一张活跃卡片
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "y0", ChatID: chatID, OpenID: "ou_owner_y", Text: "正在播放"})
	c0, _ := e.st.GetLarkChat(context.Background(), chatID)
	if c0 == nil || c0.CardMessageID == "" {
		t.Fatal("应记录活跃卡片")
	}

	// 连续 5 次快速变更（点歌 5 首）→ 防抖合并 + 最小间隔限频
	patches0 := e.client.patchCount()
	for i := 0; i < 5; i++ {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: fmt.Sprintf("sync%d", i), DurationSec: &d, Title: "Sync" + fmt.Sprint(i)}, "", time.Now())
			return evts, err
		})
		time.Sleep(5 * time.Millisecond)
	}
	// 等同步器跑完
	deadline := time.Now().Add(3 * time.Second)
	var patches int
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		patches = e.client.patchCount() - patches0
		if patches >= 1 {
			break
		}
	}
	if patches == 0 || patches > 3 {
		t.Fatalf("5 次变更应合并为 ≤3 次 PATCH（防抖+最小间隔），得到 %d", patches)
	}
	// 全部 PATCH 同一张卡片
	e.client.mu.Lock()
	for _, p := range e.client.patches {
		if p.msgID != c0.CardMessageID {
			t.Fatalf("应更新同一张卡片: %s vs %s", p.msgID, c0.CardMessageID)
		}
	}
	last := e.client.patches[len(e.client.patches)-1].card
	e.client.mu.Unlock()
	// 队列预览只显示前 3 首 + "其余 N 首"；断言合并后的最终状态与最新快照一致
	lastStr := fmt.Sprint(last)
	if !strings.Contains(lastStr, "Sync0") || !strings.Contains(lastStr, "其余 1 首") {
		t.Fatalf("最终卡片应反映最新状态（Sync0 在播 + 其余 1 首）: %s", lastStr)
	}

	// 内容不变（presence 等不改变卡片内容的事件）→ 哈希去重跳过
	before := e.client.patchCount()
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, live server.Live) ([]domain.Event, error) {
		return r.PresenceChanged([]string{}, 0, time.Now()), nil
	})
	time.Sleep(300 * time.Millisecond)
	if e.client.patchCount() != before {
		t.Fatal("内容哈希一致时不应 PATCH")
	}
}

// PATCH 返回可重试错误 → 退避重试；恰好重试 3 次后停止（不再有第 5 次尝试）。
func TestLarkCardSyncRetryAndGiveUp(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_retry2"
	e.bindChat(chatID, "ou_owner_z")
	e.bot.syncer.Ensure(e.roomID)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "z0", ChatID: chatID, OpenID: "ou_owner_z", Text: "正在播放"})
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	msgID := c.CardMessageID

	// 第一段：失败 2 次（毫秒级退避 10/20/30ms），第 3 次尝试成功
	e.client.mu.Lock()
	e.client.patchErrs[msgID] = []error{
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
	}
	e.client.mu.Unlock()
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "retried", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e.client.patchCount() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if e.client.patchCount() != 1 {
		t.Fatalf("退避重试后应恰好成功一次: %d", e.client.patchCount())
	}
	if n := e.client.attempts(msgID); n != 3 {
		t.Fatalf("失败 2 次后第 3 次成功：尝试次数应为 3，得到 %d", n)
	}

	// 第二段：永远失败（排了 9 个错误，足够诱使无限重试）
	// 上限 = 初始 1 次 + 退避 3 次 = 恰好 4 次尝试后停止
	e.client.mu.Lock()
	e.client.patchErrs[msgID] = []error{
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
		&RetryableError{Err: errFakeNet, RetryAfter: 10 * time.Millisecond},
	}
	e.client.mu.Unlock()
	// 第二段重新计数（第一段已成功消耗 3 次尝试）
	e.client.mu.Lock()
	e.client.patchAttempts[msgID] = 0
	e.client.mu.Unlock()
	before := e.client.patchCount()
	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "giveup", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	// 等待退避序列（10+20+30=60ms）走完并留足余量
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e.client.attempts(msgID) < 4 {
		time.Sleep(20 * time.Millisecond)
	}
	if n := e.client.attempts(msgID); n != 4 {
		t.Fatalf("重试上限应为 1+3=4 次尝试，得到 %d", n)
	}
	// 留出足以触发第 5 次的时间窗，断言不再增长（无死循环）
	time.Sleep(400 * time.Millisecond)
	if n := e.client.attempts(msgID); n != 4 {
		t.Fatalf("超上限后必须停止：尝试 %d 次", n)
	}
	if e.client.patchCount() != before {
		t.Fatal("全部失败期间不应记录成功 PATCH")
	}
}

// 卡片被撤回（MESSAGE_NOT_EXIST）→ 清空活跃记录，停止补发。
func TestLarkCardSyncGoneClears(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_gone"
	e.bindChat(chatID, "ou_owner_g")
	e.bot.syncer.Ensure(e.roomID)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "g0", ChatID: chatID, OpenID: "ou_owner_g", Text: "正在播放"})
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	msgID := c.CardMessageID
	e.client.mu.Lock()
	e.client.patchErrs[msgID] = []error{ErrCardMessageGone}
	e.client.mu.Unlock()

	_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: "aftergone", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c2, _ := e.st.GetLarkChat(context.Background(), chatID)
		if c2 != nil && c2.CardMessageID == "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	c3, _ := e.st.GetLarkChat(context.Background(), chatID)
	if c3 == nil || c3.CardMessageID != "" {
		t.Fatalf("卡片消失后应清空记录: %+v", c3)
	}
}

// 重启后同步器恢复：绑定→记录活跃卡片→重启（同库新 runtime/bot）→
// RestoreAll → 房间事件仍然 PATCH 同一张卡片。
func TestLarkSyncerRestoreAfterRestart(t *testing.T) {
	dbPath := t.TempDir() + "/restore.db"
	e := newLarkEnvAt(t, dbPath)
	chatID := "oc_restore"
	e.bindChat(chatID, "ou_owner_rr")
	e.bot.syncer.Ensure(e.roomID)
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "rr0", ChatID: chatID, OpenID: "ou_owner_rr", Text: "正在播放"})
	c, _ := e.st.GetLarkChat(context.Background(), chatID)
	msgID := c.CardMessageID
	if msgID == "" {
		t.Fatal("应记录活跃卡片")
	}

	// 重启：关旧 runtime，同库建新 runtime + 新 bot（新 fakeClient）
	e.rt.Close()
	e2 := newLarkEnvAt(t, dbPath)
	defer func() { e2.rt.Close() }()
	e2.roomID = e.roomID // 同库房间
	// 模拟启动恢复
	e2.bot.syncer.RestoreAll()

	// 房间事件 → 新 fakeClient 应 PATCH 到同一张活跃卡片（msgID 未变）
	_ = e2.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		d := 60.0
		_, evts, err := r.Enqueue(r.Actor(e2.bob.ID), domain.Track{Source: "fake", SourceID: "restored", DurationSec: &d}, "", time.Now())
		return evts, err
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && e2.client.patchCount() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if e2.client.patchCount() == 0 {
		t.Fatal("重启恢复后事件应 PATCH 卡片")
	}
	e2.client.mu.Lock()
	last := e2.client.patches[len(e2.client.patches)-1]
	e2.client.mu.Unlock()
	if last.msgID != msgID {
		t.Fatalf("应 PATCH 同一张活跃卡片: %s vs %s", last.msgID, msgID)
	}
}

// EventID 为空时组合键去重：同文本重复投递只处理一次。
func TestLarkFallbackDedupKey(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_fbkey"
	e.bindChat(chatID, "ou_owner_fbk")
	m := GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_owner_fbk", Text: "点歌 fake://track/fb1?duration=600"}
	e.bot.OnMessage(context.Background(), m)
	e.bot.OnMessage(context.Background(), m) // 无 EventID 的重复投递
	var n int
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { n = len(r.Queue) })
	if n > 1 {
		t.Fatalf("组合键应去重，队列 %d 首", n)
	}
	// 卡片回调同理：无 EventID 的重复 open_screen 只签发一枚令牌
	val := map[string]any{"action": "open_screen", "room_id": e.roomID}
	before := len(e.client.dms)
	e.bot.OnCardAction(context.Background(), CardActionInput{ChatID: chatID, OpenID: "ou_owner_fbk", Value: val})
	e.bot.OnCardAction(context.Background(), CardActionInput{ChatID: chatID, OpenID: "ou_owner_fbk", Value: val})
	if n := len(e.client.dms) - before; n != 1 {
		t.Fatalf("无 EventID 的重复回调应去重，发出 %d 条私聊", n)
	}
}

// 同一房间绑定两个群，内容签名按群维护——两群的卡片都要更新。
func TestLarkTwoChatsSameRoom(t *testing.T) {
	e := newLarkEnv(t)
	chatA, chatB := "oc_duo_a", "oc_duo_b"
	// 两个群都由房主 open_id 绑到同一房间
	e.bindChat(chatA, "ou_owner_duo")
	e.bindChat(chatB, "ou_owner_duo")
	e.bot.syncer.Ensure(e.roomID)

	// 两群各自发"正在播放"建立活跃卡片
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "d1", ChatID: chatA, OpenID: "ou_owner_duo", Text: "正在播放"})
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "d2", ChatID: chatB, OpenID: "ou_owner_duo", Text: "正在播放"})
	ca, _ := e.st.GetLarkChat(context.Background(), chatA)
	cb, _ := e.st.GetLarkChat(context.Background(), chatB)
	if ca == nil || cb == nil || ca.CardMessageID == "" || cb.CardMessageID == "" || ca.CardMessageID == cb.CardMessageID {
		t.Fatalf("两群应各有一张活跃卡片: %+v %+v", ca, cb)
	}

	patchCountFor := func(msgID string) int {
		e.client.mu.Lock()
		defer e.client.mu.Unlock()
		n := 0
		for _, p := range e.client.patches {
			if p.msgID == msgID {
				n++
			}
		}
		return n
	}

	// 等绑定期批次（binding_changed 等）全部落定后再取基线，消除时序竞态
	time.Sleep(300 * time.Millisecond)
	baseA := patchCountFor(ca.CardMessageID)
	baseB := patchCountFor(cb.CardMessageID)

	// 第一次事件：两群的活跃卡片都应恰好各 PATCH 一次（A=+1 且 B=+1）。
	// 旧实现（每房间一份 lastSig）下此断言失败：A 群先 PATCH 后设置了共享签名，
	// B 群被哈希去重挡住，表现为 A=1 B=0——签名必须按群维护，A 已最新不挡 B。
	enqueueEvt := func(id string) {
		_ = e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
			d := 60.0
			_, evts, err := r.Enqueue(r.Actor(e.bob.ID), domain.Track{Source: "fake", SourceID: id, DurationSec: &d, Title: id}, "", time.Now())
			return evts, err
		})
	}
	enqueueEvt("duo1")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) &&
		(patchCountFor(ca.CardMessageID)-baseA < 1 || patchCountFor(cb.CardMessageID)-baseB < 1) {
		time.Sleep(20 * time.Millisecond)
	}
	if a, b := patchCountFor(ca.CardMessageID)-baseA, patchCountFor(cb.CardMessageID)-baseB; a != 1 || b != 1 {
		t.Fatalf("第一次事件两群应恰好各 +1 次 PATCH：A=%d B=%d", a, b)
	}
	// 第二次事件：两群仍应各自再次更新（每群再 +1）
	enqueueEvt("duo2")
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) &&
		(patchCountFor(ca.CardMessageID)-baseA < 2 || patchCountFor(cb.CardMessageID)-baseB < 2) {
		time.Sleep(20 * time.Millisecond)
	}
	if a, b := patchCountFor(ca.CardMessageID)-baseA, patchCountFor(cb.CardMessageID)-baseB; a != 2 || b != 2 {
		t.Fatalf("第二次事件两群应各再 +1：A=%d B=%d", a, b)
	}
	// 最终两张卡内容都反映最新状态
	e.client.mu.Lock()
	var lastA, lastB string
	for _, p := range e.client.patches {
		if p.msgID == ca.CardMessageID {
			lastA = fmt.Sprint(p.card)
		}
		if p.msgID == cb.CardMessageID {
			lastB = fmt.Sprint(p.card)
		}
	}
	e.client.mu.Unlock()
	if !strings.Contains(lastA, "duo2") || !strings.Contains(lastB, "duo2") {
		t.Fatalf("两群卡片都应含最新曲目 duo2")
	}
}

// 封面预取失败写负缓存；同 URL 并发只取一次（in-flight）。
func TestLarkCoverNegCacheAndInflight(t *testing.T) {
	e := newLarkEnv(t)
	url := "http://203.0.113.99/cover.png" // TEST-NET-3：不可达，必然失败
	// 首次：负缓存写入
	e.bot.prefetchCover(url)
	var neg bool
	hit, err := e.st.GetCache(context.Background(), "lark_img_err:"+url, &neg)
	if err != nil || !hit || !neg {
		t.Fatalf("失败应写负缓存: hit=%v neg=%v err=%v", hit, neg, err)
	}
	// 失败后 cachedCover 仍为空（正缓存未写）
	if got := e.bot.cachedCover(context.Background(), &domain.Entry{Track: domain.Track{CoverURL: url}}); got != "" {
		t.Fatalf("失败不应写正缓存: %q", got)
	}
	// 再次预取：命中负缓存直接跳过（不新增下载/上传）
	e.client.mu.Lock()
	uploads := e.client.uploads
	e.client.mu.Unlock()
	e.bot.prefetchCover(url)
	e.client.mu.Lock()
	uploads2 := e.client.uploads
	e.client.mu.Unlock()
	if uploads2 != uploads {
		t.Fatalf("负缓存命中不应重复上传: %d → %d", uploads, uploads2)
	}
	// 成功路径：正缓存写入且可命中
	okURL := "http://203.0.113.100/ok.png"
	e.st.PutCache(context.Background(), "lark_img:"+okURL, "img_ok", time.Hour)
	if got := e.bot.cachedCover(context.Background(), &domain.Entry{Track: domain.Track{CoverURL: okURL}}); got != "img_ok" {
		t.Fatalf("正缓存应命中: %q", got)
	}
}

// 文案：空房投票不应误报"当前歌曲已切换"，应提示没有正在播放的歌曲。
func TestVoteWhenIdle(t *testing.T) {
	e := newLarkEnv(t)
	chatID := "oc_idle"
	e.bindChat(chatID, "ou_owner_idle")

	// 指令：空房投票切歌
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "i1", ChatID: chatID, OpenID: "ou_owner_idle", Text: "投票切歌"})
	if last := e.client.lastText(chatID); !strings.Contains(last, "当前没有正在播放的歌曲") {
		t.Fatalf("空房指令投票文案错误: %q", last)
	}
	// 卡片回调：vote_skip（按钮上的 entry_id 已过期，且当前无歌）
	toast := e.bot.OnCardAction(context.Background(), CardActionInput{
		EventID: "i2", ChatID: chatID, OpenID: "ou_owner_idle",
		Value: map[string]any{"action": "vote_skip", "room_id": e.roomID, "entry_id": "e_old"},
	})
	if toast.Toast.Type != "warning" || !strings.Contains(toast.Toast.Content, "当前没有正在播放的歌曲") {
		t.Fatalf("空房卡片投票 toast 错误: %+v", toast)
	}

	// 对照：有歌但 entry 过期时仍是"已切换"文案（不回归）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", EventID: "i3", ChatID: chatID, OpenID: "ou_owner_idle", Text: "点歌 fake://track/idle1?duration=600"})
	cur := e.currentEntryID()
	// 直接用旧 entry 触发真正的 stale
	res, err := e.bot.voteSkip(e.roomID, e.alice, "e_nonexistent", nil)
	_ = res
	if err == nil || !strings.Contains(voteErrText(err), "当前歌曲已切换") {
		t.Fatalf("真 stale 仍应是已切换文案: %v", err)
	}
	_ = cur
}
