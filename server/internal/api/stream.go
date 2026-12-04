package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/mygo/music"
	"github.com/luckybot-dev/MusicGo/server/internal/server"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
	"github.com/luckybot-dev/MusicGo/server/internal/store"
)

// 插件音源的音频转发。
//
// 音频标签发不了 Authorization 头，所以成员先用令牌换一个随机地址，再交给播放器。
// 随机地址只对应一个房间里正在播放的那一首，切歌、退出或被移出房间后立即失效；真正的音频地址和
// 请求头只留在服务端。

const (
	ticketTTL = 12 * time.Hour
	// maxPerUser 是一个人最多留着几个随机地址，超过就作废最早的。
	maxPerUser = 8
	// audioTTL 是同一首歌的音频地址复用多久，免得每个听众都去问一次插件。
	audioTTL = 10 * time.Minute
	// perTicket 是一个随机地址同时能有几个请求：播放器跳转时会短暂重叠，
	// 同一个人也可能开着几个页面。
	perTicket = 8
)

type streamTicket struct {
	roomID, entryID  string
	userID           string
	source, sourceID string
	expires          time.Time
	active           int
}

type audioEntry struct {
	mu    sync.Mutex // 同一首歌一次只问一次插件
	audio source.Audio
	at    time.Time
}

type streamer struct {
	reg             *source.Registry
	public, private *http.Client

	mu      sync.Mutex
	tickets map[string]*streamTicket
	audio   map[string]*audioEntry
}

func newStreamer(reg *source.Registry) *streamer {
	client := func(control func(network, address string, c syscall.RawConn) error) *http.Client {
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: control}
		return &http.Client{Transport: &http.Transport{
			DialContext:           d.DialContext,
			ForceAttemptHTTP2:     true,
			DisableCompression:    true,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		}}
	}
	return &streamer{
		reg:     reg,
		public:  client(publicOnly),
		private: client(nil),
		tickets: map[string]*streamTicket{},
		audio:   map[string]*audioEntry{},
	}
}

// publicOnly 拒绝连到内网。它看的是解析后的 IP，域名指向内网也拦得住。
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !source.PublicIP(ap.Addr()) {
		return errors.New("音频地址指向内网，已拒绝")
	}
	return nil
}

// issue 给出随机地址。同一个人反复要同一首，得到的是同一个地址。
func (s *streamer) issue(t streamTicket, now time.Time) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	mine, oldest := 0, ""
	for k, old := range s.tickets {
		switch {
		case now.After(old.expires):
			delete(s.tickets, k)
		case old.userID != t.userID:
		case old.roomID == t.roomID && old.entryID == t.entryID:
			old.expires = now.Add(ticketTTL)
			return k, nil
		default:
			mine++
			if oldest == "" || old.expires.Before(s.tickets[oldest].expires) {
				oldest = k
			}
		}
	}
	if mine >= maxPerUser {
		delete(s.tickets, oldest)
	}
	t.expires = now.Add(ticketTTL)
	s.tickets[id] = &t
	return id, nil
}

func (s *streamer) acquire(id string, now time.Time) (streamTicket, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tickets[id]
	if t == nil || now.After(t.expires) {
		return streamTicket{}, http.StatusNotFound
	}
	if t.active >= perTicket {
		return streamTicket{}, http.StatusTooManyRequests
	}
	t.active++
	return *t, 0
}

func (s *streamer) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tickets[id]; t != nil {
		t.active--
	}
}

func (s *streamer) revoke(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tickets, id)
}

// resolve 问插件要音频地址；fresh 表示不要用记住的。
func (s *streamer) resolve(ctx context.Context, name, id string, fresh bool) (source.Audio, error) {
	src, ok := s.reg.Audio(name)
	if !ok {
		return source.Audio{}, source.Err(source.CodeNotEmbeddable, "这个音源没有开启")
	}
	s.mu.Lock()
	for k, e := range s.audio {
		if e.mu.TryLock() {
			if time.Since(e.at) > audioTTL {
				delete(s.audio, k)
			}
			e.mu.Unlock()
		}
	}
	e := s.audio[name+"\x00"+id]
	if e == nil {
		e = &audioEntry{}
		s.audio[name+"\x00"+id] = e
	}
	s.mu.Unlock()

	asked := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	// 等锁的时候别人已经取到新的，就用新的。
	if !e.at.IsZero() && time.Since(e.at) < audioTTL && (!fresh || e.at.After(asked)) {
		return e.audio, nil
	}
	a, err := src.Audio(ctx, id)
	if err != nil {
		return source.Audio{}, err
	}
	e.audio, e.at = a, time.Now()
	return a, nil
}

var audioTypes = map[string]string{
	"mp3": "audio/mpeg", "flac": "audio/flac", "ogg": "audio/ogg", "opus": "audio/ogg",
	"wav": "audio/wav", "m4a": "audio/mp4", "mp4": "audio/mp4", "aac": "audio/aac",
}

func contentType(a source.Audio) string {
	if t := audioTypes[strings.ToLower(a.Type)]; t != "" {
		return t
	}
	return "audio/mpeg"
}

// handleStreamTicket 给成员一个能直接播放当前曲目的地址。
func (a *App) handleStreamTicket(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		EntryID string `json:"entry_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	var track domain.Track
	member, current := false, false
	err := a.rt.Read(roomID(r), func(rd *domain.Room, _ server.Live) {
		member = rd.Member(u.ID) != nil
		if rd.Current != nil && rd.Current.ID == req.EntryID {
			current, track = true, rd.Current.Track
		}
	})
	switch {
	case err != nil:
		writeDomainError(w, err)
		return
	case !member:
		writeError(w, "forbidden", "不是房间成员", nil)
		return
	case !current:
		writeError(w, "stale_entry", "当前歌曲已切换", nil)
		return
	case !track.Capabilities.AudioStream:
		writeError(w, "invalid_request", "这首歌不由服务端提供音频", nil)
		return
	}
	// 先取一次地址：放不了的歌在这里就能告诉客户端原因。
	audio, err := a.streams.resolve(r.Context(), track.Source, track.SourceID, false)
	if err != nil {
		a.logger.Warn("audio unavailable", "source", track.Source, "room", roomID(r), "code", domainErrCode(err))
		writeDomainError(w, err)
		return
	}
	id, err := a.streams.issue(streamTicket{
		roomID: roomID(r), entryID: req.EntryID, userID: u.ID, source: track.Source, sourceID: track.SourceID,
	}, time.Now())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": "/v1/stream/" + id, "type": contentType(audio)})
}

// handleStream 转发音频。地址里的随机编号就是凭据，不再看令牌。
func (a *App) handleStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("ticket")
	t, status := a.streams.acquire(id, time.Now())
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	defer a.streams.release(id)
	valid := false
	err := a.rt.Read(t.roomID, func(rd *domain.Room, _ server.Live) {
		valid = rd.Current != nil && rd.Current.ID == t.entryID && rd.Member(t.userID) != nil
	})
	if err != nil || !valid {
		a.streams.revoke(id)
		http.Error(w, "gone", http.StatusGone)
		return
	}

	audio, err := a.streams.resolve(r.Context(), t.source, t.sourceID, false)
	if err != nil {
		http.Error(w, "audio unavailable", http.StatusBadGateway)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", contentType(audio))
	if path, ok := music.PathOf(audio.URL); ok {
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, "audio unavailable", http.StatusBadGateway)
			return
		}
		defer f.Close()
		g := newStallGuard(w)
		defer g.done()
		http.ServeContent(g, r, "", time.Time{}, f)
		return
	}

	res, err := a.streams.open(r, audio)
	if err == nil && expired(res.StatusCode) {
		// 地址有时效，过期就重新要一个。
		res.Body.Close()
		if audio, err = a.streams.resolve(r.Context(), t.source, t.sourceID, true); err == nil {
			res, err = a.streams.open(r, audio)
		}
	}
	if err != nil {
		if r.Context().Err() == nil {
			a.logger.Warn("audio upstream failed", "source", t.source, "room", t.roomID)
		}
		http.Error(w, "audio unavailable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
	default:
		a.logger.Warn("audio upstream refused", "source", t.source, "room", t.roomID, "status", res.StatusCode)
		http.Error(w, "audio unavailable", http.StatusBadGateway)
		return
	}
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	if r.Method != http.MethodHead {
		g := newStallGuard(w)
		defer g.done()
		_, _ = io.Copy(g, res.Body)
	}
}

// stallTimeout 是客户端多久不收数据就断开。播放器缓冲够了会停收，断开后它会用
// Range 接着要，所以不影响播放；不断开的话，上游连接会一直被占着。
const stallTimeout = 2 * time.Minute

type stallGuard struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func newStallGuard(w http.ResponseWriter) stallGuard {
	return stallGuard{w, http.NewResponseController(w)}
}

// done 取消期限：这条连接之后还会用于别的请求。
func (g stallGuard) done() { _ = g.rc.SetWriteDeadline(time.Time{}) }

func (g stallGuard) Write(b []byte) (int, error) {
	_ = g.rc.SetWriteDeadline(time.Now().Add(stallTimeout))
	return g.ResponseWriter.Write(b)
}

func expired(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	}
	return false
}

func (s *streamer) open(r *http.Request, a source.Audio) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, a.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", music.Agent)
	for k, v := range a.Headers {
		req.Header.Set(k, v)
	}
	for _, k := range []string{"Range", "If-Range"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	client := s.public
	if a.AllowPrivate {
		client = s.private
	}
	return music.HeadersStay(client, req.URL.Hostname(), a.Headers).Do(req)
}
