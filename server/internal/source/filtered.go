package source

import (
	"context"
	"regexp"
	"strings"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

type filteredSource struct {
	inner   Source
	checker filter.Checker
}

// WrapWithFilter 为音源包裹统一内容拦截层：
//   - Search：先查搜索词，命中直接返回 content_blocked（绝不请求上游 YouTube）；再过滤命中的搜索结果，保持结果列表连续；
//   - Resolve / ResolveID：拿到曲目元数据后查标题与歌手，命中返回 content_blocked。
func WrapWithFilter(s Source, c filter.Checker) Source {
	if s == nil || c == nil || !c.Enabled() {
		return s
	}
	if fs, ok := s.(*filteredSource); ok && fs.checker == c {
		return s
	}
	return &filteredSource{inner: s, checker: c}
}

func (f *filteredSource) Name() string                      { return f.inner.Name() }
func (f *filteredSource) Capabilities() domain.Capabilities { return f.inner.Capabilities() }
func (f *filteredSource) MatchURL(raw string) bool          { return f.inner.MatchURL(raw) }

func (f *filteredSource) Resolve(ctx context.Context, rawURL string) (domain.Track, error) {
	t, err := f.inner.Resolve(ctx, rawURL)
	if err != nil {
		return domain.Track{}, err
	}
	if f.checker.Check(ctx, "resolve_url", t.Title, t.Artist) {
		return domain.Track{}, ErrContentBlocked()
	}
	return t, nil
}

func (f *filteredSource) ResolveID(ctx context.Context, sourceID string) (domain.Track, error) {
	t, err := f.inner.ResolveID(ctx, sourceID)
	if err != nil {
		return domain.Track{}, err
	}
	if f.checker.Check(ctx, "resolve_id", t.Title, t.Artist) {
		return domain.Track{}, ErrContentBlocked()
	}
	return t, nil
}

func (f *filteredSource) Search(ctx context.Context, query string, limit int) ([]domain.Track, error) {
	if f.checker.Check(ctx, "search_query", query) {
		return nil, ErrContentBlocked()
	}
	tracks, err := f.inner.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	filtered := make([]domain.Track, 0, len(tracks))
	for _, t := range tracks {
		if f.checker.Check(ctx, "search_result", t.Title, t.Artist) {
			continue
		}
		filtered = append(filtered, t)
	}
	return filtered, nil
}

type filteredAudioSource struct {
	inner   AudioSource
	checker filter.Checker
}

// WrapAudioWithFilter 为插件音源附加能力包裹歌词拦截：
//   - Audio：音频地址与请求头不涉及展示文字，原样透传；
//   - Lyrics：检查自带歌词的 LRC、翻译、行文本与逐字内容，命中时整首返回 content_blocked。
func WrapAudioWithFilter(a AudioSource, c filter.Checker) AudioSource {
	if a == nil || c == nil || !c.Enabled() {
		return a
	}
	if fa, ok := a.(*filteredAudioSource); ok && fa.checker == c {
		return a
	}
	return &filteredAudioSource{inner: a, checker: c}
}

func (f *filteredAudioSource) Audio(ctx context.Context, sourceID string) (Audio, error) {
	return f.inner.Audio(ctx, sourceID)
}

func (f *filteredAudioSource) Lyrics(ctx context.Context, sourceID string) (*Lyrics, error) {
	l, err := f.inner.Lyrics(ctx, sourceID)
	if err != nil || l == nil {
		return l, err
	}
	if isSourceLyricsBlocked(ctx, f.checker, l) {
		return nil, ErrContentBlocked()
	}
	return l, nil
}

var lrcTimestampRe = regexp.MustCompile(`[\[<]\d+:\d+(?:[.:]\d+)?[\]>]`)

func isSourceLyricsBlocked(ctx context.Context, chk filter.Checker, l *Lyrics) bool {
	if chk == nil || !chk.Enabled() || l == nil {
		return false
	}
	if l.LRC != "" {
		cleanLRC := lrcTimestampRe.ReplaceAllString(l.LRC, "")
		if chk.Check(ctx, "lyrics", cleanLRC) {
			return true
		}
	}
	if l.Translation != "" {
		cleanTrans := lrcTimestampRe.ReplaceAllString(l.Translation, "")
		if chk.Check(ctx, "lyrics", cleanTrans) {
			return true
		}
	}
	for _, line := range l.Lines {
		if chk.Check(ctx, "lyrics", line.Text, line.Translation) {
			return true
		}
		if len(line.Words) > 0 {
			var joined strings.Builder
			for _, w := range line.Words {
				joined.WriteString(w.Text)
				if hasASCIIAlnum(w.Text) && chk.Check(ctx, "lyrics", w.Text) {
					return true
				}
			}
			if s := joined.String(); s != "" && s != line.Text && chk.Check(ctx, "lyrics", s) {
				return true
			}
		}
	}
	return false
}

func hasASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}
