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
