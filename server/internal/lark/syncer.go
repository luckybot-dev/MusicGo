package lark

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// Syncer 为每个绑定了飞书群的房间维护活跃卡片：
// 房间事件 → 信号 → 防抖合并 → 最小间隔限频 → 内容哈希去重 → PATCH（失败退避重试）。
// 内容签名按群（chatID）维护——同一房间可以绑定多个群，每群的卡片各算各的。
// 绝不定时刷进度，只由事件驱动。
type Syncer struct {
	bot       *Bot
	cfg       Config
	mu        sync.Mutex
	runs      map[string]*cardSync   // roomID → worker
	chatLocks map[string]*sync.Mutex // 按群
}

func NewSyncer(b *Bot) *Syncer {
	return &Syncer{bot: b, cfg: b.cfg, runs: map[string]*cardSync{}, chatLocks: map[string]*sync.Mutex{}}
}

type cardSync struct {
	roomID string
	bot    *Bot
	cfg    Config
	kick   chan struct{} // 房间没有变化但卡片要更新（搜索结果展开、收起）
	quit   chan struct{}
	done   sync.WaitGroup

	stateMu   sync.Mutex        // 保护 lastSig/lastPatch（RecordCardSync 跨 goroutine 写）
	lastPatch time.Time         // 本房间最近一次 PATCH/SendCard 时刻（限频）
	lastSig   map[string]string // chatID → 上次成功写入该群卡片的内容签名
}

// setState / sigOf：加锁访问签名与限频时刻。
func (cs *cardSync) setState(chatID, sig string, at time.Time) {
	cs.stateMu.Lock()
	cs.lastSig[chatID] = sig
	cs.lastPatch = at
	cs.stateMu.Unlock()
}

func (cs *cardSync) sigOf(chatID string) string {
	cs.stateMu.Lock()
	defer cs.stateMu.Unlock()
	return cs.lastSig[chatID]
}

func (cs *cardSync) lastPatchOf() time.Time {
	cs.stateMu.Lock()
	defer cs.stateMu.Unlock()
	return cs.lastPatch
}

// Ensure 确保某房间的同步 worker 在跑（绑定群后调用）。watch 在 worker 内部完成。
func (s *Syncer) Ensure(roomID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[roomID]; ok {
		return
	}
	cs := &cardSync{roomID: roomID, bot: s.bot, cfg: s.cfg,
		kick: make(chan struct{}, 1), quit: make(chan struct{}), lastSig: map[string]string{}}
	s.runs[roomID] = cs
	cs.done.Add(1)
	go cs.run()
}

// RestoreAll 从 lark_chats 恢复全部绑定房间的 worker（服务启动时调用）。
func (s *Syncer) RestoreAll() {
	roomIDs, err := s.bot.st.ListLarkChatRoomIDs(context.Background())
	if err != nil {
		s.bot.log.Error("restore lark chats", "err", err)
		return
	}
	for _, roomID := range roomIDs {
		s.Ensure(roomID)
	}
	if len(roomIDs) > 0 {
		s.bot.log.Info("lark card syncers restored", "rooms", len(roomIDs))
	}
}

// RecordCardSync 记下某群的活跃卡片已经是签名为 sig 的内容，之后不再重复更新。
func (s *Syncer) RecordCardSync(chatID, roomID, sig string) {
	s.mu.Lock()
	cs := s.runs[roomID]
	s.mu.Unlock()
	if cs != nil {
		cs.setState(chatID, sig, time.Now())
	}
}

// Kick 让房间的卡片更新一次，用于房间本身没有变化的时候。
func (s *Syncer) Kick(roomID string) {
	s.mu.Lock()
	cs := s.runs[roomID]
	s.mu.Unlock()
	if cs == nil {
		return
	}
	select {
	case cs.kick <- struct{}{}:
	default: // 已经有一次在等
	}
}

// lockChat 让同一个群的发卡、更新和记录不交错，返回解锁函数。
func (s *Syncer) lockChat(chatID string) func() {
	s.mu.Lock()
	l := s.chatLocks[chatID]
	if l == nil {
		l = &sync.Mutex{}
		s.chatLocks[chatID] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// StopAll 停止全部 worker
func (s *Syncer) StopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cs := range s.runs {
		close(cs.quit)
	}
	s.runs = map[string]*cardSync{}
}

func (cs *cardSync) run() {
	defer cs.done.Done()
	sig, cancelWatch, _, err := cs.bot.rt.WatchRoom(cs.roomID)
	if err == nil {
		defer cancelWatch()
	} else {
		cs.bot.log.Error("watch room", "room", cs.roomID, "err", err)
		return
	}
	// 注册完成前发生的提交不会触发信号（watcher 尚未挂上）——
	// 注册成功后先追平一次当前状态，消除"注册竞态丢最后一次更新"的窗口。
	cs.push()
	for {
		select {
		case <-cs.quit:
			return
		case <-sig:
		case <-cs.kick:
		}
		// 等一会儿，合并接连的变化，再守住最小间隔。
		if !cs.sleep(cs.cfg.CardDebounce) || !cs.sleep(cs.cfg.CardMinInterval-time.Since(cs.lastPatchOf())) {
			return
		}
		// 等待期间的信号并入这一轮：push 读的是最新状态。之后再来的会触发下一轮。
		for _, ch := range []<-chan struct{}{sig, cs.kick} {
			select {
			case <-ch:
			default:
			}
		}
		cs.push()
	}
}

// sleep 等待 d，期间停止则返回 false。
func (cs *cardSync) sleep(d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-cs.quit:
		return false
	}
}

// push 用最新快照更新该房间所有绑定群的活跃卡片。
func (cs *cardSync) push() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	chats, err := cs.bot.st.ListLarkChatsForRoom(ctx, cs.roomID)
	if err != nil {
		cs.bot.log.Error("list lark chats", "room", cs.roomID, "err", err)
		return
	}
	for _, chat := range chats {
		cs.patchChat(chat.ChatID)
	}
}

// patchChat 把当前卡片写入该群的活跃卡片，可重试的失败按退避重试。
// 每次都重新取最新状态；退避等待可随关停取消。
func (cs *cardSync) patchChat(chatID string) {
	backoffs := cs.cfg.RetryBackoffs
	if len(backoffs) == 0 {
		backoffs = DefaultBackoffs()
	}
	for attempt := 0; ; attempt++ {
		err := cs.writeCard(chatID)
		if err == nil {
			return
		}
		if !IsRetryableErr(err) {
			cs.bot.log.Error("update card failed", "chat", chatIDSafe(chatID), "err", err)
			return
		}
		if attempt >= len(backoffs) {
			cs.bot.log.Error("update card retries exhausted", "chat", chatIDSafe(chatID), "attempts", attempt+1)
			return
		}
		if !cs.sleep(backoffs[attempt]) {
			return
		}
	}
}

// writeCard 更新该群的活跃卡片一次；没有活跃卡片而正在播放时新发一张。
func (cs *cardSync) writeCard(chatID string) error {
	defer cs.bot.syncer.lockChat(chatID)()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 拿到锁后再读记录：等锁的时候可能已经有人发了新卡片，或者换绑了房间。
	chat, err := cs.bot.st.GetLarkChat(ctx, chatID)
	if err != nil {
		return err
	}
	if chat == nil || chat.RoomID != cs.roomID {
		return nil
	}
	card, sig, err := cs.bot.buildControlCardFor(ctx, chatID, cs.roomID)
	if err != nil {
		return err
	}
	if sig == cs.sigOf(chatID) {
		return nil // 内容没变，或者这个内容的卡片刚被人撤回
	}
	if chat.CardMessageID == "" {
		if cardIsIdle(card) {
			return nil // 空闲时不主动发卡，等开播或有人 @
		}
		id, err := cs.bot.client.SendCard(withPreSanitized(ctx), chatID, card)
		if err != nil {
			// 发送失败不重试：超时的那次可能已经发出，重试会多出一张卡。
			cs.bot.log.Error("send control card", "chat", chatIDSafe(chatID), "err", err)
			return nil
		}
		cs.setState(chatID, sig, time.Now())
		return cs.bot.st.UpdateLarkCardMessage(context.Background(), chatID, id)
	}
	err = cs.bot.client.PatchCard(withPreSanitized(ctx), chat.CardMessageID, card)
	switch {
	case err == nil:
		cs.setState(chatID, sig, time.Now())
	case errors.Is(err, ErrCardMessageGone):
		// 卡片被撤回：不马上补发同样的内容，等下次有变化再发新卡。
		cs.setState(chatID, sig, time.Now())
		return cs.bot.st.UpdateLarkCardMessage(context.Background(), chatID, "")
	}
	return err
}

// cardIsIdle 判断卡片是否空闲态（空闲时无活跃卡片不凭空新建，等开播再建）。
func cardIsIdle(card map[string]any) bool {
	h, _ := card["header"].(map[string]any)
	if h == nil {
		return false
	}
	title, _ := h["title"].(map[string]any)
	if title == nil {
		return false
	}
	content, _ := title["content"].(string)
	return strings.HasPrefix(content, "等待点歌 · ")
}

// chatIDSafe 日志里只留前缀，避免完整 chat_id 进日志。
func chatIDSafe(chatID string) string {
	if len(chatID) > 10 {
		return chatID[:10] + "…"
	}
	return chatID
}

var errRoomNotFound = errors.New("房间不存在")

func sanitizeSnapshotForLark(ctx context.Context, chk filter.Checker, snap server.Snapshot) server.Snapshot {
	if chk == nil || !chk.Enabled() {
		return snap
	}
	safe := func(s string) string { return filter.SanitizeText(ctx, chk, "lark_outbound", s) }
	snap.Name = safe(snap.Name)
	memberIDs := make(map[string]struct{}, len(snap.Members))
	if len(snap.Members) > 0 {
		ms := make([]domain.Member, len(snap.Members))
		for i, m := range snap.Members {
			memberIDs[m.UserID] = struct{}{}
			m.Name = safe(m.Name)
			ms[i] = m
		}
		snap.Members = ms
	}
	sanitizeEntry := func(e *domain.Entry) *domain.Entry {
		if e == nil {
			return nil
		}
		cp := *e
		cp.Track.Title = safe(cp.Track.Title)
		cp.Track.Artist = safe(cp.Track.Artist)
		if cp.RequestedBy != "" {
			if _, ok := memberIDs[cp.RequestedBy]; !ok {
				cp.RequestedBy = safe(cp.RequestedBy)
			}
		}
		if cp.OnBehalfOf != "" {
			if _, ok := memberIDs[cp.OnBehalfOf]; !ok {
				cp.OnBehalfOf = safe(cp.OnBehalfOf)
			}
		}
		return &cp
	}
	if snap.Playback.Entry != nil {
		snap.Playback.Entry = sanitizeEntry(snap.Playback.Entry)
	}
	if len(snap.Queue) > 0 {
		q := make([]*domain.Entry, len(snap.Queue))
		for i, e := range snap.Queue {
			q[i] = sanitizeEntry(e)
		}
		snap.Queue = q
	}
	return snap
}
