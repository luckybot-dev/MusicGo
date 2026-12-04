// Package lyrics 从网易云、LRCLIB、QQ 音乐取带时间的歌词，并缓存到文件。
//
// 代码来自 github.com/aronnaxlin/mygoify 的 internal/lyrics（提交
// acaaa9447c092e5e924407f100f14d1c36fce3d9，AGPL-3.0），尽量原样保留，
// 方便以后同步。MusicGo 的改动以 "MusicGo:" 注释标出：
//
//   - 查询来自 YouTube：标题与频道名常常不是歌手，所以用清理过的标题搜索，
//     候选的歌名与歌手必须都出现在“原标题 + 频道名”里（繁简、大小写、
//     全半角统一），再按 nearestOf 选时长最近的。不写歌名/歌手/曲风词表。
//   - 文件缓存按“来源 + 曲目 ID”的 URL-safe base64 命名。
//   - 每个源有超时；Service 负责并发去重、限流、整次超时与开播预取。
//   - User-Agent 为 MusicGo，不带个人信息。
//
// match.go、clean.go、service.go 是 MusicGo 新增的匹配/清理/服务层，
// 其余文件搬自 mygoify。
//
// 网易云签名来自 Lyricify Lyrics Helper（Apache-2.0）；标题清理规则参考
// @web-scrobbler/metadata-filter（MIT）；繁简转换使用
// github.com/yanmingcao/opencc-go（Apache-2.0）。详见 NOTICE.md。
package lyrics
