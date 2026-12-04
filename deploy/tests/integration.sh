#!/usr/bin/env bash
# 在临时目录和回环端口跑通真实备份、恢复、升级、回滚；systemd 用测试 shim 替代。
set -euo pipefail
umask 077

DEPLOY_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPTS="$DEPLOY_ROOT/scripts"
TMP="$(mktemp -d /tmp/musicgo-deploy-test.XXXXXX)"
SYSTEMCTL_SHIM="$DEPLOY_ROOT/tests/systemctl-shim.sh"

cleanup() {
  local rc=$?
  if [[ -x "$TMP/bin/systemctl" ]]; then
    MUSICGO_TEST_STATE_DIR="$TMP/state" MUSICGO_TEST_ENV_FILE="$TMP/musicgo.env" \
      MUSICGO_TEST_PID_FILE="$TMP/musicgo.pid" MUSICGO_TEST_LOG="$TMP/service.log" \
      "$TMP/bin/systemctl" stop musicgo.service >/dev/null 2>&1 || true
  fi
  if ((rc != 0)) && [[ -f "$TMP/service.log" ]]; then
    printf '\n== 失败时服务日志（末尾 40 行）==\n' >&2
    tail -n 40 "$TMP/service.log" >&2 || true
  fi
  rm -rf -- "$TMP"
  exit "$rc"
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

wait_health() {
  local i
  for ((i = 0; i < 50; i++)); do
    if curl --fail --silent --max-time 2 "$MUSICGO_HEALTH_URL" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
  done
  fail "服务未通过健康检查：$MUSICGO_HEALTH_URL"
}

counts() {
  python3 - "$1" <<'PY'
import sqlite3
import sys

connection = sqlite3.connect(sys.argv[1])
try:
    users = connection.execute("SELECT count(*) FROM users").fetchone()[0]
    rooms = connection.execute("SELECT count(*) FROM rooms").fetchone()[0]
    events = connection.execute("SELECT count(*) FROM events").fetchone()[0]
    print(f"{users} {rooms} {events}")
finally:
    connection.close()
PY
}

PORT="$(python3 - <<'PY'
import socket
with socket.socket() as sock:
    sock.bind(("127.0.0.1", 0))
    print(sock.getsockname()[1])
PY
)"

export MUSICGO_HOME="$TMP/opt/musicgo"
export MUSICGO_DATA_DIR="$TMP/var/lib/musicgo"
export MUSICGO_BACKUP_DIR="$TMP/var/backups/musicgo"
export MUSICGO_DB="$MUSICGO_DATA_DIR/musicgo.db"
export MUSICGO_RELEASES_DIR="$MUSICGO_HOME/releases"
export MUSICGO_CURRENT_LINK="$MUSICGO_HOME/current"
export MUSICGO_PREVIOUS_FILE="$MUSICGO_HOME/previous"
export MUSICGO_OPS_LOCK="$MUSICGO_DATA_DIR/.musicgo-ops.lock"
export MUSICGO_SERVICE="musicgo.service"
export MUSICGO_SYSTEMCTL="$TMP/bin/systemctl"
export MUSICGO_HEALTH_URL="http://127.0.0.1:$PORT/v1/time"
export MUSICGO_HEALTH_ATTEMPTS=5
export MUSICGO_HEALTH_INTERVAL=1
export MUSICGO_LOCK_ALREADY_HELD=0
export MUSICGO_TEST_STATE_DIR="$TMP/state"
export MUSICGO_TEST_ENV_FILE="$TMP/musicgo.env"
export MUSICGO_TEST_PID_FILE="$TMP/musicgo.pid"
export MUSICGO_TEST_LOG="$TMP/service.log"

mkdir -p "$TMP/bin" "$TMP/state" "$MUSICGO_DATA_DIR" "$MUSICGO_BACKUP_DIR" "$MUSICGO_RELEASES_DIR"
cp "$SYSTEMCTL_SHIM" "$TMP/bin/systemctl"
chmod +x "$TMP/bin/systemctl"
cat >"$MUSICGO_TEST_ENV_FILE" <<EOF
MUSICGO_ADDR=127.0.0.1
MUSICGO_PORT=$PORT
MUSICGO_DB=$MUSICGO_DB
MUSICGO_WEB_DIST=$MUSICGO_HOME/current/web/dist
EOF

printf '== 构建 CGO_ENABLED=0 发布目录 ==\n'
"$SCRIPTS/build-release.sh" --version test-a --output "$TMP/release-a"
bin="$TMP/release-a/bin/musicgo"
if ldd "$bin" >"$TMP/ldd.out" 2>&1; then
  fail "二进制是动态链接：$(cat "$TMP/ldd.out")"
fi
grep -q 'not a dynamic executable' "$TMP/ldd.out" || fail "无法确认二进制为静态链接"
go version -m "$bin" | grep -q 'CGO_ENABLED=0' || fail "go version -m 未显示 CGO_ENABLED=0"

cp -a "$TMP/release-a" "$MUSICGO_RELEASES_DIR/test-a"
ln -s "$MUSICGO_RELEASES_DIR/test-a" "$MUSICGO_CURRENT_LINK"
"$MUSICGO_SYSTEMCTL" start musicgo.service
wait_health

printf '== 创建测试数据 ==\n'
admin_output="$("$MUSICGO_CURRENT_LINK/bin/musicgo" admin create-user --kind human --name deploy-test --db "$MUSICGO_DB")"
token="$(printf '%s\n' "$admin_output" | awk '/^  mgt_/ {print $1; exit}')"
[[ -n "$token" ]] || fail "未拿到测试令牌"
room_output="$(MUSICGO_SERVER="http://127.0.0.1:$PORT" MUSICGO_TOKEN="$token" \
  "$MUSICGO_CURRENT_LINK/bin/musicgo" room create --name deploy-test)"
room_id="$(printf '%s\n' "$room_output" | awk -F'：' '/^房间已创建：/ {print $2}')"
[[ -n "$room_id" ]] || fail "未创建测试房间"
MUSICGO_SERVER="http://127.0.0.1:$PORT" MUSICGO_TOKEN="$token" \
  "$MUSICGO_CURRENT_LINK/bin/musicgo" queue add --room "$room_id" \
  --url 'fake://track/deploy-test?duration=600&title=Deploy%20Test' >/dev/null
expected_counts="$(counts "$MUSICGO_DB")"
[[ -s "$MUSICGO_DB-wal" ]] || fail "写入后 WAL 为空，无法验证在线备份覆盖 WAL"
printf '测试数据计数（users rooms events）：%s；WAL 非空\n' "$expected_counts"

printf '== 在线备份 ==\n'
backup="$("$SCRIPTS/backup.sh")"
[[ -f "$backup" && -f "$backup.sha256" ]] || fail "备份或校验文件不存在"
[[ "$(counts "$backup")" == "$expected_counts" ]] || fail "备份内容与在线数据库不一致"

printf '== 损坏备份必须被拒绝，服务保持运行 ==\n'
"$MUSICGO_CURRENT_LINK/bin/musicgo" admin create-user --kind human --name after-backup --db "$MUSICGO_DB" >/dev/null
[[ "$(counts "$MUSICGO_DB")" != "$expected_counts" ]] || fail "备份后没有产生新数据"
cp "$backup" "$TMP/corrupt.sqlite3"
printf 'x' | dd of="$TMP/corrupt.sqlite3" bs=1 seek=0 conv=notrunc status=none
python3 - "$backup.sha256" "$TMP/corrupt.sqlite3.sha256" <<'PY'
from pathlib import Path
import sys
lines = Path(sys.argv[1]).read_text(encoding="utf-8").splitlines()
digest = lines[0].split()[0]
Path(sys.argv[2]).write_text(f"{digest}  corrupt.sqlite3\n", encoding="utf-8")
PY
if "$SCRIPTS/restore.sh" "$TMP/corrupt.sqlite3" --yes >"$TMP/corrupt-restore.out" 2>&1; then
  fail "损坏备份竟然恢复成功"
fi
"$MUSICGO_SYSTEMCTL" is-active --quiet musicgo.service || fail "损坏备份测试后服务未运行"
[[ "$(counts "$MUSICGO_DB")" != "$expected_counts" ]] || fail "损坏备份测试意外修改了数据库"

printf '== 恢复备份并核对数据 ==\n'
db_owner_before="$(stat -c '%u:%g' "$MUSICGO_DB")"
"$SCRIPTS/restore.sh" "$backup" --yes >/dev/null
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "恢复后数据计数不一致"
[[ "$(stat -c '%u:%g' "$MUSICGO_DB")" == "$db_owner_before" ]] || fail "恢复后数据库属主发生变化"
[[ "$(stat -c '%a' "$MUSICGO_DB")" == 600 ]] || fail "恢复后数据库权限不是 0600"
curl --fail --silent --show-error -H "Authorization: Bearer $token" \
  "http://127.0.0.1:$PORT/v1/me" | grep -q 'deploy-test' || fail "恢复后原令牌不可用"
curl --fail --silent --show-error "http://127.0.0.1:$PORT/" | grep -qi '<html' || fail "静态网页不可用"

printf '== 后端 WebSocket ==\n'
set +e
ws_output="$(timeout 3 "$MUSICGO_CURRENT_LINK/bin/musicgo" live --server "http://127.0.0.1:$PORT" \
  --token "$token" --room "$room_id" 2>&1)"
ws_rc=$?
set -e
[[ "$ws_rc" == 124 ]] || fail "WebSocket 测试退出码异常：$ws_rc"
printf '%s\n' "$ws_output" | grep -q '已连接' || fail "WebSocket 未连接"
# WebSocket 上线/下线会产生 presence_changed 事件；以此时的真实计数作为后续基线。
expected_counts="$(counts "$MUSICGO_DB")"

printf '== 升级与回滚 ==\n'
cp -a "$TMP/release-a" "$TMP/release-b"
python3 - "$TMP/release-b/release.json" <<'PY'
import json
from pathlib import Path
import sys
path = Path(sys.argv[1])
data = json.loads(path.read_text(encoding="utf-8"))
data["version"] = "test-b"
path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
PY
python3 "$SCRIPTS/verify_release.py" manifest "$TMP/release-b"
"$SCRIPTS/upgrade.sh" "$TMP/release-b" --id test-b >/dev/null
[[ "$(readlink "$MUSICGO_CURRENT_LINK")" == "$MUSICGO_RELEASES_DIR/test-b" ]] || fail "升级后 current 未指向 test-b"
[[ "$(cat "$MUSICGO_PREVIOUS_FILE")" == "test-a" ]] || fail "升级后 previous 未指向 test-a"
wait_health
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "升级后数据发生变化"

"$SCRIPTS/rollback.sh" >/dev/null
[[ "$(readlink "$MUSICGO_CURRENT_LINK")" == "$MUSICGO_RELEASES_DIR/test-a" ]] || fail "回滚后 current 未指向 test-a"
[[ "$(cat "$MUSICGO_PREVIOUS_FILE")" == "test-b" ]] || fail "回滚后 previous 未指向 test-b"
wait_health
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "回滚后数据发生变化"

printf '== 坏版本升级必须自动回滚 ==\n'
cp -a "$TMP/release-b" "$TMP/release-bad"
printf '#!/bin/sh\nexit 1\n' >"$TMP/release-bad/bin/musicgo"
chmod +x "$TMP/release-bad/bin/musicgo"
python3 - "$TMP/release-bad/release.json" <<'PY'
import json
from pathlib import Path
import sys
path = Path(sys.argv[1])
data = json.loads(path.read_text(encoding="utf-8"))
data["version"] = "test-bad"
path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
PY
python3 "$SCRIPTS/verify_release.py" manifest "$TMP/release-bad"
if "$SCRIPTS/upgrade.sh" "$TMP/release-bad" --id test-bad >"$TMP/bad-upgrade.out" 2>&1; then
  fail "坏版本升级竟然成功"
fi
[[ "$(readlink "$MUSICGO_CURRENT_LINK")" == "$MUSICGO_RELEASES_DIR/test-a" ]] || fail "坏版本升级后未自动回滚 current"
[[ "$(cat "$MUSICGO_PREVIOUS_FILE")" == "test-b" ]] || fail "坏版本升级后 previous 记录错误"
grep -q '服务健康检查通过' "$TMP/bad-upgrade.out" || fail "坏版本自动回滚后未确认服务健康"
wait_health
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "坏版本升级后数据发生变化"

printf '== best-effort 健康确认失败只告警 ==\n'
if MUSICGO_HEALTH_URL="http://127.0.0.1:1/v1/time" MUSICGO_HEALTH_ATTEMPTS=1 MUSICGO_HEALTH_INTERVAL=1 \
  bash -c 'source "$1"; best_effort_health_check' _ "$SCRIPTS/common.sh" >"$TMP/health-warning.out" 2>&1; then
  :
else
  fail "best-effort 健康确认失败改变了退出状态"
fi
grep -q '警告：服务健康检查失败' "$TMP/health-warning.out" || fail "best-effort 健康确认失败未告警"

printf '== commit 失败必须恢复原服务运行状态 ==\n'
real_python="$(command -v python3)"
mkdir -p "$TMP/fail-bin"
cat >"$TMP/fail-bin/python3" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [[ "\${1:-}" == "$SCRIPTS/sqlite_restore.py" && "\${2:-}" == "commit" ]]; then
  echo "注入 commit 失败" >&2
  exit 1
fi
exec "$real_python" "\$@"
EOF
chmod +x "$TMP/fail-bin/python3"
if PATH="$TMP/fail-bin:$PATH" "$SCRIPTS/restore.sh" "$backup" --yes >"$TMP/commit-failure.out" 2>&1; then
  fail "注入 commit 失败后恢复竟然成功"
fi
grep -q '注入 commit 失败' "$TMP/commit-failure.out" || fail "未触发预期的 commit 失败"
"$MUSICGO_SYSTEMCTL" is-active --quiet musicgo.service || fail "commit 失败后原服务未重新启动"
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "commit 失败后数据库发生变化"

printf '== 空数据库恢复（新服务器灾难恢复） ==\n'
empty_backup="$("$SCRIPTS/backup.sh")"
"$MUSICGO_SYSTEMCTL" stop musicgo.service
mkdir -p "$TMP/saved-db"
for file in "$MUSICGO_DB" "$MUSICGO_DB-wal" "$MUSICGO_DB-shm"; do
  [[ ! -e "$file" ]] || mv -- "$file" "$TMP/saved-db/"
done
"$SCRIPTS/restore.sh" "$empty_backup" --yes >/dev/null
[[ "$(counts "$MUSICGO_DB")" == "$expected_counts" ]] || fail "空数据库恢复后数据计数不一致"
if "$MUSICGO_SYSTEMCTL" is-active --quiet musicgo.service; then
  fail "空数据库恢复前服务未运行，恢复后不应自动启动"
fi
"$MUSICGO_SYSTEMCTL" start musicgo.service
wait_health

if grep -Eq '^[A-Za-z_][A-Za-z0-9_]*=' "$DEPLOY_ROOT/config/musicgo.env.example"; then
  fail "环境变量样例含有赋值"
fi
grep -q 'musicgo.example.com' "$DEPLOY_ROOT/config/Caddyfile" || fail "Caddyfile 缺少占位域名"
grep -q 'reverse_proxy 127.0.0.1:8870' "$DEPLOY_ROOT/config/Caddyfile" || fail "Caddyfile 缺少回环反代"

printf '\nPASS: 静态构建、在线备份、损坏备份拒绝、恢复属主、空数据库恢复、升级、回滚、坏版本自动回滚健康确认、健康确认告警语义、commit 失败服务恢复、HTTP、静态页、后端 WebSocket\n'
