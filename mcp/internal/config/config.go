// Package config 读取并校验 musicgo-mcp 的环境变量配置。
//
// 令牌只保存在内存中，绝不写入日志、错误信息或仓库。
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// DefaultServerURL 是服务端默认地址（仅本机）。
const DefaultServerURL = "http://127.0.0.1:8870"

// Config 是 musicgo-mcp 的运行配置。
type Config struct {
	// ServerURL 是 MusicGo 服务端根地址，例如 http://127.0.0.1:8870。
	ServerURL string
	// Token 是 MusicGo 用户令牌（mgt_*）；只从环境变量读取。
	Token string
	// RoomID 是可选的默认房间 ID；配置后需要 room_id 的工具可省略该参数。
	RoomID string
}

// Lookup 与 os.Getenv 签名一致，便于测试注入。
type Lookup func(string) string

// Load 从环境变量读取配置，并做严格校验。
func Load(getenv Lookup) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	rawServer := strings.TrimSpace(getenv("MUSICGO_SERVER"))
	if rawServer == "" {
		rawServer = DefaultServerURL
	}
	serverURL, err := NormalizeServerURL(rawServer)
	if err != nil {
		return Config{}, fmt.Errorf("MUSICGO_SERVER 配置无效：%w", err)
	}

	token := strings.TrimSpace(getenv("MUSICGO_TOKEN"))
	if token == "" {
		return Config{}, errors.New("MUSICGO_TOKEN 未设置或为空：" +
			"需要 MusicGo 的 mgt_ 令牌。请在 MCP 客户端的环境变量中配置 MUSICGO_TOKEN，" +
			"不要把令牌写进仓库、日志或提交记录")
	}

	return Config{
		ServerURL: serverURL,
		Token:     token,
		RoomID:    strings.TrimSpace(getenv("MUSICGO_ROOM_ID")),
	}, nil
}

// NormalizeServerURL 校验服务端根地址并去掉末尾的斜杠。
// 只接受 http/https，且不允许把查询串、片段或用户信息塞进基础地址。
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		// 不拼接原始输入，避免用户误把令牌写进地址时被回显到 stderr。
		return "", errors.New("不是合法 URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("只支持 http 或 https，当前为 %q", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("缺少主机名")
	}
	if u.User != nil {
		return "", errors.New("不要在地址里携带用户名或密码（令牌请用 MUSICGO_TOKEN）")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("基础地址不能带查询串或 # 片段")
	}
	if p := strings.TrimRight(u.Path, "/"); p != "" {
		return "", fmt.Errorf("应为服务端根地址（例如 %s），不要带路径；令牌请放在 MUSICGO_TOKEN", DefaultServerURL)
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = ""
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}
