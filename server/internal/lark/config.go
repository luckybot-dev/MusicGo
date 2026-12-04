// Package lark 实现 MusicGo 的飞书/Lark 应用机器人接入：
// 长连接收事件与卡片回调、群指令、正在播放卡片同步（限频）、
// 一次性绑定码、open_id 自动建用户。凭据缺省时整个模块关闭，服务照常运行。
//
// 官方 SDK：github.com/larksuite/oapi-sdk-go/v3（larkws 长连接 + larkevent 事件 + card 回调），
// 不手写长连接/签名/事件解析。
package lark

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
)

// Config 是飞书接入配置（全部来自环境变量）。
type Config struct {
	AppID           string          // MUSICGO_LARK_APP_ID
	AppSecret       string          // MUSICGO_LARK_APP_SECRET
	Domain          string          // feishu | lark | https://... 自定义
	BaseURL         string          // 解析后的 REST base URL（lark.FeishuBaseUrl 等）
	WebURL          string          // MUSICGO_WEB_URL，拼大屏链接
	CardMinInterval time.Duration   // 卡片 PATCH 最小间隔，默认 1500ms
	CardDebounce    time.Duration   // 防抖窗口，默认 400ms
	SearchLimit     int             // 一次搜索最多列出几条（卡片最多显示 5 条）
	SearchPerMinute int             // 每用户每分钟搜索次数
	BotPerMinute    int             // 每个机器人发言者每分钟动作数（防互相触发），默认 10
	BindCodeTTL     time.Duration   // 绑定码有效期，默认 10 分钟
	RetryBackoffs   []time.Duration // 限频退避序列，默认 2s/4s/8s（测试注入毫秒级）

	NotifyFirstWindow time.Duration // 通知首窗口：空闲后第一个变化最多等 1s 就发
	NotifyMergeWindow time.Duration // 通知合并窗口：之后 3s 内的变化并成下一条
	NotifyMinInterval time.Duration // 每群两次通知的最小间隔
	SelectionTTL      time.Duration // 关键词编号列表有效期（默认 5 分钟）
	UsageHintTTL      time.Duration // 机器人无效内容的用法提示最小间隔（默认 10 分钟）
	SearchEnabled     bool          // 群内关键词搜索开关（默认禁用，MUSICGO_LARK_SEARCH=1 开）
	BotNameCooldown   time.Duration // 机器人名字解析失败后的重试冷却（默认 5 分钟）
}

// LoadConfig 读取飞书接入配置。searchEnv 取值非法时返回错误（启动时 fatal）。
func LoadConfig() (Config, error) {
	minMS := envInt("MUSICGO_LARK_CARD_MIN_INTERVAL", 1500)
	c := Config{
		AppID:           os.Getenv("MUSICGO_LARK_APP_ID"),
		AppSecret:       os.Getenv("MUSICGO_LARK_APP_SECRET"),
		Domain:          envOr("MUSICGO_LARK_DOMAIN", "feishu"),
		WebURL:          strings.TrimRight(os.Getenv("MUSICGO_WEB_URL"), "/"),
		CardMinInterval: time.Duration(minMS) * time.Millisecond,
		CardDebounce:    400 * time.Millisecond,
		SearchLimit:     5,
		SearchPerMinute: envInt("MUSICGO_LARK_SEARCH_PER_MINUTE", 10),
		BotPerMinute:    envInt("MUSICGO_LARK_BOT_PER_MINUTE", 10),
		BindCodeTTL:     10 * time.Minute,

		NotifyFirstWindow: time.Duration(envInt("MUSICGO_LARK_NOTIFY_FIRST_WINDOW_MS", 1000)) * time.Millisecond,
		NotifyMergeWindow: time.Duration(envInt("MUSICGO_LARK_NOTIFY_MERGE_WINDOW_MS", 3000)) * time.Millisecond,
		NotifyMinInterval: time.Duration(envInt("MUSICGO_LARK_NOTIFY_MIN_INTERVAL_MS", 3000)) * time.Millisecond,
		SelectionTTL:      time.Duration(envInt("MUSICGO_LARK_SELECTION_TTL_MS", 5*60*1000)) * time.Millisecond,
		UsageHintTTL:      10 * time.Minute,
		BotNameCooldown:   5 * time.Minute,
	}
	switch strings.ToLower(os.Getenv("MUSICGO_LARK_SEARCH")) {
	case "", "0", "false", "off", "no":
		c.SearchEnabled = false
	case "1", "true", "on", "yes":
		c.SearchEnabled = true
	default:
		return Config{}, fmt.Errorf("MUSICGO_LARK_SEARCH 取值非法: %q（可用 0/1/true/false/on/off）", os.Getenv("MUSICGO_LARK_SEARCH"))
	}
	c.BaseURL = ResolveBaseURL(c.Domain)
	c.RetryBackoffs = DefaultBackoffs()
	return c, nil
}

// DefaultBackoffs 默认退避序列（429/99991400 → 2s→4s→8s，最多 3 次）。
func DefaultBackoffs() []time.Duration {
	return []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
}

func (c Config) Enabled() bool { return c.AppID != "" && c.AppSecret != "" }

// ResolveBaseURL 把 MUSICGO_LARK_DOMAIN 解析为 REST base URL。
// feishu → 官方飞书域名；lark → 国际版；http(s)://... 原样（假服务测试用）。
func ResolveBaseURL(domain string) string {
	switch {
	case domain == "" || strings.EqualFold(domain, "feishu"):
		return lark.FeishuBaseUrl
	case strings.EqualFold(domain, "lark"):
		return lark.LarkBaseUrl
	case strings.HasPrefix(domain, "http://") || strings.HasPrefix(domain, "https://"):
		return strings.TrimRight(domain, "/")
	default:
		// 未识别的值视为飞书域名前缀错误，保守回落官方域名
		return lark.FeishuBaseUrl
	}
}

// WsDomain 返回长连接应使用的域名（与 REST 一致）。
func (c Config) WsDomain() string { return c.BaseURL }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if s := os.Getenv(k); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// ScreenURL 拼装个人大屏链接（令牌只进仅本人可见的临时卡片，不进群可见消息、不进日志）。
func (c Config) ScreenURL(roomID, token string) string {
	return fmt.Sprintf("%s/rooms/%s#token=%s", c.WebURL, roomID, token)
}
