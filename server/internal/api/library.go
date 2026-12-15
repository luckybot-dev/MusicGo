package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

const (
	maxBatchLibraryItems = 200
	maxFavoriteCheckRefs = 200
	maxPlaylistNameRunes = 60
	maxPlaylistDescRunes = 200
)

func emptyFavoritesSummary(now time.Time) store.Playlist {
	return store.Playlist{
		ID:          store.PlaylistKindFavorites,
		Name:        store.DefaultFavoritesName,
		Kind:        store.PlaylistKindFavorites,
		Description: "",
		ItemCount:   0,
		CoverURLs:   []string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

func writeStoreLibraryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrPlaylistNotFound):
		writeError(w, "not_found", "歌单不存在", nil)
	case errors.Is(err, store.ErrFavoritesImmutable):
		writeError(w, "invalid_request", "默认收藏歌单不能修改或删除", nil)
	case errors.Is(err, store.ErrPlaylistLimitExceeded):
		writeError(w, "playlist_limit_exceeded", "已达到自定义歌单数量上限", map[string]any{"limit": store.MaxCustomPlaylistsPerUser})
	case errors.Is(err, store.ErrPlaylistItemsLimitExceeded):
		writeError(w, "playlist_limit_exceeded", "歌单曲目数量已达上限", nil)
	default:
		writeError(w, "internal", "歌单读写失败", nil)
	}
}

func formatTrackRequester(rd *domain.Room, requestedBy, onBehalfOf string) string {
	if strings.TrimSpace(onBehalfOf) != "" {
		return strings.TrimSpace(onBehalfOf)
	}
	if rd != nil {
		if m := rd.Member(requestedBy); m != nil && m.Name != "" {
			return m.Name
		}
	}
	return requestedBy
}

func (a *App) resolveEntryFromRoom(ctx context.Context, u *store.User, roomIDVal, entryID string) (store.PlaylistItemInput, error) {
	var found bool
	var isMember bool
	var in store.PlaylistItemInput
	err := a.rt.Read(roomIDVal, func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		isMember = true
		in.RoomID = rd.ID
		in.RoomName = rd.Name
		if rd.Current != nil && rd.Current.ID == entryID {
			found = true
			in.Track = rd.Current.Track
			in.RequestedByName = formatTrackRequester(rd, rd.Current.RequestedBy, rd.Current.OnBehalfOf)
			return
		}
		for _, e := range rd.Queue {
			if e.ID == entryID {
				found = true
				in.Track = e.Track
				in.RequestedByName = formatTrackRequester(rd, e.RequestedBy, e.OnBehalfOf)
				return
			}
		}
		for _, h := range rd.History {
			if h.EntryID == entryID {
				found = true
				in.Track = h.Track
				in.RequestedByName = formatTrackRequester(rd, h.RequestedBy, h.OnBehalfOf)
				return
			}
		}
	})
	if err != nil {
		return store.PlaylistItemInput{}, err
	}
	if !isMember {
		return store.PlaylistItemInput{}, domain.Errf(domain.CodeForbidden, "不是房间成员")
	}
	if !found {
		rec, err := a.st.GetRoomPlayHistoryByEntryID(ctx, roomIDVal, entryID)
		if err != nil {
			return store.PlaylistItemInput{}, domain.Errf("internal", "查询历史记录失败")
		}
		if rec == nil {
			return store.PlaylistItemInput{}, domain.Errf(domain.CodeNotFound, "未找到对应的曲目记录")
		}
		found = true
		in.Track = rec.Track()
		if rec.OnBehalfOf != "" {
			in.RequestedByName = rec.OnBehalfOf
		} else {
			in.RequestedByName = rec.RequestedByName
		}
	}
	if a.rt.CheckTrack(ctx, "favorite", in.Track) {
		return store.PlaylistItemInput{}, domain.ErrContentBlocked()
	}
	chk := a.rt.Filter()
	in.RoomName = filter.SanitizeText(ctx, chk, "room_name", in.RoomName)
	in.RequestedByName = filter.SanitizeText(ctx, chk, "requester", in.RequestedByName)
	return in, nil
}

type playlistItemAddReq struct {
	RoomID          string        `json:"room_id"`
	EntryID         string        `json:"entry_id"`
	Track           *domain.Track `json:"track"`
	RoomName        string        `json:"room_name"`
	RequestedByName string        `json:"requested_by_name"`
}

type fromRoomHistoryReq struct {
	RoomID   string   `json:"room_id"`
	EntryIDs []string `json:"entry_ids"`
}

func (a *App) buildItemInput(ctx context.Context, u *store.User, req playlistItemAddReq) (store.PlaylistItemInput, error) {
	if req.Track != nil {
		t := *req.Track
		t.Source = strings.TrimSpace(t.Source)
		t.SourceID = strings.TrimSpace(t.SourceID)
		t.Title = strings.TrimSpace(t.Title)
		t.Artist = strings.TrimSpace(t.Artist)
		if t.Source == "" || t.SourceID == "" || t.Title == "" {
			return store.PlaylistItemInput{}, domain.Errf(domain.CodeInvalidRequest, "track 缺少 source / source_id / title")
		}
		if err := domain.ValidateTrack(t); err != nil {
			return store.PlaylistItemInput{}, err
		}
		roomName := strings.TrimSpace(req.RoomName)
		reqBy := strings.TrimSpace(req.RequestedByName)
		if a.rt.CheckTrack(ctx, "favorite", t) || a.rt.CheckText(ctx, "favorite_context", roomName, reqBy) {
			return store.PlaylistItemInput{}, domain.ErrContentBlocked()
		}
		return store.PlaylistItemInput{
			Track:           t,
			RoomID:          strings.TrimSpace(req.RoomID),
			RoomName:        roomName,
			RequestedByName: reqBy,
		}, nil
	}
	if strings.TrimSpace(req.RoomID) != "" && strings.TrimSpace(req.EntryID) != "" {
		return a.resolveEntryFromRoom(ctx, u, strings.TrimSpace(req.RoomID), strings.TrimSpace(req.EntryID))
	}
	return store.PlaylistItemInput{}, domain.Errf(domain.CodeInvalidRequest, "需要提供 track 或 room_id + entry_id")
}

func (a *App) resolveFromRoomHistory(ctx context.Context, u *store.User, from *fromRoomHistoryReq) ([]store.PlaylistItemInput, error) {
	if from == nil {
		return nil, nil
	}
	rid := strings.TrimSpace(from.RoomID)
	if rid == "" || len(from.EntryIDs) == 0 {
		return nil, domain.Errf(domain.CodeInvalidRequest, "from_room_history 需要 room_id 和 entry_ids")
	}
	if len(from.EntryIDs) > maxBatchLibraryItems {
		return nil, domain.Errf(domain.CodeInvalidRequest, "一次最多导入 %d 首曲目", maxBatchLibraryItems)
	}

	var isMember bool
	var roomName string
	inMem := make(map[string]store.PlaylistItemInput)
	err := a.rt.Read(rid, func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		isMember = true
		roomName = rd.Name
		if rd.Current != nil {
			inMem[rd.Current.ID] = store.PlaylistItemInput{
				Track:           rd.Current.Track,
				RoomID:          rd.ID,
				RoomName:        rd.Name,
				RequestedByName: formatTrackRequester(rd, rd.Current.RequestedBy, rd.Current.OnBehalfOf),
			}
		}
		for _, h := range rd.History {
			inMem[h.EntryID] = store.PlaylistItemInput{
				Track:           h.Track,
				RoomID:          rd.ID,
				RoomName:        rd.Name,
				RequestedByName: formatTrackRequester(rd, h.RequestedBy, h.OnBehalfOf),
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if !isMember {
		return nil, domain.Errf(domain.CodeForbidden, "不是房间成员")
	}

	recs, err := a.st.ListRoomPlayHistoryByEntryIDs(ctx, rid, from.EntryIDs)
	if err != nil {
		return nil, domain.Errf("internal", "查询房间历史失败")
	}
	byID := make(map[string]store.PlaylistItemInput, len(recs)+len(inMem))
	for k, v := range inMem {
		byID[k] = v
	}
	for _, rec := range recs {
		reqBy := rec.RequestedByName
		if rec.OnBehalfOf != "" {
			reqBy = rec.OnBehalfOf
		}
		byID[rec.EntryID] = store.PlaylistItemInput{
			Track:           rec.Track(),
			RoomID:          rid,
			RoomName:        roomName,
			RequestedByName: reqBy,
		}
	}

	chk := a.rt.Filter()
	out := make([]store.PlaylistItemInput, 0, len(from.EntryIDs))
	for _, eid := range from.EntryIDs {
		it, ok := byID[strings.TrimSpace(eid)]
		if !ok {
			continue
		}
		if a.rt.CheckTrack(ctx, "playlist_import", it.Track) {
			continue
		}
		it.RoomName = filter.SanitizeText(ctx, chk, "room_name", it.RoomName)
		it.RequestedByName = filter.SanitizeText(ctx, chk, "requester", it.RequestedByName)
		out = append(out, it)
	}
	return out, nil
}

func (a *App) filterPlaylistItemsForRead(ctx context.Context, items []store.PlaylistItem) []store.PlaylistItem {
	if items == nil {
		return []store.PlaylistItem{}
	}
	chk := a.rt.Filter()
	if chk == nil || !chk.Enabled() {
		return items
	}
	out := make([]store.PlaylistItem, 0, len(items))
	for _, it := range items {
		if a.rt.CheckTrack(ctx, "playlist_read", it.Track()) {
			continue
		}
		it.RoomName = filter.SanitizeText(ctx, chk, "room_name", it.RoomName)
		it.RequestedByName = filter.SanitizeText(ctx, chk, "requester", it.RequestedByName)
		out = append(out, it)
	}
	return out
}

// ---- Favorites handlers ----

func (a *App) handleListFavorites(w http.ResponseWriter, r *http.Request, u *store.User) {
	pl, err := a.st.GetFavoritesPlaylist(r.Context(), u.ID)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	if pl == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"playlist":    emptyFavoritesSummary(a.clock.Now()),
			"items":       []store.PlaylistItem{},
			"next_cursor": "",
		})
		return
	}
	limit := parseLimit(r, 50, 200)
	q := r.URL.Query().Get("q")
	cursor := r.URL.Query().Get("cursor")
	items, nextCursor, err := a.st.ListPlaylistItems(r.Context(), pl.ID, q, cursor, limit)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	items = a.filterPlaylistItemsForRead(r.Context(), items)
	writeJSON(w, http.StatusOK, map[string]any{
		"playlist":    pl,
		"items":       items,
		"next_cursor": nextCursor,
	})
}

func (a *App) handleAddFavorite(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req playlistItemAddReq
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	in, err := a.buildItemInput(r.Context(), u, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	added, item, err := a.st.AddFavorite(r.Context(), u.ID, in, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added": added,
		"item":  item,
	})
}

func (a *App) handleRemoveFavorite(w http.ResponseWriter, r *http.Request, u *store.User) {
	src := r.PathValue("source")
	srcID := r.PathValue("source_id")
	if src == "" {
		src = r.URL.Query().Get("source")
	}
	if srcID == "" {
		srcID = r.URL.Query().Get("source_id")
	}
	if decoded, err := url.PathUnescape(srcID); err == nil && r.PathValue("source_id") != "" {
		srcID = decoded
	}
	src = strings.TrimSpace(src)
	srcID = strings.TrimSpace(srcID)
	if src == "" || srcID == "" {
		writeError(w, "invalid_request", "缺少 source 或 source_id", nil)
		return
	}
	removed, err := a.st.RemoveFavoriteByTrack(r.Context(), u.ID, src, srcID, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

func (a *App) handleCheckFavorites(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Tracks []store.TrackRef `json:"tracks"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if len(req.Tracks) > maxFavoriteCheckRefs {
		writeError(w, "invalid_request", "一次最多查询 200 首曲目", map[string]any{"limit": maxFavoriteCheckRefs})
		return
	}
	keys, err := a.st.CheckFavoritedTracks(r.Context(), u.ID, req.Tracks)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"favorited": keys})
}

func (a *App) handleExportFavorites(w http.ResponseWriter, r *http.Request, u *store.User) {
	format, clean, ok := parseExportParams(w, r)
	if !ok {
		return
	}
	pl, err := a.st.GetFavoritesPlaylist(r.Context(), u.ID)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	var items []store.PlaylistItem
	meta := map[string]any{"id": store.PlaylistKindFavorites, "name": store.DefaultFavoritesName, "kind": store.PlaylistKindFavorites}
	if pl != nil {
		items, _, err = a.st.ListPlaylistItems(r.Context(), pl.ID, "", "", store.MaxFavoritesItems)
		if err != nil {
			writeStoreLibraryError(w, err)
			return
		}
		items = a.filterPlaylistItemsForRead(r.Context(), items)
		meta = map[string]any{"id": pl.ID, "name": pl.Name, "kind": pl.Kind}
	}
	rows := make([]exportTrackRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, playlistItemToExportRow(it))
	}
	writeTrackExport(w, format, clean, "favorites", meta, rows, a.clock.Now())
}

// ---- Playlists handlers ----

func (a *App) handleListPlaylists(w http.ResponseWriter, r *http.Request, u *store.User) {
	list, err := a.st.ListUserPlaylists(r.Context(), u.ID)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	if len(list) == 0 || list[0].Kind != store.PlaylistKindFavorites {
		list = append([]store.Playlist{emptyFavoritesSummary(a.clock.Now())}, list...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlists": list})
}

func validatePlaylistMeta(name, desc *string) error {
	if name != nil {
		n := strings.TrimSpace(*name)
		rc := utf8.RuneCountInString(n)
		if rc < 1 || rc > maxPlaylistNameRunes {
			return domain.Errf(domain.CodeInvalidRequest, "歌单名称长度需在 1~%d 个字符之间", maxPlaylistNameRunes)
		}
		*name = n
	}
	if desc != nil {
		d := strings.TrimSpace(*desc)
		if utf8.RuneCountInString(d) > maxPlaylistDescRunes {
			return domain.Errf(domain.CodeInvalidRequest, "歌单简介最多 %d 个字符", maxPlaylistDescRunes)
		}
		*desc = d
	}
	return nil
}

func (a *App) handleCreatePlaylist(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Name            string               `json:"name"`
		Description     string               `json:"description"`
		Items           []playlistItemAddReq `json:"items"`
		FromRoomHistory *fromRoomHistoryReq  `json:"from_room_history"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	name := req.Name
	desc := req.Description
	if err := validatePlaylistMeta(&name, &desc); err != nil {
		writeDomainError(w, err)
		return
	}
	if a.rt.CheckText(r.Context(), "playlist_meta", name, desc) {
		writeDomainError(w, domain.ErrContentBlocked())
		return
	}
	if len(req.Items) > maxBatchLibraryItems {
		writeError(w, "invalid_request", "一次最多添加 200 首曲目", map[string]any{"limit": maxBatchLibraryItems})
		return
	}
	inputs := make([]store.PlaylistItemInput, 0, len(req.Items))
	for _, itemReq := range req.Items {
		in, err := a.buildItemInput(r.Context(), u, itemReq)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		inputs = append(inputs, in)
	}
	if req.FromRoomHistory != nil {
		histInputs, err := a.resolveFromRoomHistory(r.Context(), u, req.FromRoomHistory)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		inputs = append(inputs, histInputs...)
	}
	if len(inputs) > maxBatchLibraryItems {
		writeError(w, "invalid_request", "一次最多添加 200 首曲目", map[string]any{"limit": maxBatchLibraryItems})
		return
	}

	pl, addRes, err := a.st.CreateCustomPlaylist(r.Context(), u.ID, name, desc, inputs, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"playlist": pl,
		"added":    addRes.Added,
		"skipped":  addRes.Skipped,
	})
}

func (a *App) resolveUserPlaylistForRead(ctx context.Context, u *store.User, playlistID string) (*store.Playlist, bool, error) {
	if playlistID == store.PlaylistKindFavorites {
		pl, err := a.st.GetFavoritesPlaylist(ctx, u.ID)
		if err != nil {
			return nil, false, err
		}
		if pl == nil {
			return nil, true, nil
		}
		return pl, false, nil
	}
	pl, err := a.st.GetUserPlaylist(ctx, u.ID, playlistID)
	if err != nil {
		return nil, false, err
	}
	return pl, false, nil
}

func (a *App) handleGetPlaylist(w http.ResponseWriter, r *http.Request, u *store.User) {
	pid := r.PathValue("playlist_id")
	pl, isVirtualEmpty, err := a.resolveUserPlaylistForRead(r.Context(), u, pid)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	if isVirtualEmpty {
		writeJSON(w, http.StatusOK, map[string]any{
			"playlist":    emptyFavoritesSummary(a.clock.Now()),
			"items":       []store.PlaylistItem{},
			"next_cursor": "",
		})
		return
	}
	limit := parseLimit(r, 100, 200)
	q := r.URL.Query().Get("q")
	cursor := r.URL.Query().Get("cursor")
	items, nextCursor, err := a.st.ListPlaylistItems(r.Context(), pl.ID, q, cursor, limit)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	items = a.filterPlaylistItemsForRead(r.Context(), items)
	writeJSON(w, http.StatusOK, map[string]any{
		"playlist":    pl,
		"items":       items,
		"next_cursor": nextCursor,
	})
}

func (a *App) handleUpdatePlaylist(w http.ResponseWriter, r *http.Request, u *store.User) {
	pid := r.PathValue("playlist_id")
	if pid == store.PlaylistKindFavorites {
		writeStoreLibraryError(w, store.ErrFavoritesImmutable)
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if req.Name == nil && req.Description == nil {
		writeError(w, "invalid_request", "至少提供 name 或 description", nil)
		return
	}
	if err := validatePlaylistMeta(req.Name, req.Description); err != nil {
		writeDomainError(w, err)
		return
	}
	if (req.Name != nil && a.rt.CheckText(r.Context(), "playlist_meta", *req.Name)) ||
		(req.Description != nil && a.rt.CheckText(r.Context(), "playlist_meta", *req.Description)) {
		writeDomainError(w, domain.ErrContentBlocked())
		return
	}
	pl, err := a.st.UpdateCustomPlaylist(r.Context(), u.ID, pid, req.Name, req.Description, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": pl})
}

func (a *App) handleDeletePlaylist(w http.ResponseWriter, r *http.Request, u *store.User) {
	pid := r.PathValue("playlist_id")
	if pid == store.PlaylistKindFavorites {
		writeStoreLibraryError(w, store.ErrFavoritesImmutable)
		return
	}
	if err := a.st.DeleteCustomPlaylist(r.Context(), u.ID, pid); err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (a *App) handleAddPlaylistItems(w http.ResponseWriter, r *http.Request, u *store.User) {
	pid := r.PathValue("playlist_id")
	var req struct {
		Items           []playlistItemAddReq `json:"items"`
		FromRoomHistory *fromRoomHistoryReq  `json:"from_room_history"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	if len(req.Items) == 0 && req.FromRoomHistory == nil {
		writeError(w, "invalid_request", "需要提供 items 或 from_room_history", nil)
		return
	}
	if len(req.Items) > maxBatchLibraryItems {
		writeError(w, "invalid_request", "一次最多添加 200 首曲目", map[string]any{"limit": maxBatchLibraryItems})
		return
	}
	inputs := make([]store.PlaylistItemInput, 0, len(req.Items))
	for _, itemReq := range req.Items {
		in, err := a.buildItemInput(r.Context(), u, itemReq)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		inputs = append(inputs, in)
	}
	if req.FromRoomHistory != nil {
		histInputs, err := a.resolveFromRoomHistory(r.Context(), u, req.FromRoomHistory)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		inputs = append(inputs, histInputs...)
	}
	if len(inputs) > maxBatchLibraryItems {
		writeError(w, "invalid_request", "一次最多添加 200 首曲目", map[string]any{"limit": maxBatchLibraryItems})
		return
	}

	if pid == store.PlaylistKindFavorites {
		pl, err := a.st.EnsureFavoritesPlaylist(r.Context(), u.ID, a.clock.Now())
		if err != nil {
			writeStoreLibraryError(w, err)
			return
		}
		pid = pl.ID
	}
	res, err := a.st.AddPlaylistItems(r.Context(), u.ID, pid, inputs, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added":   res.Added,
		"skipped": res.Skipped,
		"items":   res.Items,
	})
}

func (a *App) handleRemovePlaylistItem(w http.ResponseWriter, r *http.Request, u *store.User) {
	pid := r.PathValue("playlist_id")
	itemID := r.PathValue("item_id")
	if pid == store.PlaylistKindFavorites {
		pl, err := a.st.GetFavoritesPlaylist(r.Context(), u.ID)
		if err != nil {
			writeStoreLibraryError(w, err)
			return
		}
		if pl == nil {
			writeJSON(w, http.StatusOK, map[string]any{"removed": false})
			return
		}
		pid = pl.ID
	}
	removed, err := a.st.RemovePlaylistItemByID(r.Context(), u.ID, pid, itemID, a.clock.Now())
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

func (a *App) handleExportPlaylist(w http.ResponseWriter, r *http.Request, u *store.User) {
	format, clean, ok := parseExportParams(w, r)
	if !ok {
		return
	}
	pid := r.PathValue("playlist_id")
	pl, isVirtualEmpty, err := a.resolveUserPlaylistForRead(r.Context(), u, pid)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	if isVirtualEmpty {
		writeTrackExport(w, format, clean, "favorites", map[string]any{
			"id": store.PlaylistKindFavorites, "name": store.DefaultFavoritesName, "kind": store.PlaylistKindFavorites,
		}, nil, a.clock.Now())
		return
	}
	maxItems := store.MaxPlaylistItems
	if pl.Kind == store.PlaylistKindFavorites {
		maxItems = store.MaxFavoritesItems
	}
	items, _, err := a.st.ListPlaylistItems(r.Context(), pl.ID, "", "", maxItems)
	if err != nil {
		writeStoreLibraryError(w, err)
		return
	}
	items = a.filterPlaylistItemsForRead(r.Context(), items)
	rows := make([]exportTrackRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, playlistItemToExportRow(it))
	}
	slug := pl.Name
	if pl.Kind == store.PlaylistKindFavorites {
		slug = "favorites"
	}
	writeTrackExport(w, format, clean, slug, map[string]any{
		"id": pl.ID, "name": pl.Name, "kind": pl.Kind, "description": pl.Description,
	}, rows, a.clock.Now())
}

// ---- Shared export helpers ----

type exportTrackRow struct {
	Source          string    `json:"source"`
	SourceID        string    `json:"source_id"`
	Title           string    `json:"title"`
	CleanTitle      string    `json:"clean_title"`
	Artist          string    `json:"artist"`
	CleanQuery      string    `json:"clean_query"`
	DurationSec     *float64  `json:"duration_sec"`
	URL             string    `json:"url"`
	RoomID          string    `json:"room_id,omitempty"`
	RoomName        string    `json:"room_name,omitempty"`
	RequestedByName string    `json:"requested_by_name,omitempty"`
	Timestamp       time.Time `json:"timestamp"`
}

func playlistItemToExportRow(it store.PlaylistItem) exportTrackRow {
	ct := lyrics.CleanTitle(it.Title)
	cq := it.CleanQuery
	if cq == "" {
		cq = lyrics.BuildCleanQuery(it.Title, it.Artist)
	}
	return exportTrackRow{
		Source:          it.Source,
		SourceID:        it.SourceID,
		Title:           it.Title,
		CleanTitle:      ct,
		Artist:          it.Artist,
		CleanQuery:      cq,
		DurationSec:     it.DurationSec,
		URL:             it.URL,
		RoomID:          it.RoomID,
		RoomName:        it.RoomName,
		RequestedByName: it.RequestedByName,
		Timestamp:       it.AddedAt,
	}
}

func parseExportParams(w http.ResponseWriter, r *http.Request) (format string, clean bool, ok bool) {
	format = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	switch format {
	case "csv", "txt", "json":
	default:
		writeError(w, "invalid_request", "format 仅支持 csv、txt 或 json", nil)
		return "", false, false
	}
	cleanParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("clean")))
	clean = cleanParam != "0" && cleanParam != "false"
	return format, clean, true
}

func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func safeFilenameSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
		if b.Len() >= 32 {
			break
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "musicgo"
	}
	return out
}

func formatExportLine(row exportTrackRow, clean bool) string {
	title := row.Title
	if clean && row.CleanTitle != "" {
		title = row.CleanTitle
	}
	artist := strings.TrimSpace(row.Artist)
	if artist == "" || strings.Contains(title, " - ") || strings.Contains(strings.ToLower(title), strings.ToLower(artist)) {
		return title
	}
	return artist + " - " + title
}

func writeTrackExport(w http.ResponseWriter, format string, clean bool, slug string, meta map[string]any, rows []exportTrackRow, now time.Time) {
	if rows == nil {
		rows = []exportTrackRow{}
	}
	fname := fmt.Sprintf("musicgo-%s-%s.%s", safeFilenameSlug(slug), now.UTC().Format("20060102"), format)
	switch format {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM for Excel compatibility
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"Track Name", "Artist Name", "Duration (s)", "Source", "Source URL", "Found In Room", "Added At"})
		for _, r := range rows {
			title := r.Title
			if clean && r.CleanTitle != "" {
				title = r.CleanTitle
			}
			dur := ""
			if r.DurationSec != nil {
				dur = strconv.FormatFloat(*r.DurationSec, 'f', -1, 64)
			}
			_ = cw.Write([]string{
				csvSafeCell(title),
				csvSafeCell(r.Artist),
				dur,
				csvSafeCell(r.Source),
				csvSafeCell(r.URL),
				csvSafeCell(r.RoomName),
				r.Timestamp.UTC().Format(time.RFC3339),
			})
		}
		cw.Flush()
	case "txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		w.WriteHeader(http.StatusOK)
		lines := make([]string, 0, len(rows))
		for _, r := range rows {
			lines = append(lines, formatExportLine(r, clean))
		}
		if len(lines) > 0 {
			_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
		}
	case "json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"export":      meta,
			"exported_at": now.UTC().Format(time.RFC3339),
			"items":       rows,
		})
	}
}
