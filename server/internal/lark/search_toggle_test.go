package lark

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// ===== 群内关键词搜索可插拔，默认禁用 =====

func newFastNotifyTT(t *testing.T, searchOn bool) *larkEnv {
	return newFastNotifyEnv(t, func(c *Config) { c.SearchEnabled = searchOn })
}

// 关闭（默认）时：关键词/选号整条路径不存在，音源零调用；链接照常；帮助与卡片不引导搜索。
func Test035Disabled(t *testing.T) {
	e := newFastNotifyTT(t, false)
	calls := e.useCountingSearch()
	chatID := "oc-off"
	e.bindChat(chatID, "ou_owner035")

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_h", EventID: "a1", Text: "点歌某个秘密关键词"})
	last := e.client.lastText(chatID)
	if !strings.Contains(last, "没有开启搜索") {
		t.Fatalf("真人关键词应提示未开启: %q", last)
	}
	if strings.Contains(last, "秘密关键词") {
		t.Fatal("提示不回显关键词")
	}

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", ChatID: chatID, OpenID: "ou_b035", EventID: "a2", Text: "点歌 某个关键词"})
	mt := e.client.textsMentionTo(chatID, "ou_b035")
	if len(mt) == 0 || !strings.Contains(mt[len(mt)-1].text, "ERR search_disabled") {
		t.Fatalf("机器人应收到 ERR search_disabled: %+v", mt)
	}

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_h", EventID: "a3", Text: "选 1"})
	if !strings.Contains(e.client.lastText(chatID), "没有开启") {
		t.Fatalf("选号应提示未开启: %q", e.client.lastText(chatID))
	}

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_h", EventID: "a4", Text: "点歌 fake://track/off1?duration=60"})
	if _, ok := e.waitNotify(chatID, "点歌开播", 3*time.Second); !ok {
		t.Fatal("链接点歌照常")
	}

	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_h", EventID: "a5", Text: "帮助"})
	if h := e.client.lastText(chatID); strings.Contains(h, "选 <序号>") {
		t.Fatalf("关闭态帮助不介绍选号: %q", h)
	}
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "bot", ChatID: chatID, OpenID: "ou_b035", EventID: "a6", Text: "帮助"})
	mth := e.client.textsMentionTo(chatID, "ou_b035")
	if strings.Contains(mth[len(mth)-1].text, "关键词返回") {
		t.Fatalf("关闭态机器人帮助不介绍关键词搜索: %q", mth[len(mth)-1].text)
	}

	reply := e.bot.OnCardAction(context.Background(), ctlInput("a7", chatID, "ou_h", "refresh", roomOfChat(e, chatID), nil))
	if reply.Card == nil {
		t.Fatal("refresh 应返回控制卡")
	}
	j, _ := json.Marshal(reply.Card)
	if !strings.Contains(string(j), "粘贴歌曲链接") || strings.Contains(string(j), "输入歌名关键词") {
		t.Fatalf("关闭时输入框占位应为“粘贴歌曲链接”: %s", j)
	}

	time.Sleep(300 * time.Millisecond)
	if n := calls(); n != 0 {
		t.Fatalf("关闭时音源搜索调用必须为 0，实际 %d", n)
	}
}

// 开启时保持既有行为。
func Test035EnabledKeepsBehavior(t *testing.T) {
	e := newFastNotifyTT(t, true)
	chatID := "oc-on"
	e.bindChat(chatID, "ou_owner035on")
	e.bot.OnMessage(context.Background(), GroupMessage{SenderType: "user", ChatID: chatID, OpenID: "ou_h2", EventID: "on1", Text: "点歌 晚安曲"})
	if len(e.client.searchCardsTo(chatID, "ou_h2")) != 1 {
		t.Fatal("开启时真人关键词应出搜索卡")
	}
	if n := len(e.client.cardsTo(chatID)); n != 0 {
		t.Fatalf("搜索结果不应发给全群: %d", n)
	}
}

// LoadConfig 对 MUSICGO_LARK_SEARCH 非法取值报错；默认关闭。
func Test035LoadConfigSearchValue(t *testing.T) {
	t.Setenv("MUSICGO_LARK_APP_ID", "x")
	t.Setenv("MUSICGO_LARK_APP_SECRET", "y")
	t.Setenv("MUSICGO_LARK_SEARCH", "maybe")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("非法取值应报错")
	}
	t.Setenv("MUSICGO_LARK_SEARCH", "1")
	c, err := LoadConfig()
	if err != nil || !c.SearchEnabled {
		t.Fatalf("=1 应开启: %v %v", c.SearchEnabled, err)
	}
	t.Setenv("MUSICGO_LARK_SEARCH", "")
	c, err = LoadConfig()
	if err != nil || c.SearchEnabled {
		t.Fatalf("默认（空）应关闭: %v %v", c.SearchEnabled, err)
	}
}
