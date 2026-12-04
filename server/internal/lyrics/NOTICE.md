# 歌词包的来源与许可

本目录是 MusicGo 的歌词实现。除了下面列出的部分，其余代码搬自 mygoify。

## mygoify（AGPL-3.0）

- 来源：https://github.com/aronnaxlin/mygoify
- 提交：`acaaa9447c092e5e924407f100f14d1c36fce3d9`
- 路径：`internal/lyrics/`（整个包，含测试）
- 许可：AGPL-3.0（原仓库 LICENSE）
- 改动：每个文件头部注明来源；以 `MusicGo:` 开头的注释标出改动。User-Agent
  改为 `MusicGo`；增加 YouTube 标题/频道名候选校验、安全的缓存键、源超时、
  单飞/限流/预取（`service.go`）、标题清理（`clean.go`）、匹配（`match.go`）。
- `match.go`、`clean.go`、`service.go`、`doc.go` 是 MusicGo 新写的文件；
  `clean.go` 的规则来自下面的 metadata-filter。

MusicGo 整体采用 AGPL-3.0：仓库根目录的 `LICENSE` 是
GNU AGPL-3.0 官方全文，`README.md` 有许可说明。分发包含本目录代码的二进制
或服务时，按 AGPL-3.0 提供相应源代码与许可。

## 网易云签名

网易云的 EAPI 签名算法（`netease.go` 的 `eapiSign`）来自：

- 来源：https://github.com/WXRIW/Lyricify-Lyrics-Helper（`EapiHelper.cs`）
- 许可：Apache-2.0

## 标题清理规则

- 来源：https://github.com/web-scrobbler/metadata-filter
- 版本：3.3.0
- 许可：MIT，Copyright © 2020-2021 Web Scrobbler Team

`clean.go` 用 Go 正则重新表达其规则，没有复制 JavaScript 代码；另有少量
MusicGo 补充（`(MV)`/`(PV)`、不在括号里的 `Official Music Video` 等）。
MIT 许可全文：

```
The MIT License (MIT)

Copyright © 2020-2021 Web Scrobbler Team

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## 繁简转换

- 模块：`github.com/yanmingcao/opencc-go` v1.0.0
- 来源：https://github.com/yanmingcao/opencc-go（OpenCC 的纯 Go 移植）
- 许可：Apache-2.0（每个源文件头部带 Apache-2.0 声明，README 声明
  Apache-2.0；该版本仓库没有顶层 LICENSE 文件，选用时已记录此风险）
- 数据：OpenCC 的 `TSPhrases`/`TSCharacters` 词典，通过 `embed` 打进二进制
  （约 1.4 MB），运行时不需要数据文件。
- 依赖：仅 `testify`（测试用），没有被链接进生产二进制的 GPL 代码。

选型时也评估了 `github.com/longbridgeapp/opencc`（Apache-2.0）：它通过
`github.com/liuzl/da` 依赖 `github.com/liuzl/cedar-go`，后者是 GPL-2.0，
与 AGPL-3.0 组合有许可风险，因此没有采用。
