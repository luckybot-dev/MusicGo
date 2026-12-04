# 部署材料

```text
config/    systemd、Caddy、环境变量和词表下载配置的样例
scripts/   构建发布目录、备份、恢复、升级、回滚、下载过滤词表
tests/     在临时目录里演练上面这些脚本
```

- [部署文档](../docs/deployment.md)：从构建、安装到 HTTPS。
- [运维手册](../docs/operations.md)：备份、恢复、升级、回滚和故障处理。

## 测试

```sh
tests/static.sh                  # 脚本语法、样例、systemd unit
tests/integration.sh             # 用真实服务端演练备份、恢复、升级、回滚
sudo tests/restore_owner.sh      # 以 root 恢复后数据库的属主
```

`integration.sh` 构建当前提交，只使用临时目录、本机空闲端口和测试音源，systemd 由 `tests/systemctl-shim.sh` 代替。它不覆盖真实的 systemd 沙箱、Caddy、证书和公网访问，这些要在新服务器上另外确认。
