// musicgo-mcp 是 MusicGo 的 MCP stdio 服务端。
//
// stdout 专供 MCP JSON-RPC 帧；所有日志和启动错误一律写 stderr。
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckybot-dev/MusicGo/mcp/internal/client"
	"github.com/luckybot-dev/MusicGo/mcp/internal/config"
	"github.com/luckybot-dev/MusicGo/mcp/internal/tools"
)

func main() {
	os.Exit(run(os.Getenv, os.Stderr))
}

// run 便于测试缺失令牌时的启动失败路径；正常运行时 getenv=os.Getenv、stderr=os.Stderr。
func run(getenv config.Lookup, stderr io.Writer) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "musicgo-mcp 启动失败：%v\n", err)
		return 1
	}

	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	c, err := client.New(client.Options{
		BaseURL: cfg.ServerURL,
		Token:   cfg.Token,
	})
	if err != nil {
		logger.Error("创建服务端客户端失败", "err", err)
		return 1
	}

	srv := tools.NewServer(c, tools.Options{
		DefaultRoomID: cfg.RoomID,
		Logger:        logger,
	})

	logger.Info("musicgo-mcp 启动（stdio）", "server", cfg.ServerURL, "default_room", cfg.RoomID)
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		logger.Error("MCP 服务退出", "err", err)
		return 1
	}
	return 0
}
