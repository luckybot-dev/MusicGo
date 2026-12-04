package domain

import (
	"time"
)

// fairInsertIndex 计算 fair（轮转）模式下新条目的插入下标。
//
// 定义：条目 E 的轮次 m(E) = 它是其点歌人 pending 条目中的第几个（1 起）。
// 用户 U 再点一首成为其第 n+1 首（n = U 当前 pending 数）。插入位置 = 队列中
// 最后一个满足 [m(E) < n+1，或（m(E) = n+1 且 turn(owner(E)) < turn(U)）] 的条目之后；
// turn(X) = X 的第一首 pending 歌在队列中的位置（没有则为 +∞）。
// 直观含义：各用户的第 1 首先轮流播完，再第 2 首……同一轮内按各自第一首的先后。
// 人工调整（move）后的顺序不会被后续点歌移动——本函数只决定新条目的落点。
func fairInsertIndex(q []*Entry, userID string) int {
	n := 0
	for _, e := range q {
		if e.RequestedBy == userID {
			n++
		}
	}
	target := n + 1 // 新条目是 U 的第几首

	firstPos := map[string]int{} // 用户 → 第一首 pending 的下标
	ordinal := make([]int, len(q))
	cnt := map[string]int{}
	for i, e := range q {
		cnt[e.RequestedBy]++
		ordinal[i] = cnt[e.RequestedBy]
		if _, ok := firstPos[e.RequestedBy]; !ok {
			firstPos[e.RequestedBy] = i
		}
	}
	myTurn, ok := firstPos[userID]
	if !ok {
		myTurn = int(^uint(0) >> 1) // +∞：新加入者排在所有已有点歌用户的第一轮之后
	}

	insertAfter := -1
	for i := range q {
		if ordinal[i] < target || (ordinal[i] == target && firstPos[q[i].RequestedBy] < myTurn) {
			insertAfter = i
		}
	}
	return insertAfter + 1
}

func (r *Room) pendingCount(userID string) int {
	n := 0
	for _, e := range r.Queue {
		if e.RequestedBy == userID {
			n++
		}
	}
	return n
}

// pendingLimit 返回该用户在本房间的 pending 上限；-1 表示不受限
// （owner/admin 中的 human 不受限；agent 即使是 admin 也受限——agent 无特权）。
func (r *Room) pendingLimit(a Actor) int {
	if a.Kind == KindHuman && a.IsAdmin() {
		return -1
	}
	if a.Kind == KindHuman {
		return r.Settings.MaxPendingHuman
	}
	return r.Settings.MaxPendingAgent
}

// Enqueue 点歌。空闲房间立即开播。同一 (source, source_id) 已 pending 时拒绝。
func (r *Room) Enqueue(a Actor, track Track, onBehalfOf string, now time.Time) (*Entry, []Event, error) {
	if a.Role == "" {
		return nil, nil, Errf(CodeForbidden, "不是房间成员")
	}
	if err := ValidateTrack(track); err != nil {
		return nil, nil, err
	}
	// 同一首歌已在 pending 队列：拒绝重复点，返回已有条目（不会新增歌曲，先于上限检查）
	for _, e := range r.Queue {
		if e.Track.SameAs(track) {
			return nil, nil, ErrDetails(CodeDuplicateTrack, "这首歌已在队列中", map[string]any{"existing_entry": e})
		}
	}
	limit := r.pendingLimit(a)
	if limit >= 0 && r.pendingCount(a.UserID) >= limit {
		return nil, nil, ErrDetails(CodeQueueLimitExceeded, "点歌数量达到上限", map[string]any{"limit": limit})
	}
	entry := &Entry{
		ID:          NewID("e_"),
		Track:       track,
		RequestedBy: a.UserID,
		OnBehalfOf:  onBehalfOf,
		QueuedAt:    now,
	}
	pos := len(r.Queue)
	if r.Settings.OrderMode == OrderFair {
		pos = fairInsertIndex(r.Queue, a.UserID)
	}
	r.Queue = append(r.Queue, nil)
	copy(r.Queue[pos+1:], r.Queue[pos:])
	r.Queue[pos] = entry

	evts := []Event{r.emit("track_enqueued", map[string]any{"entry": r.trackJSON(entry)}, now)}
	if r.Current == nil {
		evts = append(evts, r.startNext(now)...)
	}
	return entry, evts, nil
}

// Retract 撤回尚未播放的条目。正在播放的条目不能撤回（返回 stale_entry，请用切歌）。
func (r *Room) Retract(a Actor, entryID string, now time.Time) ([]Event, error) {
	idx := -1
	for i, e := range r.Queue {
		if e.ID == entryID {
			idx = i
			break
		}
	}
	if idx < 0 {
		if r.Current != nil && r.Current.ID == entryID {
			return nil, Errf(CodeStaleEntry, "该条目正在播放，不能撤回，请用切歌")
		}
		return nil, Errf(CodeNotFound, "条目不存在")
	}
	e := r.Queue[idx]
	if !a.IsAdmin() && e.RequestedBy != a.UserID {
		return nil, Errf(CodeForbidden, "只能撤回自己点的歌")
	}
	r.Queue = append(r.Queue[:idx], r.Queue[idx+1:]...)
	return []Event{r.emit("entry_retracted", map[string]any{
		"entry_id": entryID, "by": a.UserID, "reason": "retract", "track": e.Track,
	}, now)}, nil
}

// MoveEntry 人工调整顺序（owner/admin）。position 是 pending 队列的新下标。
func (r *Room) MoveEntry(a Actor, entryID string, position int, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以调整顺序")
	}
	idx := -1
	for i, e := range r.Queue {
		if e.ID == entryID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, Errf(CodeNotFound, "条目不存在")
	}
	if position < 0 {
		position = 0
	}
	if position > len(r.Queue)-1 {
		position = len(r.Queue) - 1
	}
	if position == idx {
		return nil, nil // 无变化
	}
	e := r.Queue[idx]
	r.Queue = append(r.Queue[:idx], r.Queue[idx+1:]...)
	r.Queue = append(r.Queue, nil)
	copy(r.Queue[position+1:], r.Queue[position:])
	r.Queue[position] = e
	return []Event{r.emit("queue_reordered", map[string]any{
		"entry_id": entryID, "from": idx, "to": position,
	}, now)}, nil
}
