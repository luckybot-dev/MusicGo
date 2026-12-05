package domain

import (
	"sort"
	"time"
)

// queueUnit 是 fair 排序的最小单位：普通条目各自是一个单位；同一 DJ 段落（set）
// 在队列里连续的条目合成一个单位，排序时整段只算点歌人的“一轮”，别人插不进中间。
type queueUnit struct {
	owner      string
	start, end int // 条目下标 [start, end)
}

func queueUnits(q []*Entry) []queueUnit {
	var us []queueUnit
	for i, e := range q {
		if e.SetID != "" && len(us) > 0 {
			last := &us[len(us)-1]
			if q[last.end-1].SetID == e.SetID && last.owner == e.RequestedBy {
				last.end = i + 1
				continue
			}
		}
		us = append(us, queueUnit{owner: e.RequestedBy, start: i, end: i + 1})
	}
	return us
}

// fairInsertIndex 计算 fair（轮转）模式下新单位的插入下标（返回条目下标，总在单位边界上）。
//
// 定义：单位 E 的轮次 m(E) = 它是其点歌人 pending 单位中的第几个（1 起）。
// 用户 U 新加一个单位成为其第 n+1 个（n = U 当前 pending 单位数）。插入位置 = 最后一个满足
// [m(E) < n+1，或（m(E) = n+1 且 turn(owner(E)) < turn(U)）] 的单位之后；
// turn(X) = X 的第一个 pending 单位在队列中的位置（没有则为 +∞）。
// 直观含义：各用户的第 1 首（或第 1 段）先轮流播完，再第 2 首……同一轮内按各自第一首的先后。
// 人工调整（move）后的顺序不会被后续点歌移动——本函数只决定新单位的落点。
func fairInsertIndex(q []*Entry, userID string) int {
	us := queueUnits(q)
	n := 0
	for _, u := range us {
		if u.owner == userID {
			n++
		}
	}
	target := n + 1

	firstPos := map[string]int{}
	ordinal := make([]int, len(us))
	cnt := map[string]int{}
	for i, u := range us {
		cnt[u.owner]++
		ordinal[i] = cnt[u.owner]
		if _, ok := firstPos[u.owner]; !ok {
			firstPos[u.owner] = i
		}
	}
	myTurn, ok := firstPos[userID]
	if !ok {
		myTurn = int(^uint(0) >> 1) // +∞：新加入者排在所有已有点歌用户的第一轮之后
	}

	insertAfter := -1
	for i, u := range us {
		if ordinal[i] < target || (ordinal[i] == target && firstPos[u.owner] < myTurn) {
			insertAfter = i
		}
	}
	if insertAfter < 0 {
		return 0
	}
	return us[insertAfter].end
}

// leadingSetRun 返回队首紧接着正在播放段落的条目数：正在播的是段落里的一首时，
// 同一段落剩下的歌必须接着播，任何新条目都只能排在它们之后。
func (r *Room) leadingSetRun() int {
	if r.Current == nil || r.Current.SetID == "" {
		return 0
	}
	n := 0
	for n < len(r.Queue) && r.Queue[n].SetID == r.Current.SetID && r.Queue[n].RequestedBy == r.Current.RequestedBy {
		n++
	}
	return n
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
// DJ 期间取 DJ 授权的上限与平时上限中较大的一个。
func (r *Room) pendingLimit(a Actor, now time.Time) int {
	if a.Kind == KindHuman && a.IsAdmin() {
		return -1
	}
	limit := r.Settings.MaxPendingAgent
	if a.Kind == KindHuman {
		limit = r.Settings.MaxPendingHuman
	}
	if g := r.ActiveDJ(a.UserID, now); g != nil && g.MaxPending > limit {
		limit = g.MaxPending
	}
	return limit
}

// PendingLimit 是 pendingLimit 的导出版本（-1 表示不受限）。
func (r *Room) PendingLimit(a Actor, now time.Time) int { return r.pendingLimit(a, now) }

// Enqueue 点歌。空闲房间立即开播。同一 (source, source_id) 已 pending 时拒绝。
func (r *Room) Enqueue(a Actor, track Track, onBehalfOf string, now time.Time) (*Entry, []Event, error) {
	return r.addTrack(a, track, onBehalfOf, "", now)
}

// addTrack 是点歌的实现。setID 非空时把歌加进该 DJ 段落：段落已有待播的歌就接在段尾，
// 否则（新段落）按普通规则找落点。只有当前有效的 DJ 可以编排段落。
func (r *Room) addTrack(a Actor, track Track, onBehalfOf, setID string, now time.Time) (*Entry, []Event, error) {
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
	limit := r.pendingLimit(a, now)
	if limit >= 0 && r.pendingCount(a.UserID) >= limit {
		return nil, nil, ErrDetails(CodeQueueLimitExceeded, "点歌数量达到上限", map[string]any{"limit": limit})
	}
	pos := -1
	if setID != "" {
		if r.ActiveDJ(a.UserID, now) == nil {
			return nil, nil, Errf(CodeForbidden, "只有 DJ 可以编排段落")
		}
		size, last := 0, -1
		if r.Current != nil && r.Current.SetID == setID {
			if r.Current.RequestedBy != a.UserID {
				return nil, nil, Errf(CodeForbidden, "只能往自己的段落里加歌")
			}
			size++
		}
		for i, e := range r.Queue {
			if e.SetID == setID {
				if e.RequestedBy != a.UserID {
					return nil, nil, Errf(CodeForbidden, "只能往自己的段落里加歌")
				}
				size++
				last = i
			}
		}
		if size >= MaxSetLen {
			return nil, nil, Errf(CodeInvalidRequest, "一个段落最多 %d 首", MaxSetLen)
		}
		switch {
		case last >= 0:
			pos = last + 1
		case size > 0: // 段落只剩正在播放的那首：接在它后面
			pos = 0
		}
	}
	if pos < 0 {
		pos = len(r.Queue)
		if r.Settings.OrderMode == OrderFair {
			pos = fairInsertIndex(r.Queue, a.UserID)
		}
		if floor := r.leadingSetRun(); pos < floor {
			pos = floor
		}
	}
	entry := &Entry{
		ID:          NewID("e_"),
		Track:       track,
		RequestedBy: a.UserID,
		OnBehalfOf:  onBehalfOf,
		QueuedAt:    now,
		SetID:       setID,
	}
	r.Queue = append(r.Queue, nil)
	copy(r.Queue[pos+1:], r.Queue[pos:])
	r.Queue[pos] = entry

	evts := []Event{r.emit("track_enqueued", map[string]any{"entry": r.trackJSON(entry), "position": pos}, now)}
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

// setIntact 判断各段落在队列里是否完整：同一段落的待播条目连续，且正在播放的段落
// 剩下的歌紧接在队首。返回每个段落是否完整。
func (r *Room) setIntact(q []*Entry) map[string]bool {
	first, last, count := map[string]int{}, map[string]int{}, map[string]int{}
	for i, e := range q {
		if e.SetID == "" {
			continue
		}
		if _, ok := first[e.SetID]; !ok {
			first[e.SetID] = i
		}
		last[e.SetID] = i
		count[e.SetID]++
	}
	out := map[string]bool{}
	for id := range first {
		ok := last[id]-first[id]+1 == count[id]
		if ok && r.Current != nil && r.Current.SetID == id && first[id] != 0 {
			ok = false
		}
		out[id] = ok
	}
	return out
}

// ReorderOwn 在“自己占的位置”之间重排自己的歌：entryIDs 是新的先后顺序，
// 这些条目按顺序填回它们原来占的那些位置，别人的歌一个位置都不动。
// 非 owner/admin 只能重排自己点的歌。原本完整的段落不能被拆散。
func (r *Room) ReorderOwn(a Actor, entryIDs []string, now time.Time) ([]Event, error) {
	if a.Role == "" {
		return nil, Errf(CodeForbidden, "不是房间成员")
	}
	if len(entryIDs) < 2 {
		return nil, Errf(CodeInvalidRequest, "至少要给出两首歌的新顺序")
	}
	index := map[string]int{}
	for i, e := range r.Queue {
		index[e.ID] = i
	}
	seen := map[string]bool{}
	slots := make([]int, 0, len(entryIDs))
	for _, id := range entryIDs {
		if seen[id] {
			return nil, Errf(CodeInvalidRequest, "entry_ids 里有重复：%s", id)
		}
		seen[id] = true
		i, ok := index[id]
		if !ok {
			if r.Current != nil && r.Current.ID == id {
				return nil, Errf(CodeStaleEntry, "该条目正在播放，不能调整顺序")
			}
			return nil, Errf(CodeNotFound, "条目不存在：%s", id)
		}
		if !a.IsAdmin() && r.Queue[i].RequestedBy != a.UserID {
			return nil, Errf(CodeForbidden, "只能调整自己点的歌")
		}
		slots = append(slots, i)
	}
	sort.Ints(slots)
	before := r.setIntact(r.Queue)
	nq := append([]*Entry(nil), r.Queue...)
	changed := false
	for k, id := range entryIDs {
		e := r.Queue[index[id]]
		if nq[slots[k]] != e {
			changed = true
		}
		nq[slots[k]] = e
	}
	if !changed {
		return nil, nil
	}
	after := r.setIntact(nq)
	for id, ok := range before {
		if ok && !after[id] {
			return nil, ErrDetails(CodeInvalidRequest, "这样会拆散段落；段落要整段一起移动（可交换同样长度的段落，或在段落内部调整）", map[string]any{"set_id": id})
		}
	}
	r.Queue = nq
	return []Event{r.emit("queue_reordered", map[string]any{
		"by": a.UserID, "entry_ids": entryIDs, "reason": "reorder_own",
	}, now)}, nil
}
