# 服务端

房间、队列和播放状态的唯一来源；网页、飞书、命令行和 MCP 都是它的客户端。纯 Go，无 cgo。

```sh
CGO_ENABLED=0 go build ./cmd/musicgo
CGO_ENABLED=0 go test ./...
```

`musicgo help` 列出全部命令。接口见 [docs/api.md](../docs/api.md)，内部结构见 [docs/architecture.md](../docs/architecture.md)。
