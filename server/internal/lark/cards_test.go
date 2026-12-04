package lark

import (
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// ---- 卡片结构（严格对照 lark-cards.md）----

func snapForCard(t *testing.T, status string) server.Snapshot {
	t.Helper()
	now := time.Date(2026, 12, 2, 20, 15, 30, 0, time.UTC)
	d := 212.0
	owner := domain.Member{UserID: "u_owner", Name: "房主", Kind: domain.KindHuman, Role: domain.RoleOwner}
	agent := domain.Member{UserID: "u_bot", Name: "LuckyBot", Kind: domain.KindAgent, Role: domain.RoleMember, JoinedAt: now}
	human := domain.Member{UserID: "u_alice", Name: "alice", Kind: domain.KindHuman, Role: domain.RoleMember}
	snap := server.Snapshot{
		ID: "r_demo", Name: "周五音乐房", Revision: 9,
		Settings: domain.DefaultSettings("周五音乐房"),
		Members:  []domain.Member{owner, agent, human},
		Playback: domain.PlaybackView{Status: status, EntryID: "e_cur"},
		Online:   []string{},
	}
	if status == "playing" || status == "paused" {
		snap.Playback.DurationSec = &d
		snap.Playback.Entry = &domain.Entry{
			ID: "e_cur",
			Track: domain.Track{
				Source: "youtube", SourceID: "LDU_Txk06tM",
				Title:        "Crab Rave*带特殊字符`_~[]<>\\",
				Artist:       "Noisestorm",
				DurationSec:  &d,
				Capabilities: domain.Capabilities{BackgroundPlayback: false},
			},
			RequestedBy: "u_bot",
			OnBehalfOf:  "u_alice",
		}
	}
	return snap
}

func TestSearchCard(t *testing.T) {
	d := 192.0
	tracks := []TrackRef{
		{Source: "youtube", Label: "YouTube", SourceID: "a1", Title: "Crab Rave", Artist: "Noisestorm", Duration: &d},
		{Source: "fake", Label: "测试音源", SourceID: "b1", Title: "晚安曲", Artist: "测试"},
	}
	card := BuildSearchCard("r_demo", "Crab Rave", tracks)
	if card["schema"] != "2.0" {
		t.Fatal("schema")
	}
	if !contains(card["header"], "点歌搜索：Crab Rave") || card["header"].(map[string]any)["template"] != "blue" {
		t.Fatalf("搜索卡头部: %v", card["header"])
	}
	body := card["body"].(map[string]any)
	els := body["elements"].([]any)
	// 2 行 + hr + 页脚 = 4
	if len(els) != 4 {
		t.Fatalf("元素数: %d", len(els))
	}
	row := els[0].(map[string]any)
	md := row["columns"].([]any)[0].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if !contains(md["content"], "03:12 · YouTube") {
		t.Fatalf("第一行时长与音源: %v", md["content"])
	}
	btn := row["columns"].([]any)[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if btn["element_id"] != "btn_pick_1" || !contains(btn["text"], "点歌") {
		t.Fatalf("点歌按钮: %v", btn)
	}
	beh := btn["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
	if beh["action"] != "enqueue_track" || beh["room_id"] != "r_demo" || beh["source"] != "youtube" || beh["source_id"] != "a1" {
		t.Fatalf("回调 value: %v", beh)
	}
	row2 := els[2].(map[string]any)
	md2 := row2["columns"].([]any)[0].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if !contains(md2["content"], "时长未知 · 测试音源") {
		t.Fatalf("时长未知与音源别名: %v", md2["content"])
	}
}

// ---- 配置解析 ----

func TestResolveBaseURL(t *testing.T) {
	cases := map[string]string{
		"":                      "https://open.feishu.cn",
		"feishu":                "https://open.feishu.cn",
		"Feishu":                "https://open.feishu.cn", // 大小写不敏感
		"lark":                  "https://open.larksuite.com",
		"https://x.y/":          "https://x.y",
		"http://127.0.0.1:9999": "http://127.0.0.1:9999",
	}
	for in, want := range cases {
		if got := ResolveBaseURL(in); got != want {
			t.Errorf("ResolveBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func contains(v any, sub string) bool {
	switch s := v.(type) {
	case map[string]any:
		for _, vv := range s {
			if contains(vv, sub) {
				return true
			}
		}
		return false
	case string:
		return strings.Contains(s, sub)
	default:
		return false
	}
}

func contains2(s, sub string) bool { return strings.Contains(s, sub) }
