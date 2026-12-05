package domain

import (
	"sort"
	"time"
)

// DJ 模式：owner/admin 授权某个成员（人或 agent）在一段时间内当 DJ。
// DJ 期间：待播上限提高到 MaxPending；可以把自己的歌编成段落（set），
// 段落中间不会被别人插队；批量编辑一次可提交更多操作。到期自动恢复为普通成员，
// 已排好的段落照常播完、照样受保护。

// DJGrant 是一次 DJ 授权。
type DJGrant struct {
	UserID     string    `json:"user_id"`
	GrantedBy  string    `json:"granted_by"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
	MaxPending int       `json:"max_pending"`
}

const (
	DJMinDuration       = time.Minute
	DJMaxDuration       = 72 * time.Hour
	DJDefaultMaxPending = 30
	DJMaxPendingCap     = 100
	// MaxSetLen 是一个段落最多的曲目数（含正在播放的那首）。
	MaxSetLen = 12
)

// ActiveDJ 返回该用户当前有效的 DJ 授权；没有或已到期返回 nil。
func (r *Room) ActiveDJ(userID string, now time.Time) *DJGrant {
	g := r.DJs[userID]
	if g == nil || !now.Before(g.Until) {
		return nil
	}
	return g
}

// ActiveDJs 返回当前有效的 DJ（按开始时间排序），用于快照。
func (r *Room) ActiveDJs(now time.Time) []DJGrant {
	out := []DJGrant{}
	for _, g := range r.DJs {
		if now.Before(g.Until) {
			out = append(out, *g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].UserID < out[j].UserID
	})
	return out
}

// GrantDJ 授权 DJ（owner/admin）。已是 DJ 时覆盖为新的时长与上限（用于延长）。
// maxPending 为 0 时用默认值。默认是交接：其他正在值班的 DJ 下台（reason=handover），
// 他们排好的段落照常播完；coDJ 为 true 时与现任 DJ 同时值班。
func (r *Room) GrantDJ(a Actor, targetID string, d time.Duration, maxPending int, coDJ bool, now time.Time) (*DJGrant, []Event, error) {
	if !a.IsAdmin() {
		return nil, nil, Errf(CodeForbidden, "只有 owner/admin 可以指定 DJ")
	}
	if r.Members[targetID] == nil {
		return nil, nil, Errf(CodeNotFound, "该用户不是房间成员")
	}
	if d < DJMinDuration || d > DJMaxDuration {
		return nil, nil, Errf(CodeInvalidRequest, "DJ 时长需在 1 分钟到 72 小时之间")
	}
	if maxPending == 0 {
		maxPending = DJDefaultMaxPending
	}
	if maxPending < 1 || maxPending > DJMaxPendingCap {
		return nil, nil, Errf(CodeInvalidRequest, "max_pending 需在 1 到 %d 之间", DJMaxPendingCap)
	}
	if r.DJs == nil {
		r.DJs = map[string]*DJGrant{}
	}
	var evts []Event
	if !coDJ {
		for _, cur := range r.ActiveDJs(now) {
			if cur.UserID == targetID {
				continue
			}
			delete(r.DJs, cur.UserID)
			evts = append(evts, r.emit("dj_ended", map[string]any{
				"user_id": cur.UserID, "by": a.UserID, "reason": "handover", "to": targetID,
			}, now))
		}
	}
	g := &DJGrant{UserID: targetID, GrantedBy: a.UserID, Since: now, Until: now.Add(d), MaxPending: maxPending}
	renewed := false
	if old := r.ActiveDJ(targetID, now); old != nil {
		g.Since = old.Since // 延长不重置开始时间
		renewed = true
	}
	r.DJs[targetID] = g
	evts = append(evts, r.emit("dj_granted", map[string]any{
		"user_id": targetID, "by": a.UserID, "since": g.Since, "until": g.Until, "max_pending": g.MaxPending, "co_dj": coDJ, "renewed": renewed,
	}, now))
	return g, evts, nil
}

// EndDJ 结束 DJ：owner/admin 可以撤销任何人，DJ 本人可以自己下台。
func (r *Room) EndDJ(a Actor, targetID string, now time.Time) ([]Event, error) {
	if a.Role == "" {
		return nil, Errf(CodeForbidden, "不是房间成员")
	}
	if !a.IsAdmin() && a.UserID != targetID {
		return nil, Errf(CodeForbidden, "只有 owner/admin 或 DJ 本人可以结束 DJ")
	}
	if r.ActiveDJ(targetID, now) == nil {
		delete(r.DJs, targetID)
		return nil, Errf(CodeNotFound, "该用户当前不是 DJ")
	}
	delete(r.DJs, targetID)
	reason := "revoked"
	if a.UserID == targetID {
		reason = "resigned"
	}
	return []Event{r.emit("dj_ended", map[string]any{
		"user_id": targetID, "by": a.UserID, "reason": reason,
	}, now)}, nil
}

// expireDJs 清理到期的授权，每个产生一条 dj_ended（reason=expired）。
func (r *Room) expireDJs(now time.Time) []Event {
	var ids []string
	for id, g := range r.DJs {
		if !now.Before(g.Until) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var evts []Event
	for _, id := range ids {
		delete(r.DJs, id)
		evts = append(evts, r.emit("dj_ended", map[string]any{
			"user_id": id, "by": "", "reason": "expired",
		}, now))
	}
	return evts
}

// nextDJExpiry 返回最早的 DJ 到期时刻。
func (r *Room) nextDJExpiry() (time.Time, bool) {
	var at time.Time
	ok := false
	for _, g := range r.DJs {
		if !ok || g.Until.Before(at) {
			at, ok = g.Until, true
		}
	}
	return at, ok
}
