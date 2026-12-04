// Package source 定义音源接口与注册表。音源只负责“识别链接、搜索、取元数据”，
// 绝不下载、提取或转发任何音视频流——播放由客户端的官方内嵌播放器完成。
package source

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

// 错误码：稳定、可映射到 HTTP 状态。
const (
	CodeUnsupportedURL = "unsupported_url"
	CodeNotFound       = "not_found"
	CodeNotEmbeddable  = "not_embeddable"
	CodeAPIKeyMissing  = "youtube_api_key_missing"
	CodeSourceError    = "source_error"
	CodeInvalidRequest = "invalid_request"
	CodeContentBlocked = filter.CodeContentBlocked
)

// ErrContentBlocked 返回固定内容拦截错误（不回显输入、标题或命中词）。
func ErrContentBlocked() *Error {
	return &Error{Code: CodeContentBlocked, Message: filter.BlockedMessage}
}

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Err(code, msg string) *Error { return &Error{Code: code, Message: msg} }

// Cache 是音源可用的 API 结果缓存（上限 30 天，由实现保证 TTL）。
type Cache interface {
	Get(ctx context.Context, key string, into any) (bool, error)
	Put(ctx context.Context, key string, val any, ttl time.Duration) error
}

// Source 每个音源声明自己的能力（至少 background_playback）并随曲目返回给客户端。
// 将来接入 Subsonic/Navidrome 自建曲库时，实现同一接口即可，不需要改其他层。
type Source interface {
	Name() string
	Capabilities() domain.Capabilities
	// MatchURL 判断链接是否属于该音源。
	MatchURL(raw string) bool
	// Resolve 从链接取元数据。
	Resolve(ctx context.Context, rawURL string) (domain.Track, error)
	// ResolveID 从音源内 ID 取元数据（点歌接口支持 source+track_id 直接点）。
	ResolveID(ctx context.Context, sourceID string) (domain.Track, error)
	//Search 搜索曲目。
	Search(ctx context.Context, query string, limit int) ([]domain.Track, error)
}

// Audio 是音源给出的音频地址。只在服务端使用：地址和请求头里可能有登录信息，
// 不能发给客户端。
type Audio struct {
	URL     string
	Type    string // mp3、flac、ogg、wav、m4a 或 aac
	Headers map[string]string
	// AllowPrivate 表示管理员在设置里填了这台内网服务器，允许访问内网地址。
	AllowPrivate bool
}

// LyricLine 是音源自带歌词的一行，时间为毫秒。
type LyricLine struct {
	StartMS, EndMS int64
	Text           string
	Translation    string
	Words          []LyricWord
}

type LyricWord struct {
	StartMS, EndMS int64
	Text           string
}

// Lyrics 是音源自带的歌词：Lines 优先，否则是 LRC 文本。
type Lyrics struct {
	LRC, Translation string
	Lines            []LyricLine
}

// AudioSource 是由服务端取音频的音源（mygo-music 插件）的附加能力。
type AudioSource interface {
	Audio(ctx context.Context, sourceID string) (Audio, error)
	// Lyrics 没有歌词时返回 nil。
	Lyrics(ctx context.Context, sourceID string) (*Lyrics, error)
}

// Registry 音源注册表；配置 Filter 后所有检索与解析出口统一经过内容拦截，
// 同时保留插件音源通过 RegisterAudio 登记的音频与自带歌词能力。
type Registry struct {
	mu     sync.RWMutex
	byName map[string]Source
	order  []string
	filter filter.Checker
	audio  map[string]AudioSource
	labels map[string]string
}

func NewRegistry() *Registry {
	return &Registry{byName: map[string]Source{}, audio: map[string]AudioSource{}, labels: map[string]string{}}
}

// RegisterAudio 登记音源的附加能力。它与 Register 分开，这样音源外面再包一层
// （缓存、内容检查）时不会丢掉这些能力。
func (r *Registry) RegisterAudio(name, label string, a AudioSource) {
	r.mu.Lock()
	r.audio[name] = a
	r.labels[name] = label
	r.mu.Unlock()
}

func (r *Registry) Audio(name string) (AudioSource, bool) {
	r.mu.RLock()
	a, ok := r.audio[name]
	c := r.filter
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return WrapAudioWithFilter(a, c), true
}

// Label 是给人看的音源名。
func (r *Registry) Label(name string) string {
	r.mu.RLock()
	l := r.labels[name]
	r.mu.RUnlock()
	if l != "" {
		return l
	}
	switch name {
	case "youtube":
		return "YouTube"
	case "fake":
		return "测试音源"
	}
	return name
}

func (r *Registry) SetFilter(c filter.Checker) {
	r.mu.Lock()
	r.filter = c
	r.mu.Unlock()
}

func (r *Registry) Register(s Source) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[s.Name()]; !ok {
		r.order = append(r.order, s.Name())
	}
	r.byName[s.Name()] = s
}

func (r *Registry) ByName(name string) (Source, bool) {
	r.mu.RLock()
	s, ok := r.byName[name]
	c := r.filter
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return WrapWithFilter(s, c), true
}

// ForURL 找认识这个链接的音源。自带音源优先：插件声明的域名不能抢走它们的链接；
// 返回的音源统一经过内容拦截包装。
func (r *Registry) ForURL(raw string) (Source, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, plugins := range []bool{false, true} {
		for _, name := range r.order {
			if _, isPlugin := r.audio[name]; isPlugin != plugins {
				continue
			}
			if s := r.byName[name]; s.MatchURL(raw) {
				return WrapWithFilter(s, r.filter), true
			}
		}
	}
	return nil, false
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string{}, r.order...)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PublicIP 报告地址是不是公网的。
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() &&
		!ip.IsUnspecified() && !ip.IsMulticast() && !cgnat.Contains(ip)
}
