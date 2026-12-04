package api

import (
	"net/http"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

func (a *App) handlePlayback(w http.ResponseWriter, r *http.Request, u *store.User) {
	var view domain.PlaybackView
	var rev int64
	allowed := false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, live server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		allowed = true
		view = rd.PlaybackView(a.clock.Now())
		rev = rd.Revision
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !allowed {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"playback": view, "revision": rev})
}

func (a *App) handleSkip(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		EntryID string `json:"entry_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var playback domain.PlaybackView
		var rev int64
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			evts, err := rd.Skip(actorOf(rd, u), req.EntryID, a.clock.Now())
			playback, rev = rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"skipped": true, "playback": playback, "revision": rev}
	})
}

func (a *App) handleVoteSkip(w http.ResponseWriter, r *http.Request, u *store.User) {
	a.vote(w, r, u, domain.VoteKindSkip)
}

func (a *App) handleUnplayable(w http.ResponseWriter, r *http.Request, u *store.User) {
	a.vote(w, r, u, domain.VoteKindUnplayable)
}

func (a *App) vote(w http.ResponseWriter, r *http.Request, u *store.User, kind string) {
	var req struct {
		EntryID string `json:"entry_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var res domain.VoteResult
		var playback domain.PlaybackView
		var rev int64
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			v, evts, err := rd.CastVote(actorOf(rd, u), req.EntryID, kind, live.OnlineHumans(), a.clock.Now())
			res = v
			playback, rev = rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{
			"counted": res.Counted, "count": res.Count, "threshold": res.Threshold,
			"skipped": res.Skipped, "playback": playback, "revision": rev,
		}
	})
}

// pauseResumeOp 处理 pause/resume（无 entry_id、幂等）。
func (a *App) pauseResumeOp(w http.ResponseWriter, r *http.Request, u *store.User,
	op func(rd *domain.Room, act domain.Actor, now time.Time) ([]domain.Event, error)) {
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var playback domain.PlaybackView
		var rev int64
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			evts, err := op(rd, actorOf(rd, u), a.clock.Now())
			playback, rev = rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"playback": playback, "revision": rev}
	})
}

func (a *App) handlePause(w http.ResponseWriter, r *http.Request, u *store.User) {
	a.pauseResumeOp(w, r, u, func(rd *domain.Room, act domain.Actor, now time.Time) ([]domain.Event, error) {
		return rd.Pause(act, now)
	})
}

func (a *App) handleResume(w http.ResponseWriter, r *http.Request, u *store.User) {
	a.pauseResumeOp(w, r, u, func(rd *domain.Room, act domain.Actor, now time.Time) ([]domain.Event, error) {
		return rd.Resume(act, now)
	})
}

func (a *App) handleSeek(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		EntryID     string  `json:"entry_id"`
		PositionSec float64 `json:"position_sec"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var playback domain.PlaybackView
		var rev int64
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			evts, err := rd.Seek(actorOf(rd, u), req.EntryID, req.PositionSec, a.clock.Now())
			playback, rev = rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"playback": playback, "revision": rev}
	})
}

func (a *App) handleCompleted(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		EntryID string `json:"entry_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var playback domain.PlaybackView
		var rev int64
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			evts, err := rd.ReportCompleted(actorOf(rd, u), req.EntryID, a.clock.Now())
			playback, rev = rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"advanced": true, "playback": playback, "revision": rev}
	})
}

// ---- 音源查询 ----

func (a *App) handleResolveTrack(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.URL == "" {
		writeError(w, "invalid_request", "缺少 url", nil)
		return
	}
	src, ok := a.reg.ForURL(req.URL)
	if !ok {
		writeError(w, "unsupported_url", "没有音源能识别该链接", map[string]any{"url": req.URL})
		return
	}
	track, err := src.Resolve(r.Context(), req.URL)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"track": track})
}

// handleSources 列出已开启的音源（MUSICGO_SOURCES），供客户端决定显示哪些入口。
func (a *App) handleSources(w http.ResponseWriter, _ *http.Request, _ *store.User) {
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	list := []item{}
	for _, id := range a.reg.Names() {
		list = append(list, item{ID: id, Name: a.reg.Label(id)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": list})
}

func (a *App) handleSearch(w http.ResponseWriter, r *http.Request, u *store.User) {
	srcName := r.URL.Query().Get("source")
	q := r.URL.Query().Get("q")
	if srcName == "" || q == "" {
		writeError(w, "invalid_request", "缺少 source 或 q 参数", nil)
		return
	}
	src, ok := a.reg.ByName(srcName)
	if !ok {
		writeError(w, "invalid_request", "未知音源（可用："+joinNames(a.reg.Names())+"）", nil)
		return
	}
	limit := parseLimit(r, 10, 25)
	// 搜索按用户限流（YouTube 配额保护）
	if ok, retry := a.limiter.Allow(u.ID + ":" + srcName); !ok {
		writeError(w, "rate_limited", "搜索过于频繁，请稍后再试", map[string]any{"retry_after_seconds": retry})
		return
	}
	tracks, err := src.Search(r.Context(), q, limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": tracks})
}

func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}
