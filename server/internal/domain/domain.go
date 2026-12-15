// Package domain 是 MusicGo 的纯领域逻辑：房间、成员、队列、播放、投票与权限。
// 它不依赖 HTTP、数据库与系统时钟（时钟通过 Clock 注入），因此可完全离线测试。
package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

// ---- 基础设施 ----

type Clock interface{ Now() time.Time }

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

const (
	KindHuman = "human"
	KindAgent = "agent"

	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"

	StatusPlaying = "playing"
	StatusPaused  = "paused"
	StatusIdle    = "idle"

	OrderFair = "fair"
	OrderFIFO = "fifo"
)

// NewID 生成带前缀的随机 ID，如 u_/r_/e_。
func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand 失败属于不可恢复的环境问题
	}
	return prefix + hex.EncodeToString(b)
}

// NewToken 生成令牌原文（只在创建时展示一次，服务端只存哈希）。
func NewToken() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "mgt_" + hex.EncodeToString(b)
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

const inviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789"

func NewInviteCode() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	var sb strings.Builder
	for i := range b {
		sb.WriteByte(inviteAlphabet[int(b[i])%len(inviteAlphabet)])
	}
	return sb.String()
}

// ---- 错误 ----

// Error 带稳定错误码的领域错误；API 层据此映射 HTTP 状态。
type Error struct {
	Code    string
	Message string
	Details map[string]any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func ErrDetails(code, message string, details map[string]any) *Error {
	return &Error{Code: code, Message: message, Details: details}
}

const (
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeInvalidRequest     = "invalid_request"
	CodeStaleEntry         = "stale_entry"
	CodeDuplicateTrack     = "duplicate_track"
	CodeQueueLimitExceeded = "queue_limit_exceeded"
	CodeInviteInvalid      = "invite_invalid"
	CodeContentBlocked     = filter.CodeContentBlocked
)

// ErrContentBlocked 返回固定内容拦截错误（不回显输入、标题或命中词）。
func ErrContentBlocked() *Error {
	return &Error{Code: CodeContentBlocked, Message: filter.BlockedMessage}
}

// ---- 音源无关的曲目结构 ----

type Capabilities struct {
	BackgroundPlayback bool `json:"background_playback"`
	// AudioStream 表示音频由本服务转发，客户端用普通音频播放器播放
	//（先 POST /v1/rooms/{id}/playback/stream 换取地址）。
	AudioStream bool `json:"audio_stream,omitempty"`
}

type Track struct {
	Source       string       `json:"source"`
	SourceID     string       `json:"source_id"`
	Title        string       `json:"title"`
	Artist       string       `json:"artist"`
	DurationSec  *float64     `json:"duration_sec"` // nil 表示时长未知，等客户端上报播完
	CoverURL     string       `json:"cover_url"`
	URL          string       `json:"url"`
	Capabilities Capabilities `json:"capabilities"`
}

func (t Track) SameAs(o Track) bool { return t.Source == o.Source && t.SourceID == o.SourceID }

// ---- 房间实体 ----

type Member struct {
	UserID   string    `json:"user_id"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

type Entry struct {
	ID          string    `json:"id"`
	Track       Track     `json:"track"`
	RequestedBy string    `json:"requested_by"`
	OnBehalfOf  string    `json:"on_behalf_of,omitempty"` // 仅展示，不带来任何权限
	QueuedAt    time.Time `json:"queued_at"`
	// SetID 非空表示属于 DJ 的一个段落（set）：同一段落的条目在队列里连续，
	// 别人的点歌不会插进段落中间。
	SetID string `json:"set_id,omitempty"`
}

type HistoryItem struct {
	EntryID     string    `json:"entry_id"`
	Track       Track     `json:"track"`
	RequestedBy string    `json:"requested_by"`
	OnBehalfOf  string    `json:"on_behalf_of,omitempty"` // 仅展示，不带来任何权限
	SetID       string    `json:"set_id,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at"`
}

type Binding struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
}

type Settings struct {
	Name                    string  `json:"name"`
	VoteRatio               float64 `json:"vote_ratio"`
	MaxPendingHuman         int     `json:"max_pending_human"`
	MaxPendingAgent         int     `json:"max_pending_agent"`
	OrderMode               string  `json:"order_mode"` // fair | fifo
	AutoAdvanceGraceSeconds int     `json:"auto_advance_grace_seconds"`
}

// MaxTrackDurationSec 是曲目时长的上限（7 天），防止 duration 换算溢出与恶意值。
const MaxTrackDurationSec = 7 * 24 * 3600

// ValidateTrack 校验曲目元数据（时长上下限），入队前调用。
func ValidateTrack(t Track) error {
	if t.DurationSec == nil {
		return nil
	}
	d := *t.DurationSec
	if math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 || d > MaxTrackDurationSec {
		return Errf(CodeInvalidRequest, "时长无效（需 > 0 且 ≤ %d 秒）", MaxTrackDurationSec)
	}
	return nil
}

func DefaultSettings(name string) Settings {
	return Settings{
		Name:                    name,
		VoteRatio:               0.5,
		MaxPendingHuman:         5,
		MaxPendingAgent:         2,
		OrderMode:               OrderFair,
		AutoAdvanceGraceSeconds: 3,
	}
}

// SettingsPatch 用于 PATCH：nil 字段保持不变。
type SettingsPatch struct {
	Name                    *string
	VoteRatio               *float64
	MaxPendingHuman         *int
	MaxPendingAgent         *int
	OrderMode               *string
	AutoAdvanceGraceSeconds *int
}

func (s Settings) Apply(p SettingsPatch) (Settings, error) {
	out := s
	if p.Name != nil {
		if strings.TrimSpace(*p.Name) == "" {
			return s, Errf(CodeInvalidRequest, "房间名不能为空")
		}
		out.Name = *p.Name
	}
	if p.VoteRatio != nil {
		if *p.VoteRatio <= 0 || *p.VoteRatio > 1 {
			return s, Errf(CodeInvalidRequest, "vote_ratio 必须在 (0,1] 区间")
		}
		out.VoteRatio = *p.VoteRatio
	}
	if p.MaxPendingHuman != nil {
		if *p.MaxPendingHuman < 0 {
			return s, Errf(CodeInvalidRequest, "max_pending_human 不能为负")
		}
		out.MaxPendingHuman = *p.MaxPendingHuman
	}
	if p.MaxPendingAgent != nil {
		if *p.MaxPendingAgent < 0 {
			return s, Errf(CodeInvalidRequest, "max_pending_agent 不能为负")
		}
		out.MaxPendingAgent = *p.MaxPendingAgent
	}
	if p.OrderMode != nil {
		if *p.OrderMode != OrderFair && *p.OrderMode != OrderFIFO {
			return s, Errf(CodeInvalidRequest, "order_mode 只能是 fair 或 fifo")
		}
		out.OrderMode = *p.OrderMode
	}
	if p.AutoAdvanceGraceSeconds != nil {
		if *p.AutoAdvanceGraceSeconds < 0 {
			return s, Errf(CodeInvalidRequest, "auto_advance_grace_seconds 不能为负")
		}
		out.AutoAdvanceGraceSeconds = *p.AutoAdvanceGraceSeconds
	}
	return out, nil
}

// Event 一次房间变更产生的事件；Revision 由 emit 顺序分配，严格递增。
type Event struct {
	Revision int64          `json:"revision"`
	Type     string         `json:"type"`
	Payload  map[string]any `json:"payload,omitempty"`
	At       time.Time      `json:"at"`
}

// Actor 是一次请求的执行者（身份已由外层解析）。
type Actor struct {
	UserID string
	Name   string
	Kind   string // human | agent
	Role   string // owner | admin | member；非成员为 ""
}

func (a Actor) IsAdmin() bool { return a.Role == RoleOwner || a.Role == RoleAdmin }

// VoteResult 是投票/无法播放上报的结果。
type VoteResult struct {
	Counted   bool `json:"counted"`
	Count     int  `json:"count"`
	Threshold int  `json:"threshold"`
	Skipped   bool `json:"skipped"`
}

// Room 是房间的全部持久状态。JSON 序列化后由 store 保存。
type Room struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Revision     int64               `json:"revision"`
	InviteCode   string              `json:"invite_code"`
	CreatedAt    time.Time           `json:"created_at"`
	Settings     Settings            `json:"settings"`
	Members      map[string]*Member  `json:"members"`
	MemberOrder  []string            `json:"member_order"`
	Queue        []*Entry            `json:"queue"` // pending，按播放顺序
	Current      *Entry              `json:"current,omitempty"`
	Status       string              `json:"status"`
	BasePosition float64             `json:"base_position_sec"`
	BaseAt       time.Time           `json:"base_at"` // paused 时为零值
	StartedAt    time.Time           `json:"started_at"`
	Votes        map[string]string   `json:"votes"` // voter → skip | unplayable
	History      []HistoryItem       `json:"history"`
	Bindings     []Binding           `json:"bindings"`
	DJs          map[string]*DJGrant `json:"djs,omitempty"` // user_id → DJ 授权（含可能已到期未清理的）
}

// CreateRoom 创建房间，创建者为 owner。revision 从 1（room_created）开始。
func CreateRoom(a Actor, id, name string, now time.Time) (*Room, Event, error) {
	if a.Role != "" {
		return nil, Event{}, Errf(CodeInvalidRequest, "创建者不能已是成员")
	}
	if strings.TrimSpace(name) == "" {
		return nil, Event{}, Errf(CodeInvalidRequest, "房间名不能为空")
	}
	r := &Room{
		ID:          id,
		Name:        name,
		InviteCode:  NewInviteCode(),
		CreatedAt:   now,
		Settings:    DefaultSettings(name),
		Members:     map[string]*Member{},
		MemberOrder: []string{},
		Status:      StatusIdle,
		Votes:       map[string]string{},
	}
	m := &Member{UserID: a.UserID, Name: a.Name, Kind: a.Kind, Role: RoleOwner, JoinedAt: now}
	r.Members[a.UserID] = m
	r.MemberOrder = append(r.MemberOrder, a.UserID)
	ev := r.emit("room_created", map[string]any{"name": name, "owner": a.UserID}, now)
	return r, ev, nil
}

func (r *Room) emit(typ string, payload map[string]any, now time.Time) Event {
	r.Revision++
	if payload == nil {
		payload = map[string]any{}
	}
	return Event{Revision: r.Revision, Type: typ, Payload: payload, At: now}
}

func (r *Room) Member(userID string) *Member { return r.Members[userID] }

func (r *Room) CurrentID() string {
	if r.Current == nil {
		return ""
	}
	return r.Current.ID
}

func (r *Room) Actor(userID string) Actor {
	m := r.Members[userID]
	if m == nil {
		return Actor{UserID: userID}
	}
	return Actor{UserID: userID, Name: m.Name, Kind: m.Kind, Role: m.Role}
}

// PositionAt 推算当前进度：playing 时 = 基准进度 +（now - 基准时间）。
// 该公式对服务重启天然成立：持久化的就是两个基准值。
func (r *Room) PositionAt(now time.Time) float64 {
	if r.Current == nil || r.Status != StatusPlaying {
		return r.BasePosition
	}
	d := now.Sub(r.BaseAt).Seconds()
	if d < 0 {
		d = 0
	}
	return r.BasePosition + d
}

// NextAdvanceAt 返回下一次自动切歌应发生的时刻（时长已知且 playing 时）：
// 当推算进度达到 时长+宽限 的时刻，即 base_at + (时长+宽限-基准进度)。
// 时长在入队时已校验上限，这里再防御性钳制，确保不溢出 time.Duration。
func (r *Room) NextAdvanceAt() (time.Time, bool) {
	if r.Current == nil || r.Status != StatusPlaying || r.Current.Track.DurationSec == nil {
		return time.Time{}, false
	}
	wait := *r.Current.Track.DurationSec + float64(r.Settings.AutoAdvanceGraceSeconds) - r.BasePosition
	if wait < 0 {
		wait = 0
	}
	maxWait := float64(MaxTrackDurationSec) + float64(r.Settings.AutoAdvanceGraceSeconds)
	if wait > maxWait {
		wait = maxWait
	}
	return r.BaseAt.Add(time.Duration(wait * float64(time.Second))), true
}

// NextWakeAt 返回调度器下一次需要调用 Tick 的时刻：自动切歌或 DJ 到期，取较早者。
func (r *Room) NextWakeAt() (time.Time, bool) {
	at, ok := r.NextAdvanceAt()
	if dj, ok2 := r.nextDJExpiry(); ok2 && (!ok || dj.Before(at)) {
		at, ok = dj, true
	}
	return at, ok
}

// VoteThreshold 计算切歌门槛：在线收听 human 数 × 比例，向上取整，至少 1。
func VoteThreshold(onlineHumans int, ratio float64) int {
	t := int(math.Ceil(ratio * float64(onlineHumans)))
	if t < 1 {
		t = 1
	}
	return t
}

func (r *Room) VoteCount() int { return len(r.Votes) }

// PlaybackView 是快照中的播放状态。
type PlaybackView struct {
	EntryID      string     `json:"entry_id"`
	Entry        *Entry     `json:"entry"` // 完整条目（曲目/点歌人/on_behalf_of），idle 时为 null
	Status       string     `json:"status"`
	PositionSec  float64    `json:"position_sec"`
	DurationSec  *float64   `json:"duration_sec"`
	BasePosition float64    `json:"base_position_sec"`
	BaseAt       *time.Time `json:"base_at"`
	StartedAt    *time.Time `json:"started_at"`
}

func (r *Room) PlaybackView(now time.Time) PlaybackView {
	v := PlaybackView{Status: StatusIdle}
	if r.Current == nil {
		return v
	}
	v.EntryID = r.Current.ID
	v.Entry = r.Current
	v.Status = r.Status
	v.DurationSec = r.Current.Track.DurationSec
	v.PositionSec = r.PositionAt(now)
	v.BasePosition = r.BasePosition
	if !r.BaseAt.IsZero() {
		b := r.BaseAt
		v.BaseAt = &b
	}
	if !r.StartedAt.IsZero() {
		s := r.StartedAt
		v.StartedAt = &s
	}
	return v
}

func (r *Room) trackJSON(e *Entry) map[string]any {
	m := map[string]any{"id": e.ID, "track": e.Track, "requested_by": e.RequestedBy, "on_behalf_of": e.OnBehalfOf, "queued_at": e.QueuedAt}
	if e.SetID != "" {
		m["set_id"] = e.SetID
	}
	return m
}
