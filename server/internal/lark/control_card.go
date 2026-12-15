package lark

import (
	"fmt"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
)

// Control card callback actions.
const (
	ControlActionPlayForm        = "play_form"
	ControlActionEnqueueTrack    = "enqueue_track"
	ControlActionCloseSearch     = "close_search" // 只剩旧卡片上还有
	ControlActionSkip            = "skip"
	ControlActionVoteSkip        = "vote_skip"
	ControlActionPause           = "pause"
	ControlActionResume          = "resume"
	ControlActionRetractMine     = "retract_mine"
	ControlActionRefresh         = "refresh"
	ControlActionOpenScreen      = "open_screen"
	ControlActionFavoriteCurrent = "favorite_current"
)

// ControlOperator is the resolved identity behind a card action.
//
// It is intentionally not rendered into the card: JSON 2.0 control cards are
// shared by everyone in the chat. The server must use this identity (and the
// callback's operator.open_id) for domain-level authorization instead.
type ControlOperator struct {
	OpenID string
	Actor  domain.Actor
}

// ControlCardData is the complete input to BuildControlCard.
type ControlCardData struct {
	Snapshot server.Snapshot
	Operator ControlOperator
	ImgKey   string // Empty omits the cover column.
	Now      time.Time
	// SearchDisabled：群内关键词搜索关闭时为 true——输入框只收链接
	//（占位文字变化），不出现搜索引导文案。默认 false（开启）。
	SearchDisabled bool
}

// BuildControlCard renders a shared MusicGo control card as Feishu Card JSON 2.0.
// It performs no I/O, clock reads, mutation, permission checks, or callback routing.
func BuildControlCard(d ControlCardData) map[string]any {
	snap := d.Snapshot
	status := controlPlaybackStatus(snap)
	hasPlayback := status != domain.StatusIdle

	title, template := "等待点歌 · "+controlPlainText(snap.Name, 40), "grey"
	switch status {
	case domain.StatusPlaying:
		title, template = "正在播放 · "+controlPlainText(snap.Name, 40), "blue"
	case domain.StatusPaused:
		title = "已暂停 · " + controlPlainText(snap.Name, 40)
	}

	idleHint := "当前没有正在播放的歌曲。请在下方输入歌名关键词或粘贴歌曲链接点歌。"
	if d.SearchDisabled {
		idleHint = "当前没有正在播放的歌曲。在下方粘贴歌曲链接即可点歌。"
	}
	elements := []any{}
	if hasPlayback {
		elements = append(elements, controlMainArea(d, status))
	} else {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": idleHint,
		})
	}

	queue := controlQueueEntries(snap.Queue)
	if hasPlayback || len(queue) > 0 {
		elements = append(elements,
			map[string]any{"tag": "hr"},
			controlQueuePreview(snap, queue),
		)
	}

	// form must be a direct child of body.elements.
	elements = append(elements,
		map[string]any{"tag": "hr"},
		controlPlayForm(snap.ID, d.SearchDisabled),
	)

	elements = append(elements, map[string]any{"tag": "hr"})
	if hasPlayback {
		elements = append(elements,
			controlUpperButtons(status, snap, controlEntryID(snap)),
			controlPlaybackSecondaryButtons(snap, controlEntryID(snap)),
		)
	}
	elements = append(elements, controlLowerButtons(snap))
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"text_size": "notation",
		"content": fmt.Sprintf("<font color='grey'>更新于 %s · 所有人共用此卡，操作按本人权限校验</font>",
			d.Now.Format("15:04:05")),
	})

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"template": template,
		},
		"body": map[string]any{"elements": elements},
	}
}

func controlPlaybackStatus(snap server.Snapshot) string {
	if snap.Playback.Entry == nil {
		return domain.StatusIdle
	}
	switch snap.Playback.Status {
	case domain.StatusPlaying, domain.StatusPaused:
		return snap.Playback.Status
	default:
		return domain.StatusIdle
	}
}

func controlEntryID(snap server.Snapshot) string {
	if snap.Playback.Entry != nil && snap.Playback.Entry.ID != "" {
		return snap.Playback.Entry.ID
	}
	return snap.Playback.EntryID
}

func controlMainArea(d ControlCardData, status string) map[string]any {
	snap := d.Snapshot
	e := snap.Playback.Entry
	columns := []any{}
	if d.ImgKey != "" {
		columns = append(columns, map[string]any{
			"tag":   "column",
			"width": "auto",
			"elements": []any{map[string]any{
				"tag":        "img",
				"img_key":    d.ImgKey,
				"alt":        map[string]any{"tag": "plain_text", "content": controlPlainText(e.Track.Title, 40)},
				"preview":    false,
				"scale_type": "crop_center",
				"size":       "medium",
			}},
		})
	}

	lines := []string{
		"**" + controlMarkdownText(e.Track.Title, 60) + "**",
		"作者：" + controlArtist(e.Track.Artist),
		controlRequesterLine(snap, e),
		controlStatusLine(status, snap.Playback),
		fmt.Sprintf("切歌投票：%d / %d", snap.Votes.Count, snap.Votes.Threshold),
	}
	columns = append(columns, map[string]any{
		"tag":      "column",
		"width":    "weighted",
		"weight":   1,
		"elements": []any{map[string]any{"tag": "markdown", "content": strings.Join(lines, "\n")}},
	})
	return map[string]any{
		"tag":                "column_set",
		"flex_mode":          "none",
		"horizontal_spacing": "medium",
		"columns":            columns,
	}
}

func controlStatusLine(status string, pb domain.PlaybackView) string {
	switch status {
	case domain.StatusPlaying:
		return "状态：播放中 · " + controlPositionDuration(pb.PositionSec, pb.DurationSec)
	case domain.StatusPaused:
		return "状态：已暂停 · " + controlPositionDuration(pb.PositionSec, pb.DurationSec)
	default:
		return "状态：空闲"
	}
}

func controlPositionDuration(pos float64, dur *float64) string {
	if dur == nil {
		return "时长未知"
	}
	return controlFormatSeconds(pos) + " / " + controlFormatSeconds(*dur)
}

func controlRequesterLine(snap server.Snapshot, e *domain.Entry) string {
	name, kind := controlMember(snap, e.RequestedBy)
	mark := ""
	if kind == domain.KindAgent {
		mark = " [AI]"
	}
	if e.OnBehalfOf != "" {
		target, _ := controlMember(snap, e.OnBehalfOf)
		return fmt.Sprintf("点歌：%s%s（代 %s 点）",
			controlMarkdownText(name, 40), mark, controlMarkdownText(target, 40))
	}
	return "点歌：" + controlMarkdownText(name, 40) + mark
}

func controlMember(snap server.Snapshot, userID string) (string, string) {
	for _, m := range snap.Members {
		if m.UserID == userID {
			if strings.TrimSpace(m.Name) == "" {
				return userID, m.Kind
			}
			return m.Name, m.Kind
		}
	}
	if strings.TrimSpace(userID) == "" {
		return "未知用户", ""
	}
	return userID, ""
}

func controlArtist(artist string) string {
	if strings.TrimSpace(artist) == "" {
		return "未知艺术家"
	}
	return controlMarkdownText(artist, 40)
}

func controlQueueEntries(queue []*domain.Entry) []*domain.Entry {
	out := make([]*domain.Entry, 0, len(queue))
	for _, e := range queue {
		if e != nil {
			out = append(out, e)
		}
	}
	return out
}

func controlQueuePreview(snap server.Snapshot, queue []*domain.Entry) map[string]any {
	if len(queue) == 0 {
		return map[string]any{"tag": "markdown", "content": "**接下来**\n暂无待播曲目"}
	}
	lines := []string{"**接下来**"}
	for i, e := range queue {
		if i >= 3 {
			break
		}
		name, kind := controlMember(snap, e.RequestedBy)
		mark := ""
		if kind == domain.KindAgent {
			mark = " [AI]"
		}
		lines = append(lines, fmt.Sprintf("%d. %s — %s（%s%s）", i+1,
			controlMarkdownText(e.Track.Title, 60),
			controlArtist(e.Track.Artist),
			controlMarkdownText(name, 40), mark))
	}
	if len(queue) > 3 {
		lines = append(lines, fmt.Sprintf("其余 %d 首，@我发送“队列”查看", len(queue)-3))
	}
	return map[string]any{"tag": "markdown", "content": strings.Join(lines, "\n")}
}

func controlPlayForm(roomID string, searchDisabled bool) map[string]any {
	placeholderText := "输入歌名关键词或歌曲链接"
	if searchDisabled {
		placeholderText = "粘贴歌曲链接" // 搜索关闭时只收链接
	}
	input := map[string]any{
		"tag":        "input",
		"element_id": "inp_play_query",
		"name":       "query",
		"input_type": "text",
		"width":      "fill",
		"max_length": 200,
		"required":   false,
		"placeholder": map[string]any{
			"tag":     "plain_text",
			"content": placeholderText,
		},
	}
	submit := controlButton("btn_form_play", "点歌", "primary", map[string]any{
		"action":  ControlActionPlayForm,
		"room_id": roomID,
	})
	submit["name"] = "btn_form_play"
	submit["form_action_type"] = "submit"

	return map[string]any{
		"tag":        "form",
		"element_id": "form_play",
		"name":       "play_form",
		"elements": []any{map[string]any{
			"tag":                "column_set",
			"flex_mode":          "none",
			"horizontal_spacing": "small",
			"columns": []any{
				controlWeightedColumn(4, input),
				controlButtonColumn(submit),
			},
		}},
	}
}

func controlUpperButtons(status string, snap server.Snapshot, entryID string) map[string]any {
	pauseAction, pauseText := ControlActionPause, "暂停"
	if status == domain.StatusPaused {
		pauseAction, pauseText = ControlActionResume, "继续"
	}
	buttons := []map[string]any{
		controlButton("btn_skip", "切歌", "default", map[string]any{
			"action": ControlActionSkip, "room_id": snap.ID, "entry_id": entryID,
		}),
		controlButton("btn_vote_skip", fmt.Sprintf("投票切歌 (%d/%d)", snap.Votes.Count, snap.Votes.Threshold), "default", map[string]any{
			"action": ControlActionVoteSkip, "room_id": snap.ID, "entry_id": entryID,
		}),
		controlButton("btn_toggle_pause", pauseText, "default", map[string]any{
			"action": pauseAction, "room_id": snap.ID, "entry_id": entryID,
		}),
	}
	return controlButtonRow("trisect", buttons)
}

func controlPlaybackSecondaryButtons(snap server.Snapshot, entryID string) map[string]any {
	buttons := []map[string]any{
		controlButton("btn_favorite_current", "♡ 收藏这首", "default", map[string]any{
			"action": ControlActionFavoriteCurrent, "room_id": snap.ID, "entry_id": entryID,
		}),
		controlButton("btn_retract_mine", "撤回我点的", "default", map[string]any{
			"action": ControlActionRetractMine, "room_id": snap.ID,
		}),
	}
	return controlButtonRow("bisect", buttons)
}

func controlLowerButtons(snap server.Snapshot) map[string]any {
	buttons := []map[string]any{
		controlButton("btn_refresh", "刷新", "default", map[string]any{
			"action": ControlActionRefresh, "room_id": snap.ID,
		}),
		controlButton("btn_open_screen", "打开大屏", "primary", map[string]any{
			"action": ControlActionOpenScreen, "room_id": snap.ID,
		}),
	}
	return controlButtonRow("bisect", buttons)
}

func controlButtonRow(flexMode string, buttons []map[string]any) map[string]any {
	columns := make([]any, 0, len(buttons))
	for _, button := range buttons {
		columns = append(columns, controlButtonColumn(button))
	}
	return map[string]any{
		"tag":                "column_set",
		"flex_mode":          flexMode,
		"horizontal_spacing": "small",
		"columns":            columns,
	}
}

func controlWeightedColumn(weight int, elements ...any) map[string]any {
	return map[string]any{
		"tag":      "column",
		"width":    "weighted",
		"weight":   weight,
		"elements": elements,
	}
}

func controlButtonColumn(button map[string]any) map[string]any {
	return map[string]any{
		"tag":            "column",
		"width":          "weighted",
		"weight":         1,
		"vertical_align": "center",
		"elements":       []any{button},
	}
}

func controlButton(id, text, typ string, value map[string]any) map[string]any {
	return map[string]any{
		"tag":        "button",
		"element_id": id,
		"text":       map[string]any{"tag": "plain_text", "content": text},
		"type":       typ,
		"width":      "fill",
		"behaviors": []any{map[string]any{
			"type":  "callback",
			"value": value,
		}},
	}
}

func controlPlainText(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "未命名"
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func controlMarkdownText(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		s = "未知"
	}
	r := []rune(s)
	if len(r) > max {
		if max <= 3 {
			s = string(r[:max])
		} else {
			s = string(r[:max-1]) + "…"
		}
	}
	repl := strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", "\\*",
		"_", "\\_",
		"~", "\\~",
		"[", "\\[",
		"]", "\\]",
		"<", "\\<",
		">", "\\>",
	)
	return repl.Replace(s)
}

func controlFormatSeconds(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int64(sec)
	return fmt.Sprintf("%02d:%02d", total/60, total%60)
}
