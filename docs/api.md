# MusicGo API 契约（/v1）

服务端是唯一事实来源。本文档是外部客户端（Web / 手机 / CLI / MCP / 飞书机器人）与服务端交互的完整契约。

- 传输：JSON over HTTP；路径一律以 `/v1` 开头。
- 认证：`Authorization: Bearer <token>`（WebSocket 亦可用查询参数 `?token=`，方便浏览器）。
- 时间：ISO 8601 UTC 字符串；另有 `/v1/time` 供客户端校准时钟。
- 字符串 ID：用户 `u_*`，令牌 `mgt_*`，房间 `r_*`，条目 `e_*`，邀请码为 8 位随机字母数字。

## 统一错误格式

所有非 2xx 响应体：

```json
{ "error": { "code": "forbidden", "message": "人类可读的说明", "details": {} } }
```

`code` 稳定不变，供 AI 客户端程序化处理；`message` 仅供展示。

| code | HTTP | 含义 |
|---|---|---|
| `invalid_request` | 400 | 参数缺失或格式错误 |
| `unauthorized` | 401 | 缺少/无效/已吊销令牌 |
| `forbidden` | 403 | 已认证但角色不允许该操作，或房间存在但未加入（成员专属端点对非成员一律 403） |
| `not_found` | 404 | 资源不存在（房间/条目/绑定等） |
| `stale_entry` | 409 | 请求携带的 entry_id 不是当前条目/已不在队列（用于防止并发连切两首） |
| `duplicate_track` | 409 | 同一首歌已在队列中，`details.existing_entry` 返回已有条目 |
| `already_member` | 200 | 加入房间时已是成员（幂等成功） |
| `invite_invalid` | 403 | 邀请码错误 |
| `queue_limit_exceeded` | 422 | 该用户 pending 歌曲数达到上限，`details.limit` |
| `playlist_limit_exceeded` | 422 | 个人自建歌单数量或单歌单曲目数达到上限 |
| `not_embeddable` | 422 | 音源声明该曲目不可内嵌播放，已拒绝 |
| `content_blocked` | 422 | 内容被服务端拦截，固定提示“这个内容不能在这里点，换一首吧。”（不回显输入、标题与命中词） |
| `unsupported_url` | 422 | 没有音源能识别该链接，`details.url` |
| `rate_limited` | 429 | 触发限流（如 YouTube 搜索按用户限流），`details.retry_after_seconds` |
| `idempotency_in_progress` | 409 | 同一 Idempotency-Key 的前一个请求仍在处理 |
| `source_error` | 502 | 音源上游返回错误 |
| `youtube_api_key_missing` | 503 | 未配置 `YOUTUBE_API_KEY`，YouTube 音源不可用；其余功能正常 |
| `internal` | 500 | 服务端内部错误 |

## 幂等（Idempotency-Key）

会改变播放或队列状态的写请求支持 `Idempotency-Key: <任意字符串>` 头（适用：入队、撤回、切歌、投票切歌、暂停、继续、跳转、播完上报、无法播放上报、移动条目）。键的作用域是（用户, 房间, 键）。重放行为：

- 前一请求已成功：原样返回相同的响应体与状态码，附加响应头 `Idempotent-Replay: true`。
- 前一请求处理中：返回 `idempotency_in_progress`。
- 前一请求已失败（非 2xx）：不缓存，正常重试。
- 缓存保留 24 小时。

即便不传 Idempotency-Key，切歌 / 跳转 / 播完上报 / 无法播放上报都必须携带 `entry_id`；若该条目已不是当前条目，返回 `stale_entry`，不产生任何效果——这保证两个人同时点切歌不会连切两首。

## 身份

用户分 `human` 与 `agent` 两类，令牌属于某一用户；令牌原文只在创建时展示一次，服务端只存哈希。agent 点歌可带 `on_behalf_of`（展示用，不带来任何权限）。

用户可绑定外部身份（飞书接入用它对应群成员）：

- `GET /v1/me` → `{ "id", "kind", "name", "identities": [{"provider","external_id"}] }`
- `POST /v1/me/identities` `{ "provider": "feishu", "external_id": "ou_..." }`
- `DELETE /v1/me/identities/{provider}/{external_id}`

### 个人收藏与歌单

收藏与歌单归属于个人账号（`user_id`），跨房间生效；每条曲目保留快照、`clean_query`（清洗后的外部搜索词）与发现上下文（`room_id`、`room_name`、`requested_by_name`）。

- `GET /v1/me/favorites?q=&limit=50&cursor=` → `{ "playlist", "items", "next_cursor" }`
- `PUT /v1/me/favorites` `{ "room_id", "entry_id" }` 或 `{ "track": {...}, "room_id"?, "room_name"?, "requested_by_name"? }` → 幂等收藏，返回 `{ "added": bool, "item" }`
- `DELETE /v1/me/favorites?source=&source_id=`（也支持 `DELETE /v1/me/favorites/{source}/{source_id}`）→ 幂等取消收藏 `{ "removed": bool }`
- `POST /v1/me/favorites/check` `{ "tracks": [{"source","source_id"}] }`（最多 200）→ `{ "favorited": ["source:source_id", ...] }`
- `GET /v1/me/favorites/export?format=csv|txt|json&clean=1` → 导出默认收藏
- `GET /v1/me/playlists` → 列出个人歌单（首位固定为默认收藏 `kind="favorites"`）
- `POST /v1/me/playlists` `{ "name", "description"?, "items"?, "from_room_history"?: { "room_id", "entry_ids": [...] } }` → 201 `{ "playlist", "added", "skipped" }`
- `GET /v1/me/playlists/{playlist_id}?q=&limit=100&cursor=` → 支持 `"favorites"` 别名；非拥有者返回 404
- `PATCH /v1/me/playlists/{playlist_id}` / `DELETE /v1/me/playlists/{playlist_id}` → 修改/删除自定义歌单（默认收藏不可改删，返回 400）
- `POST /v1/me/playlists/{playlist_id}/items` / `DELETE /v1/me/playlists/{playlist_id}/items/{item_id}` → 批量添加/移除歌单曲目
- `GET /v1/me/playlists/{playlist_id}/export?format=csv|txt|json&clean=1` → 导出歌单

第一个用户和令牌用管理命令创建：`musicgo admin create-user --kind human --name <n>`（打印令牌）。令牌吊销：`musicgo admin revoke-token --token <t>`。

## 房间

角色：`owner`（一人）、`admin`、`member`。房间可绑定外部会话（如飞书 chat_id）。

- `POST /v1/rooms` `{ "name": "..." }` → 创建者成为 owner，返回 201 + 房间快照（含 `invite_code`）。
- `GET /v1/rooms` → 我所在的房间列表。返回体固定包装 `{"rooms": [...]}`，每项：`{ "id", "name", "revision", "role", "kind", "playback_status", "current_entry_id" }`（`current_entry_id` 为空串表示 idle）。
- `GET /v1/rooms/{room_id}` → 返回体为 `{ "room": <快照> }`（快照包在 `room` 字段里；WS 的 snapshot 消息里对应 `state` 字段）。仅成员可访问（非成员 403）；仅 owner/admin 可见 `invite_code`。
- `POST /v1/rooms/{room_id}/join` `{ "invite_code": "..." }` → 加入；已是成员则幂等返回快照（`already_member: true`）。
- `POST /v1/rooms/{room_id}/invite/reset`（owner）→ 返回新 `invite_code`。
- `POST /v1/rooms/{room_id}/owner/transfer` `{ "user_id": "u_..." }`（owner）→ 转让房主，自己降为 admin。
- `POST /v1/rooms/{room_id}/members/{user_id}/role` `{ "role": "admin" | "member" }`（owner）
- `POST /v1/rooms/{room_id}/members/{user_id}/kick`（owner）→ 踢出；被踢者的 pending 条目一并移出、投票清零、其 WebSocket 被断开；不能踢自己/另一 owner；被踢者若是当前播放条目的点歌人，正在播的歌不受影响
- `PATCH /v1/rooms/{room_id}/settings`（owner），任意字段可省略：
  ```json
  {
    "name": "周五音乐房",
    "vote_ratio": 0.5,
    "max_pending_human": 5,
    "max_pending_agent": 2,
    "order_mode": "fair" | "fifo",
    "auto_advance_grace_seconds": 3
  }
  ```
- `POST /v1/rooms/{room_id}/bindings` `{ "provider", "external_id" }`（owner/admin）
- `POST /v1/rooms/{room_id}/lark-bind-code`（owner）→ `{ "code": "Ab3xK9mQ", "expires_at": "...", "usage": "..." }`：一次性飞书绑定码（10 分钟有效、只存哈希；群里 `@机器人 绑定 <码>` 消费，见 [lark.md](lark.md)）
- `GET /v1/rooms/{room_id}/bindings`（仅成员，非成员 403）、`DELETE /v1/rooms/{room_id}/bindings/{provider}/{external_id}`

### 权限矩阵

| 操作 | owner | admin | member（点歌人） | member（他人） |
|---|---|---|---|---|
| 点歌（受上限约束） | ✅（human 不受上限） | ✅（human 不受上限） | ✅ | ✅ |
| 撤回未播条目 | ✅ 任意 | ✅ 任意 | ✅ 自己的 | ❌ |
| 调整顺序（任意条目） | ✅ | ✅ | ❌ | ❌ |
| 在自己占的位置之间重排自己的歌（reorder） | ✅ | ✅ | ✅ | ✅ |
| 指定 / 撤销 DJ | ✅ | ✅ | ❌（DJ 可以自己下台） | ❌ |
| 切歌（直接） | ✅ | ✅ | ✅ 仅自己正在播的 | ❌ |
| 投票切歌 | ✅ | ✅ | ✅（human 计票，agent 不计） | ✅（human 计票） |
| 暂停 / 继续 / 跳转 | ✅ | ✅ | ❌ | ❌ |
| 播完上报 / 无法播放上报 | ✅ | ✅ | ✅ | ✅ |
| 设置 / 邀请码 / 任免 / 踢人 / 转让 / 外部绑定 | ✅（绑定 admin 也可） | 绑定 ✅ 其余 ❌ | ❌ | ❌ |

注：`member` 中 human 和 agent 权限相同，仅点歌上限（human 5 / agent 2，房间可改）与投票计票不同。

### 队列规则

- 每人 pending（未开播）条目数上限：human 默认 5、agent 默认 2，房间可改；owner/admin 中的 human 不受限（agent admin 仍受限）。
- 同一 `(source, source_id)` 已在 pending 队列时拒绝重复点，返回 `duplicate_track` + `details.existing_entry`。
- 排序模式 `order_mode`：`fair`（默认，轮转公平）或 `fifo`（先来先播）。fair 的插入规则见 [architecture.md](architecture.md#排序fair默认与-fifo)；人工调整过的顺序不会被后来的点歌移动。
- DJ 段落：条目带 `set_id` 表示属于某个 DJ 段落，同一段落的条目在队列里连续。新点的歌不会插进段落中间；fair 模式下一整段只算 DJ 的一轮。正在播的是段落里的一首时，段落剩下的歌先播完。owner/admin 用 `move` 手动调整的除外。

### DJ 模式

- `POST /v1/rooms/{room_id}/djs` `{ "user_id": "u_...", "duration_minutes": 120, "max_pending": 30, "co_dj": false }`（owner/admin；时长 1 分钟到 72 小时；`max_pending` 可省略，默认 30，上限 100）→ `{ "dj": { "user_id", "granted_by", "since", "until", "max_pending" } }`。对已是 DJ 的人再调用一次就是改时长或上限。已有别人在值班时默认是**交接**：现任 DJ 下台（`dj_ended`，`reason: "handover"`，`to` 是新 DJ），他们排好的段落照常播完；`co_dj: true` 表示与现任 DJ 同时值班。
- `DELETE /v1/rooms/{room_id}/djs/{user_id}` → 204。owner/admin 可以撤销任何人，DJ 本人可以自己下台。
- DJ 期间：待播上限取 `max_pending` 与平时上限中较大的一个；批量编辑一批最多 50 条（平时 20 条）；`add` 可以写 `set` 编排段落（一段最多 12 首）。到期由服务端自动结束（事件 `dj_ended`，`reason: "expired"`），已排好的段落照常播完、仍受保护。
- 当前 DJ 在快照的 `djs` 里。

## 音源与曲目

`Track` 结构（点歌入队/搜索/解析的返回）：

```json
{
  "source": "youtube",
  "source_id": "dQw4w9WgXcQ",
  "title": "...", "artist": "...",
  "duration_sec": 212,            // 未知为 null；null 表示等客户端上报播完
  "cover_url": "...", "url": "https://...",
  "capabilities": { "background_playback": false }
}
```

- `POST /v1/tracks/resolve` `{ "url": "..." }` → 由能识别该链接的音源解析出 Track（不产生房间副作用）。
- `GET /v1/sources` → `{ "sources": [{ "id": "youtube", "name": "YouTube" }] }`，列出已开启的音源：自带的加上装好的插件。环境变量 `MUSICGO_SOURCES`（逗号分隔）不为空时只开列出的；没开启的音源既不识别链接也不能搜索。
- `GET /v1/tracks/search?source=<name>&q=<query>&limit=<n>`（limit ≤ 25，默认 10）→ `{ "tracks": [...] }`。YouTube 搜索按用户限流（默认每用户每分钟 10 次，`rate_limited`），结果缓存。
- `POST /v1/tracks/search/batch` `{ "source": "netease", "queries": ["晴天", "Plastic Love"], "limit": 5 }`（最多 10 个关键词，limit 默认 5）→ `{ "results": [ { "query", "tracks": [...], "error"? } ] }`。每个关键词计入搜索限流；单个关键词失败只在它那一项里带 `error`。
- 内置音源：`fake`（测试用，`fake://track/<id>`）与 `youtube`（`background_playback` 恒为 `false`）。youtube 仅使用官方 YouTube Data API v3 做元数据与搜索；未配置密钥返回 `youtube_api_key_missing`；不可内嵌的视频返回 `not_embeddable`。YouTube 的播放一律由客户端官方内嵌播放器完成，服务端不下载、提取或转发。

### 插件音源

服务端能原样运行 [mygo-music 的插件](https://music.egoist.dev/zh/plugins)（`playback` 为 `stream` 的那些），每个插件是一个音源，音源名就是插件的 `id`。由管理员在服务器上安装，见 [plugins.md](plugins.md)。

- 插件曲目的 `capabilities` 是 `{ "background_playback": true, "audio_stream": true }`，音频由服务端转发，客户端用普通音频播放器播放。
- `source_id` 只对搜索过或用链接解析过的曲目有效（记 30 天），否则 `not_found`。
- 链接交给插件识别；插件不认识时返回 `unsupported_url`，不会退回成关键词搜索。
- 封面若要登录信息才能取，或在自建服务器上，`cover_url` 为空。

`POST /v1/rooms/{room_id}/playback/stream`（成员）

请求 `{ "entry_id": "e_..." }`，响应 `{ "url": "/v1/stream/…", "type": "audio/mpeg" }`。

- `url` 是本服务上的随机地址，可直接交给 `<audio>` 等播放器，不需要 `Authorization`，支持 `Range`。它最长有效 12 小时，只对应当前这一首，切歌、退出或被移出房间后返回 `410`。不要分享或记录它。
- 错误：`stale_entry`（已切歌）、`invalid_request`（曲目没有 `audio_stream`）、`not_embeddable`（放不了）、`source_error`（插件出错、未登录或未设置）。

## 队列与播放

- `POST /v1/rooms/{room_id}/queue`（Idempotency-Key）`{ "url": "..." }` 或 `{ "source": "fake", "track_id": "..." }`，可加 `"on_behalf_of": "u_..."`（仅 agent 有意义）→ 200 `{ "entry": {...} }`。空闲房间点歌立即开播。
- `GET /v1/rooms/{room_id}/queue` → `{ "entries": [...], "queue_version": "3f9a…" }`（pending 顺序，**不含正在播放的条目**；正在播的条目在 `playback.entry`）。仅成员可访问（非成员 403）。`queue_version` 是队列（含正在播放）的指纹，只随队列内容和顺序变化。
- `POST /v1/rooms/{room_id}/queue/batch`（Idempotency-Key，`dry_run` 时不需要）批量编辑，见下文。
- `DELETE /v1/rooms/{room_id}/queue/{entry_id}` → 撤回；对正在播放的条目撤回返回 `stale_entry`（请用切歌）。
- `POST /v1/rooms/{room_id}/queue/{entry_id}/move` `{ "position": 0 }`（owner/admin；position 是 pending 队列的新下标）
- `GET /v1/rooms/{room_id}/history` → 仅成员可访问（非成员 403）。`{ "items": [ { "entry_id", "track", "requested_by", "on_behalf_of", "set_id?", "started_at", "ended_at" } ] }`（最近 100 条，新的在前；`on_behalf_of` 存在时展示“代点”，不带来任何权限）
- `GET /v1/rooms/{room_id}/history/sessions?gap_minutes=60&limit_sessions=20&before=` → 仅成员可访问。从完整播放历史按静默间隔（默认 60 分钟，允许 15~720）分组返回听歌场次（最新场次在前，场次内按播放时间升序），包含 `ongoing` 标记、`dj_sets` 与清洗后的 `clean_query`。
- `GET /v1/rooms/{room_id}/history/export?format=csv|txt|json&clean=1&entry_ids=...` → 仅成员可访问。导出指定 `entry_ids`（逗号分隔，最多 500）、`from`/`to`（RFC3339）或最近 200 条历史；CSV 含 UTF-8 BOM 并防公式注入。
- `GET /v1/rooms/{room_id}/playback` → `playback` 对象（见快照）。仅成员可访问（非成员 403）
- `POST /v1/rooms/{room_id}/playback/skip`（Idempotency-Key）`{ "entry_id": "e_..." }` → 直接切歌。没有下一首时进入 `idle`。
- `POST /v1/rooms/{room_id}/playback/vote-skip` `{ "entry_id": "e_..." }` → 记一票。响应 `{ "counted": true, "count": 2, "threshold": 3, "skipped": false }`。agent 票被接受但不计（`counted: false`）；达到门槛自动切歌并返回 `skipped: true`。票在条目切换时清零。
- `POST /v1/rooms/{room_id}/playback/unplayable` `{ "entry_id": "e_..." }` → 客户端上报无法播放，等同一张切歌票（仅 human 计票，同人对同一条目重复上报幂等无副作用）。
- `POST /v1/rooms/{room_id}/playback/pause` / `resume` → 请求体可为空对象；**可选携带 `entry_id`，服务端接受并忽略**（暂停/继续不是条目操作，重复请求无副作用）。
- `POST /v1/rooms/{room_id}/playback/seek` `{ "entry_id", "position_sec": 42 }` → 校准进度（owner/admin）。
- `POST /v1/rooms/{room_id}/playback/completed`（Idempotency-Key）`{ "entry_id" }` → 客户端上报播完，切下一首。**时长未知的歌由此切歌**；已知时长的歌由服务端到点自动切，客户端不必上报——但若提前上报（如播放器提前结束），服务端也接受：立即切歌并使原定时器作废，不会双切。只接受当前条目；针对旧条目返回 `stale_entry`（重复上报不会连切两首）。

### 批量编辑队列

`POST /v1/rooms/{room_id}/queue/batch`

```json
{
  "if_queue_version": "3f9a…",   // 可选：队列变了就整批拒绝（stale_queue，409，details.queue_version 是最新值）
  "dry_run": false,              // true 时只预演，返回执行后的队列，房间不变（预演里的 entry_id 是临时的）
  "ops": [
    { "op": "add", "source": "netease", "track_id": "…", "set": "opening" },
    { "op": "add", "url": "https://…", "on_behalf_of": "u_…" },
    { "op": "remove", "entry_id": "e_…" },
    { "op": "reorder", "entry_ids": ["e_3", "e_1", "e_2"] },
    { "op": "move", "entry_id": "e_…", "position": 0 }
  ]
}
```

- 按顺序执行，全部成功才生效。每条仍按单条接口的规则：查重、待播上限、fair 落点，`remove` 只能撤回自己的（owner/admin 例外），`move` 仅 owner/admin。先 `remove` 再 `add` 可以腾出名额。
- `reorder`：给出若干条目的新先后顺序，它们依次填回原来占的那些位置，其他条目位置不动。非 owner/admin 只能重排自己的；原本完整的段落不能被拆开（可以在段落内部调整，或交换同样长度的段落）。
- `set`（仅 DJ）：任意标签表示本批新建的段落，同一标签的歌连成一段；已有的 `set_id`（`s_` 开头）表示加到那段末尾。
- 一批最多 20 条，DJ 50 条。
- 成功 200：`{ "applied": true, "dry_run": false, "results": [ { "index", "op", "ok", "entry" } ], "queue": [...], "queue_version", "playback" }`。
- 有任何一条失败 422 `batch_rejected`，整批不生效：`details.results` 里每条有 `ok`，失败的带 `error: { code, message }`；`details.queue` 是当前真实队列。曲目解析失败（链接不认识、音源出错、内容被拦截）同样整批拒绝。
- 事件：成功时每条操作照常产生事件（`track_enqueued`、`entry_retracted`、`queue_reordered` 等），在同一次提交里。

投票门槛：`threshold = max(1, ceil(在线收听 human 数 × vote_ratio))`，默认 `vote_ratio = 0.5`。在线收听以该房间的 WebSocket 连接为准；agent 的票不计入。

播放状态由服务端掌握，客户端据此推算进度：

```json
"playback": {
  "entry_id": "e_...",          // null 表示 idle
  "entry": {...},               // 完整条目（track/requested_by/on_behalf_of/queued_at），idle 时为 null；正在播的歌从这取元数据，不要去 queue 里找
  "status": "playing" | "paused" | "idle",
  "position_sec": 37.5,         // 服务端按基准算出的当前进度（快照时刻）
  "duration_sec": 212,         // 可能为 null（未知）
  "base_position_sec": 30,     // 基准进度
  "base_at": "2026-12-02T15:00:00Z",   // 基准时间（paused/idle 时为 null）
  "started_at": "2026-12-02T14:59:30Z"
}
```

`position = base_position + (now - base_at)`（playing 时）。已知时长的歌由服务端到点自动切下一首（留可配置宽限，默认 3 秒，`auto_advance_grace_seconds`）；服务重启后依据持久化的基准状态恢复，进度推算不丢。时长未知的歌等客户端 `completed` 上报。

## 歌词

`GET /v1/rooms/{room_id}/lyrics?entry_id=e_...`

- 仅房间成员可访问（非成员 403）。`entry_id` 必须是**当前正在播放**或 **pending 队列中**的条目，否则 404 `not_found`；缺少 `entry_id` 返回 400 `invalid_request`。
- 插件曲目先用插件自带的歌词（`source` 为插件 ID）；没有时，与 YouTube 曲目一样，服务端按标题与歌手（或频道名）向网易云、LRCLIB、QQ 音乐查询，命中后按 `(来源, 曲目 ID)` 缓存。测试音源返回 `status: "none"`。
- 同一首歌并发只查一次。单个源超时（默认 4 秒）、整次查询超时（默认 8 秒）、同时查询数（默认 4）与每分钟**新查询**数（默认 120，缓存命中不计入限流）都有上限；开播时服务端会预取当前和下一首。
- 某个源连续 5 次失败后会暂停 10 分钟；暂停期间只用其余源判断，不再把该源的错误算成 `unavailable`（其余源说没有就是 `none`）。10 分钟后会再试它；只有所有源都在暂停时才返回 `unavailable`。
- 即使 `status` 不是 `found`，HTTP 状态也是 200：

```json
{
  "entry_id": "e_...",
  "status": "found" | "none" | "unavailable",
  "source": "netease" | "lrclib" | "qq" | "",
  "lines": [
    {
      "at_ms": 12000,
      "end_ms": 15500,
      "text": "春日影",
      "translation": "春日之影",
      "timed": true,
      "words": [ { "text": "春", "start_ms": 12000, "end_ms": 12300 } ]
    }
  ]
}
```

- `found`：`source` 是命中的源，`lines` 非空。`timed=true` 表示 `words` 带逐字时间（网易云 YRC 或增强 LRC）；否则 `words` 是按行时长与字数均分的估算。无翻译时 `translation` 为空串；无逐字时 `words` 为空数组或估算值。
- `none`：确实没有（所有启用的源都回答没有）。`unavailable`：至少一个源暂时问不到（超时、限流、被拒绝等），可稍后重试；此时 `source` 与 `lines` 均为空。
- YouTube 曲目的时长或标题未知（如直播、元数据还没回来）时返回 `unavailable`，待元数据到齐后可重试；不会谎报 `none`。
- 匹配：用清理后的标题搜索；候选的歌名与歌手必须**都**出现在“原标题 + 频道名”里（统一繁简、大小写、全半角），再按 `nearestOf` 选时长最近的。YouTube 视频允许 10 秒的时长差（MV 常有前奏/尾奏），其他查询沿用 3 秒。同名翻唱、别人的同名歌不会被当成原曲。候选过滤不依赖歌名/歌手/曲风词表。
- 环境变量（三个源默认都开；取值 `off` / `0` / `false` / `no` 关闭）：
  - `MUSICGO_LYRICS_NETEASE`、`MUSICGO_LYRICS_LRCLIB`、`MUSICGO_LYRICS_QQ`
  - `MUSICGO_LYRICS_CACHE_DIR`：缓存目录，默认 `<数据库所在目录>/lyrics-cache`；`serve --lyrics-cache` 也可覆盖。
  - `MUSICGO_LYRICS_RATE_PER_MIN`：每分钟新查询上限，默认 120；`-1` 表示不限；缓存命中不计。
  - 某个源在部署环境长期不可用（例如网易云按 IP 拒绝）时，用环境变量关掉它；否则它的错误会让没有歌词的歌返回 `unavailable` 而不是 `none`。

## 房间快照（GET /v1/rooms/{id} 与 WebSocket snapshot 共用）

```json
{
  "id": "r_...", "name": "...", "revision": 42, "created_at": "...",
  "invite_code": "Ab3xK9mQ",
  "settings": { "vote_ratio": 0.5, "max_pending_human": 5, "max_pending_agent": 2,
                "order_mode": "fair", "auto_advance_grace_seconds": 3 },
  "members": [ { "user_id": "u_...", "kind": "human", "name": "alice", "role": "owner", "joined_at": "..." } ],
  "queue": [ { "id": "e_...", "track": {...}, "requested_by": "u_...", "on_behalf_of": null, "queued_at": "..." } ],
  "playback": { "entry_id": "e_...", "entry": { ...同上条目结构... }, "status": "playing", ... },
  "votes": { "threshold": 2, "count": 1, "voters": ["u_..."] },
  "online": ["u_...", "u_..."],
  "bindings": [ { "provider": "feishu", "external_id": "oc_..." } ],
  "history": [...],
  "djs": [ { "user_id": "u_...", "granted_by": "u_...", "since": "...", "until": "...", "max_pending": 30 } ],
  "queue_version": "3f9a…"
}
```

## WebSocket：实时事件与在线判定

`GET /v1/rooms/{room_id}/ws?token=<token>&last_revision=<N>`（认证也可走 Header）。

1. 连接后先收到 `{"type":"hello","user_id":"...","room_id":"...","revision":N}`，然后：
   - 无 `last_revision`：完整 `{"type":"snapshot","revision":N,"state":{...}}`。
   - 有 `last_revision`：从该 revision 之后重放事件 `{"type":"event","revision":N,"payload":{...}}`，重放完发 `{"type":"resumed","from_revision":N,"to_revision":M}`；若续不上（事件已被清理或 revision 落后太多）发完整 snapshot。之后实时推送事件（每条含 `revision`，严格递增）。
2. 客户端消息：`{"type":"ping"}` → 回 `{"type":"pong"}`；`{"type":"sync","last_revision":N}` → 服务端回**完整 snapshot**（运行中的 sync 不做重放，避免与实时推送重复；断线重连的续传请用连接时的 `last_revision` 查询参数）。
3. 在线判定：**认证后的 WebSocket 连接即视为在线收听**（断开即离线）。在线变化会触发事件 `presence_changed`（并重算投票门槛）。
4. 慢客户端不会拖住房间：事件按 revision 单调推送，落后/阻塞的连接会被断开，客户端用 `last_revision` 重连续传。非成员连接会收到 `{"type":"error",...}` 后被服务端关闭。被踢出房间的用户其 WebSocket 会被服务端断开。

事件 payload 类型与字段（`payload.type` 及各事件的字段，均为当前实现的准确行为）：

| payload.type | 字段 |
|---|---|
| `room_created` | `name`, `owner` |
| `member_joined` | `user_id`, `kind`, `name` |
| `member_name_changed` | `user_id`, `name` |
| `member_kind_changed` | `user_id`, `kind`（误记成 agent 的真人被更正为 human） |
| `member_role_changed` | `user_id`, `role` |
| `member_kicked` | `user_id`, `removed_entry_ids`（被移出的 pending 条目） |
| `owner_transferred` | `from_user_id`, `to_user_id` |
| `invite_reset` | （无字段；新邀请码仅 owner/admin 从快照获取） |
| `settings_changed` | `settings`（完整 Settings 对象） |
| `binding_changed` | `action`("added"\|"removed"), `provider`, `external_id` |
| `track_enqueued` | `entry`（完整条目对象） |
| `entry_retracted` | `entry_id`, `by`, `reason`("retract"\|"kicked"), `track` |
| `queue_reordered` | owner/admin 调整：`entry_id`, `from`, `to`；重排自己的歌：`by`, `entry_ids`, `reason`("reorder_own")，客户端收到后拉快照 |
| `dj_granted` | `user_id`, `by`, `since`, `until`, `max_pending`, `co_dj`, `renewed`（给现任 DJ 改时长时为 true） |
| `dj_ended` | `user_id`, `by`, `reason`("revoked"\|"resigned"\|"expired"\|"handover"), `to`（交接时） |
| `playback_started` | `entry_id`, `entry`（完整条目）, `track`, `requested_by`；投票已清零 |
| `playback_paused` | `entry_id`, `by`, `position_sec` |
| `playback_resumed` | `entry_id`, `by`, `position_sec` |
| `playback_seeked` | `entry_id`, `position_sec`, `by` |
| `playback_skipped` | `entry_id`, `by`, `reason`("direct"\|"vote"\|"unplayable_vote"), `track`；投票类附 `votes:{count,threshold}` |
| `playback_advanced` | `entry_id`, `reason`("duration_reached"), `track` |
| `playback_idle` | （无字段；队列已空） |
| `playback_completed` | `entry_id`, `by`, `track` |
| `vote_recorded` | `entry_id`, `user_id`, `kind`("skip"\|"unplayable"), `count`, `threshold` |
| `presence_changed` | `online`（在线 user_id 数组）, `online_humans`（在线 human 数） |

条目对象统一结构：`{ "id", "track", "requested_by", "on_behalf_of", "queued_at", "set_id"? }`（`set_id` 只在属于 DJ 段落时出现）（`on_behalf_of` 无时代码为空串）。事件字段不全时客户端可按 revision 防抖回源拉快照。

## 服务器时间

- `GET /v1/time` → `{ "unix_ms": 1764586800000, "iso": "2026-12-01T09:00:00Z" }`

## 客户端进入链接约定

服务端本身不定义网页路由，但约定大屏/网页客户端的入口链接为：

```
https://<web-host>/rooms/<room_id>#token=<token>
```

即 `?room=<room_id>#token=<token>` 或路径形式 `/rooms/<room_id>#token=<token>` 均可；凭据放在 `#` 后，客户端读取后应立即擦除。链接解析由客户端完成（服务端不定义网页路由），此约定仅为统一。API 认证对 HTTP 支持 `Authorization: Bearer` 与 `?token=` 查询参数两种（WebSocket 同样）。

## 部署面

- 默认只监听 `127.0.0.1`，端口可配置：`--addr`/`--port` 参数，默认取环境变量 `MUSICGO_ADDR`（127.0.0.1）与 `MUSICGO_PORT`（8870）；启动时检查端口被占用则明确报错退出（本机有其他服务，绝不抢占）。
- 数据库：SQLite（`--db` 参数或 `MUSICGO_DB` 环境变量，默认 `musicgo.db`），纯 Go 驱动，无需 cgo。
- 曲目时长入队校验：需 > 0 且 ≤ 7 天（604800 秒），否则 `invalid_request`。
- **静态托管**：`musicgo serve` 同时托管网页构建产物（`MUSICGO_WEB_DIST`，默认 `web/dist`，不存在则跳过）；`/v1/*` 走 API，`/mcp` 走 MCP 入口，其余路径找文件，找不到回退 `index.html`（SPA 路由如 `/rooms/<room_id>`）。
- **MCP 远程入口**：`/mcp`（Streamable HTTP，无会话，只支持 `POST`），只认 `Authorization: Bearer`，不接受 `?token=`。用法见 [mcp/README.md](../mcp/README.md)。
- **飞书接入**（详见 [lark.md](lark.md)）：配置 `MUSICGO_LARK_APP_ID`/`MUSICGO_LARK_APP_SECRET` 后启用独立应用机器人（长连接）；`MUSICGO_LARK_DOMAIN`（feishu/lark/自定义 URL）、`MUSICGO_WEB_URL`（大屏链接根地址）、`MUSICGO_LARK_CARD_MIN_INTERVAL`、`MUSICGO_LARK_SEARCH_PER_MINUTE`；未配置凭据时该模块关闭，服务照常。
- **内容拦截**（见 [filter.md](filter.md)）：配置 `MUSICGO_FILTER_DIR` 指向外部词表目录（读全部 `.txt`，一行一词），可选 `MUSICGO_FILTER_ALLOW` 指向放行词文件；未配置时照常启动并记录“内容拦截未开启”，配置但不可读或为空时启动失败。
