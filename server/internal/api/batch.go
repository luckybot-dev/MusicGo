package api

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// ---- 批量编辑队列 ----

type batchOpReq struct {
	Op string `json:"op"`
	enqueueReq
	Set      string   `json:"set"`
	EntryID  string   `json:"entry_id"`
	EntryIDs []string `json:"entry_ids"`
	Position *int     `json:"position"`
}

type batchReq struct {
	Ops            []batchOpReq `json:"ops"`
	IfQueueVersion string       `json:"if_queue_version"`
	DryRun         bool         `json:"dry_run"`
}

type batchResultView struct {
	Index int            `json:"index"`
	Op    string         `json:"op"`
	OK    bool           `json:"ok"`
	Entry *domain.Entry  `json:"entry,omitempty"`
	Error map[string]any `json:"error,omitempty"`
}

// resolveConcurrency 是一批里同时解析曲目的上限（解析要访问音源）。
const resolveConcurrency = 4

func (a *App) handleQueueBatch(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req batchReq
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if len(req.Ops) == 0 {
		writeError(w, "invalid_request", "ops 不能为空", nil)
		return
	}
	if len(req.Ops) > domain.MaxBatchOpsDJ {
		writeError(w, "invalid_request", "一批操作太多", map[string]any{"limit": domain.MaxBatchOpsDJ})
		return
	}

	// 先在房间外并发解析全部 add 的曲目；任何一首解析失败，整批不进房间。
	ops := make([]domain.BatchOp, len(req.Ops))
	prepErrs := make([]error, len(req.Ops))
	var wg sync.WaitGroup
	sem := make(chan struct{}, resolveConcurrency)
	for i, o := range req.Ops {
		op := domain.BatchOp{Op: strings.TrimSpace(o.Op), OnBehalfOf: o.OnBehalfOf, Set: o.Set, EntryID: o.EntryID, EntryIDs: o.EntryIDs}
		if o.Position != nil {
			op.Position = *o.Position
		} else if op.Op == domain.OpMove {
			prepErrs[i] = domain.Errf(domain.CodeInvalidRequest, "move 需要 position")
		}
		ops[i] = op
		if op.Op != domain.OpAdd {
			continue
		}
		wg.Add(1)
		go func(i int, o batchOpReq) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			t, err := a.prepareTrack(r, o.enqueueReq)
			if err != nil {
				prepErrs[i] = err
				return
			}
			ops[i].Track = &t
		}(i, o)
	}
	wg.Wait()
	prepFailed := false
	for _, err := range prepErrs {
		if err != nil {
			prepFailed = true
		}
	}
	if prepFailed {
		results := make([]batchResultView, len(ops))
		for i, op := range ops {
			results[i] = batchResultView{Index: i, Op: op.Op, OK: prepErrs[i] == nil}
			if prepErrs[i] != nil {
				results[i].Error = errObj(prepErrs[i])["error"].(map[string]any)
			}
		}
		writeJSON(w, http.StatusUnprocessableEntity, errorBody("batch_rejected", "有操作无法执行，整批没有生效", map[string]any{
			"applied": false, "results": results,
		}))
		return
	}

	run := func() (int, any) {
		var out domain.BatchOutcome
		var playback domain.PlaybackView
		var batchErr error
		now := a.clock.Now()
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			o, evts, err := rd.ApplyBatch(actorOf(rd, u), ops, req.IfQueueVersion, req.DryRun, now)
			if err != nil {
				batchErr = err
				return nil, nil
			}
			out = o
			playback = rd.PlaybackView(now)
			return evts, nil
		})
		if err == nil {
			err = batchErr
		}
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		results := make([]batchResultView, len(out.Results))
		failed := false
		for i, res := range out.Results {
			results[i] = batchResultView{Index: res.Index, Op: res.Op, OK: res.Err == nil, Entry: res.Entry}
			if res.Err != nil {
				failed = true
				results[i].Error = errObj(res.Err)["error"].(map[string]any)
			}
		}
		if failed {
			return http.StatusUnprocessableEntity, errorBody("batch_rejected", "有操作无法执行，整批没有生效", map[string]any{
				"applied": false, "results": results, "queue": out.Queue, "queue_version": out.QueueVersion,
			})
		}
		return http.StatusOK, map[string]any{
			"applied":       out.Applied,
			"dry_run":       req.DryRun,
			"results":       results,
			"queue":         out.Queue,
			"queue_version": out.QueueVersion,
			"playback":      playback,
		}
	}
	if req.DryRun {
		status, body := run()
		writeJSON(w, status, body)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), run)
}

// ---- DJ ----

func (a *App) handleGrantDJ(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		UserID          string `json:"user_id"`
		DurationMinutes int    `json:"duration_minutes"`
		MaxPending      int    `json:"max_pending"`
		CoDJ            bool   `json:"co_dj"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.UserID == "" || req.DurationMinutes <= 0 {
		writeError(w, "invalid_request", "需要 user_id 和 duration_minutes", nil)
		return
	}
	var grant *domain.DJGrant
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		g, evts, err := rd.GrantDJ(actorOf(rd, u), req.UserID, time.Duration(req.DurationMinutes)*time.Minute, req.MaxPending, req.CoDJ, a.clock.Now())
		grant = g
		return evts, err
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dj": grant})
}

func (a *App) handleEndDJ(w http.ResponseWriter, r *http.Request, u *store.User) {
	target := r.PathValue("user_id")
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		return rd.EndDJ(actorOf(rd, u), target, a.clock.Now())
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 批量搜索 ----

// MaxSearchQueries 是一次批量搜索最多的关键词数。每个关键词都计入搜索限流。
const MaxSearchQueries = 10

func (a *App) handleSearchBatch(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Source  string   `json:"source"`
		Queries []string `json:"queries"`
		Limit   int      `json:"limit"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.Source == "" || len(req.Queries) == 0 {
		writeError(w, "invalid_request", "需要 source 和 queries", nil)
		return
	}
	if len(req.Queries) > MaxSearchQueries {
		writeError(w, "invalid_request", "一次最多搜索 10 个关键词", map[string]any{"limit": MaxSearchQueries})
		return
	}
	src, ok := a.reg.ByName(req.Source)
	if !ok {
		writeError(w, "invalid_request", "未知音源（可用："+joinNames(a.reg.Names())+"）", nil)
		return
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 25 {
		limit = 25
	}
	type result struct {
		Query  string         `json:"query"`
		Tracks []domain.Track `json:"tracks"`
		Error  map[string]any `json:"error,omitempty"`
	}
	results := make([]result, len(req.Queries))
	var wg sync.WaitGroup
	sem := make(chan struct{}, resolveConcurrency)
	for i, q := range req.Queries {
		results[i] = result{Query: q, Tracks: []domain.Track{}}
		q = strings.TrimSpace(q)
		if q == "" {
			results[i].Error = errorBody("invalid_request", "关键词为空", nil)["error"].(map[string]any)
			continue
		}
		if ok, retry := a.limiter.Allow(u.ID + ":" + req.Source); !ok {
			results[i].Error = errorBody("rate_limited", "搜索过于频繁，请稍后再试", map[string]any{"retry_after_seconds": retry})["error"].(map[string]any)
			continue
		}
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tracks, err := src.Search(r.Context(), q, limit)
			if err != nil {
				results[i].Error = errObj(err)["error"].(map[string]any)
				return
			}
			if tracks != nil {
				results[i].Tracks = tracks
			}
		}(i, q)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
