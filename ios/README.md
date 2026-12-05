# MusicGo iOS 客户端

最小可用版：登录、跟着房间一起听、看歌词和队列、搜索点歌、暂停、切歌和调进度。需要 iOS 18 或更高版本。

## 使用

粘贴房间的进入链接（`https://musicgo.example.com/rooms/<房间>#token=<令牌>`）即可。服务器地址来自链接，令牌存在钥匙串。

- 静音和锁屏上的播放、暂停只管本机，锁屏上的「下一首」会切整个房间的歌；房间的暂停、切歌按[权限](../docs/api.md#权限矩阵)生效。
- YouTube 的歌还不能在 App 里播放，会提示改用网页版。
- 房间空闲或暂停时切到后台，系统可能会挂起 App，回到前台后自动重连。

## 开发

```sh
brew install xcodegen
cd ios && xcodegen && open MusicGo.xcodeproj
```

`MusicGo.xcodeproj` 由 `project.yml` 生成，不进仓库。真机运行时，在 Xcode 里选自己的开发团队，需要时改 `PRODUCT_BUNDLE_IDENTIFIER`。

| 目录 | 内容 |
|---|---|
| `MusicGoKit/` | 接口、数据结构、链接解析、进度推算。Linux 上也能 `swift test` |
| `App/` | SwiftUI 界面、实时连接、播放。播放页和歌词改写自开源项目，见 [NOTICE](App/Player/NOTICE.md) |
| `UITests/` | 对着真实服务端走完整流程的界面测试 |
| `scripts/test-server.sh` | 启动界面测试用的服务端，音源是 `testplugin/` 里的纯音 |

没有 Mac 时，改动推到 PR，由 `.github/workflows/ios.yml` 编译、测试并上传模拟器截图（产物 `ios-screenshots`）。
