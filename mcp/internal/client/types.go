package client

import "time"

// User 是 GET /v1/me 的返回。
type User struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	Identities []Identity `json:"identities,omitempty"`
}

// Identity 是绑定的外部身份（展示用）。
type Identity struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
}

// RoomSummary 是 GET /v1/rooms 的列表项。
type RoomSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Revision       int64  `json:"revision"`
	Role           string `json:"role"`
	Kind           string `json:"kind"`
	PlaybackStatus string `json:"playback_status"`
	CurrentEntryID string `json:"current_entry_id"`
}

// Capabilities 是音源能力声明。
type Capabilities struct {
	BackgroundPlayback bool `json:"background_playback"`
}

// Track 是服务端统一曲目结构。
type Track struct {
	Source       string       `json:"source"`
	SourceID     string       `json:"source_id"`
	Title        string       `json:"title"`
	Artist       string       `json:"artist"`
	DurationSec  *float64     `json:"duration_sec"`
	CoverURL     string       `json:"cover_url"`
	URL          string       `json:"url"`
	Capabilities Capabilities `json:"capabilities"`
}

// Entry 是队列/播放条目。
type Entry struct {
	ID          string    `json:"id"`
	Track       Track     `json:"track"`
	RequestedBy string    `json:"requested_by"`
	OnBehalfOf  string    `json:"on_behalf_of"`
	QueuedAt    time.Time `json:"queued_at"`
	SetID       string    `json:"set_id,omitempty"`
}

// Member 是房间成员。
type Member struct {
	UserID   string    `json:"user_id"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

// Settings 是房间设置。
type Settings struct {
	VoteRatio               float64 `json:"vote_ratio"`
	MaxPendingHuman         int     `json:"max_pending_human"`
	MaxPendingAgent         int     `json:"max_pending_agent"`
	OrderMode               string  `json:"order_mode"`
	AutoAdvanceGraceSeconds int     `json:"auto_advance_grace_seconds"`
}

// Playback 是服务端播放状态。position_sec 是快照时刻的推算进度。
type Playback struct {
	EntryID      string     `json:"entry_id"`
	Entry        *Entry     `json:"entry"`
	Status       string     `json:"status"`
	PositionSec  float64    `json:"position_sec"`
	DurationSec  *float64   `json:"duration_sec"`
	BasePosition float64    `json:"base_position_sec"`
	BaseAt       *time.Time `json:"base_at"`
	StartedAt    *time.Time `json:"started_at"`
}

// Votes 是房间当前切歌票统计。
type Votes struct {
	Count     int      `json:"count"`
	Threshold int      `json:"threshold"`
	Voters    []string `json:"voters"`
}

// HistoryItem 是已播出条目。
type HistoryItem struct {
	EntryID     string     `json:"entry_id"`
	Track       Track      `json:"track"`
	RequestedBy string     `json:"requested_by"`
	OnBehalfOf  string     `json:"on_behalf_of"`
	StartedAt   *time.Time `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
}

// Snapshot 是 GET /v1/rooms/{room_id} 的房间快照（只保留 MCP 需要的字段）。
type Snapshot struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Revision   int64         `json:"revision"`
	InviteCode string        `json:"invite_code,omitempty"`
	Settings   Settings      `json:"settings"`
	Members    []Member      `json:"members"`
	Queue      []*Entry      `json:"queue"`
	Playback   Playback      `json:"playback"`
	Votes      Votes         `json:"votes"`
	Online     []string      `json:"online"`
	History    []HistoryItem `json:"history"`
	// DJs 是当前有效的 DJ；QueueVersion 是队列指纹（旧版服务端没有这两项）。
	DJs          []DJGrant `json:"djs"`
	QueueVersion string    `json:"queue_version"`
}

// DJGrant 是一次 DJ 授权。
type DJGrant struct {
	UserID     string    `json:"user_id"`
	GrantedBy  string    `json:"granted_by"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
	MaxPending int       `json:"max_pending"`
}

// BatchOp 是 POST /v1/rooms/{room_id}/queue/batch 的一条操作。
type BatchOp struct {
	Op         string   `json:"op"`
	URL        string   `json:"url,omitempty"`
	Source     string   `json:"source,omitempty"`
	TrackID    string   `json:"track_id,omitempty"`
	OnBehalfOf string   `json:"on_behalf_of,omitempty"`
	Set        string   `json:"set,omitempty"`
	EntryID    string   `json:"entry_id,omitempty"`
	EntryIDs   []string `json:"entry_ids,omitempty"`
	Position   *int     `json:"position,omitempty"`
}

// BatchRequest 是批量编辑队列的请求体。
type BatchRequest struct {
	Ops            []BatchOp `json:"ops"`
	IfQueueVersion string    `json:"if_queue_version,omitempty"`
	DryRun         bool      `json:"dry_run,omitempty"`
}

// BatchOpResult 是一条操作的结果。
type BatchOpResult struct {
	Index int       `json:"index"`
	Op    string    `json:"op"`
	OK    bool      `json:"ok"`
	Entry *Entry    `json:"entry,omitempty"`
	Error *APIError `json:"error,omitempty"`
}

// BatchResult 是批量编辑的结果；被整批拒绝时 Applied=false，Results 里有失败原因。
type BatchResult struct {
	Applied      bool            `json:"applied"`
	DryRun       bool            `json:"dry_run"`
	Results      []BatchOpResult `json:"results"`
	Queue        []*Entry        `json:"queue"`
	QueueVersion string          `json:"queue_version"`
	Playback     Playback        `json:"playback"`
}

// SearchBatchResult 是批量搜索里一个关键词的结果。
type SearchBatchResult struct {
	Query  string    `json:"query"`
	Tracks []Track   `json:"tracks"`
	Error  *APIError `json:"error,omitempty"`
}

// EnqueueRequest 是 POST /v1/rooms/{room_id}/queue 的请求体。
// URL 与 (Source, TrackID) 二选一。
type EnqueueRequest struct {
	URL        string `json:"url,omitempty"`
	Source     string `json:"source,omitempty"`
	TrackID    string `json:"track_id,omitempty"`
	OnBehalfOf string `json:"on_behalf_of,omitempty"`
}

// EnqueueResult 是入队结果。
type EnqueueResult struct {
	Entry    *Entry   `json:"entry"`
	Playback Playback `json:"playback"`
	Revision int64    `json:"revision"`
}

// VoteResult 是投票切歌结果。
type VoteResult struct {
	Counted   bool     `json:"counted"`
	Count     int      `json:"count"`
	Threshold int      `json:"threshold"`
	Skipped   bool     `json:"skipped"`
	Playback  Playback `json:"playback"`
	Revision  int64    `json:"revision"`
}

// SkipResult 是直接切歌结果。
type SkipResult struct {
	Skipped  bool     `json:"skipped"`
	Playback Playback `json:"playback"`
	Revision int64    `json:"revision"`
}

// PlaybackResult 是暂停/继续的结果。
type PlaybackResult struct {
	Playback Playback `json:"playback"`
	Revision int64    `json:"revision"`
}

// Source 是服务端开启的一个音源。
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
