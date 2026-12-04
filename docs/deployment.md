# 部署

本文面向一台新的 Linux 服务器。示例域名是 `musicgo.example.com`，部署前必须替换。服务端只监听回环地址，公网入口由 Caddy 提供。

## 1. 架构与目录

```text
Internet
   │ HTTPS :443 / WebSocket Upgrade
   ▼
Caddy ──HTTP──> 127.0.0.1:8870 ──> musicgo.service
                                      │
                                      ├─ /opt/musicgo/current/bin/musicgo
                                      ├─ /opt/musicgo/current/web/dist
                                      └─ /var/lib/musicgo/musicgo.db (SQLite WAL)
```

发布目录采用版本化布局：

```text
/opt/musicgo/
├── current -> releases/v1.0.0
├── previous                       # 上一版本 ID，供 rollback.sh 使用
├── releases/
│   ├── v1.0.0/
│   │   ├── bin/musicgo
│   │   ├── web/dist/
│   │   ├── release.json
│   │   └── SHA256SUMS
│   └── v1.1.0/
├── scripts/                       # deploy/scripts 里的脚本
└── ...
```

`current` 的切换使用同目录临时软链接加原子重命名。旧版本默认保留，不自动删除。

## 2. 前置条件

- Linux 服务器，systemd 可管理服务。
- 已安装 Caddy，且 DNS 已把实际域名指向服务器。
- 服务器上已安装 `python3`（标准库 `sqlite3`）、`curl`、`flock`、`tar`。
- 构建可以在另一台机器上进行，需要 Git、Python 3、Bun，以及 Go 1.27.4 或与 `server/go.mod` 一致的版本。
- 放行 TCP 80/443；不要向公网放行 8870。
- 如需 YouTube 搜索/解析，准备 YouTube Data API v3 密钥。
- 如需飞书机器人，准备独立飞书/Lark 应用凭据；不配置时该模块关闭。

部署用户示例：

```sh
sudo useradd --system --home /var/lib/musicgo --shell /usr/sbin/nologin musicgo
sudo install -d -o root -g root -m 0755 /opt/musicgo
sudo install -d -o root -g root -m 0755 /opt/musicgo/releases
sudo install -d -o root -g root -m 0755 /opt/musicgo/scripts
sudo install -d -o musicgo -g musicgo -m 0750 /var/lib/musicgo
sudo install -d -o root -g root -m 0700 /var/backups/musicgo
sudo install -d -o root -g musicgo -m 0750 /etc/musicgo
```

如果用户或目录已存在，不要重复创建，按现有权限核对。

## 3. 构建发布目录

在仓库根目录构建。服务端和网页来自同一个提交，不包含未提交的改动：

```sh
deploy/scripts/build-release.sh \
  --ref HEAD \
  --version v1.0.0 \
  --output /tmp/musicgo-release-v1.0.0
```

脚本固定使用 `CGO_ENABLED=0`，默认目标为 `linux/amd64`。其他架构可通过 `MUSICGO_BUILD_GOOS`、`MUSICGO_BUILD_GOARCH` 覆盖。产物包含：

- `bin/musicgo`：纯 Go 服务端二进制；
- `web/dist/`：已构建的网页；
- `LICENSE`、`THIRD_PARTY_NOTICES.md`、`third_party/`：许可文件；
- `release.json`：版本、源码提交、构建时间、目标平台和 CGO 状态；
- `SHA256SUMS`：所有发布文件的校验清单。

构建后自动校验清单。复制到服务器后再校验一次：

```sh
sudo install -d -o root -g root -m 0755 /opt/musicgo/releases/v1.0.0
sudo cp -a /tmp/musicgo-release-v1.0.0/. /opt/musicgo/releases/v1.0.0/
sudo python3 /opt/musicgo/scripts/verify_release.py verify /opt/musicgo/releases/v1.0.0
```

## 4. 安装脚本与配置

把部署脚本安装到固定路径，避免升级时替换运维工具：

```sh
cd deploy
sudo install -m 0755 scripts/*.sh /opt/musicgo/scripts/
sudo install -m 0644 scripts/*.py /opt/musicgo/scripts/
sudo install -m 0644 config/musicgo.service /etc/systemd/system/musicgo.service
sudo install -m 0644 config/musicgo-backup.service /etc/systemd/system/musicgo-backup.service
sudo install -m 0644 config/musicgo-backup.timer /etc/systemd/system/musicgo-backup.timer
sudo install -m 0640 -o root -g musicgo config/musicgo.env.example /etc/musicgo/musicgo.env
```

`musicgo.env.example` 只有变量名和说明，没有值。按实际环境编辑 `/etc/musicgo/musicgo.env`。常用项：

- `MUSICGO_ADDR`、`MUSICGO_PORT`：保持回环监听，端口与 Caddyfile 一致。
- `MUSICGO_DB`：`/var/lib/musicgo/musicgo.db`。
- `MUSICGO_WEB_DIST`：`/opt/musicgo/current/web/dist`。
- `MUSICGO_WEB_URL`：`https://你的实际域名`，供飞书卡片生成大屏链接。
- `MUSICGO_LARK_APP_ID`、`MUSICGO_LARK_APP_SECRET`：可选。
- `YOUTUBE_API_KEY`：可选。
- `MUSICGO_SOURCES`：只开放列出的音源，例如 `bilibili,netease`；插件的安装见[音源插件](plugins.md)。
- `MUSICGO_LYRICS_CACHE_DIR`：歌词缓存目录，默认在数据库旁边；应保持在 `/var/lib/musicgo` 内，否则 systemd 沙箱会拒绝写入。属于可重建缓存，不纳入数据库备份。
- `MUSICGO_LYRICS_NETEASE`、`MUSICGO_LYRICS_LRCLIB`、`MUSICGO_LYRICS_QQ`：歌词源开关。
- `MUSICGO_LYRICS_RATE_PER_MIN`：每分钟新歌词查询上限。

环境文件由 systemd 读取，不要提交到 Git，也不要把令牌写进网页静态文件。

## 5. 首次启动

建立 `current` 软链接并启动服务：

```sh
sudo ln -s /opt/musicgo/releases/v1.0.0 /opt/musicgo/current
sudo systemctl daemon-reload
sudo systemctl enable --now musicgo.service
sudo systemctl status musicgo.service --no-pager
curl --fail --silent --show-error http://127.0.0.1:8870/v1/time
```

健康检查应返回包含 `unix_ms` 和 `iso` 的 JSON。日志：

```sh
sudo journalctl -u musicgo.service -f
```

创建第一个用户。令牌只显示一次，不要粘贴到公开日志：

```sh
sudo -u musicgo /opt/musicgo/current/bin/musicgo admin create-user \
  --kind human --name 房主 --db /var/lib/musicgo/musicgo.db
```

用刚创建的令牌建房：

```sh
export MUSICGO_SERVER=http://127.0.0.1:8870
export MUSICGO_TOKEN='在这里填入一次性令牌'
/opt/musicgo/current/bin/musicgo room create --name 我的房间
```

大屏入口形式为 `https://你的实际域名/rooms/<room_id>#token=<用户令牌>`。令牌放在 fragment 中，前端读取后应立即清除。

## 6. Caddy HTTPS 与 WebSocket

把 `config/Caddyfile` 中的 `musicgo.example.com` 替换为实际域名，并确认 `reverse_proxy` 端口与服务端一致。安装示例：

```sh
sudo cp config/Caddyfile /etc/caddy/Caddyfile
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

Caddy 的 `reverse_proxy` 会自动处理 WebSocket 的 `Upgrade`/`Connection`，不需要额外手动设置这两个头。样例假设 Caddy 直接面向客户端；如果前面还有负载均衡，需要按实际拓扑配置 `trusted_proxies`。MusicGo 的 WebSocket 路径是：

```text
/v1/rooms/{room_id}/ws
```

HTTPS 站点地址会让 Caddy 自动申请和续期证书，因此需要服务器能从公网访问 80/443。默认不启用访问日志，因为 WebSocket 令牌可能出现在 URL 查询参数中；如果启用日志，必须先脱敏查询参数。

验证：

```sh
curl --fail --silent --show-error https://你的实际域名/v1/time
```

浏览器或 WebSocket 客户端再验证 `wss://你的实际域名/v1/rooms/<room_id>/ws?token=...`。不要把含令牌的完整 URL 贴到报告或日志。

### 使用 Nginx Proxy Manager

也可以用 Nginx Proxy Manager 代替 Caddy：代理主机指向 MusicGo 的地址和端口，打开 **Websockets Support**，并在 Advanced 里加上：

```nginx
proxy_read_timeout 3600s;
proxy_send_timeout 3600s;
proxy_buffering off;
```

它若运行在 Docker 里，访问不到宿主机的 `127.0.0.1`：把 `MUSICGO_ADDR` 设为 Docker 网桥在宿主机上的地址，运维脚本的 `MUSICGO_HEALTH_URL` 也改成同一地址。不要监听公网地址。

## 7. 在线备份定时器

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now musicgo-backup.timer
systemctl list-timers musicgo-backup.timer --no-pager
```

默认每天 03:30 运行，`Persistent=true` 会补跑关机期间错过的任务。手动备份：

```sh
sudo /opt/musicgo/scripts/backup.sh
```

备份写到 `/var/backups/musicgo/musicgo-<UTC 时间>-<PID>.sqlite3`，同时生成 `.sha256`。脚本使用 SQLite Online Backup API，服务可保持运行，输出是已包含 WAL 内容的一致单文件，不依赖 `-wal`/`-shm` 文件。

脚本不自动删除旧备份。按磁盘容量和合规要求制定保留策略，并定期把备份复制到另一台机器或对象存储；脚本不会上传到外部。

## 8. 升级与回滚

升级：

```sh
sudo /opt/musicgo/scripts/upgrade.sh /tmp/musicgo-release-v1.1.0 --id v1.1.0
```

回滚：

```sh
sudo /opt/musicgo/scripts/rollback.sh
# 或明确指定版本
sudo /opt/musicgo/scripts/rollback.sh --id v1.0.0
```

两者都会先在线备份，再切换 `current`、重启服务并检查 `/v1/time`。失败会自动恢复旧代码，并尽力确认旧服务健康；健康确认失败只告警，不改变失败退出码。详细行为和数据库注意事项见[运维手册](operations.md)。

恢复数据库使用 `restore.sh`。新数据库优先继承原数据库属主；没有原数据库时继承数据目录属主。按本文安装的 `/var/lib/musicgo` 为 `musicgo:musicgo`，因此不要用 root 独占该目录，否则以 root 恢复后服务用户仍可能无法读写。

## 9. 安全与限制

- 服务端令牌只存哈希；备份文件和数据库按 `0600` 保护。
- 不要公网暴露 8870，也不要把 SQLite 目录放进静态网页目录。
- 升级前确认新版本能读旧数据库；代码回滚不等于数据库回滚。
