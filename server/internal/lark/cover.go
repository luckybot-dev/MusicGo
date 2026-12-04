package lark

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/luckybot-dev/MusicGo/server/internal/domain"
)

// 封面处理：cover_url → 下载 → 校验 → 上传飞书换 img_key → 缓存（TTL ≤ 7 天）。
// 安全要求：仅公网地址（SSRF 防护）、单图 ≤ 2MB、超时 ≤ 3s、失败降级无图不阻塞。

const (
	coverMaxBytes = 2 << 20 // 2MB
	coverTimeout  = 3 * time.Second
	coverCacheTTL = 7 * 24 * time.Hour
)

// errSSRF 表示封面地址解析到内网/保留地址，已被拒绝。
var errSSRF = fmt.Errorf("封面地址解析到内网/保留地址，已拒绝")

// cachedCover 查正缓存；未命中返回空串（异步预热由调用方做）。
func (b *Bot) cachedCover(ctx context.Context, e *domain.Entry) string {
	if e == nil || e.Track.CoverURL == "" {
		return ""
	}
	var key string
	ok, err := b.st.GetCache(ctx, posCoverKey(e.Track.CoverURL), &key)
	if err != nil || !ok {
		return ""
	}
	return key
}

const coverNegCacheTTL = 10 * time.Minute // 失败负缓存：短时间内不重试坏封面

func posCoverKey(coverURL string) string { return "lark_img:" + coverURL }
func negCoverKey(coverURL string) string { return "lark_img_err:" + coverURL }

// prefetchCover 异步预热封面缓存：
//   - in-flight 合并：同一 URL 并发只取一次；
//   - 失败负缓存：失败的 URL 10 分钟内不再重试（防坏图反复打上游）。
//
// 返回 true 表示刚取到封面。仅抓公开静态缩略图，不触碰任何音视频流。
func (b *Bot) prefetchCover(coverURL string) bool {
	b.coverMu.Lock()
	if _, ok := b.coverInflight[coverURL]; ok {
		b.coverMu.Unlock()
		return false
	}
	var neg bool
	if hit, _ := b.st.GetCache(context.Background(), negCoverKey(coverURL), &neg); hit && neg {
		b.coverMu.Unlock()
		return false
	}
	b.coverInflight[coverURL] = struct{}{}
	b.coverMu.Unlock()
	defer func() {
		b.coverMu.Lock()
		delete(b.coverInflight, coverURL)
		b.coverMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	key, err := b.fetchAndUpload(ctx, coverURL)
	if err != nil {
		b.log.Warn("fetch cover failed; card will degrade without image", "err", err)
		_ = b.st.PutCache(context.Background(), negCoverKey(coverURL), true, coverNegCacheTTL)
		return false
	}
	_ = b.st.PutCache(context.Background(), posCoverKey(coverURL), key, coverCacheTTL)
	return true
}

func (b *Bot) fetchAndUpload(ctx context.Context, coverURL string) (string, error) {
	data, err := downloadImage(ctx, coverURL)
	if err != nil {
		return "", err
	}
	upCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return b.client.UploadImage(upCtx, data)
}

// downloadImage 带 SSRF 防护的封面下载：解析后的 IP 必须是公网地址。
func downloadImage(ctx context.Context, rawURL string) ([]byte, error) {
	return downloadImageWithClient(ctx, rawURL, ssrfSafeClient())
}

// ssrfSafeClient 构造带 SSRF 防护的 HTTP 客户端：
// 解析 → 全 IP 校验 → 直接拨已校验的 IP（不再二次解析，杜绝 DNS rebinding 窗口）。
// TLS SNI / Host 头仍按原域名发送（transport 用请求 URL 的 host 做 SNI，与拨号地址无关）。
func ssrfSafeClient() *http.Client {
	return &http.Client{
		Timeout: coverTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				if len(ips) == 0 {
					return nil, errSSRF
				}
				for _, ip := range ips {
					if IsPrivateIP(ip.IP) {
						return nil, errSSRF
					}
				}
				d := net.Dialer{Timeout: coverTimeout}
				return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
		},
	}
}

// downloadImageWithClient 用给定客户端下载并校验（client 注入便于测试 CT/大小逻辑）。
func downloadImageWithClient(ctx context.Context, rawURL string, client *http.Client) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("封面地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		// SSRF 拒绝要可区分（含明确文案），其余网络错误脱敏
		if errors.Is(err, errSSRF) || strings.Contains(err.Error(), errSSRF.Error()) {
			return nil, errSSRF
		}
		return nil, fmt.Errorf("下载封面失败（网络错误或被拒绝）")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("封面下载返回 %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "image") {
		return nil, fmt.Errorf("封面 Content-Type 不是图片：%s", ct)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, coverMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取封面失败")
	}
	if len(data) > coverMaxBytes {
		return nil, fmt.Errorf("封面超过 2MB 限制")
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("封面不是有效图片")
	}
	return data, nil
}
