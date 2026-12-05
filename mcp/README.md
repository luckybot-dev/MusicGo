# musicgo-mcp

MusicGo 的 MCP（Model Context Protocol）工具：让 AI Agent 通过标准 MCP 工具查看房间、查看正在播放和队列、搜索（可一次搜多个关键词）、点歌（可代点）、批量编辑队列、撤回自己点的歌、投票切歌、直接切歌、暂停/继续。

有两种接法，工具、身份和权限完全一样：

- **远程**：服务端自带 `/mcp` 入口，只填地址和令牌，不用安装程序。
- **本地**：在自己电脑上运行 `musicgo-mcp`，供只支持 stdio 的客户端使用。

## 远程接入

服务端启动后入口就是 `<服务端地址>/mcp`（Streamable HTTP），随网页和接口走同一个域名和反向代理，不用另外配置。把地址和令牌换成自己的：

```json
{
  "mcpServers": {
    "musicgo": {
      "type": "http",
      "url": "https://musicgo.example.com/mcp",
      "headers": { "Authorization": "Bearer mgt_REDACTED" }
    }
  }
}
```

- 令牌对应的用户要先加入房间，见[快速开始](#快速开始首次配置)。给每个 Agent 建自己的 `agent` 用户，不要共用令牌。
- 只加入了一个房间时，工具不用传 `room_id`。
- 令牌只能放在 `Authorization` 请求头里，不接受放在地址里。令牌等同于身份，公网使用必须走 HTTPS。
- 入口不保存会话，服务端重启后客户端不用重连。只支持 `POST`。

## 实现

- 使用官方 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) `github.com/modelcontextprotocol/go-sdk/mcp`（v1.9.0）。
- 只通过服务端 HTTP `/v1` 接口操作；**不直接读数据库，不引用服务端内部代码**。
- 纯 Go、无 cgo；`CGO_ENABLED=0` 可直接构建与交叉编译。
- 本地方式用 stdio 传输；`stdout` 只承载 MCP JSON-RPC，日志和启动错误一律写 `stderr`。

## 许可

MusicGo MCP 以 **GNU Affero General Public License v3.0（AGPL-3.0-only）** 发布，全文见 [LICENSE](../LICENSE)。第三方依赖及许可见 [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md)。

通过网络提供修改后的服务时，按 AGPL-3.0 第 13 条向网络用户提供对应源代码。

## 工具

| 工具 | 作用 | 关键参数 |
|---|---|---|
| `list_rooms` | 列出所在房间（房间 ID、名称、角色、播放状态、当前条目） | 无 |
| `get_now_playing` | 房间信息、我的角色/类型/待播上限、正在播放曲目、推算进度、点歌人、`on_behalf_of`、`is_mine`、票数与门槛 | `room_id`（可选） |
| `get_queue` | 待播队列（不含正在播放），含位置、`entry_id`、点歌人、`on_behalf_of`、`is_mine`、我的待播数量/上限 | `room_id`（可选） |
| `search_tracks` | 搜索曲目；传 `queries` 一次搜多个关键词，结果按关键词分组 | `query` 或 `queries`（最多 10 个）、`source`（省略时用服务端默认音源，结果里的 `sources` 列出可选的）、`limit`（默认 5，上限 25） |
| `enqueue_track` | 点歌；房间空闲时立即开播，否则入队 | `room_id`、`url` 或 `source`+`track_id`、`on_behalf_of`（可选） |
| `edit_queue` | 批量编辑队列：`add` / `remove` / `reorder` / `move` 一次提交，全部成功才生效 | `ops`（必填）、`if_queue_version`（推荐，来自 `get_queue`）、`dry_run` |
| `retract_track` | 撤回自己点的未播歌曲 | `entry_id`（必填） |
| `vote_skip` | 对当前曲目投票切歌 | `entry_id`（必填） |
| `skip_track` | 直接切歌（owner/admin 或点歌人本人） | `entry_id`（必填） |
| `pause_playback` | 暂停（仅 owner/admin） | `room_id`（可选） |
| `resume_playback` | 继续（仅 owner/admin） | `room_id`（可选） |

需要 `room_id` 的工具都可以省略该参数：先用环境变量 `MUSICGO_ROOM_ID`（仅本地方式），没有配置则用你所在的唯一一个房间；在多个房间里时返回带 `list_rooms` 指引的错误。

### 批量编辑与 DJ

`edit_queue` 的每条操作仍按单条规则执行：查重、待播上限照常，不能删或挪别人的歌。任何一条失败，整批都不生效，错误里列出每条失败的原因。

- `reorder`：给出自己若干首歌的新先后顺序，它们依次填回原来占的那些位置，别人的歌位置不动。
- `move`：调整任意条目的位置，仅 owner/admin。
- `if_queue_version`：从 `get_queue` 拿到；提交时队列已经变了就返回 `stale_queue`，重新读取再提交。
- `dry_run: true`：只预演，返回执行后的队列，房间不变。

房主或管理员可以在网页、飞书（`DJ <名字> 2小时`）或接口（`POST /v1/rooms/{id}/djs`）指定 DJ。DJ 期间（`get_now_playing` 的 `me.dj` 非空）：

- 待播上限提高（默认 30 首），一批最多 50 条操作。
- `add` 可以写 `set`，把几首歌编成段落（一段最多 12 首）。写任意标签表示新段落，同一标签的歌连在一起；写已有的 `set_id`（`s_` 开头）表示接到那段末尾。
- 段落中间不会被别人插队。fair 模式下整段只算 DJ 的一轮，别人点的歌排在段落之间。
- 到期后恢复普通上限，已排好的段落照常播完，仍然受保护。

`retract_track` / `vote_skip` / `skip_track` **必须显式传 `entry_id`**，工具不会自动代填：先调用 `get_queue` 或 `get_now_playing`，再用返回的最新 ID 操作，避免状态刚好切换时误操作到下一首。

## 构建

```bash
cd mcp
CGO_ENABLED=0 go build -trimpath -o musicgo-mcp ./cmd/musicgo-mcp
```

四平台交叉编译：

```bash
for target in linux/amd64 linux/arm64 darwin/arm64 windows/amd64; do
  GOOS=${target%/*} GOARCH=${target#*/}
  out="musicgo-mcp-${GOOS}-${GOARCH}"
  if [ "$GOOS" = windows ]; then out="$out.exe"; fi
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -o "$out" ./cmd/musicgo-mcp
done
```

## 快速开始（首次配置）

1. 先让房主创建房间，并把房间 ID（`r_...`）和邀请码（8 位）给你。
2. **用这个 agent 将要使用的同一个令牌，先执行 `room join`，再把 MCP 配置进去**：

   ```bash
   # 这里的 MUSICGO_SERVER / MUSICGO_TOKEN 必须与 MCP 客户端配置完全一致
   MUSICGO_SERVER=http://127.0.0.1:8870 \
   MUSICGO_TOKEN=mgt_... \
   musicgo room join --room r_... --code <邀请码>
   ```

   原因：服务端所有房间端点（`GET /v1/rooms/{id}`、`/queue`、`/playback` 等）都要求成员身份，非成员访问返回 403；而 MCP 工具里没有 join/建房工具，MCP 本身无法替你加入房间。如果没有先 join：

   - `list_rooms` 会返回空列表；
   - 带 `room_id` 调 `get_now_playing` / `get_queue` 会得到 `forbidden`（不是房间成员）。

   `musicgo` 是服务端二进制（`musicgo serve` / `musicgo room ...`）；不在 `PATH` 里时用它的绝对路径。

3. join 成功后，把 `MUSICGO_SERVER`、`MUSICGO_TOKEN`、`MUSICGO_ROOM_ID` 配到 MCP 客户端（见下一节），再启动。
4. 启动后先调一次 `list_rooms`，确认能看到该房间；再调 `get_now_playing` 确认状态。

## 本地方式的配置（环境变量）

| 变量 | 必填 | 说明 |
|---|---|---|
| `MUSICGO_SERVER` | 否 | 服务端根地址，默认 `http://127.0.0.1:8870`。只支持 `http`/`https`，不能带查询串、片段、路径或用户信息。 |
| `MUSICGO_TOKEN` | **是** | MusicGo 用户令牌（`mgt_*`）。缺失或为空时进程向 `stderr` 报错并以非零码退出。令牌不会写入日志、错误信息或仓库。 |
| `MUSICGO_ROOM_ID` | 否 | 默认房间 ID。配置后需要 `room_id` 的工具可以省略该参数。 |

## 本地方式的客户端配置示例

以 Claude Desktop / 兼容 `mcpServers` 的客户端为例（把路径和令牌换成自己的）：

```json
{
  "mcpServers": {
    "musicgo": {
      "command": "/absolute/path/to/musicgo-mcp",
      "args": [],
      "env": {
        "MUSICGO_SERVER": "http://127.0.0.1:8870",
        "MUSICGO_TOKEN": "mgt_REDACTED",
        "MUSICGO_ROOM_ID": "r_你的房间"
      }
    }
  }
}
```

通用 stdio 启动命令：

```bash
MUSICGO_SERVER=http://127.0.0.1:8870 \
MUSICGO_TOKEN=mgt_... \
MUSICGO_ROOM_ID=r_... \
/absolute/path/to/musicgo-mcp
```

令牌只放在 MCP 客户端的环境变量里；不要放进 `args`（会出现在进程列表里），也不要提交到仓库、写进 `README`、日志或提交信息。客户端配置文件的权限也应收紧。

## 使用顺序建议

1. `list_rooms` → 拿到 `room_id`。
2. `get_now_playing` / `get_queue` → 确认当前状态和最新 `entry_id`。
3. `search_tracks` → 选择曲目；把结果的 `source` 和 `source_id` 作为 `source`+`track_id` 传给 `enqueue_track`。
4. 撤回：用 `get_queue` 找 `is_mine=true` 的条目 → `retract_track`。
5. 切歌：用 `get_now_playing` 的 `playback.entry_id` → `vote_skip`（普通成员/agent）或 `skip_track`（owner/admin/点歌人）。
6. 暂停/继续：`pause_playback` / `resume_playback`（仅 owner/admin）。

## 错误信息

所有业务拒绝和可预期错误都通过 MCP `CallToolResult.IsError = true` 返回，文本格式统一为：

```
[错误码] 原因说明。下一步建议：...
```

覆盖服务端 [接口文档](../docs/api.md) 的全部错误码，包括：

- `unauthorized`：停止重试，检查 `MUSICGO_TOKEN` 是否被吊销。
- `forbidden`：按操作区分——读房间/入队需要是成员；暂停/继续仅 owner/admin；直接切歌仅 owner/admin 或点歌人；撤回仅自己的未播条目。
- `stale_entry`：重新调用 `get_now_playing` 或 `get_queue` 拿最新 `entry_id`。
- `duplicate_track`：返回 `existing_entry_id`，引导用 `get_queue` 查看。
- `queue_limit_exceeded`：返回上限数字，引导用 `retract_track` 撤回或等待播放消耗。
- `not_embeddable` / `unsupported_url` / `rate_limited` / `youtube_api_key_missing` / `not_found` / `source_error` / `idempotency_in_progress` / `internal` 等都有对应的下一步动作。
- 连接失败/超时：`[connection_failed]` / `[timeout]`，提示检查服务端地址、端口和进程状态。

服务端回显内容中的令牌会被替换为 `mgt_[REDACTED]`，日志只记录脱敏后的错误文本。

## 测试

```bash
cd mcp
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go test ./... -count=1
```

`e2e/` 会编译并启动真实的服务端（默认用仓库里的 `server/`，也可以用 `MUSICGO_SERVER_DIR` 指定），再以真实 stdio 调用全部工具，并检查 `/mcp` 远程入口，覆盖权限、重复点歌、点歌上限、过期 `entry_id` 和令牌不泄漏。它只用临时数据库、本机空闲端口和测试音源。

## 设计边界

- **不直连数据库**：所有数据都通过服务端 `/v1` HTTP 接口获取或修改。
- **不 import 服务端内部包**：`go.mod` 完全独立，只依赖标准库与官方 MCP Go SDK。
- **无 cgo**：不写 `import "C"`，不引入需要 C 编译器的依赖。
- **stdio 纯净**：严禁向 `os.Stdout` 打印日志；所有日志走 `os.Stderr`。
- **写请求幂等**：入队、撤回、投票、切歌、暂停、继续都会自动生成唯一的 `Idempotency-Key`；GET 请求不生成。
- **超时**：单次 HTTP 请求默认 10 秒，避免 MCP 工具长期挂起。
- **权限由服务端决定**：客户端不做权限放行，所有拒绝都翻译成可读的下一步建议。

## 目录结构

```
cmd/musicgo-mcp/      启动入口（环境变量、日志、stdio）
internal/config/      环境变量读取与校验
internal/client/      /v1 HTTP 客户端、类型、APIError、Idempotency-Key
internal/tools/       MCP 工具注册、入参校验、输出格式化、错误翻译
remote/               远程入口（Streamable HTTP），由服务端挂在 /mcp
e2e/                  真实服务端 + 真实 MCP stdio 客户端端到端测试
```
