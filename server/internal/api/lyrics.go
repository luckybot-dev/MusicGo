// MusicGo: 歌词查询端点。与播放一样，只有房间成员能查，且只能查当前条目
// 或队列里的条目；服务端统一问网易云、LRCLIB、QQ 音乐，并缓存结果。
package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/lyrics"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

type lyricsWordJSON struct {
	Text    string `json:"text"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
}

type lyricsLineJSON struct {
	AtMS        int64            `json:"at_ms"`
	EndMS       int64            `json:"end_ms"`
	Text        string           `json:"text"`
	Translation string           `json:"translation"`
	Timed       bool             `json:"timed"`
	Words       []lyricsWordJSON `json:"words"`
}

type lyricsResponse struct {
	EntryID string           `json:"entry_id"`
	Status  string           `json:"status"`
	Source  string           `json:"source"`
	Lines   []lyricsLineJSON `json:"lines"`
}

// lyricsUnavailableYet reports whether a track can be looked up later but not
// now: a video whose duration or title hasn't come in, so a candidate
// can't be confirmed.
func lyricsUnavailableYet(track domain.Track) bool {
	if !lyrics.CanLookUp(track) {
		return false
	}
	return track.DurationSec == nil || strings.TrimSpace(track.Title) == ""
}

func (a *App) handleLyrics(w http.ResponseWriter, r *http.Request, u *store.User) {
	entryID := r.URL.Query().Get("entry_id")
	if entryID == "" {
		writeError(w, "invalid_request", "缺少 entry_id 参数", nil)
		return
	}

	var track domain.Track
	allowed, found := false, false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		if rd.Member(u.ID) == nil {
			return
		}
		allowed = true
		if rd.Current != nil && rd.Current.ID == entryID {
			track, found = rd.Current.Track, true
			return
		}
		for _, e := range rd.Queue {
			if e.ID == entryID {
				track, found = e.Track, true
				return
			}
		}
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !allowed {
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	}
	if !found {
		writeError(w, "not_found", "条目不在当前播放或队列中", nil)
		return
	}

	resp := lyricsResponse{EntryID: entryID, Status: lyrics.StatusNone, Source: "", Lines: []lyricsLineJSON{}}
	// 插件自带的歌词最准，有就用它；命中内容过滤时整首视为无歌词，不再回落外部歌词源。
	if lines, blocked := a.pluginLyrics(r, track); blocked {
		writeJSON(w, http.StatusOK, resp)
		return
	} else if len(lines) > 0 {
		resp.Status, resp.Source, resp.Lines = lyrics.StatusFound, track.Source, linesJSON(lines)
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if a.lyricsSvc == nil || a.QueryForLyrics == nil {
		resp.Status = lyrics.StatusUnavailable
		writeJSON(w, http.StatusOK, resp)
		return
	}
	// 只查 YouTube 视频与插件曲目的歌词（候选校验需要标题与频道名）。
	q, ok := a.QueryForLyrics(track)
	if !ok {
		// 视频时长未知（如直播、元数据还没回来）时不是“确实没有”：
		// 等时长已知后可以再查。
		if lyricsUnavailableYet(track) {
			resp.Status = lyrics.StatusUnavailable
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	res := a.lyricsSvc.Lookup(r.Context(), q)
	if res.Err != nil {
		a.logger.Debug("lyrics unavailable", "room", roomID(r), "entry", entryID, "err", res.Err)
	}
	resp.Status = res.Status
	if resp.Status == "" {
		resp.Status = lyrics.StatusUnavailable
	}
	if res.Status == lyrics.StatusFound {
		if lyrics.IsBlocked(r.Context(), a.rt.Filter(), res.Lines) {
			resp.Status = lyrics.StatusNone
		} else {
			resp.Source = res.Source
			resp.Lines = linesJSON(res.Lines)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func linesJSON(lines []lyrics.Line) []lyricsLineJSON {
	out := make([]lyricsLineJSON, 0, len(lines))
	for _, l := range lines {
		line := lyricsLineJSON{
			AtMS:        l.At.Milliseconds(),
			EndMS:       l.End.Milliseconds(),
			Text:        l.Text,
			Translation: l.Translation,
			Timed:       l.Timed,
			Words:       make([]lyricsWordJSON, 0, len(l.Words)),
		}
		for _, word := range l.Words {
			line.Words = append(line.Words, lyricsWordJSON{
				Text:    word.Text,
				StartMS: word.Start.Milliseconds(),
				EndMS:   word.End.Milliseconds(),
			})
		}
		out = append(out, line)
	}
	return out
}

// pluginLyrics 是插件自带的歌词；没有、出错或超时都当没有，再去查别的来源；
// 若命中内容过滤则返回 blocked=true，上层直接把整首歌当作没有歌词。
func (a *App) pluginLyrics(r *http.Request, track domain.Track) ([]lyrics.Line, bool) {
	src, ok := a.reg.Audio(track.Source)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	l, err := src.Lyrics(ctx, track.SourceID)
	if err != nil {
		var se *source.Error
		if errors.As(err, &se) && se.Code == source.CodeContentBlocked {
			return nil, true
		}
		return nil, false
	}
	if l == nil {
		return nil, false
	}
	lines := lyrics.FromSource(l)
	if lyrics.IsBlocked(ctx, a.rt.Filter(), lines) {
		return nil, true
	}
	return lines, false
}
