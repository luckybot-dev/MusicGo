# MusicGo Android 客户端

功能与网页版相同：一起听、点歌、调整队列、逐字歌词、投票切歌、收藏和歌单、管理成员和房间设置。需要 Android 8.0 或更高版本。

## 使用

粘贴房间的进入链接（`https://musicgo.example.com/rooms/<房间>#token=<令牌>`）即可。服务器地址来自链接，令牌存在 App 的私有目录，不参与系统备份。还不是成员时，链接里可以带 `invite=<邀请码>`。公网服务器必须用 `https`。

- 静音，以及通知和耳机上的播放、暂停只管本机；通知里的「下一首」和进度条会影响整个房间。房间的暂停、切歌按[权限](../docs/api.md#权限矩阵)生效。
- YouTube 用官方的内嵌播放器，只在播放页打开时播放，不能在后台听。
- 歌放完后，App 会在后台等 30 分钟，有人点歌就接着放。
- 点待播歌曲右边的 ✕ 撤回；房主和管理员拖动把手可以调整顺序。
- 点歌曲右边的 ⋮ 可以收藏、加入自建歌单，或者去 Spotify、网易云等平台搜同一首。
- 右上角的 ♡ 打开「我的收藏」：收藏和自建歌单跟着账号走，可以点进当前房间，也可以导出 CSV（Spotify 迁移）、纯文本或 JSON。
- 「最近播放」可以按场次看，挑出一场里的歌存成歌单或导出。
- 去哪些平台搜歌在「房间 → 外部搜歌来源」里改，可以自己加，只存在本机。
- 歌词的时间偏移和手动选的歌词只存在本机。

## 开发

需要 JDK 21 和 Android SDK（设好 `ANDROID_HOME`）。

```sh
cd android
./gradlew :app:installDebug                     # 装到已连接的设备
./gradlew :app:testDebugUnitTest :app:lintDebug # 单元测试和静态检查
scripts/ui-test.sh                              # 界面测试，需要开着模拟器，还需要 Go
./gradlew :app:assembleRelease                  # 发布版
```

正式版本由 GitHub Release 发布（见根目录 README），用仓库密钥 `MUSICGO_KEYSTORE_BASE64` 等签名，每个版本必须用同一把密钥，否则无法覆盖安装。本地编译发布版时，签名读取环境变量 `MUSICGO_KEYSTORE`、`MUSICGO_KEYSTORE_PASSWORD`、`MUSICGO_KEY_ALIAS` 和 `MUSICGO_KEY_PASSWORD`；没设 `MUSICGO_KEYSTORE` 时用调试密钥，只适合自己安装。

| 目录（`app/src/main/java/dev/luckybot/musicgo/`） | 内容 |
|---|---|
| `api/` | 接口、数据结构、链接解析、进度推算、歌词解析 |
| `player/` | 跟着房间播放，以及通知和锁屏控制（Media3） |
| `ui/` | Compose 界面 |
| `RoomSession.kt` | 实时连接和房间操作 |

界面测试在 `app/src/androidTest`，对着 `ios/scripts/test-server.sh` 启动的真实服务端走完整流程。改动推到 PR 后，`.github/workflows/android.yml` 会编译、测试并上传截图（产物 `android-screenshots`）和 APK。
