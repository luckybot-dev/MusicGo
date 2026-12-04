# 网页大屏

React、TypeScript、Vite，通过 HTTP 和 WebSocket 连接服务端。

```bash
bun install
bun run dev        # 开发服务器，/v1 转发到 127.0.0.1:8870
bun run build      # 输出到 dist/，由 musicgo serve 托管
bun run typecheck
bun run lint
bun test
```

没有服务端时，可以用 `mock/server.ts` 里的模拟服务端。
