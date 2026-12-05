package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
)

type editQueueOpIn struct {
	Op         string   `json:"op" jsonschema:"必填。add（点歌）| remove（撤回自己的待播）| reorder（在自己占的位置之间重排自己的歌）| move（调整任意条目，仅 owner/admin）。"`
	URL        string   `json:"url,omitempty" jsonschema:"add 用：曲目链接（与 source+track_id 二选一）。"`
	Source     string   `json:"source,omitempty" jsonschema:"add 用：音源 ID，用 search_tracks 结果里的 source。"`
	TrackID    string   `json:"track_id,omitempty" jsonschema:"add 用：search_tracks 结果里的 source_id。"`
	OnBehalfOf string   `json:"on_behalf_of,omitempty" jsonschema:"add 用，可选：代某位用户点，仅展示。"`
	Set        string   `json:"set,omitempty" jsonschema:"add 用，可选，仅 DJ：段落。写任意标签（如 \"opening\"）表示本次新建的段落，同一标签的歌连成一段；写已有的 set_id（s_ 开头）表示加到那个段落末尾。段落中间不会被别人插队，一段最多 12 首。"`
	EntryID    string   `json:"entry_id,omitempty" jsonschema:"remove/move 用：条目 ID（e_ 开头），从 get_queue 获取。"`
	EntryIDs   []string `json:"entry_ids,omitempty" jsonschema:"reorder 用：自己的若干条目按想要的先后顺序排列。它们会依次填回原来占的那些位置，别人的歌一个位置都不动；不能把段落拆开。"`
	Position   *int     `json:"position,omitempty" jsonschema:"move 用：新位置，0 起的待播下标。"`
}

type editQueueIn struct {
	RoomID         string          `json:"room_id,omitempty" jsonschema:"可选。房间 ID（r_ 开头）。只在一个房间里时可以省略。"`
	Ops            []editQueueOpIn `json:"ops,omitempty" jsonschema:"必填。按顺序执行的操作。普通成员一批最多 20 条，DJ 最多 50 条。先删后加可以腾出待播名额。"`
	IfQueueVersion string          `json:"if_queue_version,omitempty" jsonschema:"推荐。get_queue 返回的 queue_version；队列在这之后变了就整批拒绝（stale_queue），避免基于旧队列做决定。"`
	DryRun         bool            `json:"dry_run,omitempty" jsonschema:"可选。true 时只预演：返回每条的结果和执行后的队列，不改变房间（预演里的 entry_id 是临时的）。"`
}

type editQueueResultOut struct {
	Index   int    `json:"index"`
	Op      string `json:"op"`
	OK      bool   `json:"ok"`
	EntryID string `json:"entry_id,omitempty"`
	Title   string `json:"title,omitempty"`
	SetID   string `json:"set_id,omitempty"`
	Error   string `json:"error,omitempty"`
}

type editQueueOut struct {
	RoomID       string               `json:"room_id"`
	Applied      bool                 `json:"applied"`
	DryRun       bool                 `json:"dry_run"`
	Results      []editQueueResultOut `json:"results"`
	Queue        []queueEntryOut      `json:"queue"`
	QueueVersion string               `json:"queue_version,omitempty"`
	Notice       string               `json:"notice,omitempty"`
}

func (t *toolset) editQueue(ctx context.Context, _ *mcp.CallToolRequest, in editQueueIn) (*mcp.CallToolResult, editQueueOut, error) {
	roomID, err := t.resolveRoomID(ctx, in.RoomID)
	if err != nil {
		return failed[editQueueOut](err.Error())
	}
	if len(in.Ops) == 0 {
		return failed[editQueueOut]("[invalid_request] 缺少必填参数 ops。下一步建议：传入要执行的操作列表，例如 [{\"op\":\"add\",\"source\":\"netease\",\"track_id\":\"…\"}]；先用 get_queue 看清队列和 queue_version。")
	}
	req := client.BatchRequest{IfQueueVersion: strings.TrimSpace(in.IfQueueVersion), DryRun: in.DryRun}
	for i, o := range in.Ops {
		op := client.BatchOp{
			Op: strings.TrimSpace(o.Op), URL: strings.TrimSpace(o.URL), Source: strings.TrimSpace(o.Source),
			TrackID: strings.TrimSpace(o.TrackID), OnBehalfOf: strings.TrimSpace(o.OnBehalfOf), Set: strings.TrimSpace(o.Set),
			EntryID: strings.TrimSpace(o.EntryID), EntryIDs: o.EntryIDs, Position: o.Position,
		}
		if op.Op == "add" {
			if err := validateEnqueueInput(enqueueTrackIn{URL: op.URL, Source: op.Source, TrackID: op.TrackID}); err != nil {
				return failed[editQueueOut](fmt.Sprintf("第 %d 条（add）：%s", i, err.Error()))
			}
		}
		req.Ops = append(req.Ops, op)
	}

	res, err := t.client.QueueBatch(ctx, roomID, req)
	if err != nil {
		if ae, ok := client.AsAPIError(err); ok && ae.Code == "batch_rejected" && res != nil {
			return failed[editQueueOut](t.batchRejectedText(res))
		}
		return t.callFailed[editQueueOut](opBatch, roomID, "", err)
	}

	me, _ := t.currentUser(ctx)
	meID := ""
	if me != nil {
		meID = me.ID
	}
	var members map[string]client.Member
	if snap, serr := t.client.GetRoomSnapshot(ctx, roomID); serr == nil {
		members = memberMap(snap)
	}
	out := editQueueOut{RoomID: roomID, Applied: res.Applied, DryRun: res.DryRun, QueueVersion: res.QueueVersion}
	for _, r := range res.Results {
		item := editQueueResultOut{Index: r.Index, Op: r.Op, OK: r.OK}
		if r.Entry != nil {
			item.EntryID, item.Title, item.SetID = r.Entry.ID, r.Entry.Track.Title, r.Entry.SetID
		}
		out.Results = append(out.Results, item)
	}
	out.Queue = make([]queueEntryOut, 0, len(res.Queue))
	for i, e := range res.Queue {
		if e != nil {
			out.Queue = append(out.Queue, toQueueEntry(i+1, e, meID, members))
		}
	}
	if res.DryRun {
		out.Notice = "这是预演，房间没有变化（预演里的 entry_id 是临时的）。满意的话去掉 dry_run、带上同一个 if_queue_version 再提交一次。"
	} else {
		out.Notice = fmt.Sprintf("整批 %d 条操作已生效。queue 是执行后的待播顺序（不含正在播放）；下次编辑请带 if_queue_version=%s。", len(res.Results), res.QueueVersion)
	}
	return nil, out, nil
}

func (t *toolset) batchRejectedText(res *client.BatchResult) string {
	var lines []string
	for _, r := range res.Results {
		if r.OK || r.Error == nil {
			continue
		}
		lines = append(lines, fmt.Sprintf("第 %d 条（%s）：[%s] %s", r.Index, r.Op, r.Error.Code, strings.TrimSpace(r.Error.Message)))
	}
	text := "[batch_rejected] 有操作无法执行，整批都没有生效（包括其中本来能成功的那些）。失败的操作：\n" + strings.Join(lines, "\n") +
		"\n下一步建议：按原因修正或去掉这些操作后整批重新提交；duplicate_track 表示歌已在队列里，queue_limit_exceeded 可以先 remove 自己的歌再 add，forbidden 多半是动了别人的歌或不是 DJ 却用了 set。"
	if res.QueueVersion != "" {
		text += fmt.Sprintf(" 当前 queue_version=%s。", res.QueueVersion)
	}
	return t.formatter.redactText(text)
}

// ---- 批量搜索 ----

type searchGroupOut struct {
	Query  string           `json:"query"`
	Count  int              `json:"count"`
	Tracks []searchTrackOut `json:"tracks"`
	Error  string           `json:"error,omitempty"`
}

func (t *toolset) searchMany(ctx context.Context, source string, queries []string, limit int, sources []client.Source) (*mcp.CallToolResult, searchOut, error) {
	clean := make([]string, 0, len(queries))
	for _, q := range queries {
		if q = strings.TrimSpace(q); q != "" {
			clean = append(clean, q)
		}
	}
	if len(clean) == 0 {
		return failed[searchOut]("[invalid_request] queries 里没有有效关键词。下一步建议：传入歌名或歌手。")
	}
	results, err := t.client.SearchBatch(ctx, source, clean, limit)
	if err != nil {
		return t.callFailed[searchOut](opSearch, "", "", err)
	}
	out := searchOut{Source: source, Query: strings.Join(clean, " / "), Tracks: []searchTrackOut{}}
	for _, r := range results {
		g := searchGroupOut{Query: r.Query, Tracks: []searchTrackOut{}}
		for _, tr := range r.Tracks {
			g.Tracks = append(g.Tracks, toSearchTrack(tr))
		}
		g.Count = len(g.Tracks)
		out.Count += g.Count
		if r.Error != nil {
			g.Error = fmt.Sprintf("[%s] %s", r.Error.Code, r.Error.Message)
		}
		out.Results = append(out.Results, g)
	}
	for _, s := range sources {
		out.Sources = append(out.Sources, sourceOut{ID: s.ID, Name: s.Name})
	}
	out.Notice = "results 按关键词分组。选好后把 source 和 source_id 作为 add 操作的 source+track_id，用 edit_queue 一次提交；单首也可以用 enqueue_track。"
	return nil, out, nil
}
