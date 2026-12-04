# mygo-music 插件运行时

本目录的 `plugin`、`music` 与 `examples` 取自 [egoist/mygo-music](https://github.com/egoist/mygo-music)
（提交 `a717245f18e773f27ffe9ee08b330dd101218515`，AGPL-3.0），用来原样运行它的插件：
<https://music.egoist.dev/zh/plugins>。

改动：

- 包路径改到本仓库；`i18n` 只留插件用到的部分。
- 保留名改为 MusicGo 自己的音源名（`Reserved`）。
- `plugin/install.go` 新增 `OwnsFile`：插件只能让 MusicGo 播放它自己目录里的文件。
- 没有登录窗口时不提供 `host.webSignIn`，插件会改用扫码等别的方式。
- 测试里示例插件的位置。

MusicGo 自己的适配代码在 `internal/source/mygosrc`，不在本目录。
