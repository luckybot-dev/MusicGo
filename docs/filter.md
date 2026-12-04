# 内容过滤

## 默认状态与开启方式
- **默认关闭**：内容拦截是可选能力。未配置 `MUSICGO_FILTER_DIR` 时，服务以默认状态照常启动（启动日志 `INFO` 输出 `内容拦截未开启`），所有接口、音源、歌词与飞书行为与未启用过滤完全一致，不产生额外查库或包装开销。
- **如何开启**：在仓库外准备好词表目录（含至少一个非空 `.txt` 文件，一行一个词条），启动前设置环境变量：
  ```bash
  export MUSICGO_FILTER_DIR=/etc/musicgo/filter-words
  # 可选：放行词/放行短语文件（一行一个词条，支持 # 注释）
  export MUSICGO_FILTER_ALLOW=/etc/musicgo/filter-allow.txt
  ```
- **Fail-Closed 策略**：一旦配置了 `MUSICGO_FILTER_DIR`，若目录不可读、无 `.txt` 或有效词条数为 0，或配置了 `MUSICGO_FILTER_ALLOW` 但文件不可读，服务**直接启动失败**，绝不静默放行。

## 架构与扩展
- 独立包 `internal/filter` 暴露最小接口 `Checker`（`Check(ctx, entry, texts...) bool`、`Enabled() bool`），当前由纯 Go、无 cgo 的 `WordlistChecker` 实现（基于 `golang.org/x/text/unicode/norm`、`github.com/yanmingcao/opencc-go` 与 `github.com/rrethy/ahocorasick` 双数组 Trie 自动机，10 万条不共享前缀占位词实测常驻内存增量约 40–55 MB）。
- 后续如需接入分类模型或多级组合判定，仅需实现 `Checker` 接口注入即可，无需修改 API、音源、歌词或飞书层。

## 匹配与响应策略
- 规范化：NFKC 归一化、去除零宽格式字符（`Cf`）与剩余组合附加符号（`Mn`）、OpenCC 繁转简（初始化失败时 fail-closed）、小写折叠。
- 二次检查：去掉中文字（Han）之间的空白与标点符号后再匹配一次（不跨越 `\n`、`\r`、`\t`、`|` 结构边界）；纯 ASCII 词条与首尾为字母数字的多词 ASCII 短语仅做首尾整词边界匹配。
- 统一响应：错误码 `content_blocked`（HTTP 422），固定提示 `这个内容不能在这里点，换一首吧。`，不回显用户输入、曲目标题或命中词；日志仅记录拦截入口与累计次数。

## 覆盖的入口与出口
- **音源层与插件音源（`mygo-music`）**：
  - `Registry.ByName` 与 `Registry.ForURL`（保持自带音源优先于插件音源）统一经 `WrapWithFilter` 包装，覆盖搜索词（命中直接拦截、不调用上游）、搜索结果（剔除命中条并保持连续编号）、链接解析与 ID 入队。
  - `Registry.RegisterAudio` / `Audio` / `Label` 保留插件音频播放与展示名能力，音频地址与封面 URL 不涉及展示文字不做过滤；`AudioSource.Lyrics` 经 `WrapAudioWithFilter` 包装过滤插件自带歌词。
- **歌词服务（`internal/lyrics` 与 `GET /v1/rooms/{id}/lyrics`）**：
  - 原文（LRC/Lines）、翻译（Translation）、逐字（YRC/Words）、插件自带歌词以及磁盘缓存命中均在返回前检查；任一处命中即**整首视为无歌词**（`status: "none"`、`lines: []`），插件歌词命中后不再回落外部歌词源。
- **服务端核心、HTTP API、WebSocket 与 CLI**：
  - 覆盖房间新建/改名、用户名（建用户、入房、`SyncUserName`）、代点人 `on_behalf_of` 及入队复检；重启开启或更新词表时静默清理存量房间状态与历史事件并制造 revision 断口（使旧 WebSocket 重连回退干净快照，且不向飞书群补发通知）。
- **飞书控制卡、群消息与出站兜底**：
  - 覆盖群内点歌、编号选歌、表单搜索/链接/纯数字点歌、卡内点歌按钮、群成员真名与已有坏名用户入房。
  - 控制卡快照（房间名、成员名、播放/队列标题/歌手/代点人）及搜索结果卡的曲目与关键词在渲染前逐项预脱敏（避免跨模板误伤与签名分裂）；回调 `Toast`、超时 `@` 点击者说明（`replyLate`）、通知与普通出站消息均经出站包装器兜底，命中的外部字段替换为 `（内容已隐藏）`；纯 URL 行与大屏临时卡片里的令牌链接不被误替换。

## 外部词表拉取脚本
- 仓库不内置任何词表文件或文件清单。管理员可在仓库外复制 `deploy/config/filter-words.conf.example`，填入来源地址、固定 40 位提交哈希与文件清单（建议附 SHA-256）后执行：
  ```bash
  bash deploy/scripts/fetch-filter-words.sh --config /etc/musicgo/filter-words.conf
  ```
- 脚本拒绝将词表写入 git 仓库内部，校验非空与可选 SHA-256，且绝不向终端打印任何词条正文。
