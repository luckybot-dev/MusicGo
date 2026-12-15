package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

const (
	defaultSessionGapMinutes = 60
	minSessionGapMinutes     = 15
	maxSessionGapMinutes     = 720
	defaultMaxSessions       = 20
	maxAllowedSessions       = 50
	maxHistoryExportItems    = 500
)

type sessionHistoryItem struct {
	EntryID         string       `json:"entry_id"`
	SetID           string       `json:"set_id,omitempty"`
	Track           domain.Track `json:"track"`
	CleanQuery      string       `json:"clean_query"`
	RequestedBy     string       `json:"requested_by"`
	RequestedByName string       `json:"requested_by_name"`
	OnBehalfOf      string       `json:"on_behalf_of,omitempty"`
	EndReason       string       `json:"end_reason,omitempty"`
	Ongoing         bool         `json:"ongoing,omitempty"`
	StartedAt       time.Time    `json:"started_at"`
	EndedAt         time.Time    `json:"ended_at"`
}

type historySession struct {
	SessionKey string               `json:"session_key"`
	StartedAt  time.Time            `json:"started_at"`
	EndedAt    time.Time            `json:"ended_at"`
	Ongoing    bool                 `json:"ongoing"`
	TrackCount int                  `json:"track_count"`
	DJSets     []string             `json:"dj_sets"`
	Items      []sessionHistoryItem `json:"items"`
}

func (a *App) buildSessionItemFromHistory(ctx context.Context, rec store.PlayHistoryRecord) (sessionHistoryItem, bool) {
	trk := rec.Track()
	if a.rt.CheckTrack(ctx, "history_sessions", trk) {
		return sessionHistoryItem{}, false
	}
	chk := a.rt.Filter()
	reqName := filter.SanitizeText(ctx, chk, "requester", rec.RequestedByName)
	onBehalf := filter.SanitizeText(ctx, chk, "on_behalf_of", rec.OnBehalfOf)
	return sessionHistoryItem{
		EntryID:         rec.EntryID,
		SetID:           rec.SetID,
		Track:           trk,
		CleanQuery:      lyrics.BuildCleanQuery(trk.Title, trk.Artist),
		RequestedBy:     rec.RequestedBy,
		RequestedByName: reqName,
		OnBehalfOf:      onBehalf,
		EndReason:       rec.EndReason,
		StartedAt:       rec.StartedAt,
		EndedAt:         rec.EndedAt,
	}, true
}

func (a *App) handleHistorySessions(w http.ResponseWriter, r *http.Request, u *store.User) {
	rid := roomID(r)
	gapMin := defaultSessionGapMinutes
	if s := strings.TrimSpace(r.URL.Query().Get("gap_minutes")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < minSessionGapMinutes || n > maxSessionGapMinutes {
			writeError(w, "invalid_request", fmt.Sprintf("gap_minutes 必须在 %d~%d 之间", minSessionGapMinutes, maxSessionGapMinutes), nil)
			return
		}
		gapMin = n
	}
	limitSessions := defaultMaxSessions
	if s := strings.TrimSpace(r.URL.Query().Get("limit_sessions")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxAllowedSessions {
			writeError(w, "invalid_request", fmt.Sprintf("limit_sessions 必须在 1~%d 之间", maxAllowedSessions), nil)
			return
		}
		limitSessions = n
	}
	var beforePtr *time.Time
	if s := strings.TrimSpace(r.URL.Query().Get("before")); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			writeError(w, "invalid_request", "before 必须是合法的 RFC3339 时间", nil)
			return
		}
		utc := t.UTC()
		beforePtr = &utc
	}

	var isMember bool
	var ongoingItem *sessionHistoryItem
	now := a.clock.Now()
	err := a.rt.Read(rid, func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		isMember = true
		if beforePtr == nil && rd.Current != nil {
			if !a.rt.CheckTrack(r.Context(), "history_sessions", rd.Current.Track) {
				chk := a.rt.Filter()
				reqName := rd.Current.RequestedBy
				if m := rd.Member(rd.Current.RequestedBy); m != nil && m.Name != "" {
					reqName = m.Name
				}
				reqName = filter.SanitizeText(r.Context(), chk, "requester", reqName)
				onBehalf := filter.SanitizeText(r.Context(), chk, "on_behalf_of", rd.Current.OnBehalfOf)
				startedAt := rd.StartedAt
				if startedAt.IsZero() {
					startedAt = now
				}
				ongoingItem = &sessionHistoryItem{
					EntryID:         rd.Current.ID,
					SetID:           rd.Current.SetID,
					Track:           rd.Current.Track,
					CleanQuery:      lyrics.BuildCleanQuery(rd.Current.Track.Title, rd.Current.Track.Artist),
					RequestedBy:     rd.Current.RequestedBy,
					RequestedByName: reqName,
					OnBehalfOf:      onBehalf,
					Ongoing:         true,
					StartedAt:       startedAt,
					EndedAt:         now,
				}
			}
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !isMember {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}

	recs, err := a.st.ListRoomPlayHistory(r.Context(), rid, beforePtr, 1000)
	if err != nil {
		writeError(w, "internal", "读取播放历史失败", nil)
		return
	}

	// Reverse records to chronological (oldest-first) for natural idle-gap grouping.
	chron := make([]sessionHistoryItem, 0, len(recs)+1)
	for i := len(recs) - 1; i >= 0; i-- {
		if item, ok := a.buildSessionItemFromHistory(r.Context(), recs[i]); ok {
			chron = append(chron, item)
		}
	}
	if ongoingItem != nil {
		chron = append(chron, *ongoingItem)
	}

	idleGap := time.Duration(gapMin) * time.Minute
	var grouped []historySession
	for _, it := range chron {
		if len(grouped) == 0 {
			grouped = append(grouped, newHistorySession(it))
			continue
		}
		last := &grouped[len(grouped)-1]
		if it.StartedAt.Sub(last.EndedAt) > idleGap {
			grouped = append(grouped, newHistorySession(it))
			continue
		}
		appendToHistorySession(last, it)
	}

	// Reverse sessions so the newest session appears first; keep items inside each session chronological.
	for i, j := 0, len(grouped)-1; i < j; i, j = i+1, j-1 {
		grouped[i], grouped[j] = grouped[j], grouped[i]
	}
	if len(grouped) > limitSessions {
		grouped = grouped[:limitSessions]
	}
	if grouped == nil {
		grouped = []historySession{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"gap_minutes": gapMin,
		"sessions":    grouped,
	})
}

func newHistorySession(it sessionHistoryItem) historySession {
	djSets := []string{}
	if it.SetID != "" {
		djSets = append(djSets, it.SetID)
	}
	return historySession{
		SessionKey: fmt.Sprintf("%d-%s", it.StartedAt.Unix(), it.EntryID),
		StartedAt:  it.StartedAt,
		EndedAt:    it.EndedAt,
		Ongoing:    it.Ongoing,
		TrackCount: 1,
		DJSets:     djSets,
		Items:      []sessionHistoryItem{it},
	}
}

func appendToHistorySession(sess *historySession, it sessionHistoryItem) {
	sess.Items = append(sess.Items, it)
	sess.TrackCount = len(sess.Items)
	if it.EndedAt.After(sess.EndedAt) {
		sess.EndedAt = it.EndedAt
	}
	if it.Ongoing {
		sess.Ongoing = true
	}
	if it.SetID != "" {
		found := false
		for _, s := range sess.DJSets {
			if s == it.SetID {
				found = true
				break
			}
		}
		if !found {
			sess.DJSets = append(sess.DJSets, it.SetID)
		}
	}
}

func (a *App) handleHistoryExport(w http.ResponseWriter, r *http.Request, u *store.User) {
	format, clean, ok := parseExportParams(w, r)
	if !ok {
		return
	}
	rid := roomID(r)

	var isMember bool
	var roomName string
	var curRow *exportTrackRow
	var curEntryID string
	now := a.clock.Now()
	err := a.rt.Read(rid, func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		isMember = true
		roomName = rd.Name
		if rd.Current != nil && !a.rt.CheckTrack(r.Context(), "history_export", rd.Current.Track) {
			chk := a.rt.Filter()
			curEntryID = rd.Current.ID
			reqName := filter.SanitizeText(r.Context(), chk, "requester", formatTrackRequester(rd, rd.Current.RequestedBy, rd.Current.OnBehalfOf))
			startedAt := rd.StartedAt
			if startedAt.IsZero() {
				startedAt = now
			}
			curRow = &exportTrackRow{
				Source:          rd.Current.Track.Source,
				SourceID:        rd.Current.Track.SourceID,
				Title:           rd.Current.Track.Title,
				CleanTitle:      lyrics.CleanTitle(rd.Current.Track.Title),
				Artist:          rd.Current.Track.Artist,
				CleanQuery:      lyrics.BuildCleanQuery(rd.Current.Track.Title, rd.Current.Track.Artist),
				DurationSec:     rd.Current.Track.DurationSec,
				URL:             rd.Current.Track.URL,
				RoomID:          rid,
				RoomName:        filter.SanitizeText(r.Context(), chk, "room_name", rd.Name),
				RequestedByName: reqName,
				Timestamp:       startedAt,
			}
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !isMember {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}

	var recs []store.PlayHistoryRecord
	includeCurrent := false
	rawIDs := strings.TrimSpace(r.URL.Query().Get("entry_ids"))
	if rawIDs != "" {
		parts := strings.Split(rawIDs, ",")
		ids := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if curEntryID != "" && p == curEntryID {
				includeCurrent = true
			}
			ids = append(ids, p)
		}
		if len(ids) > maxHistoryExportItems {
			writeError(w, "invalid_request", fmt.Sprintf("一次最多导出 %d 条历史记录", maxHistoryExportItems), nil)
			return
		}
		if len(ids) > 0 {
			recs, err = a.st.ListRoomPlayHistoryByEntryIDs(r.Context(), rid, ids)
		}
	} else {
		var fromPtr, toPtr *time.Time
		if s := strings.TrimSpace(r.URL.Query().Get("from")); s != "" {
			t, parseErr := time.Parse(time.RFC3339Nano, s)
			if parseErr != nil {
				writeError(w, "invalid_request", "from 必须是合法的 RFC3339 时间", nil)
				return
			}
			utc := t.UTC()
			fromPtr = &utc
		}
		if s := strings.TrimSpace(r.URL.Query().Get("to")); s != "" {
			t, parseErr := time.Parse(time.RFC3339Nano, s)
			if parseErr != nil {
				writeError(w, "invalid_request", "to 必须是合法的 RFC3339 时间", nil)
				return
			}
			utc := t.UTC()
			toPtr = &utc
		}
		recs, err = a.st.ListRoomPlayHistoryRange(r.Context(), rid, fromPtr, toPtr, 200)
		// Reverse newest-first into chronological order for export
		for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
			recs[i], recs[j] = recs[j], recs[i]
		}
	}
	if err != nil {
		writeError(w, "internal", "读取播放历史失败", nil)
		return
	}

	chk := a.rt.Filter()
	safeRoomName := filter.SanitizeText(r.Context(), chk, "room_name", roomName)
	rows := make([]exportTrackRow, 0, len(recs)+1)
	for _, rec := range recs {
		trk := rec.Track()
		if a.rt.CheckTrack(r.Context(), "history_export", trk) {
			continue
		}
		reqName := rec.RequestedByName
		if rec.OnBehalfOf != "" {
			reqName = rec.OnBehalfOf
		}
		reqName = filter.SanitizeText(r.Context(), chk, "requester", reqName)
		rows = append(rows, exportTrackRow{
			Source:          trk.Source,
			SourceID:        trk.SourceID,
			Title:           trk.Title,
			CleanTitle:      lyrics.CleanTitle(trk.Title),
			Artist:          trk.Artist,
			CleanQuery:      lyrics.BuildCleanQuery(trk.Title, trk.Artist),
			DurationSec:     trk.DurationSec,
			URL:             trk.URL,
			RoomID:          rid,
			RoomName:        safeRoomName,
			RequestedByName: reqName,
			Timestamp:       rec.StartedAt,
		})
	}
	if includeCurrent && curRow != nil {
		rows = append(rows, *curRow)
	}

	writeTrackExport(w, format, clean, safeRoomName+"-history", map[string]any{
		"room_id":   rid,
		"room_name": safeRoomName,
	}, rows, now)
}
