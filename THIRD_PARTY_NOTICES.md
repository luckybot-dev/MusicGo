# 第三方代码

MusicGo 以 [GNU AGPL-3.0](LICENSE) 发布。它包含或改写了下面这些项目的代码：

| 项目 | 许可 | 用在哪里 |
|---|---|---|
| [mygo-music](https://github.com/egoist/mygo-music) | AGPL-3.0 | 音源插件运行时，[`server/internal/mygo`](server/internal/mygo/NOTICE.md) |
| [mygoify](https://github.com/aronnaxlin/mygoify)（fork 自 `egoist/mygo-cloudmusic`） | AGPL-3.0 | 歌词，[`server/internal/lyrics`](server/internal/lyrics/NOTICE.md)；网页底幕的暗角样式 |
| [Lyricify Lyrics Helper](https://github.com/WXRIW/Lyricify-Lyrics-Helper) | Apache-2.0 | 网易云 EAPI 签名算法 |
| [metadata-filter](https://github.com/web-scrobbler/metadata-filter) | MIT | 标题清理规则 |
| [AppleMusicStylePlayer](https://github.com/f728743/AppleMusicStylePlayer) | MIT | iOS 播放页，[`ios/App/Player`](ios/App/Player/NOTICE.md) |
| [MelismaKit for iOS](https://github.com/kmgcc/melismakit-ios) | AGPL-3.0 | iOS 歌词的滚动和逐字高亮，作为依赖使用，见 [`ios/project.yml`](ios/project.yml) |
| [accompanist-lyrics-ui](https://github.com/6xingyv/accompanist-lyrics-ui) | Apache-2.0 | Android 歌词的滚动和逐字高亮，作为依赖使用，见 [`libs.versions.toml`](android/gradle/libs.versions.toml) |
| [Reorderable](https://github.com/Calvin-LL/Reorderable) | Apache-2.0 | Android 拖动调整队列，作为依赖使用 |
| [Material Symbols](https://github.com/google/material-design-icons) | Apache-2.0 | Android 的图标，`android/app/src/main/res/drawable` |

所用的提交、改动和许可全文见各目录的 `NOTICE.md`。

编译进产物的依赖和它们的许可全文在 `third_party/`，由 `make notices` 生成：

- [服务端](third_party/server.txt)
- [MCP](third_party/mcp.txt)
- [网页](third_party/web.txt)

`opencc-go` v1.0.0 在源文件头部和 README 里声明 Apache-2.0，但没有附许可文件，这里用的是 [Apache-2.0 官方全文](third_party/Apache-2.0.txt)。
