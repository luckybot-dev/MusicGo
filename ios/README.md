# MusicGo iOS 客户端

功能与网页版相同：一起听、点歌、调整队列、逐字歌词、投票切歌、收藏和歌单、管理成员和房间设置。需要 iOS 18 或更高版本。

## 使用

粘贴房间的进入链接（`https://musicgo.example.com/rooms/<房间>#token=<令牌>`）即可。服务器地址来自链接，令牌存在钥匙串。还不是成员时，链接里可以带 `invite=<邀请码>`。

- 静音和锁屏上的播放、暂停只管本机，锁屏上的「下一首」和进度条会影响整个房间；房间的暂停、切歌按[权限](../docs/api.md#权限矩阵)生效。
- YouTube 用官方的内嵌播放器，只在播放页打开时播放，不能在后台听。
- 歌放完后，App 会在后台等 30 分钟，有人点歌就接着放。房间暂停时切到后台，系统会挂起 App，回到前台后自动重连并继续播放。
- 左滑撤回待播的歌；房主和管理员长按拖动可以调整顺序。
- 右滑收藏待播的歌。点歌曲右边的 ⋯ 可以收藏、加入自建歌单，或者去 Spotify、网易云等平台搜同一首。
- 右上角的 ♡ 打开「我的收藏」：收藏和自建歌单跟着账号走，可以点进当前房间，也可以导出 CSV（Spotify 迁移）、纯文本或 JSON。
- 「最近播放」可以按场次看，挑出一场里的歌存成歌单或导出。
- 去哪些平台搜歌在「房间 → 外部搜歌来源」里改，可以自己加，只存在本机。
- 歌词的时间偏移和手动选的歌词只存在本机。

## 开发

```sh
brew install xcodegen
cd ios && xcodegen && open MusicGo.xcodeproj
```

`MusicGo.xcodeproj` 由 `project.yml` 生成，不进仓库。真机运行时，在 Xcode 里选自己的开发团队，需要时改 `PRODUCT_BUNDLE_IDENTIFIER`。

| 目录 | 内容 |
|---|---|
| `MusicGoKit/` | 接口、数据结构、链接解析、进度推算。Linux 上也能 `swift test` |
| `App/` | SwiftUI 界面、实时连接、播放。播放页改写自开源项目，歌词用 MelismaKit 绘制，见 [NOTICE](App/Player/NOTICE.md) |
| `UITests/` | 对着真实服务端走完整流程的界面测试 |
| `scripts/test-server.sh` | 启动界面测试用的服务端，音源是 `testplugin/` 里的纯音 |

没有 Mac 时，改动推到 PR，由 `.github/workflows/ios.yml` 编译、测试并上传模拟器截图（产物 `ios-screenshots`）。
