# 第三方代码

| 文件 | 改写自 | 许可 |
|---|---|---|
| `PlayerView.swift`、`MiniPlayer.swift`（布局），`ElasticSlider.swift`、`MarqueeText.swift` | [AppleMusicStylePlayer](https://github.com/f728743/AppleMusicStylePlayer) `a0b5631417de` | MIT |

主要改动：

- 数据和操作换成 MusicGo 的房间状态；进度条接上房间跳转，松手才生效。
- 展开和收起改用系统的缩放转场，背景改用 `MeshGradient`，不再依赖 Kingfisher 和 Metal。

改写后的文件按 MusicGo 的 AGPL-3.0 发布，并保留下面的声明。

歌词的滚动和逐字高亮由依赖库 [MelismaKit for iOS](https://github.com/kmgcc/melismakit-ios)（AGPL-3.0，源自 [AMLL](https://github.com/amll-dev/applemusic-like-lyrics)）绘制，代码不在本仓库，版本固定在 `ios/project.yml`。

## AppleMusicStylePlayer

```text
MIT License

Copyright (c) 2025 Alexey Vorobyov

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
