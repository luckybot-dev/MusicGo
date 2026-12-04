package tools

import (
	"fmt"
	"math"
	"time"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

type capabilitiesOut struct {
	BackgroundPlayback bool `json:"background_playback"`
}

type trackOut struct {
	Source       string          `json:"source"`
	SourceID     string          `json:"source_id"`
	Title        string          `json:"title"`
	Artist       string          `json:"artist"`
	DurationSec  *float64        `json:"duration_sec,omitempty"`
	Duration     string          `json:"duration,omitempty"`
	URL          string          `json:"url,omitempty"`
	CoverURL     string          `json:"cover_url,omitempty"`
	Capabilities capabilitiesOut `json:"capabilities"`
}

type votesOut struct {
	Count     int      `json:"count"`
	Threshold int      `json:"threshold"`
	Needed    int      `json:"needed"`
	Voters    []string `json:"voters,omitempty"`
}

type playbackOut struct {
	EntryID         string    `json:"entry_id,omitempty"`
	Status          string    `json:"status"`
	Track           *trackOut `json:"track,omitempty"`
	RequestedBy     string    `json:"requested_by,omitempty"`
	RequestedByName string    `json:"requested_by_name,omitempty"`
	OnBehalfOf      string    `json:"on_behalf_of,omitempty"`
	IsMine          bool      `json:"is_mine"`
	PositionSec     float64   `json:"position_sec"`
	DurationSec     *float64  `json:"duration_sec,omitempty"`
	RemainingSec    *float64  `json:"remaining_sec,omitempty"`
	ProgressPercent *float64  `json:"progress_percent,omitempty"`
	StartedAt       string    `json:"started_at,omitempty"`
}

type roomStateOut struct {
	RoomID       string   `json:"room_id"`
	Name         string   `json:"name"`
	Revision     int64    `json:"revision"`
	Online       []string `json:"online,omitempty"`
	OnlineHumans int      `json:"online_humans"`
}

type meStateOut struct {
	UserID       string `json:"user_id"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	PendingCount int    `json:"pending_count"`
	PendingLimit *int   `json:"pending_limit,omitempty"`
	Unlimited    bool   `json:"unlimited"`
}

type queueStateOut struct {
	TotalPending int  `json:"total_pending"`
	MyPending    int  `json:"my_pending"`
	MyLimit      *int `json:"my_pending_limit,omitempty"`
	Unlimited    bool `json:"unlimited"`
}

type nowPlayingOut struct {
	Room     roomStateOut  `json:"room"`
	Me       meStateOut    `json:"me"`
	Playback playbackOut   `json:"playback"`
	Votes    votesOut      `json:"votes"`
	Queue    queueStateOut `json:"queue"`
	Notice   string        `json:"notice,omitempty"`
}

type queueEntryOut struct {
	Position        int      `json:"position"`
	EntryID         string   `json:"entry_id"`
	Source          string   `json:"source"`
	SourceID        string   `json:"source_id"`
	Title           string   `json:"title"`
	Artist          string   `json:"artist"`
	DurationSec     *float64 `json:"duration_sec,omitempty"`
	Duration        string   `json:"duration,omitempty"`
	RequestedBy     string   `json:"requested_by"`
	RequestedByName string   `json:"requested_by_name,omitempty"`
	OnBehalfOf      string   `json:"on_behalf_of,omitempty"`
	IsMine          bool     `json:"is_mine"`
	QueuedAt        string   `json:"queued_at,omitempty"`
}

type getQueueOut struct {
	Room      roomStateOut    `json:"room"`
	Entries   []queueEntryOut `json:"entries"`
	Total     int             `json:"total_pending"`
	MyPending int             `json:"my_pending"`
	MyLimit   *int            `json:"my_pending_limit,omitempty"`
	Unlimited bool            `json:"unlimited"`
	Notice    string          `json:"notice,omitempty"`
}

type searchOut struct {
	Source string           `json:"source"`
	Query  string           `json:"query"`
	Count  int              `json:"count"`
	Tracks []searchTrackOut `json:"tracks"`
	// Sources 是可以搜索的音源，换音源时用其中的 id。
	Sources []sourceOut `json:"sources,omitempty"`
	Notice  string      `json:"notice,omitempty"`
}

type searchTrackOut struct {
	Source       string          `json:"source"`
	SourceID     string          `json:"source_id"`
	Title        string          `json:"title"`
	Artist       string          `json:"artist"`
	DurationSec  *float64        `json:"duration_sec,omitempty"`
	Duration     string          `json:"duration,omitempty"`
	URL          string          `json:"url,omitempty"`
	Capabilities capabilitiesOut `json:"capabilities"`
}

type enqueueOut struct {
	RoomID         string   `json:"room_id"`
	EntryID        string   `json:"entry_id"`
	Track          trackOut `json:"track"`
	RequestedBy    string   `json:"requested_by"`
	OnBehalfOf     string   `json:"on_behalf_of,omitempty"`
	PlayingNow     bool     `json:"playing_now"`
	QueuePosition  *int     `json:"queue_position,omitempty"`
	PlaybackStatus string   `json:"playback_status"`
	CurrentEntryID string   `json:"current_entry_id,omitempty"`
	Notice         string   `json:"notice,omitempty"`
}

type retractOut struct {
	RoomID  string `json:"room_id"`
	EntryID string `json:"entry_id"`
	Notice  string `json:"notice"`
}

type voteOut struct {
	RoomID    string      `json:"room_id"`
	EntryID   string      `json:"entry_id"`
	Counted   bool        `json:"counted"`
	Count     int         `json:"count"`
	Threshold int         `json:"threshold"`
	Needed    int         `json:"needed"`
	Skipped   bool        `json:"skipped"`
	Playback  playbackOut `json:"playback"`
	Notice    string      `json:"notice"`
}

type skipOut struct {
	RoomID   string      `json:"room_id"`
	EntryID  string      `json:"entry_id"`
	Skipped  bool        `json:"skipped"`
	Playback playbackOut `json:"playback"`
	Notice   string      `json:"notice"`
}

type playbackControlOut struct {
	RoomID      string  `json:"room_id"`
	Action      string  `json:"action"`
	Status      string  `json:"status"`
	EntryID     string  `json:"entry_id,omitempty"`
	PositionSec float64 `json:"position_sec"`
	Notice      string  `json:"notice,omitempty"`
}

type listRoomsOut struct {
	Rooms  []roomSummaryOut `json:"rooms"`
	Notice string           `json:"notice,omitempty"`
}

type roomSummaryOut struct {
	ID             string `json:"id"`      // 与房间列表的 API 字段一致
	RoomID         string `json:"room_id"` // 便于直接作为其他工具的 room_id 参数
	Name           string `json:"name"`
	Role           string `json:"role"`
	Kind           string `json:"kind"`
	PlaybackStatus string `json:"playback_status"`
	CurrentEntryID string `json:"current_entry_id,omitempty"`
	IsDefault      bool   `json:"is_default,omitempty"`
}

func toTrack(t client.Track) trackOut {
	out := trackOut{
		Source:       t.Source,
		SourceID:     t.SourceID,
		Title:        t.Title,
		Artist:       t.Artist,
		DurationSec:  t.DurationSec,
		URL:          t.URL,
		CoverURL:     t.CoverURL,
		Capabilities: capabilitiesOut{BackgroundPlayback: t.Capabilities.BackgroundPlayback},
	}
	if t.DurationSec != nil {
		out.Duration = humanDuration(*t.DurationSec)
	}
	return out
}

func toSearchTrack(t client.Track) searchTrackOut {
	out := searchTrackOut{
		Source:       t.Source,
		SourceID:     t.SourceID,
		Title:        t.Title,
		Artist:       t.Artist,
		DurationSec:  t.DurationSec,
		URL:          t.URL,
		Capabilities: capabilitiesOut{BackgroundPlayback: t.Capabilities.BackgroundPlayback},
	}
	if t.DurationSec != nil {
		out.Duration = humanDuration(*t.DurationSec)
	}
	return out
}

func toPlayback(p client.Playback, meID string, members map[string]client.Member) playbackOut {
	out := playbackOut{
		EntryID:     p.EntryID,
		Status:      p.Status,
		IsMine:      p.Entry != nil && p.Entry.RequestedBy == meID,
		PositionSec: round1(p.PositionSec),
		DurationSec: p.DurationSec,
	}
	if p.StartedAt != nil {
		out.StartedAt = p.StartedAt.UTC().Format(time.RFC3339)
	}
	if p.DurationSec != nil {
		remaining := math.Max(0, *p.DurationSec-p.PositionSec)
		out.RemainingSec = ptr(round1(remaining))
		if *p.DurationSec > 0 {
			pct := math.Max(0, math.Min(100, p.PositionSec / *p.DurationSec * 100))
			out.ProgressPercent = ptr(round1(pct))
		}
	}
	if p.Entry != nil {
		track := toTrack(p.Entry.Track)
		out.Track = &track
		out.RequestedBy = p.Entry.RequestedBy
		out.OnBehalfOf = p.Entry.OnBehalfOf
		if m, ok := members[p.Entry.RequestedBy]; ok {
			out.RequestedByName = m.Name
		}
	}
	return out
}

func toQueueEntry(position int, e *client.Entry, meID string, members map[string]client.Member) queueEntryOut {
	out := queueEntryOut{
		Position:    position,
		EntryID:     e.ID,
		Source:      e.Track.Source,
		SourceID:    e.Track.SourceID,
		Title:       e.Track.Title,
		Artist:      e.Track.Artist,
		DurationSec: e.Track.DurationSec,
		RequestedBy: e.RequestedBy,
		OnBehalfOf:  e.OnBehalfOf,
		IsMine:      e.RequestedBy == meID,
		QueuedAt:    e.QueuedAt.UTC().Format(time.RFC3339),
	}
	if e.Track.DurationSec != nil {
		out.Duration = humanDuration(*e.Track.DurationSec)
	}
	if m, ok := members[e.RequestedBy]; ok {
		out.RequestedByName = m.Name
	}
	return out
}

func memberMap(snap *client.Snapshot) map[string]client.Member {
	m := make(map[string]client.Member, len(snap.Members))
	for _, member := range snap.Members {
		m[member.UserID] = member
	}
	return m
}

func memberOf(snap *client.Snapshot, userID string) (client.Member, bool) {
	for _, m := range snap.Members {
		if m.UserID == userID {
			return m, true
		}
	}
	return client.Member{}, false
}

func currentRole(snap *client.Snapshot, userID string) string {
	if m, ok := memberOf(snap, userID); ok {
		return m.Role
	}
	return ""
}

// pendingLimit 返回该用户在该房间的待播上限；nil 表示 human owner/admin 不受限。
func pendingLimit(snap *client.Snapshot, kind, role string) *int {
	if kind == "human" && (role == "owner" || role == "admin") {
		return nil
	}
	if kind == "agent" {
		return ptr(snap.Settings.MaxPendingAgent)
	}
	return ptr(snap.Settings.MaxPendingHuman)
}

func pendingCount(snap *client.Snapshot, userID string) int {
	n := 0
	for _, e := range snap.Queue {
		if e != nil && e.RequestedBy == userID {
			n++
		}
	}
	return n
}

func onlineHumans(snap *client.Snapshot) int {
	n := 0
	for _, uid := range snap.Online {
		if m, ok := memberOf(snap, uid); ok && m.Kind == "human" {
			n++
		}
	}
	return n
}

func queueSummary(snap *client.Snapshot, meID, kind, role string) queueStateOut {
	limit := pendingLimit(snap, kind, role)
	out := queueStateOut{
		TotalPending: len(snap.Queue),
		MyPending:    pendingCount(snap, meID),
		MyLimit:      limit,
		Unlimited:    limit == nil,
	}
	return out
}

func meState(snap *client.Snapshot, u *client.User) meStateOut {
	role := currentRole(snap, u.ID)
	limit := pendingLimit(snap, u.Kind, role)
	return meStateOut{
		UserID:       u.ID,
		Kind:         u.Kind,
		Name:         u.Name,
		Role:         role,
		PendingCount: pendingCount(snap, u.ID),
		PendingLimit: limit,
		Unlimited:    limit == nil,
	}
}

func ptr[T any](v T) *T { return &v }

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func playbackNotice(p client.Playback) string {
	switch p.Status {
	case "playing":
		if p.Entry != nil {
			return fmt.Sprintf("正在播放《%s》。", p.Entry.Track.Title)
		}
		return "正在播放。"
	case "paused":
		if p.Entry != nil {
			return fmt.Sprintf("当前已暂停：《%s》。", p.Entry.Track.Title)
		}
		return "当前已暂停。"
	default:
		return "当前没有正在播放的曲目（idle）。可以调用 get_queue 查看待播队列，或用 search_tracks + enqueue_track 点歌。"
	}
}

type sourceOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
