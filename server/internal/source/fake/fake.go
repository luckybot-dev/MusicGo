// Package fakesrc 是测试/离线演示用的音源。链接格式：
//
//	fake://track/<id>?duration=180&title=...&artist=...&not_embeddable=1
package fakesrc

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

type Fake struct{}

func New() *Fake { return &Fake{} }

func (f *Fake) Name() string { return "fake" }

func (f *Fake) Capabilities() domain.Capabilities {
	return domain.Capabilities{BackgroundPlayback: true}
}

func (f *Fake) MatchURL(raw string) bool {
	return strings.HasPrefix(raw, "fake://")
}

func (f *Fake) Resolve(ctx context.Context, rawURL string) (domain.Track, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return domain.Track{}, source.Err(source.CodeInvalidRequest, "链接格式错误")
	}
	p := strings.TrimPrefix(u.Path, "/track/")
	p = strings.Trim(p, "/")
	if u.Opaque != "" { // fake://track/x 形式
		p = strings.TrimPrefix(u.Opaque, "track/")
	}
	if p == "" {
		return domain.Track{}, source.Err(source.CodeUnsupportedURL, "应为 fake://track/<id>")
	}
	id := p
	q := u.Query()
	t := domain.Track{
		Source:       f.Name(),
		SourceID:     id,
		Title:        q.Get("title"),
		Artist:       q.Get("artist"),
		URL:          CanonicalURL(id),
		Capabilities: f.Capabilities(),
	}
	if t.Title == "" {
		t.Title = "Fake Track " + id
	}
	if t.Artist == "" {
		t.Artist = "Fake Artist"
	}
	if d := q.Get("duration"); d != "" {
		if sec, err := strconv.ParseFloat(d, 64); err == nil {
			t.DurationSec = &sec
		}
	}
	if q.Get("not_embeddable") == "1" {
		return domain.Track{}, source.Err(source.CodeNotEmbeddable, "该曲目不可内嵌播放")
	}
	return t, nil
}

func (f *Fake) ResolveID(ctx context.Context, sourceID string) (domain.Track, error) {
	// 支持 id 内联参数：<id>?duration=60
	id := sourceID
	var params url.Values
	if i := strings.Index(sourceID, "?"); i >= 0 {
		id = sourceID[:i]
		q, err := url.ParseQuery(sourceID[i+1:])
		if err != nil {
			return domain.Track{}, source.Err(source.CodeInvalidRequest, "参数格式错误")
		}
		params = q
	}
	t := domain.Track{
		Source:       f.Name(),
		SourceID:     id,
		Title:        "Fake Track " + id,
		Artist:       "Fake Artist",
		URL:          CanonicalURL(id),
		Capabilities: f.Capabilities(),
	}
	if d := params.Get("duration"); d != "" {
		if sec, err := strconv.ParseFloat(d, 64); err == nil {
			t.DurationSec = &sec
		}
	}
	return t, nil
}

func (f *Fake) Search(ctx context.Context, query string, limit int) ([]domain.Track, error) {
	if limit <= 0 {
		limit = 10
	}
	out := make([]domain.Track, 0, limit)
	for i := 0; i < limit; i++ {
		id := fmt.Sprintf("search-%s-%d", strings.ReplaceAll(query, " ", "_"), i)
		out = append(out, domain.Track{
			Source:       f.Name(),
			SourceID:     id,
			Title:        fmt.Sprintf("%s（结果 %d）", query, i+1),
			Artist:       "Fake Artist",
			URL:          CanonicalURL(id),
			Capabilities: f.Capabilities(),
		})
	}
	return out, nil
}

func CanonicalURL(id string) string { return "fake://track/" + id }
