# 架构与设计

接口字段见 [api.md](api.md)。

## 总览

```text
网页 / 飞书群 / 命令行 / MCP
          |
          |  HTTP /v1 + WebSocket（飞书走官方长连接）
          v
      Go 服务端
          +-- SQLite：用户、令牌哈希、房间、队列、事件、飞书绑定
          +-- 音源：YouTube Data API、mygo-music 插件
          +-- 歌词：插件自带、网易云、LRCLIB、QQ 音乐
```

服务端是房间状态的唯一来源。客户端用 HTTP 发命令，用 WebSocket 收快照和事件；MCP 只调用 `/v1` 接口，不碰数据库；`/mcp` 远程入口在服务端进程内直接调用同一套接口，按请求里的令牌识别身份。飞书里的操作按点击者或发言者的身份由服务端判断权限。

播放有两种方式：YouTube 曲目由网页里的官方内嵌播放器播放，服务端只提供元数据；插件曲目的音频由服务端转发，网页用普通音频播放器播放。

## 服务端分层

```text
cmd/musicgo               服务器和命令行
internal/domain           纯领域逻辑：房间、队列、播放、投票、权限；不依赖 HTTP、数据库和系统时钟
internal/server           运行时：每个房间一个 actor、自动切歌、事件广播
internal/store            SQLite 持久化（modernc.org/sqlite，无 cgo）
internal/api              HTTP /v1、WebSocket、认证、幂等、音频转发、网页托管
internal/lark             飞书机器人：指令、卡片、群通知
internal/source           音源接口与注册表；youtube、fake（测试用）、mygosrc（插件）
internal/mygo             运行 mygo-music 插件的运行时，取自上游
internal/lyrics           歌词查询、匹配与缓存
internal/filter           可选的内容过滤
```

`domain.Clock` 由外层传入，测试用假时钟。

## 单一事实来源：actor + revision + 事件

- 每个房间一个 actor goroutine，串行处理该房间的所有变更（HTTP 请求、WS 重算、自动切歌 tick 都投递到同一命令通道）。房间之间并行。
- 每次变更：领域方法在内存状态上执行，产出新状态与事件；revision +1。
- 持久化在一个 SQLite 事务里：`rooms.state_json`（整个房间状态快照）与 `events(room_id, revision, ...)` 同事务写入。崩溃即整体回滚，状态与事件永不脱节。
- 每次成功提交后，事件以非阻塞方式广播给订阅者（每个 WS 客户端一个带缓冲的发送队列，满了就断开该连接，客户端凭 `last_revision` 重连续传）。**慢客户端不可能拖住房间 actor。**

## 播放状态与恢复

播放状态完全由服务端掌握：`current_entry_id`、`status(playing|paused|idle)`、`base_position_sec`、`base_at`。playing 时 `position = base_position + (now - base_at)`；paused 时冻结在 `base_position`。这一公式对重启天然成立——持久化的就是这两个基准值，重启后重算即可，无需回放事件。

自动切歌：actor 在每次状态变更后计算“下一次需要 actor 醒来的时间”（当前歌到点时刻 `base_at + duration + grace`），设置一个 timer，触发时发 tick 进自己的命令通道；tick 到达时校验当前条目与时间仍成立才切歌。时长未知的歌没有 timer，等 `completed` 上报（只认当前条目 → 天然防重复上报连切）。

## 排序：fair（默认）与 fifo

- `fifo`：追加到队尾。
- `fair`（轮转，每人轮流一首）：不存“轮次”字段，每次插入时按当前队列计算。定义条目 E 的轮次 `m(E)` = 它是其点歌人 pending 条目中的第几个（1 起）。用户 U 再点一首成为其第 `n+1` 首（`n` = U 当前 pending 数），插入位置 = **最后一个满足 `m(E) < n+1` 或（`m(E) = n+1` 且 turn(owner(E)) < turn(U)）的条目之后**，其中 `turn(X)` = X 的第一首 pending 歌在队列中的位置（没有则 +∞）。
  直观含义：所有用户的第 1 首先轮流播完，再第 2 首，依此类推；同一轮内按各自第一首出现的先后。可以归纳证明：只靠 fair 入队时队列恒为标准轮转序；中途撤回/切歌后重算仍保持。
- **DJ 段落**：同一 DJ 段落（`set_id` 相同）在队列里连续的条目合成一个“单位”，普通条目各自是一个单位。上面的规则按单位计算：一整段只算 DJ 的一轮，新单位总插在单位边界上，所以别人的歌只会落在段落之间。正在播的是段落里的一首时，段落剩下的歌先播完，新条目排在它们之后。往已有段落加歌直接接在段尾。
- **批量编辑**：`queue/batch` 在房间 actor 里一次执行，先备份房间状态，任何一条失败或 `dry_run` 时整体恢复，不产生事件。曲目解析在进 actor 之前并发完成。
- **人工调整不被打乱**：`move` 显式改变条目位置后，之后的点歌仍按上式插入、绝不移动任何已有条目；此时“公平”以当前队列呈现的顺序为准（可能不再严格轮转，这是有意取舍：人工顺序优先级高于公平）。

## 投票切歌与在线

- 在线 = 该房间的已认证 WebSocket 连接（断开即离线）。在线人数属运行时状态，不入库；快照由 actor 合并运行时 presence 生成。
- 门槛 `threshold = max(1, ceil(在线 human × vote_ratio))`，默认 0.5。human 直接切自己正在播的歌不需要投票；owner/admin 直接切。agent 的票被接受但不计入门槛。`unplayable` 上报 = 一张票（同人同条目幂等）。
- 票绑定条目：记 `(entry_id → voter set)`；条目切换即清零。presence 变化后 actor 重算门槛，够了就切。

## 权限

见 [api.md 的权限矩阵](api.md#权限矩阵)。实现为领域层纯函数 `can(actor, op, target)`，配表格式测试逐格覆盖（owner/admin/member × 人类/agent × 每种操作）。

点歌上限：pending 计数按用户；human owner/admin 不受限（agent admin 仍受限——“agent 无特权”是本系统的红线）。

## 音源

```go
type Source interface {
    Name() string
    Capabilities() Capabilities                      // 音源默认能力
    MatchURL(raw string) bool
    Resolve(ctx, rawURL string) (Track, error)       // 链接 → 元数据
    ResolveID(ctx, sourceID string) (Track, error)   // ID → 元数据
    Search(ctx, q string, limit int) ([]Track, error)
}
```

`Track.Capabilities` 随条目返回（`background_playback` 等），客户端据此决定播放方式。能力维度可扩展（Subsonic 等曲库可以通过 mygo-music 插件接入，见 [plugins.md](plugins.md)）。

- fake：`fake://track/<id>?duration=180&title=..&artist=..&not_embeddable=1`，测试用，可完全离线。
- youtube：仅用官方 YouTube Data API v3。贴链接走 `videos.list`（不烧 search 配额），搜索走 `search.list` 且按用户限流（默认 10 次/分钟）+ 结果缓存；API 响应缓存 ≤ 30 天（videos 24h / search 12h）；`status.embeddable=false` 拒绝（`not_embeddable`）；无密钥明确报 `youtube_api_key_missing`，其余功能照常。**严禁**下载/提取/转发音视频流，不使用 yt-dlp 及任何私有接口；服务端只产出元数据，播放由客户端官方内嵌播放器完成。

## 幂等

API 层实现：键 =（user, room, Idempotency-Key），先在 `idempotency` 表抢位（唯一约束），成功则处理并把响应体写回；重放命中返回缓存响应（`Idempotent-Replay: true`）；撞上未完成请求返回 `idempotency_in_progress`。失败不缓存。另外切歌/跳转/播完等请求强制带 `entry_id`，非当前条目即 `stale_entry`——两道机制共同保证“同时点切歌只切一首”。

## 安全与部署

令牌只存 SHA-256 哈希，可吊销；第一个用户用 CLI 创建。默认监听 127.0.0.1，端口占用时明确报错退出。日志 log/slog JSON 到 stdout。
