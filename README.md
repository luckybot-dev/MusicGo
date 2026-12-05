# MusicGo

一群人共用的点歌房间：大家往同一个队列里点歌，所有人同步听同一首。人在飞书群里点，AI Agent 用 MCP 点，网页是大屏播放器。

- **点歌**：搜索或粘贴链接；每人轮流一首，可以撤回、投票切歌。
- **飞书群**：@ 机器人弹出控制卡，也支持纯文字指令，别的机器人也能用；每次状态变化都在群里说一声。
- **网页大屏**：封面、逐字歌词、队列和播放控制，多个屏幕同步播放。
- **AI Agent**：MCP 工具可以查房间、搜歌、点歌、撤回和投票；AI 的点歌数量单独限制，它的票不算数。
- **音源**：YouTube 用官方内嵌播放器；还能直接安装 [mygo-music 的插件](https://music.egoist.dev/zh/plugins)，例如哔哩哔哩和网易云音乐。

服务端是一个纯 Go 程序，数据存在一个 SQLite 文件里，不依赖其他服务。

## 快速开始

需要 Go 1.27.4 和 Bun 1.4.5。

```bash
git clone https://github.com/luckybot-dev/MusicGo.git
cd MusicGo
make run
```

服务在 `http://127.0.0.1:8870`。另开一个终端，在同一目录创建房主和房间：

```bash
bin/musicgo admin create-user --kind human --name 房主 --db musicgo.db
export MUSICGO_TOKEN='上一条命令显示的 mgt_ 令牌'
bin/musicgo room create --name 我的房间
```

令牌只显示一次。用输出里的房间 ID 打开大屏：

```text
http://127.0.0.1:8870/rooms/<房间 ID>#token=<令牌>
```

网页没有注册，凭链接里的个人令牌进入；页面读取后会从地址栏擦掉令牌。

要有歌可点，至少配置一种音源：

- **YouTube**：设置环境变量 `YOUTUBE_API_KEY`（YouTube Data API v3）后重启。
- **插件**：停止服务，运行 `bin/musicgo plugin install OWNER/REPO --db musicgo.db`，再启动。见[音源插件](docs/plugins.md)。

## 文档

| 想做什么 | 看这里 |
|---|---|
| 接入飞书群 | [docs/lark.md](docs/lark.md) |
| 让 AI Agent 点歌 | [mcp/README.md](mcp/README.md) |
| 安装音源插件 | [docs/plugins.md](docs/plugins.md) |
| 部署到服务器 | [docs/deployment.md](docs/deployment.md) |
| 备份、升级、回滚 | [docs/operations.md](docs/operations.md) |
| 开启内容过滤 | [docs/filter.md](docs/filter.md) |
| 写一个客户端 | [docs/api.md](docs/api.md) |
| 了解内部设计 | [docs/architecture.md](docs/architecture.md) |

## 目录

| 目录 | 内容 |
|---|---|
| `server/` | Go 服务端和命令行：房间、队列、播放、音源、歌词、飞书 |
| `web/` | 网页大屏：React、TypeScript、Vite |
| `ios/` | iOS 客户端（SwiftUI），见 [ios/README.md](ios/README.md) |
| `android/` | Android 客户端（Kotlin、Compose），见 [android/README.md](android/README.md) |
| `mcp/` | 给 AI Agent 用的 MCP 工具：服务端自带的 `/mcp` 远程入口，以及本地程序 |
| `deploy/` | systemd、Caddy 配置，以及发布、备份、升级脚本 |
| `docs/` | 文档 |
| `third_party/` | 依赖的许可全文，由 `make notices` 生成 |

## 开发

```bash
make build        # 编译服务端、MCP 和网页到 bin/ 与 web/dist/
make test         # 全部测试，包括启动真实服务端的 MCP 端到端测试
make lint         # gofmt、go vet、类型检查、ESLint
make test-deploy  # 在临时目录演练备份、恢复、升级、回滚
make release VERSION=v1.0.0
```

所有 Go 代码都以 `CGO_ENABLED=0` 编译。

推送 `v1.2.3` 这样的 tag，`.github/workflows/release.yml` 会编译 iOS 和 Android 客户端，发布到 GitHub Release：不签名的 ipa，以及能直接安装的 APK。两个 App 的版本号都取自 tag。

## 目前的限制

- 网页版不支持锁屏播放，锁屏听歌请用 iOS 或 Android 客户端。
- 歌词来自公开的歌词源，找不到就不显示。
- 插件音源的音频由你的服务器转发给房间成员，请只播放你有权播放的内容。

## 许可

[GNU AGPL-3.0](LICENSE)。修改后对外提供服务时，要向用户提供对应的源代码，用 `MUSICGO_SOURCE_URL` 设置网页上显示的源码地址。用到的第三方代码见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
