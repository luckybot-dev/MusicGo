// Package mygosrc 把 mygo-music 的插件接成 MusicGo 的音源。
//
// 插件原样运行（见 internal/mygo）。本包只做转换：搜索结果变成曲目，
// 粘贴的链接交给插件的搜索去认，音频地址与歌词按 source.AudioSource 给出。
//
// 音频和封面地址里可能带着服务器账号的登录信息，所以音频由服务端转发，
// 指向自建服务器或需要请求头的封面不对外给出。
package mygosrc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/publicsuffix"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/music"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/plugin"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

// trackTTL 是记住搜到过的曲目多久。插件没有“按编号取曲目”的接口，
// 点歌和重播都靠这份记录。
const trackTTL = 30 * 24 * time.Hour

const coverSize = 480

type Source struct {
	p     *plugin.Plugin
	info  music.Info
	cache source.Cache
	http  *http.Client
}

// New 包装一个插件。只支持由应用播放的插件（playback 为 stream）。
func New(p *plugin.Plugin, cache source.Cache) (*Source, error) {
	info := p.Info()
	switch {
	case info.Playback != music.PlaybackStream:
		return nil, fmt.Errorf("插件 %s 自己控制播放设备，MusicGo 用不了", info.ID)
	case !p.Can("search") || !p.Can("stream"):
		return nil, fmt.Errorf("插件 %s 没有搜索或播放功能，MusicGo 用不了", info.ID)
	}
	return &Source{p: p, info: info, cache: cache, http: &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (s *Source) Name() string { return s.info.ID }

func (s *Source) Label() string { return s.info.Name }

func (s *Source) Capabilities() domain.Capabilities {
	return domain.Capabilities{BackgroundPlayback: true, AudioStream: true}
}

// ask 在 ctx 到期时不再等插件。插件自己有 30 秒上限，不会一直占着。
func ask[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		v, err := f()
		ch <- answer{v, err}
	}()
	select {
	case a := <-ch:
		return a.v, a.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// fail 把插件的错误换成音源错误。插件的原文只进日志（由调用方记录），因为
// 里面可能有带登录信息的地址。
func (s *Source) fail(err error) error {
	switch {
	case errors.Is(err, music.ErrSignIn):
		return source.Err(source.CodeSourceError, "「"+s.info.Name+"」需要管理员先在服务器上登录")
	case errors.Is(err, music.ErrSetup):
		return source.Err(source.CodeSourceError, "「"+s.info.Name+"」还没有设置好，请联系管理员")
	case errors.Is(err, music.ErrUnavailable), errors.Is(err, music.ErrUnsupported):
		return source.Err(source.CodeNotEmbeddable, "「"+s.info.Name+"」放不了这首歌")
	}
	return source.Err(source.CodeSourceError, "「"+s.info.Name+"」暂时出错，请稍后再试")
}

func (s *Source) Search(ctx context.Context, query string, limit int) ([]domain.Track, error) {
	if limit <= 0 {
		limit = 10
	}
	found, err := s.search(ctx, query)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Track, 0, min(limit, len(found)))
	for _, t := range found {
		if len(out) == limit {
			break
		}
		tr, ok := s.track(t)
		if !ok {
			continue
		}
		if err := s.remember(ctx, tr); err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, nil
}

func (s *Source) search(ctx context.Context, query string) ([]music.Track, error) {
	r, err := ask(ctx, func() (*music.SearchResult, error) { return s.p.Search(query, music.SearchTracks, 0) })
	if err != nil {
		return nil, s.fail(err)
	}
	return r.Tracks, nil
}

// track 转换一首歌；放不了或没有编号的返回 false。
func (s *Source) track(t music.Track) (domain.Track, bool) {
	if t.ID == "" || t.Name == "" || t.Unavailable {
		return domain.Track{}, false
	}
	names := make([]string, 0, len(t.Artists))
	for _, a := range t.Artists {
		if a.Name != "" {
			names = append(names, a.Name)
		}
	}
	out := domain.Track{
		Source:       s.Name(),
		SourceID:     t.ID,
		Title:        t.Name,
		Artist:       strings.Join(names, " / "),
		CoverURL:     s.publicURL(music.SizedImage(t.Album.ImageURL, coverSize), plugin.KindImage),
		URL:          s.publicURL(t.URL, ""),
		Capabilities: s.Capabilities(),
	}
	if t.Duration > 0 {
		d := float64(t.Duration) / 1000
		out.DurationSec = &d
	}
	return out, domain.ValidateTrack(out) == nil
}

// publicURL 是能给所有成员看的地址，否则为空：自建服务器、内网地址，以及要带
// 请求头才能取的图片都不给，它们的地址里常有登录信息。
func (s *Source) publicURL(raw, kind string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	if s.ownServer(u.Hostname()) || privateName(u.Hostname()) {
		return ""
	}
	if kind != "" && len(s.p.HeadersFor(u, kind)) > 0 {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

// ownServer 报告 host 是不是管理员在插件设置里填的服务器。
func (s *Source) ownServer(host string) bool {
	for _, st := range s.info.Settings {
		for _, v := range strings.FieldsFunc(s.p.Setting(st.Key), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			if !strings.Contains(v, "://") {
				v = "http://" + v
			}
			if u, err := url.Parse(v); err == nil && strings.EqualFold(u.Hostname(), host) {
				return true
			}
		}
	}
	return false
}

// privateName 报告 host 一看就是内网的：内网 IP、没有点的主机名或 .local 等。
func privateName(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return !source.PublicIP(ip)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, suffix := range []string{".local", ".lan", ".internal", ".localhost", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return !strings.Contains(host, ".")
}

func (s *Source) key(id string) string { return "mygo:" + s.Name() + ":" + id }

func (s *Source) remember(ctx context.Context, t domain.Track) error {
	if s.cache == nil {
		return nil
	}
	return s.cache.Put(ctx, s.key(t.SourceID), t, trackTTL)
}

func (s *Source) ResolveID(ctx context.Context, id string) (domain.Track, error) {
	var t domain.Track
	if s.cache != nil {
		if ok, err := s.cache.Get(ctx, s.key(id), &t); err == nil && ok {
			t.Capabilities = s.Capabilities()
			return t, nil
		}
	}
	return domain.Track{}, source.Err(source.CodeNotFound, "找不到这首歌，请重新搜索后再点")
}

// ---- 粘贴的链接 ----

// MatchURL 报告链接是不是这个插件的网站：插件声明要访问的域名，或同一个站点。
func (s *Source) MatchURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return s.site(u.Hostname())
}

func (s *Source) site(host string) bool {
	host = strings.ToLower(host)
	want, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return false
	}
	for _, h := range s.p.Permissions().Network {
		h = strings.ToLower(strings.TrimPrefix(h, "*."))
		if h == host {
			return true
		}
		if site, err := publicsuffix.EffectiveTLDPlusOne(h); err == nil && site == want {
			return true
		}
	}
	return false
}

// Resolve 让插件的搜索去认链接。不认链接的插件会把它当关键词乱搜，所以结果必须
// 与链接对得上：曲目编号或页面地址里的编号出现在链接（或短链跳转到的地址）里。
func (s *Source) Resolve(ctx context.Context, raw string) (domain.Track, error) {
	raw = strings.TrimSpace(raw)
	if !s.MatchURL(raw) {
		return domain.Track{}, source.Err(source.CodeUnsupportedURL, "不是「"+s.info.Name+"」的链接")
	}
	found, err := s.search(ctx, raw)
	if err != nil {
		return domain.Track{}, err
	}
	if len(found) > 0 {
		first := found[0]
		if sameTrack(raw, first) || sameTrack(s.redirect(ctx, raw), first) {
			t, ok := s.track(first)
			if !ok {
				return domain.Track{}, source.Err(source.CodeNotEmbeddable, "「"+s.info.Name+"」放不了这首歌")
			}
			return t, s.remember(ctx, t)
		}
	}
	return domain.Track{}, source.Err(source.CodeUnsupportedURL, "「"+s.info.Name+"」认不出这个链接，请改用歌名搜索")
}

// redirect 是短链接跳转到的地址，没有跳转或跳到别的网站时为空。
func (s *Source) redirect(ctx context.Context, raw string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || privateName(req.URL.Hostname()) {
		return ""
	}
	req.Header.Set("User-Agent", music.Agent)
	res, err := s.http.Do(req)
	if err != nil {
		return ""
	}
	res.Body.Close()
	to, err := res.Location()
	if err != nil || !s.site(to.Hostname()) {
		return ""
	}
	return to.String()
}

// ids 是文字里像编号的部分：至少 5 个字符，带数字。
func ids(text string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(text, func(r rune) bool {
		return r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-')
	}) {
		if len(f) >= 5 && strings.ContainsAny(f, "0123456789") {
			out[f] = true
		}
	}
	return out
}

// sameTrack 比较链接与曲目：看曲目编号，以及曲目页面地址的最后一段和参数。
// 地址前面的部分（栏目、日期等）许多曲目都一样，不能算数。
func sameTrack(link string, t music.Track) bool {
	in := ids(link)
	tail := ""
	if u, err := url.Parse(t.URL); err == nil {
		tail = path.Base(u.Path) + " " + u.RawQuery
	}
	for id := range ids(t.ID + " " + tail) {
		if in[id] {
			return true
		}
	}
	return false
}

// ---- 音频与歌词 ----

// Audio 取音频地址。
func (s *Source) Audio(ctx context.Context, id string) (source.Audio, error) {
	st, err := ask(ctx, func() (*music.Stream, error) { return s.p.Stream(id, "high") })
	if err != nil {
		return source.Audio{}, s.fail(err)
	}
	if file, ok := music.PathOf(st.URL); ok {
		// 只有插件自己目录里的文件能播，防止它把服务器上的其他文件交出来。
		if !s.p.OwnsFile(file) {
			return source.Audio{}, s.fail(music.ErrUnavailable)
		}
		return source.Audio{URL: st.URL, Type: st.Type}, nil
	}
	u, err := url.Parse(st.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return source.Audio{}, s.fail(music.ErrUnavailable)
	}
	return source.Audio{URL: st.URL, Type: st.Type, Headers: st.Headers, AllowPrivate: s.ownServer(u.Hostname())}, nil
}

// Lyrics 取插件自带的歌词，没有时返回 nil。
func (s *Source) Lyrics(ctx context.Context, id string) (*source.Lyrics, error) {
	if !s.p.Can("lyrics") {
		return nil, nil
	}
	l, err := ask(ctx, func() (*music.Lyrics, error) { return s.p.Lyrics(id) })
	if err != nil {
		if errors.Is(err, music.ErrUnavailable) || errors.Is(err, music.ErrUnsupported) {
			return nil, nil
		}
		return nil, s.fail(err)
	}
	out := &source.Lyrics{LRC: l.LRC, Translation: l.Translation}
	for _, line := range l.Lines {
		to := source.LyricLine{StartMS: line.Start, EndMS: line.End, Text: line.Text, Translation: line.Translation}
		for _, w := range line.Words {
			to.Words = append(to.Words, source.LyricWord{StartMS: w.Start, EndMS: w.End, Text: w.Text})
			if line.Text == "" {
				to.Text += w.Text
			}
		}
		out.Lines = append(out.Lines, to)
	}
	if len(out.Lines) == 0 && strings.TrimSpace(out.LRC) == "" {
		return nil, nil
	}
	return out, nil
}
