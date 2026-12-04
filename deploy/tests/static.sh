#!/usr/bin/env bash
# 静态检查；用临时 root 消除 systemd-analyze 对宿主 /opt 路径的依赖。
set -euo pipefail
DEPLOY_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d /tmp/musicgo-static-test.XXXXXX)"
trap 'rm -rf -- "$TMP"' EXIT

cd "$DEPLOY_ROOT"
bash -n scripts/*.sh tests/*.sh
PYTHONPYCACHEPREFIX="$TMP/pycache" python3 -m py_compile scripts/*.py

if grep -Eq '^[A-Za-z_][A-Za-z0-9_]*=' config/musicgo.env.example; then
  echo "环境变量样例含有赋值" >&2
  exit 1
fi
grep -q 'musicgo.example.com' config/Caddyfile
grep -q 'reverse_proxy 127.0.0.1:8870' config/Caddyfile

mkdir -p "$TMP/etc/systemd/system" "$TMP/opt/musicgo/current/bin" \
  "$TMP/opt/musicgo/scripts" "$TMP/usr/lib/systemd/system"
cp config/musicgo.service config/musicgo-backup.service config/musicgo-backup.timer \
  "$TMP/etc/systemd/system/"
printf '#!/bin/sh\nexit 0\n' >"$TMP/opt/musicgo/current/bin/musicgo"
printf '#!/bin/sh\nexit 0\n' >"$TMP/opt/musicgo/scripts/backup.sh"
chmod +x "$TMP/opt/musicgo/current/bin/musicgo" "$TMP/opt/musicgo/scripts/backup.sh"
for unit in sysinit.target basic.target network.target network-online.target multi-user.target timers.target; do
  printf '[Unit]\nDescription=test target\n' >"$TMP/usr/lib/systemd/system/$unit"
done
systemd-analyze verify --root="$TMP" musicgo.service musicgo-backup.service musicgo-backup.timer

printf 'PASS: Bash/Python 语法、环境变量样例、Caddy 结构、systemd unit 静态校验\n'
