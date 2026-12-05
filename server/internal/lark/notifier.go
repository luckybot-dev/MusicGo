package lark

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// Notifier 把房间状态变化主动群发到所有绑定群。
// 统一由房间事件驱动（WatchRoom 信号 + store.EventsAfter），任何来源一视同仁；
// 一次操作一条、短时合并、每群限频、出站幂等、重启不补发；通知不 @ 人、不含令牌。
// 机器人发起的变更由指令路径立即 @ 回复本群，
// 本组件通过 SuppressChat 跳过该群，其他群照常收普通通知。
type Notifier struct {
	bot  *Bot
	cfg  Config
	mu   sync.Mutex
	runs map[string]*notifySync // roomID → worker
}

func NewNotifier(b *Bot) *Notifier {
	return &Notifier{bot: b, cfg: b.cfg, runs: map[string]*notifySync{}}
}

type notifySync struct {
	roomID      string
	bot         *Bot
	cfg         Config
	sig         <-chan struct{}
	cancelWatch func()
	quit        chan struct{}
	done        sync.WaitGroup

	// 以下字段仅 worker goroutine 访问（SuppressChat 除外，见 suppressMu）
	consumedRev int64          // 已并入批次的事件 revision（内存，重启即弃）
	batch       []domain.Event // 当前合并窗口内的事件
	batchTimer  *time.Timer    // 合并窗口计时（nil=无批次在途）
	batchCh     <-chan time.Time
	pendTimer   *time.Timer // 挂起消息冷却计时
	pendCh      <-chan time.Time
	lastSendAt  time.Time // 本房间上次发出通知的时刻（决定下一批窗口 1s/3s）

	chatMu     sync.Mutex            // 保护 chatSendAt（worker 与 FallbackSend 两个写者）
	chatSendAt map[string]time.Time  // 各群上次发送时刻（限频）
	pending    map[string]pendingMsg // 限频等待中的待发消息（新批覆盖，保最终态）

	suppressMu    sync.Mutex
	suppressToRev map[string]int64 // chatID → 已由机器人 @ 回复覆盖到的 revision（跨 goroutine）
}

type pendingMsg struct {
	text string
	rev  int64
}

func (n *Notifier) Ensure(roomID string) {
	n.mu.Lock()
	if _, ok := n.runs[roomID]; ok {
		n.mu.Unlock()
		return
	}
	ns := &notifySync{
		roomID: roomID, bot: n.bot, cfg: n.cfg,
		quit:          make(chan struct{}),
		chatSendAt:    map[string]time.Time{},
		pending:       map[string]pendingMsg{},
		suppressToRev: map[string]int64{},
	}
	n.runs[roomID] = ns
	n.mu.Unlock()
	// 同步注册（在调用者 goroutine 里完成），消除 Ensure→worker 启动之间丢信号的窗口；
	// 注册时刻的 revision 作为起始游标：注册前的事件不通知（含绑定前历史），注册后的必有信号。
	sig, cancel, rev, err := n.bot.rt.WatchRoom(roomID)
	if err != nil {
		n.bot.log.Error("notifier watch room", "room", roomID, "err", err)
		n.mu.Lock()
		delete(n.runs, roomID)
		n.mu.Unlock()
		return
	}
	ns.sig, ns.cancelWatch, ns.consumedRev = sig, cancel, rev
	ns.done.Add(1)
	go ns.run()
}

func (n *Notifier) get(roomID string) *notifySync {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.runs[roomID]
}

// RestoreAll 启动恢复：重建 worker 并把各群游标推到当前 revision（重启不补发旧事件）。
// 顺序（按拍板）：先同步注册（Ensure 内部完成，注册时刻的 revision 即起始游标，
// 吞掉停机期间与启动瞬间 schedule() 补算的旧 Tick），再读当前 revision 推进 DB 游标。
// consumedRev 由注册原子赋值，此后只由 worker goroutine 前移——无跨 goroutine 写。
func (n *Notifier) RestoreAll() {
	roomIDs, err := n.bot.st.ListLarkChatRoomIDs(context.Background())
	if err != nil {
		n.bot.log.Error("notifier restore: list rooms", "err", err)
		return
	}
	for _, roomID := range roomIDs {
		n.Ensure(roomID) // 同步注册：consumedRev = 注册时刻 rev（含停机期事件，全部跳过）
		curRev := int64(0)
		_ = n.bot.rt.Read(roomID, func(r *domain.Room, _ server.Live) { curRev = r.Revision })
		if curRev > 0 {
			chats, _ := n.bot.st.ListLarkChatsForRoom(context.Background(), roomID)
			for _, c := range chats {
				_ = n.bot.st.UpdateLarkNotifiedRev(context.Background(), c.ChatID, curRev)
			}
		}
	}
	if len(roomIDs) > 0 {
		n.bot.log.Info("lark notifiers restored", "rooms", len(roomIDs))
	}
}

// StopAll 停止全部 worker（服务关停时）。
func (n *Notifier) StopAll() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ns := range n.runs {
		close(ns.quit)
	}
	n.runs = map[string]*notifySync{}
}

// SuppressChat 记录"该群已由机器人 @ 回复覆盖到 rev"（指令成功路径调用，跨 goroutine）。
func (n *Notifier) SuppressChat(chatID, roomID string, rev int64) {
	ns := n.get(roomID)
	if ns == nil {
		return
	}
	ns.suppressMu.Lock()
	defer ns.suppressMu.Unlock()
	if rev > ns.suppressToRev[chatID] {
		ns.suppressToRev[chatID] = rev
	}
}

func (ns *notifySync) takeSuppress(chatID string) int64 {
	ns.suppressMu.Lock()
	defer ns.suppressMu.Unlock()
	v := ns.suppressToRev[chatID]
	delete(ns.suppressToRev, chatID)
	return v
}

// ReleaseChat 撤销抑制（@ 回复发送失败时调用，让 worker 对该群补普通通知兜底）。
func (n *Notifier) ReleaseChat(chatID, roomID string, rev int64) {
	ns := n.get(roomID)
	if ns == nil {
		return
	}
	ns.suppressMu.Lock()
	defer ns.suppressMu.Unlock()
	if ns.suppressToRev[chatID] == rev {
		delete(ns.suppressToRev, chatID)
	}
}

// FallbackSend @ 回复慢失败后的幂等兜底：直接对该群做一次带 ClaimLarkEvent 的发送。
// 适用场景：worker 的 takeSuppress 已消费抑制并跳过本批该群（慢失败），此时无并发重复；
// 若 worker 尚未消费（快失败路径已 ReleaseChat），ClaimLarkEvent 可能与 worker 并发，
// 幂等键保证至多一条成功。
func (n *Notifier) FallbackSend(chatID, roomID, msg string, toRev int64) {
	if ns := n.get(roomID); ns != nil {
		ns.sendTo(chatID, msg, toRev)
		return
	}
	// worker 不存在（未绑定/已停止）：直接 Claim + 发送
	key := fmt.Sprintf("notify:%s:%s:%d", chatID, roomID, toRev)
	ok, err := n.bot.st.ClaimLarkEvent(context.Background(), key, time.Now())
	if err != nil || !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := n.bot.client.SendText(ctx, chatID, atEscape(msg)); err != nil {
		n.bot.log.Error("fallback send failed", "chat", chatIDSafe(chatID), "err", err)
		return
	}
	_ = n.bot.st.UpdateLarkNotifiedRev(context.Background(), chatID, toRev)
}

// RenderEvents 由房间事件渲染通知文本（worker 与机器人指令路径共用同一套模板）。
func (n *Notifier) RenderEvents(roomID string, events []domain.Event) (string, int64, bool) {
	return renderNotify(n.bot, roomID, events)
}

func (ns *notifySync) run() {
	defer ns.done.Done()
	defer ns.cancelWatch()
	for {
		var batchCh, pendCh <-chan time.Time
		if ns.batchTimer != nil {
			batchCh = ns.batchTimer.C
		}
		if ns.pendTimer != nil {
			pendCh = ns.pendTimer.C
		}
		select {
		case <-ns.quit:
			return
		case <-ns.sig:
			ns.collect()
		case <-batchCh:
			ns.flush()
		case <-pendCh:
			ns.flushPending()
		}
	}
}

// collect 收到信号：拉取事件并入批次，开启合并窗口。
// 空闲后第一批 1 秒即发（同一操作产生的多个事件足够合并）；
// 连续活动期（距上次发送不足最小间隔）用 3 秒窗口。
func (ns *notifySync) collect() {
	ns.pullEvents()
	if ns.batchTimer != nil {
		return // 已有批次在途：事件已并入
	}
	window := ns.cfg.NotifyFirstWindow
	if !ns.lastSendAt.IsZero() && time.Since(ns.lastSendAt) < ns.cfg.NotifyMinInterval {
		window = ns.cfg.NotifyMergeWindow
	}
	ns.batchTimer = time.NewTimer(window)
}

func (ns *notifySync) flush() {
	if ns.batchTimer != nil {
		ns.batchTimer.Stop()
		ns.batchTimer = nil
	}
	ns.pullEvents()
	events := ns.batch
	ns.batch = nil
	if len(events) == 0 {
		return
	}
	msg, toRev, ok := renderNotify(ns.bot, ns.roomID, events)
	if !ok {
		return
	}
	ns.lastSendAt = time.Now()
	ns.deliver(msg, toRev, events)
}

func (ns *notifySync) chatSendAtOf(chatID string) (time.Time, bool) {
	ns.chatMu.Lock()
	defer ns.chatMu.Unlock()
	t, ok := ns.chatSendAt[chatID]
	return t, ok
}

func (ns *notifySync) setChatSendAt(chatID string, at time.Time) {
	ns.chatMu.Lock()
	ns.chatSendAt[chatID] = at
	ns.chatMu.Unlock()
}

// flushPending 发送冷却到期的挂起消息。
func (ns *notifySync) flushPending() {
	if ns.pendTimer != nil {
		ns.pendTimer.Stop()
		ns.pendTimer = nil
	}
	for chatID, pm := range ns.pending {
		ns.sendTo(chatID, pm.text, pm.rev)
		delete(ns.pending, chatID)
	}
}

// deliver 发到所有绑定群：机器人抑制、每群限频（挂起新批覆盖）、幂等与退避。
func (ns *notifySync) deliver(msg string, toRev int64, events []domain.Event) {
	chats, err := ns.bot.st.ListLarkChatsForRoom(context.Background(), ns.roomID)
	if err != nil {
		ns.bot.log.Error("notifier list chats", "room", ns.roomID, "err", err)
		return
	}
	nextCooldown := time.Duration(0)
	for _, chat := range chats {
		// 机器人 @ 回复已覆盖的群：只补其未覆盖的尾部事件（保最终态）
		outMsg, outRev := msg, toRev
		if sup := ns.takeSuppress(chat.ChatID); sup > 0 {
			if toRev <= sup {
				continue
			}
			tail := make([]domain.Event, 0, len(events))
			for _, ev := range events {
				if ev.Revision > sup {
					tail = append(tail, ev)
				}
			}
			tailMsg, _, ok := renderNotify(ns.bot, ns.roomID, tail)
			if !ok {
				continue
			}
			outMsg = tailMsg
		}
		// 每群限频：冷却未到先挂起（新批覆盖旧挂起，保最终态）
		if last, ok := ns.chatSendAtOf(chat.ChatID); ok && time.Since(last) < ns.cfg.NotifyMinInterval {
			ns.pending[chat.ChatID] = pendingMsg{text: outMsg, rev: outRev}
			if wait := ns.cfg.NotifyMinInterval - time.Since(last); wait > nextCooldown {
				nextCooldown = wait
			}
			continue
		}
		ns.sendTo(chat.ChatID, outMsg, outRev)
	}
	if nextCooldown > 0 && ns.pendTimer == nil {
		ns.pendTimer = time.NewTimer(nextCooldown)
	}
}

func (ns *notifySync) sendTo(chatID, msg string, toRev int64) {
	key := fmt.Sprintf("notify:%s:%s:%d", chatID, ns.roomID, toRev)
	ok, err := ns.bot.st.ClaimLarkEvent(context.Background(), key, time.Now())
	if err != nil {
		ns.bot.log.Error("notify claim failed", "chat", chatIDSafe(chatID), "err", err)
		return // Claim 失败不能发送：幂等键不可靠，保守丢弃（后续批次会重试最终状态）
	}
	if !ok {
		return // 已被发送过（幂等键重复）
	}
	backoffs := ns.cfg.RetryBackoffs
	if len(backoffs) == 0 {
		backoffs = DefaultBackoffs()
	}
	var sendErr error
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		sendErr = ns.bot.client.SendText(ctx, chatID, atEscape(msg))
		cancel()
		if sendErr == nil {
			break
		}
		if attempt >= len(backoffs) || !IsRetryableErr(sendErr) {
			break
		}
		select {
		case <-time.After(backoffs[attempt]):
		case <-ns.quit:
			return
		}
	}
	if sendErr != nil {
		// 该批丢弃（不回退游标，避免死循环）；房间最终态由下一条通知兜底
		ns.bot.log.Error("notify send failed", "chat", chatIDSafe(chatID), "err", sendErr)
		return
	}
	ns.setChatSendAt(chatID, time.Now())
	_ = ns.bot.st.UpdateLarkNotifiedRev(context.Background(), chatID, toRev)
}

func (ns *notifySync) pullEvents() {
	from := ns.consumedRev
	for {
		evs, err := ns.bot.st.EventsAfter(context.Background(), ns.roomID, from, 500)
		if err != nil {
			ns.bot.log.Error("notifier pull events", "room", ns.roomID, "err", err)
			return
		}
		if len(evs) == 0 {
			return
		}
		for _, ev := range evs {
			if ev.Revision > ns.consumedRev {
				ns.consumedRev = ev.Revision
			}
			if isNotifiable(ev) {
				ns.batch = append(ns.batch, ev)
			}
		}
		from = ns.consumedRev
		if len(evs) < 500 {
			return
		}
	}
}

// isNotifiable 预过滤：只把可产生通知的事件并入批次（其余按 4.1 表忽略）。
func isNotifiable(ev domain.Event) bool {
	switch ev.Type {
	case "track_enqueued", "entry_retracted", "playback_started", "playback_paused",
		"playback_resumed", "playback_skipped", "playback_advanced", "playback_completed",
		"playback_idle", "member_kicked", "dj_granted", "dj_ended":
		return true
	}
	return false
}

// ---- 通知文本渲染（模板见 lark-cards-v2.md §3.2）----

type notifyCtx struct {
	checker   filter.Checker
	members   []domain.Member
	curTitle  string
	curArtist string
	curReq    string
	playing   bool
	pendingN  int
}

func (c *notifyCtx) safe(s string) string {
	return filter.SanitizeText(context.Background(), c.checker, "lark_outbound", s)
}

func (c *notifyCtx) nameOf(userID string) string {
	for _, m := range c.members {
		if m.UserID == userID {
			return m.Name
		}
	}
	return userID
}

func (c *notifyCtx) kindOf(userID string) string {
	for _, m := range c.members {
		if m.UserID == userID {
			return m.Kind
		}
	}
	return ""
}

// cleanNotifyLine 通知单行清洗：去换行、半角 | 换全角、截断 ≤60 字符。
func cleanNotifyLine(s string) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "|", "｜").Replace(strings.TrimSpace(s))
	r := []rune(s)
	if len(r) > 60 {
		s = string(r[:60]) + "…"
	}
	return s
}

func (c *notifyCtx) operator(userID string) string {
	if userID == "" {
		return "系统自动"
	}
	name := cleanNotifyLine(c.safe(c.nameOf(userID)))
	if c.kindOf(userID) == domain.KindAgent {
		name += " [AI]"
	}
	return name
}

func trackFromPayload(p map[string]any) (title, artist string) {
	switch t := p["track"].(type) {
	case domain.Track: // 内存直传（指令路径）
		return t.Title, t.Artist
	case map[string]any: // store 往返（worker 拉取）
		title, _ = t["title"].(string)
		artist, _ = t["artist"].(string)
	}
	return title, artist
}

// numOf 解析 JSON 往返后的数字（int 直传为 int，store 往返为 float64）。
func numOf(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

// strSliceOf 解析 JSON 往返后的字符串数组（[]string 直传或 []any）。
func strSliceOf(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, x := range arr {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func strFromPayload(p map[string]any, key string) string {
	if v, ok := p[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// entryFromPayload 解析 track_enqueued 事件里的 entry（由 domain.trackJSON 生成）。
func entryFromPayload(p map[string]any) (req, onBehalf, title, artist string) {
	if m, ok := p["entry"].(map[string]any); ok {
		req, _ = m["requested_by"].(string)
		onBehalf, _ = m["on_behalf_of"].(string)
		title, artist = trackFromPayload(m)
	}
	return
}

// renderNotify 由事件批确定性归约为一条通知（优先级见 lark-cards-v2.md §4.1）。
func renderNotify(b *Bot, roomID string, events []domain.Event) (string, int64, bool) {
	if len(events) == 0 {
		return "", 0, false
	}
	ctx := notifyCtx{checker: b.checker()}
	_ = b.rt.Read(roomID, func(r *domain.Room, _ server.Live) {
		for _, uid := range r.MemberOrder {
			if m, ok := r.Members[uid]; ok {
				ctx.members = append(ctx.members, *m)
			}
		}
		if r.Current != nil {
			ctx.playing = true
			ctx.curTitle = ctx.safe(r.Current.Track.Title)
			ctx.curArtist = ctx.safe(r.Current.Track.Artist)
			ctx.curReq = r.Current.RequestedBy
		}
		ctx.pendingN = len(r.Queue)
	})

	type skippedInfo struct {
		title, artist, by, reason string
		count, threshold          int
	}
	var (
		enqs                    []domain.Event
		startedSeen             bool
		skipped                 *skippedInfo
		advancedTitle           string
		advancedBy              string
		pausedBy, resumedBy     string
		pausedSeen, resumedSeen bool
		retracted               []domain.Event
		idleSeen                bool
		kickedN                 int
		djEvents                []domain.Event
	)
	for _, ev := range events {
		switch ev.Type {
		case "track_enqueued":
			enqs = append(enqs, ev)
		case "playback_started":
			startedSeen = true
		case "playback_skipped":
			si := &skippedInfo{
				by:     strFromPayload(ev.Payload, "by"),
				reason: strFromPayload(ev.Payload, "reason"),
			}
			si.title, si.artist = trackFromPayload(ev.Payload)
			si.title, si.artist = ctx.safe(si.title), ctx.safe(si.artist)
			if v, ok := ev.Payload["votes"].(map[string]any); ok {
				si.count = numOf(v["count"])
				si.threshold = numOf(v["threshold"])
			}
			skipped = si
			startedSeen = false
		case "playback_advanced", "playback_completed":
			advancedTitle, _ = trackFromPayload(ev.Payload)
			advancedTitle = ctx.safe(advancedTitle)
			advancedBy = strFromPayload(ev.Payload, "by")
			startedSeen = false
		case "playback_paused":
			pausedBy = strFromPayload(ev.Payload, "by")
			pausedSeen = true
		case "playback_resumed":
			resumedBy = strFromPayload(ev.Payload, "by")
			resumedSeen = true
		case "entry_retracted":
			retracted = append(retracted, ev)
		case "playback_idle":
			idleSeen = true
		case "member_kicked":
			kickedN += len(strSliceOf(ev.Payload["removed_entry_ids"]))
		case "dj_granted", "dj_ended":
			djEvents = append(djEvents, ev)
		}
	}
	toRev := events[len(events)-1].Revision

	// 下一首行（吸收 playback_started）
	nextLine := func() string {
		if !ctx.playing {
			if idleSeen {
				return " | 状态：队列已播完"
			}
			return ""
		}
		return fmt.Sprintf(" | 下一首：%s（%s 点）",
			cleanNotifyLine(ctx.curTitle+" — "+ctx.curArtist), ctx.operator(ctx.curReq))
	}
	prevLine := func(title string) string {
		return fmt.Sprintf("[MusicGo] 队列播完 | 上一首：%s | 操作者：系统自动 | 状态：当前房间空闲，@MusicGo 可点歌", cleanNotifyLine(title))
	}

	var msg string
	switch {
	case skipped != nil:
		switch skipped.reason {
		case "vote":
			msg = fmt.Sprintf("[MusicGo] 投票切歌通过 | 原曲：%s | 票数：%d/%d | 操作者：%s 等%s",
				cleanNotifyLine(skipped.title), skipped.count, skipped.threshold,
				ctx.operator(skipped.by), nextLine())
		case "unplayable_vote":
			msg = fmt.Sprintf("[MusicGo] 无法播放跳过 | 原曲：%s | 原因：播放端上报无法播放（投票 %d/%d） | 操作者：%s%s",
				cleanNotifyLine(skipped.title), skipped.count, skipped.threshold,
				ctx.operator(skipped.by), nextLine())
		default:
			msg = fmt.Sprintf("[MusicGo] 切歌 | 原曲：%s | 操作者：%s%s",
				cleanNotifyLine(skipped.title), ctx.operator(skipped.by), nextLine())
		}
	case advancedTitle != "":
		if idleSeen && !ctx.playing {
			msg = prevLine(advancedTitle)
		} else {
			who := advancedBy
			if who == "" {
				who = "系统自动"
			} else {
				who = ctx.operator(who)
			}
			msg = fmt.Sprintf("[MusicGo] 自动下一首 | 上一首：%s | 操作者：%s%s",
				cleanNotifyLine(advancedTitle), who, nextLine())
		}
	case pausedSeen && resumedSeen:
		msg = fmt.Sprintf("[MusicGo] 继续播放 | 歌名：%s | 操作者：%s | 说明：期间曾短暂暂停",
			cleanNotifyLine(ctx.curTitle), ctx.operator(resumedBy))
	case resumedSeen:
		msg = fmt.Sprintf("[MusicGo] 继续播放 | 歌名：%s | 操作者：%s",
			cleanNotifyLine(ctx.curTitle), ctx.operator(resumedBy))
	case pausedSeen:
		msg = fmt.Sprintf("[MusicGo] 暂停播放 | 歌名：%s | 操作者：%s",
			cleanNotifyLine(ctx.curTitle), ctx.operator(pausedBy))
	case len(enqs) == 1 && startedSeen:
		req, onBehalf, title, artist := entryFromPayload(enqs[0].Payload)
		title, artist = ctx.safe(title), ctx.safe(artist)
		who := ctx.operator(req)
		if onBehalf != "" {
			who = fmt.Sprintf("%s（代 %s 点）", who, ctx.operator(onBehalf))
		}
		msg = fmt.Sprintf("[MusicGo] 点歌开播 | 歌名：%s | 操作者：%s | 状态：立即开始播放",
			cleanNotifyLine(title+" — "+artist), who)
	case len(enqs) > 1:
		parts, reqSet := []string{}, []string{}
		for i, ev := range enqs {
			if i < 5 {
				_, _, title, _ := entryFromPayload(ev.Payload)
				parts = append(parts, fmt.Sprintf("%d. %s", i+1, cleanNotifyLine(ctx.safe(title))))
			}
			req, _, _, _ := entryFromPayload(ev.Payload)
			reqSet = append(reqSet, ctx.operator(req))
		}
		label := "批量点歌"
		if allInSets(enqs) {
			label = "DJ 段落入队" // 段落中间不会被插队
		}
		msg = fmt.Sprintf("[MusicGo] %s | 数量：%d 首 | 曲目：%s | 操作者：%s | 正在播放：%s",
			label, len(enqs), strings.Join(parts, "；"), strings.Join(dedupStr(reqSet), "、"), cleanNotifyLine(ctx.curTitle))
	case len(enqs) == 1:
		req, onBehalf, title, artist := entryFromPayload(enqs[0].Payload)
		title, artist = ctx.safe(title), ctx.safe(artist)
		who := ctx.operator(req)
		if onBehalf != "" {
			who = fmt.Sprintf("%s（代 %s 点）", who, ctx.operator(onBehalf))
		}
		msg = fmt.Sprintf("[MusicGo] 点歌入队 | 歌名：%s | 操作者：%s | 状态：已加入队列（当前待播 %d 首）",
			cleanNotifyLine(title+" — "+artist), who, ctx.pendingN)
	case startedSeen:
		msg = fmt.Sprintf("[MusicGo] 开始播放 | 歌名：%s | 操作者：%s",
			cleanNotifyLine(ctx.curTitle), ctx.operator(ctx.curReq))
	case len(retracted) > 0:
		ev := retracted[len(retracted)-1]
		title, _ := trackFromPayload(ev.Payload)
		msg = fmt.Sprintf("[MusicGo] 撤回点歌 | 歌名：%s | 操作者：%s | 状态：已从待播队列移除",
			cleanNotifyLine(ctx.safe(title)), ctx.operator(strFromPayload(ev.Payload, "by")))
	case kickedN > 0:
		msg = fmt.Sprintf("[MusicGo] 点歌移出 | 数量：%d 首 | 说明：有成员退出房间，其待播点歌已一并移出", kickedN)
	case idleSeen:
		msg = prevLine("（未知曲目）")
	case len(djEvents) > 0:
		msg = djSummary(&ctx, djEvents)
	default:
		return "", toRev, false
	}
	// DJ 上下台和别的变化在同一窗口：附在主消息后面，不丢
	if len(djEvents) > 0 && !strings.HasPrefix(msg, "[MusicGo] DJ ") {
		msg += " | " + strings.TrimPrefix(djSummary(&ctx, djEvents), "[MusicGo] ")
	}
	// 附加期间动作（主消息本身是点歌类时不重复计）
	if len(enqs) > 0 && !strings.Contains(msg, "点歌") {
		msg += fmt.Sprintf(" | 期间新增点歌 %d 首", len(enqs))
	}
	// 同窗口“撤回”未被选为主消息时（如与点歌并存），附加说明，避免静默丢弃
	if len(retracted) > 0 && !strings.Contains(msg, "撤回") {
		t, _ := trackFromPayload(retracted[len(retracted)-1].Payload)
		msg += fmt.Sprintf(" | 撤回 %d 首（最近：%s）", len(retracted), cleanNotifyLine(ctx.safe(t)))
	}
	return msg, toRev, true
}

func dedupStr(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// allInSets 判断这批点歌是否全部属于 DJ 段落。
func allInSets(enqs []domain.Event) bool {
	for _, ev := range enqs {
		m, _ := ev.Payload["entry"].(map[string]any)
		if id, _ := m["set_id"].(string); id == "" {
			return false
		}
	}
	return len(enqs) > 0
}

// notifyZone 是通知里显示时刻用的时区（群成员在国内）。
var notifyZone = time.FixedZone("UTC+8", 8*3600)

func timeFromPayload(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		if p, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return p, true
		}
	}
	return time.Time{}, false
}

// djLine 渲染 DJ 上台/下台通知。
// djSummary 渲染一批 DJ 事件：以最后一条为主；交接时在上台行里写明接替了谁。
func djSummary(ctx *notifyCtx, evs []domain.Event) string {
	last := evs[len(evs)-1]
	msg := djLine(ctx, last)
	if last.Type != "dj_granted" {
		return msg
	}
	var from []string
	for _, ev := range evs {
		if ev.Type == "dj_ended" && strFromPayload(ev.Payload, "reason") == "handover" &&
			strFromPayload(ev.Payload, "to") == strFromPayload(last.Payload, "user_id") {
			from = append(from, ctx.operator(strFromPayload(ev.Payload, "user_id")))
		}
	}
	if len(from) > 0 {
		msg += " | 交接：接替 " + strings.Join(from, "、") + "，其已排好的段落照常播完"
	}
	return msg
}

func djLine(ctx *notifyCtx, ev domain.Event) string {
	who := ctx.operator(strFromPayload(ev.Payload, "user_id"))
	if ev.Type == "dj_granted" {
		until := ""
		if t, ok := timeFromPayload(ev.Payload["until"]); ok {
			until = " | 到 " + t.In(notifyZone).Format("01-02 15:04")
		}
		if renewed, _ := ev.Payload["renewed"].(bool); renewed {
			return fmt.Sprintf("[MusicGo] DJ 改时长 | DJ：%s%s | 待播上限：%d 首 | 操作者：%s",
				who, until, numOf(ev.Payload["max_pending"]), ctx.operator(strFromPayload(ev.Payload, "by")))
		}
		return fmt.Sprintf("[MusicGo] DJ 上台 | DJ：%s%s | 待播上限：%d 首 | 说明：DJ 编排的段落不会被插队，大家点的歌排在段落之间 | 操作者：%s",
			who, until, numOf(ev.Payload["max_pending"]), ctx.operator(strFromPayload(ev.Payload, "by")))
	}
	reason := "被撤销"
	switch strFromPayload(ev.Payload, "reason") {
	case "expired":
		reason = "时间到了"
	case "resigned":
		reason = "主动下台"
	case "handover":
		reason = "交接给 " + ctx.operator(strFromPayload(ev.Payload, "to"))
	}
	return fmt.Sprintf("[MusicGo] DJ 下台 | DJ：%s | 原因：%s | 说明：已排好的段落照常播完", who, reason)
}
