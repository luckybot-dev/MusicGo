package lark

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ===== 名字同步（users 表改名 → 运行中房间/通知/持久化全部用新名） =====

func TestNameSyncAcrossRoomsAndRestart(t *testing.T) {
	dbPath := t.TempDir() + "/name.db"
	e := newLarkEnvAt(t, dbPath, func(c *Config) { c.BotNameCooldown = 30 * time.Millisecond })

	chatID := "oca"
	e.bindChat(chatID, "ou_owner") // owner=alice（真人）
	// 机器人（兜底名）点歌 → 开播（点歌人显示在通知/快照里）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", ChatID: chatID, OpenID: "ou_bot", Text: "点歌 fake://track/n1?duration=600", EventID: "n1"})
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("前置：开播通知")
	}
	// 首条建用户：注入名单前应兜底
	botUser, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_bot")
	if botUser == nil || !strings.HasPrefix(botUser.Name, "飞书机器人") {
		t.Fatalf("前置：兜底名 %+v", botUser)
	}

	// users 表改真名（模拟名单来源），再同步
	if err := e.st.UpdateUserName(context.Background(), botUser.ID, "点歌机器人"); err != nil {
		t.Fatal(err)
	}
	e.rt.SyncUserName(botUser.ID, "点歌机器人")

	// 运行中的房间快照：成员名、当前播放点歌人都用新名
	var memberName, memberKind string
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if m := r.Member(botUser.ID); m != nil {
			memberName, memberKind = m.Name, m.Kind
		}
	})
	if memberName != "点歌机器人" || memberKind != domain.KindAgent {
		t.Fatalf("运行中房间未同步：name=%q kind=%s", memberName, memberKind)
	}

	// 通知用新名（再点一首入队，操作者显示新名）
	e.bot.OnMessage(context.Background(), botMessage(chatID, "ou_bot", "点歌 fake://track/n2?duration=600", "n2"))
	msg, ok := e.waitNotify(chatID, "点歌入队", 3*time.Second)
	if !ok || !strings.Contains(msg, "点歌机器人") {
		t.Fatalf("通知应显示新名：%v %q", ok, msg)
	}

	// 持久化：重启后房间快照仍为新名（users 表与房间快照都改了）
	e.rt.Close()
	e2 := newLarkEnvAt(t, dbPath)
	defer e2.rt.Close()
	var name2 string
	_ = e2.rt.Read(e2.roomIDFor(dbPath, e.roomID), func(r *domain.Room, _ server.Live) {
		if m := r.Member(botUser.ID); m != nil {
			name2 = m.Name
		}
	})
	if name2 != "点歌机器人" {
		t.Fatalf("重启后房间成员名应保持新名：%q", name2)
	}
}

// botMessage 造一条机器人发来的群消息。
func botMessage(chatID, openID, text, id string) GroupMessage {
	return GroupMessage{SenderType: "bot", ChatID: chatID, OpenID: openID, Text: text, EventID: id}
}

// 重启后兜底名不再走名单分支也能对齐——重启加载时以 users 表为准。
func TestNameRestartAlignsWithUsersTable(t *testing.T) {
	dbPath := t.TempDir() + "/name2.db"
	e := newLarkEnvAt(t, dbPath)
	chatID := "ocb"
	e.bindChat(chatID, "ou_ownerb")

	// 真人 bob 已在房间（新环境自动加入）。users 表直接改名（模拟别处来源），
	// 不调用 SyncUserName——重启后加载时对齐。
	if err := e.st.UpdateUserName(context.Background(), e.bob.ID, "Bob真名"); err != nil {
		t.Fatal(err)
	}
	e.rt.Close()

	e2 := newLarkEnvAt(t, dbPath)
	defer e2.rt.Close()
	var name string
	_ = e2.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if m := r.Member(e.bob.ID); m != nil { // 旧房间的成员是旧环境用户 e.bob
			name = m.Name
		}
	})
	if name != "Bob真名" {
		t.Fatalf("重启加载后成员名应以 users 表为准：%q", name)
	}
}

// ===== 真人真名（members 名单） =====

func TestNameHumanRealName(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "occ"
	e.bindChat(chatID, "ou_ownerc")

	// 注入成员名单：真人 ou_new_h 的真名
	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_new_h"] = "王小明"
	e.client.mu.Unlock()

	// 新真人首次发言 → 直接用真名（非 feishu_xxx）
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_new_h", Text: "帮助", EventID: "h1"})
	u, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_new_h")
	if u == nil || u.Kind != domain.KindHuman || u.Name != "王小明" {
		t.Fatalf("真人新用户应取真名：%+v", u)
	}

	// 已有兜底名（feishu_xxx）的真人：下次发言更新
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_late", Text: "帮助", EventID: "h2"})
	u2, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_late")
	if u2 == nil || !strings.HasPrefix(u2.Name, "feishu_") {
		t.Fatalf("无名单时用兜底 feishu_xxx：%+v", u2)
	}
	time.Sleep(60 * time.Millisecond) // 越过失败冷却
	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_late"] = "李小花"
	e.client.mu.Unlock()
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_late", Text: "帮助", EventID: "h3"})
	u2b, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_late")
	if u2b == nil || u2b.Name != "李小花" {
		t.Fatalf("已有兜底名的真人应更新为真名：%+v", u2b)
	}

	// 管理员手工名（非 feishu_ 前缀）不覆盖：alice 有真名但用户名是手工的
	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_ownerc"] = "不应覆盖的名字"
	e.client.mu.Unlock()
	// 把 owner 用户名先改成一个手工名
	if err := e.st.UpdateUserName(context.Background(), e.alice.ID, "手工名甲"); err != nil {
		t.Fatal(err)
	}
	e.rt.SyncUserName(e.alice.ID, "手工名甲")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", OpenID: "ou_ownerc", ChatID: chatID, Text: "帮助", EventID: "h4"})
	alice2, _ := e.st.GetUser(context.Background(), e.alice.ID)
	if alice2 == nil || alice2.Name != "手工名甲" {
		t.Fatalf("手工名不应被名单覆盖：%+v", alice2)
	}
}

// 部署辅助：roomIDFor（重启场景下用同库重新加载房间 ID）
func (e *larkEnv) roomIDFor(dbPath string, known string) string {
	return known
}

// 通知/队列显示名一致性：改名后队列回复显示新名
func TestNameSyncQueueDisplay(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "ocd"
	e.bindChat(chatID, "ou_ownerd")
	// 机器人点歌开播（兜底名）
	e.bot.OnMessage(context.Background(), botMessage(chatID, "ou_botd", "点歌 fake://track/q1?duration=600", "q1"))
	e.waitNotify(chatID, "点歌开播", 3*time.Second)

	// 改名 + 同步
	botUser, _ := e.st.UserByIdentity(context.Background(), "feishu", "ou_botd")
	e.st.UpdateUserName(context.Background(), botUser.ID, "真名机器人")
	e.rt.SyncUserName(botUser.ID, "真名机器人")

	// 队列（真人视角的纯文本回复）应显示新名
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_ownerd", Text: "队列", EventID: "q2"})
	last := e.client.lastText(chatID)
	if !strings.Contains(last, "真名机器人") || strings.Contains(last, "飞书机器人") {
		t.Fatalf("队列显示应使用新名：%q", last)
	}
}

// member_name_changed 事件：API 事件表新成员 + 不广播通知（isNotifiable 不含它）。
func TestNameMemberNameChangedEvent(t *testing.T) {
	if isNotifiable(domain.Event{Type: "member_name_changed"}) {
		t.Fatal("member_name_changed 不应触发群通知广播")
	}
	e := newFastNotifyEnv(t)
	chatID := e.bindChat("oce", "ou_ownere")
	_ = chatID
	n0 := e.notifyCount(e.roomID)
	e.rt.SyncUserName(e.alice.ID, "手工名乙")
	time.Sleep(400 * time.Millisecond)
	if n := e.notifyCount(e.roomID); n != n0 {
		t.Fatalf("改名不应触发群通知广播：%d → %d", n0, n)
	}
}

// 真人曾被误建成机器人：飞书说是 user 后更正身份、名字与房间成员，重启仍在；
// 反方向（未知 sender_type）不降级真人；真正的机器人不受影响。
func TestKindCorrectedWhenLarkSaysUser(t *testing.T) {
	dbPath := t.TempDir() + "/kind.db"
	e := newLarkEnvAt(t, dbPath, func(c *Config) { c.BotNameCooldown = 30 * time.Millisecond })
	ctx := context.Background()
	chatID := "ock"
	e.bindChat(chatID, "ou_ownerk")
	memberKind := func(env *larkEnv, id string) string {
		kind := ""
		_ = env.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
			if m := r.Member(id); m != nil {
				kind = m.Kind
			}
		})
		return kind
	}

	e.bot.OnMessage(ctx, botMessage(chatID, "ou_wrong", "点歌 fake://track/k1?duration=600", "k1"))
	e.bot.OnMessage(ctx, botMessage(chatID, "ou_realbot", "点歌 fake://track/k2?duration=600", "k2"))
	u, _ := e.st.UserByIdentity(ctx, "feishu", "ou_wrong")
	if u == nil || u.Kind != domain.KindAgent || memberKind(e, u.ID) != domain.KindAgent {
		t.Fatalf("前置：应先被建成机器人：%+v", u)
	}

	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_wrong"] = "王小明"
	e.client.mu.Unlock()
	onlineHumans := func() (n int) {
		_ = e.rt.Read(e.roomID, func(_ *domain.Room, live server.Live) { n = live.OnlineHumans() })
		return n
	}
	if _, err := e.rt.Attach(e.roomID, u.ID); err != nil {
		t.Fatal(err)
	}
	humans := onlineHumans()
	e.bot.OnMessage(ctx, GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_wrong", Text: "点歌 fake://track/k3?duration=600", EventID: "k3"})
	if n := onlineHumans(); n != humans+1 {
		t.Fatalf("更正后在线真人数应加一：%d → %d", humans, n)
	}
	evs, _ := e.st.EventsAfter(ctx, e.roomID, 0, 1000)
	sawKind, sawPresence := false, false
	for _, ev := range evs {
		sawKind = sawKind || ev.Type == "member_kind_changed"
		sawPresence = sawPresence || (sawKind && ev.Type == "presence_changed")
	}
	if !sawKind || !sawPresence {
		t.Fatalf("应先后发 member_kind_changed 与 presence_changed：%v %v", sawKind, sawPresence)
	}
	got, _ := e.st.UserByIdentity(ctx, "feishu", "ou_wrong")
	if got == nil || got.ID != u.ID || got.Kind != domain.KindHuman || got.Name != "王小明" {
		t.Fatalf("应更正为真人并取真名：%+v", got)
	}
	if k := memberKind(e, u.ID); k != domain.KindHuman {
		t.Fatalf("房间成员身份未同步：%q", k)
	}

	// 未知类型不降级
	e.bot.OnMessage(ctx, GroupMessage{SenderType: "", ChatID: chatID, OpenID: "ou_wrong", Text: "点歌 fake://track/k4?duration=600", EventID: "k4"})
	if got, _ = e.st.UserByIdentity(ctx, "feishu", "ou_wrong"); got.Kind != domain.KindHuman {
		t.Fatalf("未知 sender_type 不应把真人降级：%+v", got)
	}
	rb, _ := e.st.UserByIdentity(ctx, "feishu", "ou_realbot")
	if rb == nil || rb.Kind != domain.KindAgent || memberKind(e, rb.ID) != domain.KindAgent {
		t.Fatalf("真正的机器人不应受影响：%+v", rb)
	}

	// 卡片点击没有发言者类型：不在真人名单里不更正，在名单里才更正
	click := func(id string) {
		e.bot.OnCardAction(ctx, CardActionInput{EventID: id, ChatID: chatID, OpenID: "ou_realbot",
			Value: map[string]any{"action": "refresh", "room_id": e.roomID}})
	}
	click("k5")
	if rb, _ = e.st.UserByIdentity(ctx, "feishu", "ou_realbot"); rb.Kind != domain.KindAgent {
		t.Fatalf("名单里没有的人点卡片不应变成真人：%+v", rb)
	}
	e.client.mu.Lock()
	e.client.botNames[chatID+"|ou_realbot"] = "李小红"
	e.client.mu.Unlock()
	time.Sleep(40 * time.Millisecond) // 过了查名单失败的冷却
	click("k6")
	if rb, _ = e.st.UserByIdentity(ctx, "feishu", "ou_realbot"); rb.Kind != domain.KindHuman {
		t.Fatalf("真人名单里的人点卡片应更正：%+v", rb)
	}
	if rb.Name != "李小红" {
		t.Fatalf("应直接用名单里的名字：%+v", rb)
	}

	// 有令牌的 agent 是特意创建的 AI 账号：真人的飞书身份挂在上面也不更正
	ai := store.User{ID: domain.NewID("u_"), Kind: domain.KindAgent, Name: "点歌AI", CreatedAt: time.Now()}
	if err := e.st.CreateUser(ctx, ai); err != nil {
		t.Fatal(err)
	}
	if err := e.st.CreateToken(ctx, store.Token{ID: domain.NewID("tk_"), UserID: ai.ID, Hash: domain.HashToken("mgt_test_ai"), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddIdentity(ctx, ai.ID, "feishu", "ou_ai_person"); err != nil {
		t.Fatal(err)
	}
	e.bot.OnMessage(ctx, GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_ai_person", Text: "队列", EventID: "k7"})
	if got, _ := e.st.GetUser(ctx, ai.ID); got == nil || got.Kind != domain.KindAgent {
		t.Fatalf("AI 账号不应被升成真人：%+v", got)
	}

	// 房间里的身份落后于 users 表：下次操作补齐
	e.rt.SyncUserKind(u.ID, domain.KindAgent)
	e.bot.OnMessage(ctx, GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_wrong", Text: "点歌 fake://track/k8?duration=600", EventID: "k8"})
	if k := memberKind(e, u.ID); k != domain.KindHuman {
		t.Fatalf("房间身份应补齐：%q", k)
	}

	// 只改 users 表（运维修数据）：重启加载时对齐到房间，并升 revision 让网页重取快照
	e.rt.SyncUserKind(u.ID, domain.KindAgent)
	var rev, rev2 int64
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { rev = r.Revision })
	e.rt.Close()
	e2 := newLarkEnvAt(t, dbPath)
	defer e2.rt.Close()
	if memberKind(e2, u.ID) != domain.KindHuman || memberKind(e2, rb.ID) != domain.KindHuman {
		t.Fatal("重启后成员身份应以 users 表为准")
	}
	_ = e2.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { rev2 = r.Revision })
	if rev2 <= rev {
		t.Fatalf("对齐身份后应升 revision：%d → %d", rev, rev2)
	}
}

var _ = server.Live(nil)
