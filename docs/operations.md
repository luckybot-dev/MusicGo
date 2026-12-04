# 运维手册

## 1. 路径和运行前提

| 项目 | 默认值 |
|---|---|
| 发布根目录 | `/opt/musicgo` |
| 当前版本 | `/opt/musicgo/current` |
| 版本目录 | `/opt/musicgo/releases` |
| 上一版本记录 | `/opt/musicgo/previous` |
| 数据目录 | `/var/lib/musicgo` |
| SQLite | `/var/lib/musicgo/musicgo.db` |
| 备份目录 | `/var/backups/musicgo` |
| 服务 | `musicgo.service` |
| 健康检查 | `http://127.0.0.1:8870/v1/time` |

脚本默认使用 systemd，并以 root 运行。可通过环境变量覆盖路径、服务名、`systemctl` 路径和健康检查 URL；测试脚本使用这些覆盖项在临时目录运行。`MUSICGO_DB` 必须位于 `MUSICGO_DATA_DIR` 内，且不能是符号链接。

恢复数据库时，属主和属组优先继承原数据库；原数据库不存在时继承数据目录。正常部署中 `/var/lib/musicgo` 为 `musicgo:musicgo`，因此以 root 执行恢复后，数据库仍为 `musicgo:musicgo 0600`，服务用户可读写。若原数据库属主已经异常，应先修正原库或数据目录属主再恢复。

脚本不会自动读取 `/etc/musicgo/musicgo.env`。如果改了数据库路径或服务端口，执行运维脚本时要显式覆盖对应变量，例如：

```sh
sudo MUSICGO_DB=/var/lib/musicgo/custom.db \
  MUSICGO_HEALTH_URL=http://127.0.0.1:8890/v1/time \
  /opt/musicgo/scripts/backup.sh
```

依赖：Bash、Python 3 标准库、`curl`、`flock`、`sha256sum` 及常见 coreutils。构建另需 Git 和 Go。

## 2. 在线备份

```sh
sudo /opt/musicgo/scripts/backup.sh
# 指定位置
sudo /opt/musicgo/scripts/backup.sh --output /var/backups/musicgo/before-change.sqlite3
```

行为：

1. 对运维操作加排他锁，避免与恢复、升级、回滚同时运行。
2. 以只读方式打开在线数据库，使用 SQLite Online Backup API 复制一致快照。
3. 在目标目录创建临时文件，执行 `PRAGMA integrity_check`。
4. 转为单文件 journal 模式，设置 `0600`，刷盘后原子创建最终文件。
5. 生成同名 `.sha256`，不覆盖已有备份。

服务不需要停止。备份包含已提交的 WAL 内容，不需要额外复制 `musicgo.db-wal` 或 `musicgo.db-shm`。

校验：

```sh
cd /var/backups/musicgo
sha256sum --check before-change.sqlite3.sha256
```

备份脚本以 root 运行，确保在 WAL 模式下可读取数据库、`-wal` 和 `-shm`。备份脚本不负责异地保存和保留期清理。删除备份前先确认其他副本可用。

## 3. 恢复

```sh
sudo /opt/musicgo/scripts/restore.sh /var/backups/musicgo/before-change.sqlite3 --yes
```

`--yes` 是必需的确认参数。执行顺序：

1. 校验备份 SHA-256 和 SQLite 完整性；失败时不会停服务。
2. 如果当前数据库存在，先做一次在线安全备份；新服务器上没有数据库时跳过这一步。
3. 在数据库目录暂存恢复文件。
4. 停止服务，把当前数据库及 `-wal`/`-shm` 移到隐藏回滚目录，再原子替换数据库；新数据库权限为 `0600`，属主/属组按上述规则继承。
5. 如果恢复前服务在运行，则启动服务并健康检查；失败会自动恢复原数据库。若 commit 阶段失败，脚本也会在原服务运行的情况下尝试重新拉起服务。
6. 健康检查通过后视为恢复成功，再清理隐藏回滚目录，并打印恢复前安全备份路径。若清理失败，数据库保持已恢复状态，隐藏目录保留供人工处理。

如果恢复前服务未运行，恢复后保持未运行；因此新服务器可以先恢复数据库，再首次启动服务。损坏备份、缺少 `.sha256`、文件名不匹配或完整性失败都会直接拒绝。

恢复中断时，数据目录可能留下 `.restore-rollback-*`。不要直接删除。停止服务后可尝试：

```sh
sudo python3 /opt/musicgo/scripts/sqlite_restore.py rollback \
  --db /var/lib/musicgo/musicgo.db \
  --rollback-dir /var/lib/musicgo/.restore-rollback-<实际目录>
```

若无法自动回滚，使用恢复前安全备份重新执行恢复。任何时候都先保留现场目录和备份。

## 4. 升级

```sh
sudo /opt/musicgo/scripts/upgrade.sh /tmp/musicgo-release-v1.1.0 --id v1.1.0
```

行为：

1. 校验发布目录：必要文件、无符号链接、清单与文件集合一致、SHA-256、`release.json` 中 `cgo_enabled=false`。
2. 要求当前 `current` 已存在，并校验当前版本。
3. 切换前在线备份数据库。
4. 把发布目录复制到 `releases/.incoming-*`，再次校验后原子改名为正式版本目录。
5. 记录旧版本到 `previous`，原子切换 `current`。
6. 如果升级前服务在运行，重启并健康检查；如果原本停止，则尝试启动并健康检查。失败自动切回旧代码和旧 `previous` 记录；若升级前服务停止，回滚后保持停止。

失败的新版本目录会保留用于排查，`.incoming-*` 临时目录会清理。旧版本不会自动删除。自动回滚会尝试重新启动旧服务，并尽力做一次健康检查；健康检查失败只记录告警，不改变原本的失败退出码。升级失败后仍必须再执行健康检查和 `journalctl` 确认。

升级前必须确认数据库兼容性。脚本不会执行 schema migration，也不会自动恢复数据库。恢复和升级都会短暂停服务；如果健康检查 URL 配错，可能把已恢复/已升级的服务误判为失败并回退。执行前先核对 `MUSICGO_HEALTH_URL`，并安排维护窗口。

## 5. 回滚

```sh
sudo /opt/musicgo/scripts/rollback.sh
# 明确版本
sudo /opt/musicgo/scripts/rollback.sh --id v1.0.0
```

默认读取 `previous`。回滚会先备份数据库；如果回滚前服务在运行则重启并健康检查，如果原本停止则尝试启动并健康检查。失败自动恢复切换前代码，并尽力确认旧服务健康；健康检查失败只记录告警，不改变原本的失败退出码，仍必须再手工确认。回滚成功后，`previous` 指向刚刚离开的版本，因此可以来回切换，但应谨慎使用。

**代码回滚不恢复数据库。** 如果新版本已经写入旧版本不认识的 schema 或数据格式，应先确认旧版本兼容性，必要时用 `restore.sh` 单独恢复升级前备份。恢复数据库会造成备份之后的数据丢失。

## 6. 紧急手工切换

当 `current` 已损坏、脚本无法运行时：

```sh
sudo systemctl stop musicgo.service
sudo ln -sfn /opt/musicgo/releases/v1.0.0 /opt/musicgo/current
sudo systemctl start musicgo.service
curl --fail --silent --show-error http://127.0.0.1:8870/v1/time
```

这只切换代码，不更改数据库，也不会更新 `previous`。操作前先保留当前 `current` 指向和日志；随后执行 `rollback.sh` 时请用 `--id` 明确目标，或手工修正 `previous`，避免读到过期记录。

## 7. 日志、定时器和磁盘

```sh
sudo journalctl -u musicgo.service -f
sudo journalctl -u musicgo-backup.service -n 100 --no-pager
systemctl list-timers musicgo-backup.timer --no-pager
df -h /var/lib/musicgo /var/backups/musicgo
du -sh /var/lib/musicgo /var/backups/musicgo /opt/musicgo/releases
```

SQLite 使用 WAL。不要运行中的数据库文件直接 `cp` 后当作完整备份；使用 `backup.sh`。也不要在服务运行时删除 `-wal`/`-shm`。歌词缓存 `lyrics-cache/` 可重建，数据库备份不包含它。

## 8. 常见故障

- **健康检查失败**：查看 `journalctl -u musicgo.service`；升级/回滚会自动尝试旧代码。若仍失败，按紧急手工切换处理。
- **备份 SHA-256 失败**：不要恢复该文件，改用其他备份；检查复制过程和磁盘。
- **恢复后服务起不来**：脚本会尝试回滚数据库；若原服务在运行，也会尝试重新拉起。查看隐藏回滚目录、安全备份和数据库属主，不要先删除现场。
- **Caddy 502**：确认 `musicgo.service` 在运行、监听 `127.0.0.1:8870`，并核对 Caddyfile 端口。
- **WebSocket 失败**：先直连后端验证，再检查 Caddy；确认走 `wss://` 且令牌有效。
- **令牌出现在日志**：立即吊销并轮换令牌；后续访问日志必须对查询参数脱敏。
