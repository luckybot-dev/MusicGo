package api

import (
	"net/http"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// roomSnapshot 读取某个房间快照（必须是成员）。
// canSeeInvite 判断用户在该房间是否可见邀请码（owner/admin）。
func (a *App) canSeeInvite(u *store.User, r *domain.Room) bool {
	m := r.Member(u.ID)
	return m != nil && (m.Role == domain.RoleOwner || m.Role == domain.RoleAdmin)
}

func (a *App) roomSnapshot(u *store.User, roomID string) (*server.Snapshot, error) {
	var snap *server.Snapshot
	err := a.rt.Read(roomID, func(r *domain.Room, live server.Live) {
		if r.Member(u.ID) == nil {
			return
		}
		s := server.BuildSnapshot(r, live, a.clock.Now(), a.canSeeInvite(u, r))
		snap = &s
	})
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, domain.Errf(domain.CodeForbidden, "不是房间成员")
	}
	snap.SourceURL = a.rt.SourceURL() // AGPL 13：源码地址随快照暴露
	return snap, nil
}

// ---- 房间 ----

func (a *App) handleCreateRoom(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.Name == "" {
		writeError(w, "invalid_request", "缺少 name", nil)
		return
	}
	room, err := a.rt.CreateRoom(domain.Actor{UserID: u.ID, Name: u.Name, Kind: u.Kind}, req.Name)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	// 直接由新房间构造快照（CreateRoom 后状态就是最新）
	var snap *server.Snapshot
	err = a.rt.Read(room.ID, func(rd *domain.Room, live server.Live) {
		s := server.BuildSnapshot(rd, live, a.clock.Now(), true)
		snap = &s
	})
	if err != nil || snap == nil {
		writeError(w, "internal", "读取快照失败", nil)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"room": snap})
}

func (a *App) handleListRooms(w http.ResponseWriter, r *http.Request, u *store.User) {
	rooms, err := a.rt.ListRoomsFor(u.ID)
	if err != nil {
		writeError(w, "internal", "列房间失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (a *App) handleRoomSnapshot(w http.ResponseWriter, r *http.Request, u *store.User) {
	snap, err := a.roomSnapshot(u, roomID(r))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"room": snap})
}

func (a *App) handleJoin(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		InviteCode string `json:"invite_code"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if a.rt.CheckText(r.Context(), "username", u.Name) {
		writeDomainError(w, domain.ErrContentBlocked())
		return
	}
	var already bool
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		al, evts, err := rd.Join(domain.Actor{UserID: u.ID, Name: u.Name, Kind: u.Kind}, req.InviteCode, a.clock.Now())
		already = al
		return evts, err
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	snap, err := a.roomSnapshot(u, roomID(r))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"already_member": already, "room": snap})
}

func (a *App) handleInviteReset(w http.ResponseWriter, r *http.Request, u *store.User) {
	var code string
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		c, evts, err := rd.ResetInvite(actorOf(rd, u), a.clock.Now())
		code = c
		return evts, err
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invite_code": code})
}

func (a *App) handleTransferOwner(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		return rd.TransferOwner(actorOf(rd, u), req.UserID, a.clock.Now())
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"owner": req.UserID})
}

func (a *App) handleSetRole(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Role string `json:"role"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	target := r.PathValue("user_id")
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		return rd.SetRole(actorOf(rd, u), target, req.Role, a.clock.Now())
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": target, "role": req.Role})
}

func (a *App) handleKick(w http.ResponseWriter, r *http.Request, u *store.User) {
	target := r.PathValue("user_id")
	var removed []string
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		evts, err := rd.Kick(actorOf(rd, u), target, a.clock.Now())
		for _, e := range evts {
			if e.Type == "member_kicked" {
				if ids, ok := e.Payload["removed_entry_ids"].([]string); ok {
					removed = ids
				}
			}
		}
		return evts, err
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	// 断开被踢者的 WebSocket（不再接收事件）
	a.rt.DetachUser(roomID(r), target)
	writeJSON(w, http.StatusOK, map[string]any{"kicked": target, "removed_entry_ids": removed})
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Name                    *string  `json:"name"`
		VoteRatio               *float64 `json:"vote_ratio"`
		MaxPendingHuman         *int     `json:"max_pending_human"`
		MaxPendingAgent         *int     `json:"max_pending_agent"`
		OrderMode               *string  `json:"order_mode"`
		AutoAdvanceGraceSeconds *int     `json:"auto_advance_grace_seconds"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.Name != nil && a.rt.CheckText(r.Context(), "room_name", *req.Name) {
		writeDomainError(w, domain.ErrContentBlocked())
		return
	}
	patch := domain.SettingsPatch{
		Name:                    req.Name,
		VoteRatio:               req.VoteRatio,
		MaxPendingHuman:         req.MaxPendingHuman,
		MaxPendingAgent:         req.MaxPendingAgent,
		OrderMode:               req.OrderMode,
		AutoAdvanceGraceSeconds: req.AutoAdvanceGraceSeconds,
	}
	var out domain.Settings
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		evts, err := rd.UpdateSettings(actorOf(rd, u), patch, a.clock.Now())
		out = rd.Settings
		return evts, err
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": out})
}

// ---- 绑定 ----

func (a *App) handleListBindings(w http.ResponseWriter, r *http.Request, u *store.User) {
	var out []domain.Binding
	allowed := false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) != nil {
			allowed = true
			out = rd.Bindings
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !allowed {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}
	if out == nil {
		out = []domain.Binding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": out})
}

func (a *App) handleAddBinding(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Provider   string `json:"provider"`
		ExternalID string `json:"external_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		return rd.AddBinding(actorOf(rd, u), req.Provider, req.ExternalID, a.clock.Now())
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": req.Provider, "external_id": req.ExternalID})
}

func (a *App) handleRemoveBinding(w http.ResponseWriter, r *http.Request, u *store.User) {
	provider := r.PathValue("provider")
	externalID := r.PathValue("external_id")
	err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
		return rd.RemoveBinding(actorOf(rd, u), provider, externalID, a.clock.Now())
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 队列 ----

// resolveTrack 由 URL 或 source+track_id 解析曲目（在房间 actor 外执行，避免阻塞房间）。
func (a *App) resolveTrack(r *http.Request, req enqueueReq) (domain.Track, error) {
	if req.URL != "" {
		src, ok := a.reg.ForURL(req.URL)
		if !ok {
			return domain.Track{}, &sourceUnsupportedError{url: req.URL}
		}
		return src.Resolve(r.Context(), req.URL)
	}
	if req.Source != "" {
		src, ok := a.reg.ByName(req.Source)
		if !ok {
			return domain.Track{}, domain.Errf(domain.CodeInvalidRequest, "未知音源 %q（可用：%v）", req.Source, a.reg.Names())
		}
		return src.ResolveID(r.Context(), req.TrackID)
	}
	return domain.Track{}, domain.Errf(domain.CodeInvalidRequest, "需要 url 或 source+track_id")
}

// prepareTrack 做点歌前房间外的全部准备：检查代点名、解析曲目、检查曲目内容。
// 返回的错误都是 *domain.Error，可直接写给客户端。
func (a *App) prepareTrack(r *http.Request, req enqueueReq) (domain.Track, error) {
	if req.OnBehalfOf != "" && a.rt.Filter().Enabled() {
		if a.rt.CheckText(r.Context(), "on_behalf_of", req.OnBehalfOf) {
			return domain.Track{}, domain.ErrContentBlocked()
		}
		if behalfUser, err := a.st.GetUser(r.Context(), req.OnBehalfOf); err == nil && behalfUser != nil {
			if a.rt.CheckText(r.Context(), "on_behalf_of", behalfUser.Name) {
				return domain.Track{}, domain.ErrContentBlocked()
			}
		}
	}
	track, err := a.resolveTrack(r, req)
	if err != nil {
		if _, ok := err.(*sourceUnsupportedError); ok {
			return domain.Track{}, domain.ErrDetails("unsupported_url", "没有音源能识别该链接", map[string]any{"url": req.URL})
		}
		return domain.Track{}, err
	}
	if a.rt.CheckTrack(r.Context(), "enqueue", track) {
		return domain.Track{}, domain.ErrContentBlocked()
	}
	return track, nil
}

type sourceUnsupportedError struct{ url string }

func (e *sourceUnsupportedError) Error() string { return "unsupported_url" }

type enqueueReq struct {
	URL        string `json:"url"`
	Source     string `json:"source"`
	TrackID    string `json:"track_id"`
	OnBehalfOf string `json:"on_behalf_of"`
}

func (a *App) handleEnqueue(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req enqueueReq
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	track, err := a.prepareTrack(r, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var entry *domain.Entry
		var playback domain.PlaybackView
		rev := int64(0)
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			e, evts, err := rd.Enqueue(actorOf(rd, u), track, req.OnBehalfOf, a.clock.Now())
			entry, playback, rev = e, rd.PlaybackView(a.clock.Now()), rd.Revision
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"entry": entry, "playback": playback, "revision": rev}
	})
}

func (a *App) handleQueue(w http.ResponseWriter, r *http.Request, u *store.User) {
	var entries []*domain.Entry
	var version string
	allowed := false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) != nil {
			allowed = true
			entries = append([]*domain.Entry{}, rd.Queue...)
			version = rd.QueueVersion()
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !allowed {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}
	if entries == nil {
		entries = []*domain.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "queue_version": version})
}

func (a *App) handleRetract(w http.ResponseWriter, r *http.Request, u *store.User) {
	entryID := r.PathValue("entry_id")
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			return rd.Retract(actorOf(rd, u), entryID, a.clock.Now())
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"retracted": entryID}
	})
}

func (a *App) handleMove(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Position int `json:"position"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	entryID := r.PathValue("entry_id")
	a.idempotent(w, r, u, roomID(r), idemKey(r), func() (int, any) {
		var queue []*domain.Entry
		err := a.rt.Mutate(roomID(r), func(rd *domain.Room, live server.Live) ([]domain.Event, error) {
			evts, err := rd.MoveEntry(actorOf(rd, u), entryID, req.Position, a.clock.Now())
			queue = rd.Queue
			return evts, err
		})
		if err != nil {
			return statusFor(domainErrCode(err)), errObj(err)
		}
		return http.StatusOK, map[string]any{"moved": entryID, "position": req.Position, "queue": queue}
	})
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request, u *store.User) {
	var items []domain.HistoryItem
	allowed := false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) != nil {
			allowed = true
			items = rd.History
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !allowed {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}
	if items == nil {
		items = []domain.HistoryItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
