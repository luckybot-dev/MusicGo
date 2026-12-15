// Package server 是运行时层：每房间一个 actor 串行处理所有变更；
// 每次变更在一个事务里持久化状态与事件，然后非阻塞地广播给订阅者。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

type Config struct {
	DBPath         string
	YouTubeAPIKey  string
	YTBaseURL      string
	YTSearchPerMin int            // 每用户每分钟 YouTube 搜索次数，默认 10
	EventKeep      int            // 每房间保留的事件数，默认 2000
	PruneEvery     int            // 每隔多少 revision 清理一次事件/幂等表（默认 512）
	SourceURL      string         // 项目源码地址（AGPL 13 条；MUSICGO_URL，未配置为空）
	Filter         filter.Checker // 内容拦截器；nil 时默认 NopChecker
}

// Op 在房间 actor 里串行执行。返回的事件将被持久化并广播；返回错误则什么都不发生。
type Op func(r *domain.Room, live Live) ([]domain.Event, error)

// Live 是房间 actor 的运行时信息（presence 等，不入库）。
type Live interface {
	OnlineUsers() []string // 去重排序后的在线用户
	OnlineHumans() int     // 在线收听 human 数（投票门槛的分母）
}

type Runtime struct {
	cfg    Config
	store  *store.Store
	clock  domain.Clock
	reg    *source.Registry
	logger *slog.Logger

	mu    sync.Mutex
	rooms map[string]*room

	hookMu          sync.RWMutex
	playbackStarted func(roomID string, current, next *domain.Track)
	checker         filter.Checker
}

func New(cfg Config, st *store.Store, clock domain.Clock, reg *source.Registry, logger *slog.Logger) (*Runtime, error) {
	if cfg.EventKeep <= 0 {
		cfg.EventKeep = 2000
	}
	if cfg.PruneEvery <= 0 {
		cfg.PruneEvery = 512
	}
	chk := cfg.Filter
	if chk == nil {
		chk = filter.NopChecker{}
	}
	if reg != nil && chk.Enabled() {
		reg.SetFilter(chk)
	}
	rt := &Runtime{cfg: cfg, store: st, clock: clock, reg: reg, logger: logger, rooms: map[string]*room{}, checker: chk}
	ctx := context.Background()
	rooms, err := st.AllRooms(ctx)
	if err != nil {
		return nil, fmt.Errorf("加载房间: %w", err)
	}
	userNames, err := st.AllUserNames(ctx)
	if err != nil {
		logger.Warn("load user names on startup", "err", err)
	}
	userKinds, err := st.AllUserKinds(ctx)
	if err != nil {
		logger.Warn("load user kinds on startup", "err", err)
	}
	for _, r := range rooms {
		aligned, sanitized := rt.prepareLoadedRoom(ctx, r, userNames)
		// 成员身份同样以 users 表为准；只升 revision 不写事件，让断线重连的网页回退到完整快照
		kindAligned := false
		for _, m := range r.Members {
			if k := userKinds[m.UserID]; k != "" && k != m.Kind {
				m.Kind = k
				kindAligned = true
			}
		}
		if kindAligned {
			r.Revision++
			aligned = true
		}
		if !sanitized && chk.Enabled() && rt.hasBlockedStoredEvents(ctx, r.ID) {
			sanitized = true
		}
		if sanitized {
			oldRev := r.Revision
			// 递增 revision 且不写事件行，制造连续性断口并清空旧事件，
			// 使携带任意旧 last_revision 重连的 WebSocket 客户端强制回退完整快照，不重放旧违规事件；
			// Notifier.RestoreAll 以新 revision 初始化游标，不会向飞书群补发通知。
			r.Revision++
			if err := st.SaveRoomStateAndPurgeEvents(ctx, r, oldRev); err != nil {
				logger.Warn("persist startup room sanitize and purge events", "room", r.ID, "err", err)
			}
		} else if aligned {
			if err := st.SaveRoomState(ctx, r); err != nil {
				logger.Warn("persist startup room name align", "room", r.ID, "err", err)
			}
		}
		if err := st.BackfillRoomHistory(ctx, r); err != nil {
			logger.Warn("backfill room play history", "room", r.ID, "err", err)
		}
		rm := rt.spawn(r)
		rm.schedule()
	}
	// R2：启动时清理上次进程崩溃遗留的 NULL 幂等占位（>5 分钟的 in-flight 必为残留）
	if err := st.DeleteStaleIdempotencyClaims(context.Background(), 5*time.Minute); err != nil {
		logger.Warn("clean stale idempotency claims", "err", err)
	}
	logger.Info("runtime ready", "rooms", len(rooms))
	return rt, nil
}

func (rt *Runtime) Store() *store.Store       { return rt.store }
func (rt *Runtime) Clock() domain.Clock       { return rt.clock }
func (rt *Runtime) Sources() *source.Registry { return rt.reg }
func (rt *Runtime) EventKeep() int            { return rt.cfg.EventKeep }

// SourceURL 返回项目源码地址（AGPL 13 条暴露用；未配置为空）。
func (rt *Runtime) SourceURL() string { return rt.cfg.SourceURL }

// Filter 返回当前生效的内容拦截器（永不为 nil）。
func (rt *Runtime) Filter() filter.Checker {
	rt.hookMu.RLock()
	c := rt.checker
	rt.hookMu.RUnlock()
	if c == nil {
		return filter.NopChecker{}
	}
	return c
}

// SetFilter 设置内容拦截器，并同步绑定到音源注册表。
func (rt *Runtime) SetFilter(c filter.Checker) {
	if c == nil {
		c = filter.NopChecker{}
	}
	rt.hookMu.Lock()
	rt.checker = c
	rt.hookMu.Unlock()
	if rt.reg != nil {
		rt.reg.SetFilter(c)
	}
}

// CheckText 使用当前内容拦截器检查一组文本。
func (rt *Runtime) CheckText(ctx context.Context, entry string, texts ...string) bool {
	return rt.Filter().Check(ctx, entry, texts...)
}

// CheckTrack 使用当前内容拦截器检查曲目元数据（标题与歌手）。
func (rt *Runtime) CheckTrack(ctx context.Context, entry string, t domain.Track) bool {
	return rt.Filter().Check(ctx, entry, t.Title, t.Artist)
}

// SetPlaybackStarted registers a hook called, off the room actor, whenever
// a track starts playing. It gets the track that started and the next in
// the queue, if any, so lyrics can be fetched before they are asked for.
func (rt *Runtime) SetPlaybackStarted(fn func(roomID string, current, next *domain.Track)) {
	rt.hookMu.Lock()
	rt.playbackStarted = fn
	rt.hookMu.Unlock()
}
func (rt *Runtime) Close() {
	rt.mu.Lock()
	rooms := make([]*room, 0, len(rt.rooms))
	for _, rm := range rt.rooms {
		rooms = append(rooms, rm)
	}
	rt.mu.Unlock()
	for _, rm := range rooms {
		rm.stop()
	}
}

// ---- 房间 actor ----

type Subscriber struct {
	ch   chan []byte
	room string
	user string
}

func (s *Subscriber) Events() <-chan []byte { return s.ch }

type room struct {
	rt          *Runtime
	id          string
	cmd         chan func()
	quit        chan struct{}
	state       *domain.Room // 仅 actor goroutine 读写
	subs        map[*Subscriber]struct{}
	online      map[string]int             // userID → 连接数
	watchers    map[chan struct{}]struct{} // 变更信号订阅者（卡片同步器等）
	timer       *time.Timer
	nextAt      time.Time
	timerActive bool
}

func (rt *Runtime) spawn(r *domain.Room) *room {
	rm := &room{
		rt:       rt,
		id:       r.ID,
		cmd:      make(chan func(), 1024),
		quit:     make(chan struct{}),
		state:    r,
		subs:     map[*Subscriber]struct{}{},
		online:   map[string]int{},
		watchers: map[chan struct{}]struct{}{},
	}
	rt.mu.Lock()
	rt.rooms[r.ID] = rm
	rt.mu.Unlock()
	go rm.run()
	return rm
}

func (rm *room) run() {
	for {
		select {
		case f := <-rm.cmd:
			f()
		case <-rm.quit:
			// 关停前排空已入队的命令，避免调用方在 <-done 上永久阻塞
			for {
				select {
				case f := <-rm.cmd:
					f()
				default:
					return
				}
			}
		}
	}
}

func (rm *room) stop() {
	select {
	case <-rm.quit:
		return
	default:
	}
	close(rm.quit)
	rm.rt.mu.Lock()
	delete(rm.rt.rooms, rm.id)
	rm.rt.mu.Unlock()
}

// live 实现 Live 接口（在 actor goroutine 内调用）。
type liveInfo struct{ rm *room }

func (l *liveInfo) OnlineUsers() []string {
	out := make([]string, 0, len(l.rm.online))
	for u, n := range l.rm.online {
		if n > 0 {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out
}

func (l *liveInfo) OnlineHumans() int {
	n := 0
	for u, c := range l.rm.online {
		if c <= 0 {
			continue
		}
		if m := l.rm.state.Member(u); m != nil && m.Kind == domain.KindHuman {
			n++
		}
	}
	return n
}

func (rm *room) live() Live { return &liveInfo{rm: rm} }

func (rt *Runtime) getRoom(id string) (*room, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rm, ok := rt.rooms[id]; ok {
		return rm, nil
	}
	return nil, domain.Errf(domain.CodeNotFound, "房间不存在")
}

// Mutate 把一次变更投递到房间 actor，串行执行、持久化、广播。
func (rt *Runtime) Mutate(roomID string, op Op) error {
	rm, err := rt.getRoom(roomID)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	f := func() {
		events, err := op(rm.state, rm.live())
		if err != nil {
			done <- err
			return
		}
		if err := rm.apply(events); err != nil {
			done <- err
			return
		}
		rm.schedule()
		done <- nil
	}
	select {
	case rm.cmd <- f:
	case <-rm.quit:
		return domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
	select {
	case err := <-done:
		return err
	case <-rm.quit:
		// 关停竞态：发送成功但 actor 正在退出（run 会排空命令，这里直接快速失败）
		return domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
}

// Read 在房间 actor 里读取状态（保证与事件流一致的快照）。
func (rt *Runtime) Read(roomID string, op func(r *domain.Room, live Live)) error {
	return rt.Mutate(roomID, func(r *domain.Room, live Live) ([]domain.Event, error) {
		op(r, live)
		return nil, nil
	})
}

// commit 持久化（状态 + 事件同一事务）并广播。仅在 actor goroutine 调用。
func (rm *room) commit(events []domain.Event) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rm.rt.store.SaveRoom(ctx, rm.state, events); err != nil {
		return err
	}
	for _, ev := range events {
		payload := map[string]any{"type": ev.Type}
		for k, v := range ev.Payload {
			payload[k] = v
		}
		msg, err := json.Marshal(map[string]any{
			"type": "event", "revision": ev.Revision, "payload": payload,
		})
		if err != nil {
			continue
		}
		rm.broadcast(msg)
	}
	rm.notifyWatchers()
	if rm.state.Revision%int64(rm.rt.cfg.PruneEvery) == 0 {
		roomID := rm.id
		// 清理用独立 ctx：不能复用上面 defer cancel 的 ctx
		go func() {
			pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer pcancel()
			if err := rm.rt.store.PruneEvents(pctx, rm.rt.cfg.EventKeep); err != nil {
				rm.rt.logger.Error("prune events", "err", err)
			}
			if err := rm.rt.store.PruneIdempotency(pctx, 24*time.Hour); err != nil {
				rm.rt.logger.Error("prune idempotency", "err", err)
			}
			// 清理飞书事件去重表与卡死的幂等占位（NULL status > 5 分钟视为进程残留）
			if err := rm.rt.store.PruneLarkEvents(pctx, 24*time.Hour); err != nil {
				rm.rt.logger.Error("prune lark events", "err", err)
			}
			if err := rm.rt.store.DeleteStaleIdempotencyClaims(pctx, 5*time.Minute); err != nil {
				rm.rt.logger.Error("clean stale idempotency claims", "err", err)
			}
			if err := rm.rt.store.PruneRoomPlayHistory(pctx, roomID, store.MaxRoomPlayHistory); err != nil {
				rm.rt.logger.Error("prune room play history", "room", roomID, "err", err)
			}
		}()
	}
	return nil
}

// apply 提交一批事件；持久化失败时回滚内存状态，保证状态与磁盘不脱节。
func (rm *room) apply(events []domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	backup, berr := json.Marshal(rm.state)
	if err := rm.commit(events); err != nil {
		if berr == nil {
			var restored domain.Room
			if uerr := json.Unmarshal(backup, &restored); uerr == nil {
				rm.state = &restored
			}
		}
		rm.rt.logger.Error("commit failed; in-memory state rolled back", "room", rm.id, "err", err)
		return err
	}
	rm.rt.afterEvents(rm.id, events, rm.state)
	return nil
}

// afterEvents runs the playback hook when a track started. The hook runs in
// its own goroutine so a slow listener can't hold the room actor.
func (rt *Runtime) afterEvents(roomID string, events []domain.Event, state *domain.Room) {
	started := false
	for _, ev := range events {
		if ev.Type == "playback_started" {
			started = true
			break
		}
	}
	if !started || state.Current == nil {
		return
	}
	rt.hookMu.RLock()
	fn := rt.playbackStarted
	rt.hookMu.RUnlock()
	if fn == nil {
		return
	}
	cur := state.Current.Track
	var next *domain.Track
	if len(state.Queue) > 0 {
		t := state.Queue[0].Track
		next = &t
	}
	go fn(roomID, &cur, next)
}

// broadcast 非阻塞推送；慢客户端（缓冲满）直接断开连接，由客户端重连续传。
func (rm *room) broadcast(msg []byte) {
	for sub := range rm.subs {
		select {
		case sub.ch <- msg:
		default:
			// 慢客户端：关闭其通道，WS 层会断开连接并触发重连/续传
			rm.detach(sub)
		}
	}
}

func (rm *room) detach(sub *Subscriber) {
	if _, ok := rm.subs[sub]; !ok {
		return
	}
	delete(rm.subs, sub)
	rm.online[sub.user]--
	flip := rm.online[sub.user] <= 0
	if rm.online[sub.user] <= 0 {
		delete(rm.online, sub.user)
	}
	close(sub.ch)
	if flip {
		rm.apply(rm.state.PresenceChanged(rm.live().OnlineUsers(), rm.live().OnlineHumans(), rm.rt.clock.Now()))
	}
	rm.schedule()
}

// schedule 计算并设置下一次自动切歌的 timer。tick 触发后 timerActive=false，
// 即使到点时刻未变也会重新挂上（防死锁）。
func (rm *room) schedule() {
	at, ok := rm.state.NextWakeAt()
	if !ok {
		if rm.timer != nil {
			rm.timer.Stop()
			rm.timer = nil
			rm.timerActive = false
		}
		rm.nextAt = time.Time{}
		return
	}
	if rm.timerActive && at.Equal(rm.nextAt) {
		return // 已挂且目标时刻未变
	}
	if rm.timer != nil {
		rm.timer.Stop()
	}
	rm.nextAt = at
	delay := time.Until(at)
	if delay < 0 {
		delay = 0
	}
	rm.timerActive = true
	rm.timer = time.AfterFunc(delay, func() { rm.tick() })
}

func (rm *room) tick() {
	f := func() {
		rm.timerActive = false // 本 timer 已触发；若没切歌，schedule 会重新挂
		events := rm.state.Tick(rm.rt.clock.Now())
		rm.apply(events)
		rm.schedule()
	}
	select {
	case rm.cmd <- f:
	case <-rm.quit:
	default:
		// 通道满：稍后重试
		time.AfterFunc(100*time.Millisecond, func() { rm.tick() })
	}
}

// ---- WebSocket 订阅与 presence ----

type Attachment struct {
	Sub      *Subscriber
	Revision int64 // attach 完成后的房间 revision（含 presence 事件）
}

// Attach 订阅房间事件：注册订阅者、计入在线、必要时发 presence 事件。
func (rt *Runtime) Attach(roomID, userID string) (*Attachment, error) {
	rm, err := rt.getRoom(roomID)
	if err != nil {
		return nil, err
	}
	type res struct {
		att *Attachment
		err error
	}
	done := make(chan res, 1)
	f := func() {
		if m := rm.state.Member(userID); m == nil {
			done <- res{nil, domain.Errf(domain.CodeForbidden, "不是房间成员，请先加入房间")}
			return
		}
		sub := &Subscriber{ch: make(chan []byte, 256), room: roomID, user: userID}
		rm.subs[sub] = struct{}{}
		wasOffline := rm.online[userID] == 0
		rm.online[userID]++
		if wasOffline {
			rm.apply(rm.state.PresenceChanged(rm.live().OnlineUsers(), rm.live().OnlineHumans(), rt.clock.Now()))
		}
		rm.schedule()
		done <- res{&Attachment{Sub: sub, Revision: rm.state.Revision}, nil}
	}
	select {
	case rm.cmd <- f:
	case <-rm.quit:
		return nil, domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
	select {
	case r := <-done:
		return r.att, r.err
	case <-rm.quit:
		return nil, domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
}

// Detach 取消订阅并移除在线（幂等）。
func (rt *Runtime) Detach(roomID string, sub *Subscriber) {
	rm, err := rt.getRoom(roomID)
	if err != nil {
		return
	}
	f := func() { rm.detach(sub) }
	select {
	case rm.cmd <- f:
	case <-rm.quit:
	}
}

// DetachUser 断开某用户在该房间的全部订阅（踢人时用，避免被踢者继续收到事件）。
func (rt *Runtime) DetachUser(roomID, userID string) {
	rm, err := rt.getRoom(roomID)
	if err != nil {
		return
	}
	f := func() {
		for sub := range rm.subs {
			if sub.user == userID {
				rm.detach(sub)
			}
		}
	}
	select {
	case rm.cmd <- f:
	case <-rm.quit:
	}
}

// notifyWatchers 非阻塞通知信号订阅者（满则丢弃：订阅者醒来会拉最新状态，天然合并）。
func (rm *room) notifyWatchers() {
	for ch := range rm.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// WatchRoom 订阅房间变更信号（去抖由订阅者自己做）。
// 同步注册：返回信号通道、取消函数与注册时刻的房间 revision——
// revision 之后的提交才会触发信号；订阅者以该值作起始游标可做到不丢不重
// （注册前的事件本来就不该通知，注册后的事件必然有信号）。
func (rt *Runtime) WatchRoom(roomID string) (<-chan struct{}, func(), int64, error) {
	rm, err := rt.getRoom(roomID)
	if err != nil {
		return nil, nil, 0, err
	}
	ch := make(chan struct{}, 1)
	var rev int64
	done := make(chan struct{})
	f := func() {
		rm.watchers[ch] = struct{}{}
		rev = rm.state.Revision
		close(done)
	}
	select {
	case rm.cmd <- f:
	case <-rm.quit:
		return nil, nil, 0, domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
	select {
	case <-done:
	case <-rm.quit:
		return nil, nil, 0, domain.Errf(domain.CodeNotFound, "房间已关闭")
	}
	cancel := func() {
		g := func() { delete(rm.watchers, ch) }
		select {
		case rm.cmd <- g:
		case <-rm.quit:
		default:
		}
	}
	return ch, cancel, rev, nil
}

// SyncUserName 把用户显示名同步到其所在的全部已加载房间（成员表改名，
// 发 member_name_changed 事件并持久化）。通知/卡片/队列/网页的后续渲染即用新名。
func (rt *Runtime) SyncUserName(userID, name string) {
	if rt.CheckText(context.Background(), "username", name) {
		name = filter.Placeholder
	}
	rt.mutateAllRooms(func(r *domain.Room, _ Live) []domain.Event {
		return r.RenameMember(userID, name, rt.clock.Now())
	})
}

// SyncUserKind 把更正后的用户身份同步到其所在的全部已加载房间
// （点歌上限、投票计票、AI 标记随之改变），发 member_kind_changed 事件并持久化。
// 在线真人数随身份变化，所以其在线时同时重算投票门槛（presence_changed）。
func (rt *Runtime) SyncUserKind(userID, kind string) {
	rt.mutateAllRooms(func(r *domain.Room, live Live) []domain.Event {
		evs := r.SetMemberKind(userID, kind, rt.clock.Now())
		if len(evs) > 0 && slices.Contains(live.OnlineUsers(), userID) {
			evs = append(evs, r.PresenceChanged(live.OnlineUsers(), live.OnlineHumans(), rt.clock.Now())...)
		}
		return evs
	})
}

// mutateAllRooms 对全部已加载房间依次执行 f。
func (rt *Runtime) mutateAllRooms(f func(r *domain.Room, live Live) []domain.Event) {
	rt.mu.Lock()
	ids := make([]string, 0, len(rt.rooms))
	for id := range rt.rooms {
		ids = append(ids, id)
	}
	rt.mu.Unlock()
	for _, id := range ids {
		if err := rt.Mutate(id, func(r *domain.Room, live Live) ([]domain.Event, error) {
			return f(r, live), nil
		}); err != nil {
			rt.logger.Warn("sync user to room", "room", id, "err", err)
		}
	}
}

// prepareLoadedRoom 在启动加载房间（spawn 与 schedule 之前）执行两项静默整理：
//  1. 以 users 表对齐房间成员名（返回 aligned）；
//  2. 若内容拦截已开启，清理命中词表的房间名、成员名、待播队列、当前播放与历史记录，
//     当前曲目命中时直接跳过并推进到下一首合规曲目（不写历史、不发事件、不向飞书补发通知，返回 sanitized）。
func (rt *Runtime) prepareLoadedRoom(ctx context.Context, r *domain.Room, userNames map[string]string) (aligned bool, sanitized bool) {
	chk := rt.Filter()
	enabled := chk != nil && chk.Enabled()

	// 1. 对齐成员名并执行用户名拦截检查：先计算最终目标名，仅与当前 m.Name 不同时才更新并标记，
	//    避免 users 表仍留旧违规名时后续每次重启都重复触发 sanitized 与清事件。
	for _, m := range r.Members {
		target := m.Name
		fromUsers := false
		if n, ok := userNames[m.UserID]; ok && n != "" {
			target = n
			fromUsers = true
		}
		blocked := enabled && chk.Check(ctx, "startup_username", target)
		if blocked {
			target = filter.Placeholder
		}
		if target != m.Name {
			m.Name = target
			if blocked {
				sanitized = true
			} else if fromUsers {
				aligned = true
			}
		}
	}
	if !enabled {
		return aligned, false
	}

	// 2. 房间名检查
	if chk.Check(ctx, "startup_room_name", r.Name) || chk.Check(ctx, "startup_room_name", r.Settings.Name) {
		if r.Name != filter.Placeholder || r.Settings.Name != filter.Placeholder {
			r.Name = filter.Placeholder
			r.Settings.Name = filter.Placeholder
			sanitized = true
		}
	}

	isOnBehalfBlocked := func(entry, behalf string) bool {
		if behalf == "" {
			return false
		}
		if chk.Check(ctx, entry, behalf) {
			return true
		}
		if resolved, ok := userNames[behalf]; ok && resolved != "" {
			if chk.Check(ctx, entry, resolved) {
				return true
			}
		}
		return false
	}
	isEntryBlocked := func(trackEntry, behalfEntry string, e *domain.Entry) bool {
		if e == nil {
			return false
		}
		if chk.Check(ctx, trackEntry, e.Track.Title, e.Track.Artist) {
			return true
		}
		return isOnBehalfBlocked(behalfEntry, e.OnBehalfOf)
	}

	// 3. 清理待播队列中的命中条目
	if len(r.Queue) > 0 {
		cleanQ := make([]*domain.Entry, 0, len(r.Queue))
		for _, e := range r.Queue {
			if isEntryBlocked("startup_queue", "startup_on_behalf_of", e) {
				sanitized = true
				continue
			}
			cleanQ = append(cleanQ, e)
		}
		if len(cleanQ) != len(r.Queue) {
			r.Queue = cleanQ
		}
	}

	// 4. 若当前播放曲目命中：直接跳过（不入历史、不发通知），推进到下一首合规曲目或空闲
	if r.Current != nil && isEntryBlocked("startup_current", "startup_on_behalf_of", r.Current) {
		sanitized = true
		r.Votes = map[string]string{}
		if len(r.Queue) > 0 {
			next := r.Queue[0]
			r.Queue = r.Queue[1:]
			now := rt.clock.Now()
			r.Current = next
			r.Status = domain.StatusPlaying
			r.BasePosition = 0
			r.BaseAt = now
			r.StartedAt = now
		} else {
			r.Current = nil
			r.Status = domain.StatusIdle
			r.BasePosition = 0
			r.BaseAt = time.Time{}
			r.StartedAt = time.Time{}
		}
	}

	// 5. 清理历史记录中的命中曲目与代点人（用独立 histChanged 标记写回，覆盖仅 OnBehalfOf 脱敏但长度不变的场景）
	if len(r.History) > 0 {
		cleanHist := make([]domain.HistoryItem, 0, len(r.History))
		histChanged := false
		for _, h := range r.History {
			if chk.Check(ctx, "startup_history", h.Track.Title, h.Track.Artist) {
				sanitized = true
				histChanged = true
				continue
			}
			if isOnBehalfBlocked("startup_history", h.OnBehalfOf) && h.OnBehalfOf != filter.Placeholder {
				h.OnBehalfOf = filter.Placeholder
				sanitized = true
				histChanged = true
			}
			cleanHist = append(cleanHist, h)
		}
		if histChanged {
			r.History = cleanHist
		}
	}

	return aligned, sanitized
}

// hasBlockedStoredEvents 分页扫描该房间全部持久化历史事件，检查是否残留命中词表的外部文本
// （如重启前点播后撤回或改名，包括 Prune 窗口之间超出 EventKeep 的尾部最新事件）。
func (rt *Runtime) hasBlockedStoredEvents(ctx context.Context, roomID string) bool {
	chk := rt.Filter()
	if chk == nil || !chk.Enabled() {
		return false
	}
	batchSize := rt.cfg.EventKeep
	if batchSize <= 0 {
		batchSize = 512
	}
	after := int64(0)
	for {
		evs, err := rt.store.EventsAfter(ctx, roomID, after, batchSize)
		if err != nil || len(evs) == 0 {
			return false
		}
		for _, ev := range evs {
			if payloadHasBlockedText(ctx, chk, ev.Payload) {
				return true
			}
		}
		if len(evs) < batchSize {
			return false
		}
		after = evs[len(evs)-1].Revision
	}
}

var eventTextKeys = map[string]bool{
	"name": true, "title": true, "artist": true, "on_behalf_of": true,
}

func payloadHasBlockedText(ctx context.Context, chk filter.Checker, m map[string]any) bool {
	for k, v := range m {
		switch val := v.(type) {
		case string:
			if eventTextKeys[k] && val != "" && chk.Check(ctx, "startup_events", val) {
				return true
			}
		case map[string]any:
			if payloadHasBlockedText(ctx, chk, val) {
				return true
			}
		}
	}
	return false
}

// CreateRoom 创建房间并启动 actor。
func (rt *Runtime) CreateRoom(actor domain.Actor, name string) (*domain.Room, error) {
	if rt.CheckText(context.Background(), "room_name", name) {
		return nil, domain.ErrContentBlocked()
	}
	if rt.CheckText(context.Background(), "username", actor.Name) {
		return nil, domain.ErrContentBlocked()
	}
	id := domain.NewID("r_")
	r, ev, err := domain.CreateRoom(actor, id, name, rt.clock.Now())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.store.CreateRoom(ctx, r, ev); err != nil {
		return nil, err
	}
	rt.spawn(r)
	return r, nil
}

// ListRoomsFor 列出某用户所在的房间（用于 GET /v1/rooms，直接读库即可）。
func (rt *Runtime) ListRoomsFor(userID string) ([]map[string]any, error) {
	rooms, err := rt.store.AllRooms(context.Background())
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, r := range rooms {
		m := r.Member(userID)
		if m == nil {
			continue
		}
		out = append(out, map[string]any{
			"id": r.ID, "name": r.Name, "revision": r.Revision,
			"role": m.Role, "kind": m.Kind,
			"playback_status":  r.Status,
			"current_entry_id": r.CurrentID(),
		})
	}
	return out, nil
}
