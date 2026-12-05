package lark

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

func TestParseDJDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"2小时": 2 * time.Hour, "90分钟": 90 * time.Minute, "1天": 24 * time.Hour,
		"3": 3 * time.Hour, "1.5h": 90 * time.Minute, "45m": 45 * time.Minute,
	}
	for in, want := range cases {
		if got, ok := parseDJDuration(in); !ok || got != want {
			t.Errorf("%s → %v %v, want %v", in, got, ok, want)
		}
	}
	if _, ok := parseDJDuration("bob"); ok {
		t.Error("名字不是时长")
	}
}

func TestLarkDJCommand(t *testing.T) {
	e := newFastNotifyEnv(t)
	chatID := "oc_dj"
	e.bindChat(chatID, "ou_owner_dj")
	time.Sleep(200 * time.Millisecond)

	// 普通成员不能指定 DJ
	e.bot.OnMessage(context.Background(), GroupMessage{
		EventID: "ev_dj_1", ChatID: chatID, OpenID: "ou_member_dj", SenderType: "user", Text: "DJ bob",
	})
	if msg, ok := e.waitChatText(chatID, "只有房主或管理员可以指定 DJ", 2*time.Second); !ok {
		t.Fatalf("成员指定 DJ 应被拒: %q", msg)
	}

	// 房主指定 bob 当 90 分钟 DJ（用 @ 的名字）
	e.bot.OnMessage(context.Background(), GroupMessage{
		EventID: "ev_dj_2", ChatID: chatID, OpenID: "ou_owner_dj", SenderType: "user", Text: "DJ 90分钟",
		Mentions: []string{"MusicGo", e.bob.Name},
	})
	msg, ok := e.waitNotify(chatID, "DJ 上台", 3*time.Second)
	if !ok || !strings.Contains(msg, e.bob.Name) {
		t.Fatalf("应通知 DJ 上台: %q", msg)
	}
	var until time.Time
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if g := r.ActiveDJ(e.bob.ID, time.Now()); g != nil {
			until = g.Until
		}
	})
	if d := time.Until(until); d < 85*time.Minute || d > 91*time.Minute {
		t.Fatalf("DJ 时长不对: %v", d)
	}

	// 查看当前 DJ
	e.bot.OnMessage(context.Background(), GroupMessage{
		EventID: "ev_dj_3", ChatID: chatID, OpenID: "ou_owner_dj", SenderType: "user", Text: "DJ",
	})
	if msg, ok := e.waitChatText(chatID, "当前 DJ：", 2*time.Second); !ok || !strings.Contains(msg, e.bob.Name) {
		t.Fatalf("应列出当前 DJ: %q", msg)
	}

	// 房主撤销
	e.bot.OnMessage(context.Background(), GroupMessage{
		EventID: "ev_dj_4", ChatID: chatID, OpenID: "ou_owner_dj", SenderType: "user", Text: "DJ 下台 " + e.bob.Name,
	})
	if msg, ok := e.waitNotify(chatID, "DJ 下台", 3*time.Second); !ok || !strings.Contains(msg, "被撤销") {
		t.Fatalf("应通知 DJ 下台: %q", msg)
	}
}

func TestLarkDJTargetsHandoverAndKick(t *testing.T) {
	e := newFastNotifyEnv(t)
	ctx := context.Background()
	chatID := "oc_dj2"
	e.bindChat(chatID, "ou_owner_dj2")
	dup1, dup2 := e.newUser("同名"), e.newUser("同名")
	carol := e.newUser("Carol")
	if err := e.st.AddIdentity(ctx, carol.ID, "feishu", "ou_carol"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{dup1.ID, dup2.ID, carol.ID} {
		if _, err := e.join(u); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	n := 0
	send := func(text string, mentions []string, ids []string, openID string) {
		n++
		e.bot.OnMessage(ctx, GroupMessage{
			EventID: "ev_dj2_" + string(rune('a'+n)), ChatID: chatID, OpenID: openID, SenderType: "user",
			Text: text, Mentions: mentions, mentionIDs: ids,
		})
	}
	djs := func() map[string]bool {
		out := map[string]bool{}
		_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
			for _, g := range r.ActiveDJs(time.Now()) {
				out[g.UserID] = true
			}
		})
		return out
	}

	// 重名：说明里列出 user_id
	send("DJ 同名 1小时", nil, nil, "ou_owner_dj2")
	if msg, ok := e.waitChatText(chatID, "2 个成员叫「同名」", 2*time.Second); !ok || !strings.Contains(msg, dup1.ID) {
		t.Fatalf("重名应提示 user_id: %q", msg)
	}
	// user_id 直接指定
	send("DJ "+dup1.ID+" 1小时", nil, nil, "ou_owner_dj2")
	if _, ok := e.waitNotify(chatID, "DJ 上台", 3*time.Second); !ok || !djs()[dup1.ID] {
		t.Fatal("user_id 应能指定 DJ")
	}
	// @ 按 open_id 识别（群昵称与房间名不同也行），且默认交接
	send("DJ 2小时", []string{"群昵称"}, []string{"ou_carol"}, "ou_owner_dj2")
	if msg, ok := e.waitNotify(chatID, "交接：接替 同名", 3*time.Second); !ok || !strings.Contains(msg, "DJ：Carol") {
		t.Fatalf("应通知交接: %q", msg)
	}
	if d := djs(); !d[carol.ID] || d[dup1.ID] {
		t.Fatalf("应只剩 carol: %v", d)
	}
	// 再指定一次是改时长
	send("DJ "+carol.ID+" 3小时", nil, nil, "ou_owner_dj2")
	if msg, ok := e.waitNotify(chatID, "DJ 改时长", 3*time.Second); !ok || !strings.Contains(msg, "Carol") {
		t.Fatalf("续期应通知改时长: %q", msg)
	}
	// DJ 加：同时值班
	send("DJ 加 "+e.bob.Name+" 1小时", nil, nil, "ou_owner_dj2")
	deadline := time.Now().Add(3 * time.Second)
	for !(djs()[e.bob.ID] && djs()[carol.ID]) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if d := djs(); !d[e.bob.ID] || !d[carol.ID] {
		t.Fatalf("DJ 加 应两人同时值班: %v", d)
	}

	// 踢：仅房主
	send("踢 "+dup2.ID, nil, nil, "ou_member_dj2")
	if msg, ok := e.waitChatText(chatID, "只有房主可以踢人", 2*time.Second); !ok {
		t.Fatalf("成员踢人应被拒: %q", msg)
	}
	send("踢 "+dup2.ID, nil, nil, "ou_owner_dj2")
	if msg, ok := e.waitChatText(chatID, "已把「同名」移出房间", 2*time.Second); !ok {
		t.Fatalf("房主应能踢人: %q", msg)
	}
	var still bool
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) { still = r.Members[dup2.ID] != nil })
	if still {
		t.Fatal("应已移出")
	}
}
