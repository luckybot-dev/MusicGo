package domain

import "time"

const (
	VoteKindSkip       = "skip"
	VoteKindUnplayable = "unplayable"
)

// endCurrent 把当前条目写入历史并清空投票。
func (r *Room) endCurrent(now time.Time) {
	if r.Current == nil {
		return
	}
	item := HistoryItem{
		EntryID:     r.Current.ID,
		Track:       r.Current.Track,
		RequestedBy: r.Current.RequestedBy,
		OnBehalfOf:  r.Current.OnBehalfOf,
		SetID:       r.Current.SetID,
		StartedAt:   r.StartedAt,
		EndedAt:     now,
	}
	r.History = append([]HistoryItem{item}, r.History...) // 新的在前
	if len(r.History) > 100 {
		r.History = r.History[:100]
	}
	r.Current = nil
	r.Status = StatusIdle
	r.BasePosition = 0
	r.BaseAt = time.Time{}
	r.StartedAt = time.Time{}
	r.Votes = map[string]string{}
}

// startNext 从队头取下一首开始播放；队列空则进入 idle。
func (r *Room) startNext(now time.Time) []Event {
	if len(r.Queue) == 0 {
		return []Event{r.emit("playback_idle", map[string]any{}, now)}
	}
	e := r.Queue[0]
	r.Queue = r.Queue[1:]
	r.Current = e
	r.Status = StatusPlaying
	r.BasePosition = 0
	r.BaseAt = now
	r.StartedAt = now
	r.Votes = map[string]string{}
	return []Event{r.emit("playback_started", map[string]any{
		"entry_id": e.ID, "entry": r.trackJSON(e), "track": e.Track, "requested_by": e.RequestedBy,
	}, now)}
}

// advance 结束当前条目并开始下一首（或 idle）。endEvents 由调用方先产生。
func (r *Room) advance(now time.Time) []Event {
	r.endCurrent(now)
	return r.startNext(now)
}

// checkCurrent 校验 entryID 指向当前正在播放的条目，防止并发操作连切两首。
func (r *Room) checkCurrent(entryID string) error {
	if r.Current == nil {
		return Errf(CodeStaleEntry, "当前没有正在播放的条目")
	}
	if entryID != r.Current.ID {
		return Errf(CodeStaleEntry, "entry_id 不是当前条目（可能已被切歌）")
	}
	return nil
}

// Skip 直接切歌：owner/admin 任意，点歌人可跳过自己正在播的歌。
func (r *Room) Skip(a Actor, entryID string, now time.Time) ([]Event, error) {
	if err := r.checkCurrent(entryID); err != nil {
		return nil, err
	}
	if !a.IsAdmin() && r.Current.RequestedBy != a.UserID {
		return nil, Errf(CodeForbidden, "只有 owner/admin 或点歌人本人可以切这首歌")
	}
	last := r.Current
	evts := []Event{r.emit("playback_skipped", map[string]any{
		"entry_id": last.ID, "by": a.UserID, "reason": "direct", "track": last.Track,
	}, now)}
	return append(evts, r.advance(now)...), nil
}

// CastVote 投切歌票（kind = skip 或 unplayable）。只统计 human 票；
// agent 票被接受但不计（Counted=false，不改变状态）。
// onlineHumans 为当前在线收听的 human 数（由运行时提供）。
func (r *Room) CastVote(a Actor, entryID, kind string, onlineHumans int, now time.Time) (VoteResult, []Event, error) {
	if kind != VoteKindSkip && kind != VoteKindUnplayable {
		return VoteResult{}, nil, Errf(CodeInvalidRequest, "无效的投票类型")
	}
	if err := r.checkCurrent(entryID); err != nil {
		return VoteResult{}, nil, err
	}
	if a.Role == "" {
		return VoteResult{}, nil, Errf(CodeForbidden, "不是房间成员")
	}
	threshold := VoteThreshold(onlineHumans, r.Settings.VoteRatio)
	if a.Kind != KindHuman {
		// agent 的票不计入，也不产生事件
		return VoteResult{Counted: false, Count: r.VoteCount(), Threshold: threshold}, nil, nil
	}
	if _, ok := r.Votes[a.UserID]; ok {
		// 同人对同一条目重复投票：幂等，无副作用
		return VoteResult{Counted: true, Count: r.VoteCount(), Threshold: threshold}, nil, nil
	}
	r.Votes[a.UserID] = kind
	count := r.VoteCount()
	res := VoteResult{Counted: true, Count: count, Threshold: threshold}
	evts := []Event{r.emit("vote_recorded", map[string]any{
		"entry_id": r.Current.ID, "user_id": a.UserID, "kind": kind,
		"count": count, "threshold": threshold,
	}, now)}
	if count >= threshold {
		res.Skipped = true
		last := r.Current
		reason := "vote"
		if kind == VoteKindUnplayable {
			reason = "unplayable_vote"
		}
		evts = append(evts, r.emit("playback_skipped", map[string]any{
			"entry_id": last.ID, "by": a.UserID, "reason": reason, "track": last.Track,
			"votes": map[string]any{"count": count, "threshold": threshold},
		}, now))
		evts = append(evts, r.advance(now)...)
	}
	return res, evts, nil
}

// Pause / Resume / Seek
func (r *Room) Pause(a Actor, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以暂停")
	}
	if r.Current == nil {
		return nil, Errf(CodeInvalidRequest, "当前没有正在播放的条目")
	}
	if r.Status != StatusPlaying {
		return nil, nil
	}
	pos := r.PositionAt(now)
	r.Status = StatusPaused
	r.BasePosition = pos
	r.BaseAt = time.Time{}
	return []Event{r.emit("playback_paused", map[string]any{
		"entry_id": r.Current.ID, "position_sec": pos, "by": a.UserID,
	}, now)}, nil
}

func (r *Room) Resume(a Actor, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以继续播放")
	}
	if r.Current == nil || r.Status != StatusPaused {
		return nil, nil
	}
	r.Status = StatusPlaying
	r.BaseAt = now
	return []Event{r.emit("playback_resumed", map[string]any{
		"entry_id": r.Current.ID, "position_sec": r.BasePosition, "by": a.UserID,
	}, now)}, nil
}

func (r *Room) Seek(a Actor, entryID string, positionSec float64, now time.Time) ([]Event, error) {
	if !a.IsAdmin() {
		return nil, Errf(CodeForbidden, "只有 owner/admin 可以跳转进度")
	}
	if err := r.checkCurrent(entryID); err != nil {
		return nil, err
	}
	if positionSec < 0 {
		positionSec = 0
	}
	r.BasePosition = positionSec
	if r.Status == StatusPlaying {
		r.BaseAt = now
	}
	return []Event{r.emit("playback_seeked", map[string]any{
		"entry_id": r.Current.ID, "position_sec": positionSec, "by": a.UserID,
	}, now)}, nil
}

// ReportCompleted 客户端上报“播完了”（时长未知的歌由此切下一首）。
// 只接受针对当前条目的上报：条目已切走时返回 stale_entry，重复上报不会连切两首。
func (r *Room) ReportCompleted(a Actor, entryID string, now time.Time) ([]Event, error) {
	if err := r.checkCurrent(entryID); err != nil {
		return nil, err
	}
	if a.Role == "" {
		return nil, Errf(CodeForbidden, "不是房间成员")
	}
	last := r.Current
	evts := []Event{r.emit("playback_completed", map[string]any{
		"entry_id": last.ID, "by": a.UserID, "track": last.Track,
	}, now)}
	return append(evts, r.advance(now)...), nil
}

// Tick 由调度器周期调用：已知时长且到点（含宽限）则自动切下一首。
// 返回的事件为空表示无事发生（不产生 revision）。
func (r *Room) Tick(now time.Time) []Event {
	evts := r.expireDJs(now)
	return append(evts, r.tickPlayback(now)...)
}

func (r *Room) tickPlayback(now time.Time) []Event {
	if r.Current == nil || r.Status != StatusPlaying {
		return nil
	}
	d := r.Current.Track.DurationSec
	if d == nil {
		return nil // 时长未知：等客户端上报播完
	}
	if r.PositionAt(now) >= *d+float64(r.Settings.AutoAdvanceGraceSeconds) {
		last := r.Current
		evts := []Event{r.emit("playback_advanced", map[string]any{
			"entry_id": last.ID, "reason": "duration_reached", "track": last.Track,
		}, now)}
		return append(evts, r.advance(now)...)
	}
	return nil
}

// PresenceChanged 在线列表变化（由运行时触发）：重算投票门槛，够了就切歌。
// presence 属运行时状态，不入房间状态 JSON，只作为事件持久化以便断线续传重放。
func (r *Room) PresenceChanged(online []string, onlineHumans int, now time.Time) []Event {
	evts := []Event{r.emit("presence_changed", map[string]any{
		"online": online, "online_humans": onlineHumans,
	}, now)}
	if r.Current != nil && r.VoteCount() > 0 {
		threshold := VoteThreshold(onlineHumans, r.Settings.VoteRatio)
		if r.VoteCount() >= threshold {
			lastID := r.Current.ID
			evts = append(evts, r.emit("playback_skipped", map[string]any{
				"entry_id": lastID, "by": "", "reason": "vote",
			}, now))
			evts = append(evts, r.advance(now)...)
		}
	}
	return evts
}
