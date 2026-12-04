package lark

import (
	"fmt"
	"strings"
)

// 飞书 markdown 特殊字符转义与长度截断（卡片规范 lark-cards.md 通用规范）。

func mdEscape(s string) string {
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

// ptTruncate 纯文本截断（不做 Markdown 转义——纯文本消息里 \[ 这类转义会原样显示）。
func ptTruncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

// mdTruncate 截断到 max 个字符（按 rune），超长加 ...；先转义后截断避免破坏转义序列。
func mdTruncate(s string, max int) string {
	s = mdEscape(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func fmtDuration(sec *float64) string {
	if sec == nil {
		return "时长未知"
	}
	s := int(*sec)
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// fmtPosDur 生成 "mm:ss / mm:ss"。
func fmtPosDur(pos float64, dur *float64) string {
	if dur == nil {
		return "时长未知"
	}
	return fmtDuration(&pos) + " / " + fmtDuration(dur)
}

// ptArtistOrUnknown 纯文本版（无 Markdown 转义）。
func ptArtistOrUnknown(artist string) string {
	if strings_Blank(artist) {
		return "未知艺术家"
	}
	return ptTruncate(artist, 40)
}

// strings_Blank 判断字符串是否空白（卡片与纯文本共用）。
func strings_Blank(s string) bool {
	for _, c := range s {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// buttonEl 构造标准按钮（卡片组件，callback behaviors）。
func buttonEl(id, text, typ string, value map[string]any) map[string]any {
	return map[string]any{
		"tag":        "button",
		"element_id": id,
		"text":       map[string]any{"tag": "plain_text", "content": text},
		"type":       typ,
		"width":      "fill",
		"behaviors":  []any{map[string]any{"type": "callback", "value": value}},
	}
}
