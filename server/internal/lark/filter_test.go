package lark

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

type spyLarkSource struct {
	name         string
	searchCalls  int
	searchTracks []domain.Track
	resolveMap   map[string]domain.Track
}

func (s *spyLarkSource) Name() string                      { return s.name }
func (s *spyLarkSource) Capabilities() domain.Capabilities { return domain.Capabilities{} }
func (s *spyLarkSource) MatchURL(raw string) bool          { return strings.HasPrefix(raw, "spy://") }
func (s *spyLarkSource) Resolve(_ context.Context, raw string) (domain.Track, error) {
	if t, ok := s.resolveMap[raw]; ok {
		return t, nil
	}
	return domain.Track{}, source.Err(source.CodeNotFound, "not found")
}
func (s *spyLarkSource) ResolveID(_ context.Context, id string) (domain.Track, error) {
	if t, ok := s.resolveMap[id]; ok {
		return t, nil
	}
	return domain.Track{}, source.Err(source.CodeNotFound, "not found")
}
func (s *spyLarkSource) Search(_ context.Context, _ string, _ int) ([]domain.Track, error) {
	s.searchCalls++
	return s.searchTracks, nil
}

func TestLarkContentFilter_AllEntriesAndOutbound(t *testing.T) {
	ctx := context.Background()
	e := newLarkEnv(t, func(c *Config) { c.SearchEnabled = true })
	chatID := "oc_filter_chat"
	e.bindChat(chatID, "ou_filter_owner")

	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "blockedword1"}, []string{"测试禁词甲许可版"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.SetFilter(chk)

	dur := 180.0
	spy := &spyLarkSource{
		name: "youtube",
		searchTracks: []domain.Track{
			{Source: "youtube", SourceID: "ok1", Title: "海风电台", Artist: "乐队甲", DurationSec: &dur},
			{Source: "youtube", SourceID: "bad1", Title: "一首测试禁词甲的歌", Artist: "歌手乙", DurationSec: &dur},
			{Source: "youtube", SourceID: "ok2", Title: "测试禁词甲许可版", Artist: "乐队丙", DurationSec: &dur},
		},
		resolveMap: map[string]domain.Track{
			"spy://bad": {Source: "youtube", SourceID: "bad_url", Title: "测·试 禁-词 甲", Artist: "上传者", DurationSec: &dur},
			"bad_card":  {Source: "youtube", SourceID: "bad_card", Title: "blockedword1 anthem", Artist: "上传者", DurationSec: &dur},
		},
	}
	e.reg.Register(spy)

	// 1. 搜索词命中（真人与机器人）→ 绝不调上游 Search，固定提示且不回显关键词
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-q-human", ChatID: chatID, OpenID: "ou_filter_owner", SenderType: "user",
		Text: "点歌 測試禁詞甲",
	})
	if spy.searchCalls != 0 {
		t.Fatalf("expected 0 upstream search calls on blocked query, got %d", spy.searchCalls)
	}
	if last := e.client.lastText(chatID); last != filter.BlockedMessage {
		t.Fatalf("human blocked query reply = %q, want %q", last, filter.BlockedMessage)
	}

	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-q-bot", ChatID: chatID, OpenID: "ou_other_bot", SenderType: "bot",
		Text: "点歌 BLOCKEDWORD1",
	})
	if spy.searchCalls != 0 {
		t.Fatalf("expected 0 upstream search calls on bot blocked query, got %d", spy.searchCalls)
	}
	if last := e.client.lastText(chatID); !strings.Contains(last, filter.CodeContentBlocked) ||
		!strings.Contains(last, filter.BlockedMessage) || strings.Contains(strings.ToLower(last), "blockedword1") {
		t.Fatalf("bot blocked query reply leaked or wrong: %q", last)
	}

	// 2. 搜索结果过滤：去掉命中条，编号 1, 2 连续
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-res-bot", ChatID: chatID, OpenID: "ou_other_bot", SenderType: "bot",
		Text: "点歌 海风",
	})
	resReply := e.client.lastText(chatID)
	if !strings.Contains(resReply, "1. 海风电台") || !strings.Contains(resReply, "2. 测试禁词甲许可版") ||
		!strings.Contains(resReply, "「选 1」到「选 2」") {
		t.Fatalf("expected contiguous 1..2 search list, got:\n%s", resReply)
	}
	if strings.Contains(resReply, "一首测试禁词甲的歌") {
		t.Fatalf("blocked track leaked in search reply:\n%s", resReply)
	}

	// 3. 链接点歌命中 → 固定提示，不入队，不通知
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-url-bad", ChatID: chatID, OpenID: "ou_filter_owner", SenderType: "user",
		Text: "点歌 spy://bad",
	})
	if last := e.client.lastText(chatID); last != filter.BlockedMessage {
		t.Fatalf("blocked URL reply = %q, want %q", last, filter.BlockedMessage)
	}

	// 4. “选 N” 命中拦截（模拟已缓存列表中的曲目命中词表）→ 固定提示，不入队
	e.bot.saveSelection(chatID, "ou_filter_owner", e.roomID, "old", []domain.Track{
		{Source: "fake", SourceID: "picked_bad", Title: "測試禁詞甲", Artist: "歌手", DurationSec: &dur},
	})
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-pick-bad", ChatID: chatID, OpenID: "ou_filter_owner", SenderType: "user",
		Text: "选 1",
	})
	if last := e.client.lastText(chatID); last != filter.BlockedMessage {
		t.Fatalf("blocked pick reply = %q, want %q", last, filter.BlockedMessage)
	}

	// 5. 卡片点歌命中 → Toast 返回固定提示，不入队
	cardReply := e.bot.OnCardAction(ctx, CardActionInput{
		EventID: "card-bad-1",
		ChatID:  chatID,
		OpenID:  "ou_filter_owner",
		Value: map[string]any{
			"action":    "enqueue_track",
			"room_id":   e.roomID,
			"source":    "youtube",
			"source_id": "bad_card",
		},
	})
	if cardReply.Toast.Content != filter.BlockedMessage {
		t.Fatalf("blocked card enqueue toast = %+v, want %q", cardReply.Toast, filter.BlockedMessage)
	}

	// 确认房间队列为空、未开播
	var curEntry *domain.Entry
	var qLen int
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		curEntry, qLen = r.Current, len(r.Queue)
	})
	if curEntry != nil || qLen != 0 {
		t.Fatalf("blocked Lark entries must not enqueue: cur=%v queue=%d", curEntry, qLen)
	}

	// 6. 用户名拦截：群成员真名命中词表时回退安全默认名，不落库坏名字
	e.client.mu.Lock()
	if e.client.botNames == nil {
		e.client.botNames = map[string]string{}
	}
	e.client.botNames[chatID+"|ou_bad_nick"] = "测试禁词甲用户"
	e.client.mu.Unlock()
	u := e.bot.resolveMember(ctx, chatID, e.roomID, "ou_bad_nick", true, true)
	if u == nil || strings.Contains(u.Name, "测试禁词甲") {
		t.Fatalf("blocked username must not be stored: %+v", u)
	}

	// 7. 飞书发送出口最后再查一次：历史遗留脏标题在通知、卡片与直发出口统一替换为占位符
	if err := e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evts, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "legacy_dirty", Title: "历史遗留测试禁词甲曲目", Artist: "歌手", DurationSec: &dur,
		}, "", time.Now().UTC())
		return evts, err
	}); err != nil {
		t.Fatal(err)
	}

	// 7a. 通知渲染替换外部文字为占位
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-queue-dirty", ChatID: chatID, OpenID: "ou_filter_owner", SenderType: "user",
		Text: "队列",
	})
	qReply := e.client.lastText(chatID)
	if strings.Contains(qReply, "测试禁词甲") || !strings.Contains(qReply, filter.Placeholder) {
		t.Fatalf("outbound queue text must mask blocked external text: %q", qReply)
	}

	// 7b. 正在播放卡片发送出口替换占位
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-np-dirty", ChatID: chatID, OpenID: "ou_filter_owner", SenderType: "user",
		Text: "正在播放",
	})
	e.client.mu.Lock()
	cardsCopy := append([]sentCard{}, e.client.cards...)
	e.client.mu.Unlock()
	if len(cardsCopy) == 0 {
		t.Fatal("expected now playing card to be sent")
	}
	cardJSON, _ := json.Marshal(cardsCopy[len(cardsCopy)-1].card)
	if strings.Contains(string(cardJSON), "测试禁词甲") || !strings.Contains(string(cardJSON), filter.Placeholder) {
		t.Fatalf("outbound card must mask blocked external text: %s", string(cardJSON))
	}

	// 7c. 直接通过 bot.client 发送含命中词文本/DM 也会被最终出口包装器拦截替换
	if err := e.bot.client.SendText(ctx, chatID, "直接输出测试禁词甲"); err != nil {
		t.Fatal(err)
	}
	if got := e.client.lastText(chatID); got != filter.Placeholder {
		t.Fatalf("filteredClient SendText = %q, want %q", got, filter.Placeholder)
	}
	badCard := map[string]any{"schema": "2.0", "body": map[string]any{"elements": []any{
		map[string]any{"tag": "markdown", "content": "临时卡片输出blockedword1"},
	}}}
	if err := e.bot.client.SendEphemeralCard(ctx, chatID, "ou_dm_target", badCard); err != nil {
		t.Fatal(err)
	}
	e.client.mu.Lock()
	dmCount := len(e.client.dms)
	e.client.mu.Unlock()
	if dmCount != 1 {
		t.Fatalf("ephemeral card should be sent once, got %d", dmCount)
	}
}

// 回归测试：
// - #2: OnBehalfOf 含 Markdown 特殊字符（_/*）在 mdEscape 前预脱敏，BuildSearchCard 预脱敏
// - #3: 已有用户带坏名字经飞书入房时强制回退安全兜底名，不写入 room.Members
// - #4: logCmd 白名单，绝不把原始 URL 或未知用户输入打印到服务端日志
// - #5: 出站复检按行/按字段隔离，不因跨模板拼接误伤整条卡片或私聊链接
func TestLarkContentFilterRegressions(t *testing.T) {
	ctx := context.Background()
	e := newLarkEnv(t)
	var logBuf bytes.Buffer
	e.bot.log = slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	chatID := "oc_f1_chat"
	e.bindChat(chatID, "ou_f1_owner")

	// 词表含：带下划线的 ASCII 占位词（测 #2 mdEscape 绕过）、跨模板边界短词“手歌”“甲歌”（测 #5）、中文占位词
	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "bad_md_term", "手歌", "甲歌"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.SetFilter(chk)

	// #2a: OnBehalfOf 含下划线命中词，mdEscape 会把 _ 变成 \_；预脱敏必须在 mdEscape 前拦截
	dur := 180.0
	if err := e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, evs, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "ok_with_bad_behalf", Title: "晴朗海风", Artist: "蓝鲸乐队", DurationSec: &dur,
		}, "bad_md_term", time.Now().UTC())
		return evs, err
	}); err != nil {
		t.Fatal(err)
	}
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-f1-np-human", ChatID: chatID, OpenID: "ou_f1_owner", SenderType: "user",
		Text: "正在播放",
	})
	e.client.mu.Lock()
	cardJSONBytes, _ := json.Marshal(e.client.cards[len(e.client.cards)-1].card)
	e.client.mu.Unlock()
	cardJSON := string(cardJSONBytes)
	if strings.Contains(cardJSON, "bad_md_term") || strings.Contains(cardJSON, `bad\_md\_term`) {
		t.Fatalf("#2 card leaked escaped OnBehalfOf: %s", cardJSON)
	}
	if !strings.Contains(cardJSON, "晴朗海风") || !strings.Contains(cardJSON, filter.Placeholder) {
		t.Fatalf("#2 card should preserve clean title and mask OnBehalfOf: %s", cardJSON)
	}

	// #2b: 机器人 OK now 同样按字段预脱敏 OnBehalfOf 且保留正常结构
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-f1-np-bot", ChatID: chatID, OpenID: "ou_f1_bot", SenderType: "bot",
		Text: "正在播放",
	})
	botNow := e.client.lastText(chatID)
	if strings.Contains(botNow, "bad_md_term") || !strings.Contains(botNow, "OK now") || !strings.Contains(botNow, "晴朗海风") {
		t.Fatalf("#2 bot now reply broken or leaked: %q", botNow)
	}

	// #3: 已存在于 users 表的坏自定义用户名经飞书入房 → 必须回退安全兜底名，不写入坏名字
	preID := domain.NewID("u_")
	if err := e.st.CreateUser(ctx, store.User{ID: preID, Name: "测试禁词甲老用户", Kind: domain.KindHuman, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddIdentity(ctx, preID, "feishu", "ou_preexisting_bad"); err != nil {
		t.Fatal(err)
	}
	resolved := e.bot.resolveMember(ctx, chatID, e.roomID, "ou_preexisting_bad", true, true)
	if resolved == nil || strings.Contains(resolved.Name, "测试禁词甲") || !strings.HasPrefix(resolved.Name, "feishu_") {
		t.Fatalf("#3 preexisting bad user must fall back to safe name: %+v", resolved)
	}
	var preMem *domain.Member
	_ = e.rt.Read(e.roomID, func(r *domain.Room, _ server.Live) {
		if m := r.Member(preID); m != nil {
			cp := *m
			preMem = &cp
		}
	})
	if preMem == nil || strings.Contains(preMem.Name, "测试禁词甲") || !strings.HasPrefix(preMem.Name, "feishu_") {
		t.Fatalf("#3 room member stored bad preexisting username: %+v", preMem)
	}

	// #4: 日志绝不回显原始 URL 或未知首词
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-f1-rawurl", ChatID: chatID, OpenID: "ou_f1_owner", SenderType: "user",
		Text: "https://example.invalid/watch?v=secret_param_999",
	})
	e.bot.OnMessage(ctx, GroupMessage{
		EventID: "ev-f1-unknown", ChatID: chatID, OpenID: "ou_f1_owner", SenderType: "user",
		Text: "未知私密首词XYZ",
	})
	logs := logBuf.String()
	if strings.Contains(logs, "secret_param_999") || strings.Contains(logs, "未知私密首词XYZ") {
		t.Fatalf("#4 server log echoed raw user input: %s", logs)
	}
	if !strings.Contains(logs, `"(url)"`) || !strings.Contains(logs, `"(unknown)"`) {
		t.Fatalf("#4 expected sanitized (url)/(unknown) cmd labels in logs: %s", logs)
	}

	// #5a: 跨模板边界（“曲目甲\n歌手：歌手乙”中的“甲歌”与“手歌”）不得误伤正常卡片/文本
	cleanCard := map[string]any{
		"schema": "2.0",
		"body": map[string]any{
			"elements": []any{
				map[string]any{"tag": "markdown", "content": "**曲目甲**\n歌手：歌手乙\n点歌：正常用户"},
			},
		},
	}
	if _, err := e.bot.client.SendCard(ctx, chatID, cleanCard); err != nil {
		t.Fatal(err)
	}
	e.client.mu.Lock()
	lastCleanCard, _ := json.Marshal(e.client.cards[len(e.client.cards)-1].card)
	e.client.mu.Unlock()
	if strings.Contains(string(lastCleanCard), filter.Placeholder) {
		t.Fatalf("#5 cross-boundary false positive damaged clean card: %s", string(lastCleanCard))
	}

	// 新增模板标签前缀（如“原曲：”“下一首：”）同样按值隔离，不跨标签边界误伤
	if err := e.bot.client.SendText(ctx, chatID, "原曲：正常曲目\n下一首：曲目乙"); err != nil {
		t.Fatal(err)
	}
	if got := e.client.lastText(chatID); strings.Contains(got, filter.Placeholder) {
		t.Fatalf("new template labels should not false-positive: %q", got)
	}
}

// 飞书控制卡、搜索结果与关键词、回调提示及超时 @ 点击者说明的内容过滤测试。
func TestLarkContentFilter_ControlCardAndLateReply(t *testing.T) {
	ctx := context.Background()
	e := newLarkEnv(t, func(c *Config) { c.SearchEnabled = true })
	var logBuf bytes.Buffer
	e.bot.log = slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	chatID := "oc_ctrl_filter"
	e.bindChat(chatID, "ou_ctrl_owner")

	chk, err := filter.NewWordlistChecker([]string{"测试禁词甲", "bad_md_term", "blockedword1"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.SetFilter(chk)

	dur := 200.0
	spy := &spyLarkSource{
		name: "youtube",
		searchTracks: []domain.Track{
			{Source: "youtube", SourceID: "ctrl_ok1", Title: "海风电台", Artist: "蓝鲸乐队", DurationSec: &dur},
			{Source: "youtube", SourceID: "ctrl_bad1", Title: "一首测试禁词甲的歌", Artist: "歌手", DurationSec: &dur},
			{Source: "youtube", SourceID: "ctrl_ok2", Title: "晴天协奏曲", Artist: "海鸥乐团", DurationSec: &dur},
		},
		resolveMap: map[string]domain.Track{
			"spy://bad_form": {Source: "youtube", SourceID: "bad_form", Title: "測試禁詞甲现场版", Artist: "歌手", DurationSec: &dur},
			"ctrl_bad_pick":  {Source: "youtube", SourceID: "ctrl_bad_pick", Title: "blockedword1 live", Artist: "歌手", DurationSec: &dur},
		},
	}
	e.reg.Register(spy)

	// 1. 表单关键词搜索命中 → 固定提示，不调用上游 Search
	r1 := e.bot.OnCardAction(ctx, CardActionInput{
		EventID:    "ctrl-q-bad",
		ChatID:     chatID,
		OpenID:     "ou_ctrl_owner",
		ActionName: "btn_form_play",
		Value:      map[string]any{"action": ControlActionPlayForm, "room_id": e.roomID},
		FormValue:  map[string]any{"query": "測試禁詞甲"},
	})
	if r1.Toast.Content != filter.BlockedMessage {
		t.Fatalf("blocked form query toast = %+v, want %q", r1.Toast, filter.BlockedMessage)
	}
	if spy.searchCalls != 0 {
		t.Fatalf("upstream Search must not be called on blocked control card query, got %d", spy.searchCalls)
	}

	// 2. 表单链接点歌命中 → 固定提示，不入队
	r2 := e.bot.OnCardAction(ctx, CardActionInput{
		EventID:    "ctrl-url-bad",
		ChatID:     chatID,
		OpenID:     "ou_ctrl_owner",
		ActionName: "btn_form_play",
		Value:      map[string]any{"action": ControlActionPlayForm, "room_id": e.roomID},
		FormValue:  map[string]any{"query": "spy://bad_form"},
	})
	if r2.Toast.Content != filter.BlockedMessage {
		t.Fatalf("blocked form URL toast = %+v, want %q", r2.Toast, filter.BlockedMessage)
	}

	// 3. 表单正常搜索 → 剔除命中结果，搜索者收到的结果卡只展示 2 首合规结果且编号连续
	r3 := e.bot.OnCardAction(ctx, CardActionInput{
		EventID:    "ctrl-q-ok",
		ChatID:     chatID,
		OpenID:     "ou_ctrl_owner",
		ActionName: "btn_form_play",
		Value:      map[string]any{"action": ControlActionPlayForm, "room_id": e.roomID},
		FormValue:  map[string]any{"query": "海风"},
	})
	found := e.client.searchCardsTo(chatID, "ou_ctrl_owner")
	if len(found) != 1 {
		t.Fatalf("expected one private search card: %+v", r3)
	}
	r3JSON, _ := json.Marshal(found[0])
	if strings.Contains(string(r3JSON), "测试禁词甲") {
		t.Fatalf("search card leaked blocked track: %s", string(r3JSON))
	}
	if !strings.Contains(string(r3JSON), "1. 海风电台") || !strings.Contains(string(r3JSON), "2. 晴天协奏曲") {
		t.Fatalf("expected contiguous 1..2 search results: %s", string(r3JSON))
	}

	// 4. 搜索词与曲目在发卡前逐项预脱敏（如搜索后词表才更新），转义不能绕过
	if err := e.bot.sendSearchCard(ctx, chatID, "ou_stale", e.roomID, "bad_md_term 搜索词", []domain.Track{
		{Source: "youtube", SourceID: "stale_bad", Title: "bad_md_term 曲名", Artist: "测试禁词甲艺人", DurationSec: &dur},
	}); err != nil {
		t.Fatal(err)
	}
	r4JSON, _ := json.Marshal(e.client.searchCardsTo(chatID, "ou_stale"))
	if strings.Contains(string(r4JSON), "bad_md_term") || strings.Contains(string(r4JSON), `bad\\_md\\_term`) || strings.Contains(string(r4JSON), "测试禁词甲") {
		t.Fatalf("search card leaked blocked query/track: %s", string(r4JSON))
	}
	if !strings.Contains(string(r4JSON), filter.Placeholder) {
		t.Fatalf("expected placeholder in sanitized search card: %s", string(r4JSON))
	}

	// 5. 表单纯数字选歌与卡内按钮点歌命中 → 固定提示，不入队
	e.bot.saveSelection(chatID, "ou_ctrl_owner", e.roomID, "old", []domain.Track{
		{Source: "fake", SourceID: "sel_bad", Title: "测试禁词甲选歌", Artist: "歌手", DurationSec: &dur},
	})
	r5 := e.bot.OnCardAction(ctx, CardActionInput{
		EventID:    "ctrl-num-bad",
		ChatID:     chatID,
		OpenID:     "ou_ctrl_owner",
		ActionName: "btn_form_play",
		Value:      map[string]any{"action": ControlActionPlayForm, "room_id": e.roomID},
		FormValue:  map[string]any{"query": "1"},
	})
	if r5.Toast.Content != filter.BlockedMessage {
		t.Fatalf("blocked numeric pick toast = %+v, want %q", r5.Toast, filter.BlockedMessage)
	}

	r6 := e.bot.OnCardAction(ctx, CardActionInput{
		EventID: "ctrl-btn-bad",
		ChatID:  chatID,
		OpenID:  "ou_ctrl_owner",
		Value: map[string]any{
			"action":    ControlActionEnqueueTrack,
			"room_id":   e.roomID,
			"source":    "youtube",
			"source_id": "ctrl_bad_pick",
		},
	})
	if r6.Toast.Content != filter.BlockedMessage {
		t.Fatalf("blocked button enqueue toast = %+v, want %q", r6.Toast, filter.BlockedMessage)
	}

	// 6. 回调提示（撤回历史遗留脏曲目）与非白名单动作名日志：Toast 必须脱敏、日志不得回显未知动作值
	if err := e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		_, ev1, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "ok_cur", Title: "正常开播曲", Artist: "乐队", DurationSec: &dur,
		}, "", time.Now().UTC())
		if err != nil {
			return nil, err
		}
		_, ev2, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "legacy_q", Title: "遗留测试禁词甲待播", Artist: "歌手", DurationSec: &dur,
		}, "", time.Now().UTC())
		return append(ev1, ev2...), err
	}); err != nil {
		t.Fatal(err)
	}
	rRetract := e.bot.OnCardAction(ctx, CardActionInput{
		EventID: "ctrl-retract-legacy",
		ChatID:  chatID,
		OpenID:  "ou_ctrl_owner",
		Value:   map[string]any{"action": ControlActionRetractMine, "room_id": e.roomID},
	})
	if strings.Contains(rRetract.Toast.Content, "测试禁词甲") || !strings.Contains(rRetract.Toast.Content, filter.Placeholder) {
		t.Fatalf("retract toast must sanitize legacy title: %+v", rRetract.Toast)
	}
	_ = e.bot.OnCardAction(ctx, CardActionInput{
		EventID: "ctrl-unknown-act",
		ChatID:  chatID,
		OpenID:  "ou_ctrl_owner",
		Value:   map[string]any{"action": "未授权动作测试禁词甲", "room_id": e.roomID},
	})
	if strings.Contains(logBuf.String(), "未授权动作测试禁词甲") {
		t.Fatalf("card action log leaked raw action value: %s", logBuf.String())
	}

	// 7. 超时后 @ 点击者说明（replyLate）→ 必须脱敏外部文字且保留“操作未完成：”前缀与 @ 点击者
	e.bot.replyLate(
		CardActionInput{ChatID: chatID, OpenID: "ou_ctrl_owner"},
		CardReply{Toast: Toast{Type: "warning", Content: "曲目包含测试禁词甲"}},
	)
	e.client.mu.Lock()
	lastSent := e.client.texts[len(e.client.texts)-1]
	e.client.mu.Unlock()
	if lastSent.mention != "ou_ctrl_owner" {
		t.Fatalf("replyLate must mention clicker, got %+v", lastSent)
	}
	if strings.Contains(lastSent.text, "测试禁词甲") || !strings.Contains(lastSent.text, "操作未完成：") || !strings.Contains(lastSent.text, filter.Placeholder) {
		t.Fatalf("replyLate text not properly sanitized: %q", lastSent.text)
	}
}

// 联动回归测试（未修前必然失败）：
// 验证控制卡签名与最终发出卡片一致、模板前缀不跨字段误伤，
// 且回调 refresh/search → replyDelivered → Syncer.Kick 后不会因签名分裂反复触发多余 PatchCard，
// 空闲卡片的“等待点歌 · ”前缀不被破坏导致误建卡片。
func TestLarkContentFilter_ControlCardSignatureSyncerAndIdleTitle(t *testing.T) {
	ctx := context.Background()
	e := newLarkEnv(t, func(c *Config) {
		c.SearchEnabled = true
		c.CardDebounce = 15 * time.Millisecond
		c.CardMinInterval = 10 * time.Millisecond
	})
	chatID := "oc_sig_sync"
	e.bindChat(chatID, "ou_sig_owner")

	// 词表含可能跨模板拼接撞词的无害占位词：
	// - “放测甲” 会与 “正在播放 · 测甲” 跨分隔符拼接撞词
	// - “歌测丙” 会与 “等待点歌 · 测丙” 跨分隔符拼接撞词
	// - “索测乙” 会与 “点歌搜索：测乙” 跨分隔符拼接撞词
	chk, err := filter.NewWordlistChecker([]string{"放测甲", "歌测丙", "索测乙"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.SetFilter(chk)

	// 1. 空闲房间名“测丙”：必须保留“等待点歌 · 测丙”，cardIsIdle=true，无活跃卡时 Syncer 不得凭空建卡
	idleName := "测丙"
	if err := e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		return r.UpdateSettings(r.Actor(e.alice.ID), domain.SettingsPatch{Name: &idleName}, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	idleCard, _, err := e.bot.buildControlCardFor(ctx, chatID, e.roomID)
	if err != nil {
		t.Fatal(err)
	}
	if !cardIsIdle(idleCard) {
		t.Fatalf("idle card title prefix corrupted: %+v", idleCard["header"])
	}
	// 无活跃卡时 Syncer 触发也不得新建空闲卡
	e.bot.syncer.Ensure(e.roomID)
	e.bot.syncer.Kick(e.roomID)
	time.Sleep(80 * time.Millisecond)
	e.client.mu.Lock()
	idleSentCards := len(e.client.cards)
	e.client.mu.Unlock()
	if idleSentCards != 0 {
		t.Fatalf("Syncer must not create card for idle room, sent %d", idleSentCards)
	}

	// 2. 切为播放中（房间名“测甲”）+ 假搜索源（搜索词“测乙”）
	playName := "测甲"
	dur := 180.0
	if err := e.rt.Mutate(e.roomID, func(r *domain.Room, _ server.Live) ([]domain.Event, error) {
		ev1, err := r.UpdateSettings(r.Actor(e.alice.ID), domain.SettingsPatch{Name: &playName}, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		_, ev2, err := r.Enqueue(r.Actor(e.alice.ID), domain.Track{
			Source: "fake", SourceID: "ok_play", Title: "晴朗海风", Artist: "蓝鲸乐队", DurationSec: &dur,
		}, "", time.Now().UTC())
		return append(ev1, ev2...), err
	}); err != nil {
		t.Fatal(err)
	}
	spy := &spyLarkSource{
		name: "youtube",
		searchTracks: []domain.Track{
			{Source: "youtube", SourceID: "s_ok1", Title: "海风电台", Artist: "蓝鲸乐队", DurationSec: &dur},
		},
	}
	e.reg.Register(spy)

	// 发送活跃控制卡，确认标题未被误伤
	if err := e.bot.sendControlCard(ctx, chatID, e.roomID); err != nil {
		t.Fatal(err)
	}
	cRec, _ := e.st.GetLarkChat(ctx, chatID)
	if cRec == nil || cRec.CardMessageID == "" {
		t.Fatal("expected active control card message id")
	}
	e.client.mu.Lock()
	firstCardJSON, _ := json.Marshal(e.client.cards[len(e.client.cards)-1].card)
	e.client.mu.Unlock()
	if !strings.Contains(string(firstCardJSON), "正在播放 · 测甲") || strings.Contains(string(firstCardJSON), filter.Placeholder) {
		t.Fatalf("control card title cross-template false positive: %s", string(firstCardJSON))
	}

	// 3. 表单搜索“测乙” → 内联刷新回复 + replyDelivered 写入签名 → 等待 Syncer.Kick 后不得再发多余 PatchCard
	e.client.mu.Lock()
	patchBefore := len(e.client.patches)
	e.client.mu.Unlock()

	act := CardActionInput{
		EventID:    "f6-search-ok",
		ChatID:     chatID,
		MessageID:  cRec.CardMessageID,
		OpenID:     "ou_sig_owner",
		ActionName: "btn_form_play",
		Value:      map[string]any{"action": ControlActionPlayForm, "room_id": e.roomID},
		FormValue:  map[string]any{"query": "测乙"},
	}
	reply := e.bot.OnCardAction(ctx, act)
	if reply.Card == nil {
		t.Fatalf("expected inline card reply: %+v", reply)
	}
	replyJSON, _ := json.Marshal(reply.Card)
	if !strings.Contains(string(replyJSON), "正在播放 · 测甲") || strings.Contains(string(replyJSON), filter.Placeholder) {
		t.Fatalf("inline control card cross-template false positive: %s", string(replyJSON))
	}
	found := e.client.searchCardsTo(chatID, "ou_sig_owner")
	if s := fmt.Sprint(found); len(found) != 1 || !strings.Contains(s, "点歌搜索：测乙") || strings.Contains(s, filter.Placeholder) {
		t.Fatalf("search card cross-template false positive: %s", s)
	}
	e.bot.replyDelivered(act, reply)

	// 校验 Syncer 算出的签名与 replyDelivered 一致，且 Kick 后不再多余 PatchCard
	_, syncerSig, err := e.bot.buildControlCardFor(ctx, chatID, e.roomID)
	if err != nil {
		t.Fatal(err)
	}
	replySig := reply.sig
	if syncerSig != replySig {
		t.Fatalf("signature mismatch between buildControlCardFor (%s) and OnCardAction reply (%s)", syncerSig, replySig)
	}

	e.bot.syncer.Kick(e.roomID)
	time.Sleep(100 * time.Millisecond)
	e.client.mu.Lock()
	patchAfter := len(e.client.patches)
	e.client.mu.Unlock()
	if patchAfter != patchBefore {
		t.Fatalf("Syncer sent %d redundant PatchCard(s) after replyDelivered", patchAfter-patchBefore)
	}

	// 4. 私聊大屏链接首行模板与次行高熵令牌 URL 均不被误伤
	chkDM, err := filter.NewWordlistChecker([]string{"间测甲", "tokhit"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.SetFilter(chkDM)
	okDM, _ := e.bot.openScreen(ctx, GroupMessage{ChatID: chatID, OpenID: "ou_sig_owner", SenderType: "user"}, e.roomID)
	if !okDM {
		t.Fatal("openScreen failed")
	}
	e.client.mu.Lock()
	screenDM := e.client.dms[len(e.client.dms)-1].text
	e.client.mu.Unlock()
	if !strings.Contains(screenDM, "网页大屏 · 测甲") || !strings.Contains(screenDM, "#token=") || strings.Contains(screenDM, filter.Placeholder) {
		t.Fatalf("openScreen card falsely redacted: %q", screenDM)
	}
}
