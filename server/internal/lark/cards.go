package lark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// ---- 搜索结果卡片 ----

// TrackRef 是搜索结果卡片的一条候选。
type TrackRef struct {
	Source   string
	Label    string // 音源的显示名
	SourceID string
	Title    string
	Artist   string
	Duration *float64
}

func artistOrUnknown(artist string) string {
	if strings_Blank(artist) {
		return "未知艺术家"
	}
	return mdTruncate(artist, 40)
}

// BuildSearchCard 构建仅搜索者可见的搜索结果卡片（最多 5 条，每条带"点歌"按钮）。
func BuildSearchCard(roomID, query string, tracks []TrackRef) map[string]any {
	elements := []any{}
	for i, t := range tracks {
		if i > 0 {
			elements = append(elements, map[string]any{"tag": "hr"})
		}
		elements = append(elements, searchRow(roomID, i+1, t))
	}
	elements = append(elements, map[string]any{
		"tag":       "markdown",
		"text_size": "notation",
		"content":   "<font color='grey'>搜索结果仅你可见，点击对应“点歌”按钮即可加入队列</font>",
	})
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "点歌搜索：" + mdTruncate(query, 30)},
			"template": "blue",
		},
		"body": map[string]any{"elements": elements},
	}
}

func searchRow(roomID string, idx int, t TrackRef) map[string]any {
	return map[string]any{
		"tag":                "column_set",
		"flex_mode":          "none",
		"horizontal_spacing": "small",
		"columns": []any{
			map[string]any{
				"tag":    "column",
				"width":  "weighted",
				"weight": 4,
				"elements": []any{map[string]any{
					"tag": "markdown",
					"content": fmt.Sprintf("**%d. %s**\n%s · %s · %s", idx,
						mdTruncate(t.Title, 60), artistOrUnknown(t.Artist),
						fmtDuration(t.Duration), mdTruncate(t.Label, 20)),
				}},
			},
			map[string]any{
				"tag":            "column",
				"width":          "weighted",
				"weight":         1,
				"vertical_align": "center",
				"elements": []any{buttonEl(fmt.Sprintf("btn_pick_%d", idx), "点歌", "default",
					map[string]any{"action": "enqueue_track", "room_id": roomID,
						"source": t.Source, "source_id": t.SourceID})},
			},
		},
	}
}

// cardSignature 是控制卡内容的签名，用来跳过内容没变的更新。走动的播放进度和
// 页脚的更新时间不算内容；跳转、暂停和继续会改变计时起点，算内容。
func cardSignature(d ControlCardData) string {
	pb := &d.Snapshot.Playback
	pb.PositionSec = pb.BasePosition
	d.Now = time.Time{}
	b, err := json.Marshal([]any{BuildControlCard(d), pb.BasePosition, pb.BaseAt})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
