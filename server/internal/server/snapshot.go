package server

import (
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

// ---- 快照（api 与 lark 共用）----

type VotesView struct {
	Count     int      `json:"count"`
	Threshold int      `json:"threshold"`
	Voters    []string `json:"voters"`
}

type Snapshot struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Revision   int64                `json:"revision"`
	CreatedAt  time.Time            `json:"created_at"`
	InviteCode string               `json:"invite_code,omitempty"` // 仅 owner/admin 可见
	Settings   domain.Settings      `json:"settings"`
	Members    []domain.Member      `json:"members"`
	Queue      []*domain.Entry      `json:"queue"`
	Playback   domain.PlaybackView  `json:"playback"`
	Votes      VotesView            `json:"votes"`
	Online     []string             `json:"online"`
	SourceURL  string               `json:"source_url,omitempty"` // AGPL 13：源码地址
	Bindings   []domain.Binding     `json:"bindings"`
	History    []domain.HistoryItem `json:"history"`
	// DJs 是当前有效的 DJ；QueueVersion 是队列指纹，批量编辑时用作 if_queue_version。
	DJs          []domain.DJGrant `json:"djs"`
	QueueVersion string           `json:"queue_version"`
}

// BuildSnapshot 由房间状态 + 运行时信息构建完整快照。
// inviteCode 对非管理员隐藏（showInvite 由调用方按角色决定）。
func BuildSnapshot(r *domain.Room, live Live, now time.Time, showInvite bool) Snapshot {
	snap := Snapshot{
		ID:           r.ID,
		Name:         r.Name,
		Revision:     r.Revision,
		CreatedAt:    r.CreatedAt,
		Settings:     r.Settings,
		Playback:     r.PlaybackView(now),
		Online:       live.OnlineUsers(),
		Bindings:     r.Bindings,
		History:      r.History,
		DJs:          r.ActiveDJs(now),
		QueueVersion: r.QueueVersion(),
		// 空列表一律给 []，不给 null，方便客户端
		Members: []domain.Member{},
		Queue:   []*domain.Entry{},
	}
	if showInvite {
		snap.InviteCode = r.InviteCode
	}
	for _, uid := range r.MemberOrder {
		if m := r.Members[uid]; m != nil {
			snap.Members = append(snap.Members, *m)
		}
	}
	snap.Queue = append(snap.Queue, r.Queue...)
	if snap.History == nil {
		snap.History = []domain.HistoryItem{}
	}
	if snap.Bindings == nil {
		snap.Bindings = []domain.Binding{}
	}
	if snap.Online == nil {
		snap.Online = []string{}
	}
	voters := make([]string, 0, len(r.Votes))
	for v := range r.Votes {
		voters = append(voters, v)
	}
	snap.Votes = VotesView{
		Count:     len(voters),
		Threshold: domain.VoteThreshold(live.OnlineHumans(), r.Settings.VoteRatio),
		Voters:    voters,
	}
	return snap
}
