// Package youtubesrc 只使用官方 YouTube Data API v3 获取元数据与搜索。
// 不下载、不提取、不转发音视频流；播放由客户端的官方内嵌播放器完成。
//
// 配额策略：search.list 默认每天 100 次，因此贴链接一律走 videos.list；
// 搜索结果缓存（默认 12h）且由 API 层按用户限流。所有 API 响应缓存不超过 30 天。
package youtubesrc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
	"github.com/luckybot-dev/MusicGo/server/internal/source"
)

const (
	DefaultBaseURL = "https://www.googleapis.com/youtube/v3"
	videoCacheTTL  = 24 * time.Hour // ≤30 天
	searchCacheTTL = 12 * time.Hour // ≤30 天
)

type YouTube struct {
	apiKey  string
	baseURL string
	http    *http.Client
	cache   source.Cache
}

func New(apiKey, baseURL string, httpClient *http.Client, cache source.Cache) *YouTube {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &YouTube{apiKey: apiKey, baseURL: baseURL, http: httpClient, cache: cache}
}

func (y *YouTube) Name() string { return "youtube" }

// Capabilities：YouTube 网页内嵌播放器无法可靠地锁屏/后台播放，恒为 false。
func (y *YouTube) Capabilities() domain.Capabilities {
	return domain.Capabilities{BackgroundPlayback: false}
}

func (y *YouTube) MatchURL(raw string) bool {
	_, err := extractVideoID(raw)
	return err == nil
}

var (
	videoIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{5,}$`)
	shortHostRe = regexp.MustCompile(`^(www\.|m\.|music\.)?youtube\.com$|^youtu\.be$`)
)

// extractVideoID 识别常见的 YouTube 链接形式：
// youtube.com/watch?v=、youtu.be/<id>、/shorts/<id>、/embed/<id>、music.youtube.com。
func extractVideoID(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	host := strings.ToLower(u.Host)
	if !shortHostRe.MatchString(host) {
		return "", fmt.Errorf("非 YouTube 域名")
	}
	if u.Path == "" && u.Opaque == "" {
		return "", fmt.Errorf("无路径")
	}
	switch {
	case strings.HasPrefix(u.Path, "/watch"):
		if id := u.Query().Get("v"); videoIDRe.MatchString(id) {
			return id, nil
		}
		return "", fmt.Errorf("缺少 v 参数")
	case host == "youtu.be":
		id := strings.Trim(u.Path, "/")
		if videoIDRe.MatchString(id) {
			return id, nil
		}
		return "", fmt.Errorf("无效视频 ID")
	default:
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live" || parts[0] == "v") {
			if videoIDRe.MatchString(parts[1]) {
				return parts[1], nil
			}
		}
	}
	return "", fmt.Errorf("无法识别的 YouTube 链接")
}

// video 是缓存后的标准化条目。
type video struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artist     string   `json:"artist"`
	Duration   *float64 `json:"duration_sec"`
	CoverURL   string   `json:"cover_url"`
	URL        string   `json:"url"`
	Embeddable bool     `json:"embeddable"`
}

func (y *YouTube) apiKeyMissing() error {
	return source.Err(source.CodeAPIKeyMissing,
		"未配置 YOUTUBE_API_KEY，YouTube 音源不可用；配置后重启服务即可，其余功能不受影响")
}

func (y *YouTube) get(ctx context.Context, path string, params url.Values, into any) error {
	if y.apiKey == "" {
		return y.apiKeyMissing()
	}
	params.Set("key", y.apiKey)
	full := y.baseURL + path + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		return err
	}
	resp, err := y.http.Do(req)
	if err != nil {
		// 网络错误的文本含完整 URL（含 key），严禁回显——只报告错误类别
		return source.Err(source.CodeSourceError, "访问 YouTube API 失败（网络错误或上游不可达）")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return source.Err(source.CodeSourceError, "读取 YouTube API 响应失败")
	}
	if resp.StatusCode != http.StatusOK {
		msg := string(body)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			return source.Err(source.CodeSourceError, "YouTube API 拒绝请求（检查密钥/配额）: "+msg)
		}
		return source.Err(source.CodeSourceError, fmt.Sprintf("YouTube API 返回 %d: %s", resp.StatusCode, msg))
	}
	if err := json.Unmarshal(body, into); err != nil {
		return source.Err(source.CodeSourceError, "解析 YouTube API 响应失败")
	}
	return nil
}

// fetchVideos 用 videos.list 取元数据（贴链接也走这里，不消耗 search 配额）。
func (y *YouTube) fetchVideos(ctx context.Context, ids []string) ([]video, error) {
	cached := map[string]video{}
	var missing []string
	for _, id := range ids {
		if y.cache != nil {
			var v video
			ok, err := y.cache.Get(ctx, "yt:video:"+id, &v)
			if err == nil && ok {
				cached[id] = v
				continue
			}
		}
		missing = append(missing, id)
	}
	if len(missing) > 0 {
		var out struct {
			Items []struct {
				ID      string `json:"id"`
				Snippet struct {
					Title        string `json:"title"`
					ChannelID    string `json:"channelId"`
					ChannelTitle string `json:"channelTitle"`
					Thumbnails   struct {
						Medium struct {
							URL string `json:"url"`
						} `json:"medium"`
					} `json:"thumbnails"`
				} `json:"snippet"`
				ContentDetails struct {
					Duration string `json:"duration"` // ISO 8601
				} `json:"contentDetails"`
				Status struct {
					Embeddable bool `json:"embeddable"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := y.get(ctx, "/videos", url.Values{
			"part": {"snippet,contentDetails,status"},
			"id":   {strings.Join(missing, ",")},
		}, &out); err != nil {
			return nil, err
		}
		for _, it := range out.Items {
			v := video{
				ID:         it.ID,
				Title:      it.Snippet.Title,
				Artist:     it.Snippet.ChannelTitle,
				CoverURL:   it.Snippet.Thumbnails.Medium.URL,
				URL:        "https://www.youtube.com/watch?v=" + it.ID,
				Embeddable: it.Status.Embeddable,
				Duration:   parseISODuration(it.ContentDetails.Duration),
			}
			cached[it.ID] = v
			if y.cache != nil {
				if err := y.cache.Put(ctx, "yt:video:"+it.ID, v, videoCacheTTL); err != nil {
					return nil, err
				}
			}
		}
	}
	ordered := make([]video, 0, len(ids))
	for _, id := range ids {
		if v, ok := cached[id]; ok {
			ordered = append(ordered, v)
		}
	}
	return ordered, nil
}

func (v video) track(y *YouTube) domain.Track {
	return domain.Track{
		Source:       y.Name(),
		SourceID:     v.ID,
		Title:        v.Title,
		Artist:       v.Artist,
		DurationSec:  v.Duration,
		CoverURL:     v.CoverURL,
		URL:          v.URL,
		Capabilities: y.Capabilities(),
	}
}

func (y *YouTube) Resolve(ctx context.Context, rawURL string) (domain.Track, error) {
	id, err := extractVideoID(rawURL)
	if err != nil {
		return domain.Track{}, source.Err(source.CodeUnsupportedURL, "不是可识别的 YouTube 链接")
	}
	return y.ResolveID(ctx, id)
}

func (y *YouTube) ResolveID(ctx context.Context, sourceID string) (domain.Track, error) {
	if !videoIDRe.MatchString(sourceID) {
		return domain.Track{}, source.Err(source.CodeInvalidRequest, "无效的视频 ID")
	}
	vids, err := y.fetchVideos(ctx, []string{sourceID})
	if err != nil {
		return domain.Track{}, err
	}
	if len(vids) == 0 {
		return domain.Track{}, source.Err(source.CodeNotFound, "视频不存在或已删除")
	}
	if !vids[0].Embeddable {
		return domain.Track{}, source.Err(source.CodeNotEmbeddable, "该视频不允许内嵌播放，已拒绝")
	}
	return vids[0].track(y), nil
}

func (y *YouTube) Search(ctx context.Context, query string, limit int) ([]domain.Track, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 25 {
		limit = 25
	}
	cacheKey := fmt.Sprintf("yt:search:%d:%s", limit, strings.ToLower(strings.TrimSpace(query)))
	if y.cache != nil {
		var cached []video
		ok, err := y.cache.Get(ctx, cacheKey, &cached)
		if err == nil && ok {
			out := make([]domain.Track, 0, len(cached))
			for _, v := range cached {
				out = append(out, v.track(y))
			}
			return out, nil
		}
	}
	var out struct {
		Items []struct {
			ID struct {
				VideoID string `json:"videoId"`
			} `json:"id"`
		} `json:"items"`
	}
	if err := y.get(ctx, "/search", url.Values{
		"part":       {"snippet"},
		"type":       {"video"},
		"q":          {query},
		"maxResults": {strconv.Itoa(limit)},
	}, &out); err != nil {
		return nil, err
	}
	var ids []string
	for _, it := range out.Items {
		if it.ID.VideoID != "" {
			ids = append(ids, it.ID.VideoID)
		}
	}
	if len(ids) == 0 {
		return []domain.Track{}, nil
	}
	vs, err := y.fetchVideos(ctx, ids)
	if err != nil {
		return nil, err
	}
	var kept []video
	for _, v := range vs {
		if v.Embeddable { // 不可内嵌的搜索结果直接剔除
			kept = append(kept, v)
		}
	}
	if y.cache != nil {
		if err := y.cache.Put(ctx, cacheKey, kept, searchCacheTTL); err != nil {
			return nil, err
		}
	}
	tracks := make([]domain.Track, 0, len(kept))
	for _, v := range kept {
		tracks = append(tracks, v.track(y))
	}
	return tracks, nil
}

// parseISODuration 解析 ISO 8601 时长（PT1H2M3S）为秒。
func parseISODuration(s string) *float64 {
	if s == "" {
		return nil
	}
	re := regexp.MustCompile(`^P(?:(\d+)D)?T?(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?$`)
	m := re.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	var d, h, mi int
	var sec float64
	if m[1] != "" {
		d, _ = strconv.Atoi(m[1])
	}
	if m[2] != "" {
		h, _ = strconv.Atoi(m[2])
	}
	if m[3] != "" {
		mi, _ = strconv.Atoi(m[3])
	}
	if m[4] != "" {
		sec, _ = strconv.ParseFloat(m[4], 64)
	}
	total := float64(d*86400+h*3600+mi*60) + sec
	if total <= 0 {
		return nil // P0D 等零时长表示未知（直播等），等客户端上报播完
	}
	return &total
}
