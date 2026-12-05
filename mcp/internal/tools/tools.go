package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

func (t *toolset) listRooms(ctx context.Context, _ *mcp.CallToolRequest, _ listRoomsIn) (*mcp.CallToolResult, listRoomsOut, error) {
	rooms, err := t.client.ListRooms(ctx)
	if err != nil {
		return t.callFailed[listRoomsOut](opRead, "", "", err)
	}
	out := listRoomsOut{Rooms: make([]roomSummaryOut, 0, len(rooms))}
	for _, r := range rooms {
		item := roomSummaryOut{
			ID:             r.ID,
			RoomID:         r.ID,
			Name:           r.Name,
			Role:           r.Role,
			Kind:           r.Kind,
			PlaybackStatus: r.PlaybackStatus,
			CurrentEntryID: r.CurrentEntryID,
			IsDefault:      t.defaultRoomID != "" && r.ID == t.defaultRoomID,
		}
		out.Rooms = append(out.Rooms, item)
	}
	if len(out.Rooms) == 0 {
		out.Notice = "你还没有加入任何房间。下一步建议：请房主提供邀请码并邀请你加入；加入后重新调用 list_rooms。"
	} else {
		out.Notice = "把 room_id 传给 get_now_playing、get_queue、enqueue_track 等工具；省略 room_id 时会使用 MUSICGO_ROOM_ID（若已配置）。"
	}
	return nil, out, nil
}

func (t *toolset) getNowPlaying(ctx context.Context, _ *mcp.CallToolRequest, in getNowPlayingIn) (*mcp.CallToolResult, nowPlayingOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[nowPlayingOut](err.Error())
	}
	snap, me, err := t.requireRoomMembership(ctx, roomID)
	if err != nil {
		return t.callFailed[nowPlayingOut](opRead, roomID, "", err)
	}
	members := memberMap(snap)
	queue := queueSummary(snap, me.ID, me.Kind, currentRole(snap, me.ID))
	votes := votesOut{
		Count:     snap.Votes.Count,
		Threshold: snap.Votes.Threshold,
		Needed:    maxInt(0, snap.Votes.Threshold-snap.Votes.Count),
		Voters:    snap.Votes.Voters,
	}
	out := nowPlayingOut{
		Room:     t.roomState(snap),
		Me:       meState(snap, me),
		Playback: toPlayback(snap.Playback, me.ID, members),
		Votes:    votes,
		Queue:    queue,
		Notice:   playbackNotice(snap.Playback),
	}
	if snap.Playback.Status == "idle" && len(snap.Queue) > 0 {
		out.Notice += fmt.Sprintf(" 队列中还有 %d 首待播。", len(snap.Queue))
	}
	return nil, out, nil
}

func (t *toolset) getQueue(ctx context.Context, _ *mcp.CallToolRequest, in getQueueIn) (*mcp.CallToolResult, getQueueOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[getQueueOut](err.Error())
	}
	snap, me, err := t.requireRoomMembership(ctx, roomID)
	if err != nil {
		return t.callFailed[getQueueOut](opRead, roomID, "", err)
	}
	entries, version, err := t.client.QueueVersioned(ctx, roomID)
	if err != nil {
		return t.callFailed[getQueueOut](opRead, roomID, "", err)
	}
	members := memberMap(snap)
	role := currentRole(snap, me.ID)
	limit := pendingLimit(snap, me.ID, me.Kind, role)
	out := getQueueOut{
		Room:         t.roomState(snap),
		QueueVersion: version,
		DJs:          djsOut(snap),
		Entries:      make([]queueEntryOut, 0, len(entries)),
		Total:        len(entries),
		MyPending:    pendingCount(snap, me.ID),
		MyLimit:      limit,
		Unlimited:    limit == nil,
	}
	for i, e := range entries {
		if e == nil {
			continue
		}
		out.Entries = append(out.Entries, toQueueEntry(i+1, e, me.ID, members))
	}
	if len(out.Entries) == 0 {
		out.Notice = "待播队列为空（正在播放的曲目不在队列里；用 get_now_playing 查看当前播放）。"
	} else {
		out.Notice = "以上是待播顺序，不含正在播放的曲目。撤回自己点的歌请传对应 entry_id；切歌/投票请用 get_now_playing 的 playback.entry_id。"
	}
	if out.MyLimit != nil && out.MyPending >= *out.MyLimit {
		out.Notice += fmt.Sprintf(" 你的待播歌曲已达上限（%d/%d），再点会被拒绝；可先撤回一首或等待播放。", out.MyPending, *out.MyLimit)
	}
	if snap.Playback.EntryID != "" {
		out.Notice += fmt.Sprintf(" 当前正在播放 entry_id=%s。", snap.Playback.EntryID)
	}
	if djOf(snap, me.ID) != nil {
		out.Notice += " 你现在是 DJ：可以用 edit_queue 一次提交多首，并用 set 把歌编成段落（段落中间不会被别人插队）。"
	}
	return nil, out, nil
}

// defaultSource 是没指定音源时用的：YouTube 开着就用它，否则用第一个正式音源。
func defaultSource(sources []client.Source) string {
	first := ""
	for _, s := range sources {
		if s.ID == "youtube" {
			return s.ID
		}
		if first == "" && s.ID != "fake" {
			first = s.ID
		}
	}
	if first == "" {
		return "youtube"
	}
	return first
}

func (t *toolset) searchTracks(ctx context.Context, _ *mcp.CallToolRequest, in searchTracksIn) (*mcp.CallToolResult, searchOut, error) {
	if len(in.Queries) > 0 {
		sources, _ := t.client.Sources(ctx)
		source := strings.TrimSpace(in.Source)
		if source == "" {
			source = defaultSource(sources)
		}
		return t.searchMany(ctx, source, in.Queries, t.normalizedSearchLimit(in.Limit), sources)
	}
	query, err := t.requireQuery(in.Query)
	if err != nil {
		return failed[searchOut](err.Error())
	}
	// 音源列表只是辅助信息，取不到（例如旧版服务端）也照常搜索。
	sources, _ := t.client.Sources(ctx)
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = defaultSource(sources)
	}
	limit := t.normalizedSearchLimit(in.Limit)
	tracks, err := t.client.SearchTracks(ctx, source, query, limit)
	if err != nil {
		return t.callFailed[searchOut](opSearch, "", "", err)
	}
	out := searchOut{
		Source: source,
		Query:  query,
		Count:  len(tracks),
		Tracks: make([]searchTrackOut, 0, len(tracks)),
	}
	for _, tr := range tracks {
		out.Tracks = append(out.Tracks, toSearchTrack(tr))
	}
	for _, s := range sources {
		out.Sources = append(out.Sources, sourceOut{ID: s.ID, Name: s.Name})
	}
	if len(out.Tracks) == 0 {
		out.Notice = "没有找到结果。下一步建议：换关键词或换音源（source）再搜索；若用户给了完整链接，可直接用 enqueue_track 传 url。"
	} else {
		out.Notice = "把某条结果的 source 和 source_id 作为 source+track_id 传给 enqueue_track。capabilities.background_playback=false 表示锁屏后不能继续播放。"
	}
	return nil, out, nil
}

func (t *toolset) enqueueTrack(ctx context.Context, _ *mcp.CallToolRequest, in enqueueTrackIn) (*mcp.CallToolResult, enqueueOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[enqueueOut](err.Error())
	}
	in = trimIn(in)
	if err := validateEnqueueInput(in); err != nil {
		return failed[enqueueOut](err.Error())
	}
	res, err := t.client.Enqueue(ctx, roomID, client.EnqueueRequest{
		URL:        in.URL,
		Source:     in.Source,
		TrackID:    in.TrackID,
		OnBehalfOf: in.OnBehalfOf,
	})
	if err != nil {
		return t.callFailed[enqueueOut](opEnqueue, roomID, "", err)
	}

	out := enqueueOut{
		RoomID:         roomID,
		EntryID:        res.Entry.ID,
		Track:          toTrack(res.Entry.Track),
		RequestedBy:    res.Entry.RequestedBy,
		OnBehalfOf:     res.Entry.OnBehalfOf,
		PlaybackStatus: res.Playback.Status,
		CurrentEntryID: res.Playback.EntryID,
	}
	if res.Playback.EntryID == res.Entry.ID {
		out.PlayingNow = true
		out.Notice = fmt.Sprintf("已开始播放《%s》。", res.Entry.Track.Title)
	} else {
		// 入队后再查一次队列，尽量给出 1-based 位置；失败不影响点歌成功。
		if entries, qerr := t.client.GetQueue(ctx, roomID); qerr == nil {
			for i, e := range entries {
				if e != nil && e.ID == res.Entry.ID {
					pos := i + 1
					out.QueuePosition = &pos
					out.Notice = fmt.Sprintf("已加入待播队列第 %d 位：%s。可调用 get_queue 查看完整队列。", pos, res.Entry.Track.Title)
					break
				}
			}
		}
		if out.Notice == "" {
			out.Notice = fmt.Sprintf("已加入队列：%s。队列可能刚刚变化，请调用 get_queue 确认最新位置。", res.Entry.Track.Title)
		}
	}
	if out.OnBehalfOf != "" {
		out.Notice += fmt.Sprintf(" 该点歌标注为代 %s 点（仅展示，不带来权限）。", out.OnBehalfOf)
	}
	return nil, out, nil
}

func (t *toolset) retractTrack(ctx context.Context, _ *mcp.CallToolRequest, in retractTrackIn) (*mcp.CallToolResult, retractOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[retractOut](err.Error())
	}
	entryID := strings.TrimSpace(in.EntryID)
	if entryID == "" {
		return failed[retractOut](missingEntryID("retract_track"))
	}
	if err := t.client.Retract(ctx, roomID, entryID); err != nil {
		return t.callFailed[retractOut](opRetract, roomID, entryID, err)
	}
	return nil, retractOut{
		RoomID:  roomID,
		EntryID: entryID,
		Notice:  fmt.Sprintf("已撤回待播条目 %s。可调用 get_queue 确认最新队列。", entryID),
	}, nil
}

func (t *toolset) voteSkip(ctx context.Context, _ *mcp.CallToolRequest, in voteSkipIn) (*mcp.CallToolResult, voteOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[voteOut](err.Error())
	}
	entryID := strings.TrimSpace(in.EntryID)
	if entryID == "" {
		return failed[voteOut](missingEntryID("vote_skip"))
	}
	res, err := t.client.VoteSkip(ctx, roomID, entryID)
	if err != nil {
		return t.callFailed[voteOut](opVote, roomID, entryID, err)
	}
	me, _ := t.currentUser(ctx)
	meID := ""
	if me != nil {
		meID = me.ID
	}
	out := voteOut{
		RoomID:    roomID,
		EntryID:   entryID,
		Counted:   res.Counted,
		Count:     res.Count,
		Threshold: res.Threshold,
		Needed:    maxInt(0, res.Threshold-res.Count),
		Skipped:   res.Skipped,
		Playback:  toPlayback(res.Playback, meID, nil),
	}
	switch {
	case !res.Counted:
		out.Notice = fmt.Sprintf("你的 agent 投票已被服务端记录，但按服务端规则 agent 投票不计入人类切歌门槛（当前人类票数 count=%d，门槛 threshold=%d）。不要重复投票期待它生效；需要切歌时请让人类成员投票，或由房间 owner/admin 直接调用 skip_track。", res.Count, res.Threshold)
		if res.Skipped {
			out.Notice += " 服务端已切歌（由其他票触发）。"
		}
	case res.Skipped:
		out.Notice = fmt.Sprintf("投票已计入（count=%d，threshold=%d），已达到门槛，服务端已切歌。%s", res.Count, res.Threshold, playbackNotice(res.Playback))
	default:
		out.Notice = fmt.Sprintf("投票已计入（count=%d，threshold=%d），还差 %d 票达到门槛。%s", res.Count, res.Threshold, maxInt(0, res.Threshold-res.Count), playbackNotice(res.Playback))
	}
	return nil, out, nil
}

func (t *toolset) skipTrack(ctx context.Context, _ *mcp.CallToolRequest, in skipTrackIn) (*mcp.CallToolResult, skipOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[skipOut](err.Error())
	}
	entryID := strings.TrimSpace(in.EntryID)
	if entryID == "" {
		return failed[skipOut](missingEntryID("skip_track"))
	}
	res, err := t.client.Skip(ctx, roomID, entryID)
	if err != nil {
		return t.callFailed[skipOut](opSkip, roomID, entryID, err)
	}
	me, _ := t.currentUser(ctx)
	meID := ""
	if me != nil {
		meID = me.ID
	}
	out := skipOut{
		RoomID:   roomID,
		EntryID:  entryID,
		Skipped:  res.Skipped,
		Playback: toPlayback(res.Playback, meID, nil),
	}
	if res.Playback.Status == "idle" {
		out.Notice = fmt.Sprintf("已切掉 %s；队列已空，当前为 idle。", entryID)
	} else if res.Playback.Entry != nil {
		out.Notice = fmt.Sprintf("已切掉 %s，下一首是《%s》（entry_id=%s）。", entryID, res.Playback.Entry.Track.Title, res.Playback.EntryID)
	} else {
		out.Notice = fmt.Sprintf("已切掉 %s。", entryID)
	}
	return nil, out, nil
}

func (t *toolset) pausePlayback(ctx context.Context, _ *mcp.CallToolRequest, in pausePlaybackIn) (*mcp.CallToolResult, playbackControlOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[playbackControlOut](err.Error())
	}
	res, err := t.client.Pause(ctx, roomID)
	if err != nil {
		return t.callFailed[playbackControlOut](opPause, roomID, "", err)
	}
	out := playbackControlOut{
		RoomID:      roomID,
		Action:      "pause",
		Status:      res.Playback.Status,
		EntryID:     res.Playback.EntryID,
		PositionSec: round1(res.Playback.PositionSec),
	}
	switch res.Playback.Status {
	case "paused":
		out.Notice = fmt.Sprintf("已暂停，停在 %.1f 秒。可调用 resume_playback 继续。", round1(res.Playback.PositionSec))
	case "playing":
		out.Notice = "服务端仍显示 playing（可能刚刚已恢复或暂停请求无副作用）；可调用 get_now_playing 确认。"
	default:
		out.Notice = "当前没有正在播放的曲目，无需暂停。"
	}
	return nil, out, nil
}

func (t *toolset) resumePlayback(ctx context.Context, _ *mcp.CallToolRequest, in resumePlaybackIn) (*mcp.CallToolResult, playbackControlOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[playbackControlOut](err.Error())
	}
	res, err := t.client.Resume(ctx, roomID)
	if err != nil {
		return t.callFailed[playbackControlOut](opResume, roomID, "", err)
	}
	out := playbackControlOut{
		RoomID:      roomID,
		Action:      "resume",
		Status:      res.Playback.Status,
		EntryID:     res.Playback.EntryID,
		PositionSec: round1(res.Playback.PositionSec),
	}
	switch res.Playback.Status {
	case "playing":
		out.Notice = fmt.Sprintf("已继续播放，从 %s 处继续。", humanDuration(res.Playback.PositionSec))
	case "paused":
		out.Notice = "服务端仍显示 paused；可调用 get_now_playing 确认当前状态。"
	default:
		out.Notice = "当前没有正在播放的曲目，无需继续。"
	}
	return nil, out, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
