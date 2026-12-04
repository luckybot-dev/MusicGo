#!/usr/bin/env bash
# root 临时目录演练：验证恢复继承原库属主；无原库时继承数据目录属主。
set -euo pipefail
umask 077

DEPLOY_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
RESTORE="$DEPLOY_ROOT/scripts/sqlite_restore.py"
BACKUP="$DEPLOY_ROOT/scripts/sqlite_backup.py"
((EUID == 0)) || {
  echo "该演练需要 root 才能验证 chown；请使用 sudo 在临时目录运行。" >&2
  exit 2
}

if [[ -z "${MUSICGO_TEST_OWNER:-}" ]]; then
  if getent passwd musicgo >/dev/null 2>&1 && getent group musicgo >/dev/null 2>&1; then
    MUSICGO_TEST_OWNER="musicgo:musicgo"
  else
    MUSICGO_TEST_OWNER="nobody:nogroup"
  fi
fi

TMP="$(mktemp -d /tmp/musicgo-restore-owner-test.XXXXXX)"
cleanup() {
  local rc=$?
  rm -rf -- "$TMP"
  exit "$rc"
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

mkdir -p "$TMP/state"
python3 - "$TMP/source.db" <<'PY'
import sqlite3
import sys

connection = sqlite3.connect(sys.argv[1])
connection.execute("CREATE TABLE ownership_test (value TEXT NOT NULL)")
connection.execute("INSERT INTO ownership_test VALUES ('from-backup')")
connection.commit()
connection.close()
PY
python3 "$BACKUP" --db "$TMP/source.db" --output "$TMP/backup.sqlite3" >/dev/null

check_db() {
  local db="$1"
  local expected_owner="$2"
  [[ "$(stat -c '%u:%g' "$db")" == "$expected_owner" ]] || \
    fail "数据库属主为 $(stat -c '%u:%g' "$db")，期望 $expected_owner"
  [[ "$(stat -c '%a' "$db")" == 600 ]] || fail "数据库权限不是 0600"
  python3 - "$db" <<'PY'
import sqlite3
import sys

connection = sqlite3.connect(sys.argv[1])
try:
    value = connection.execute("SELECT value FROM ownership_test").fetchone()[0]
finally:
    connection.close()
if value != "from-backup":
    raise SystemExit(f"恢复内容不正确：{value!r}")
PY
}

printf '== 原数据库存在：继承原库属主 ==\n'
install -m 0600 "$TMP/source.db" "$TMP/state/musicgo.db"
chown "$MUSICGO_TEST_OWNER" "$TMP/state/musicgo.db"
expected_owner="$(stat -c '%u:%g' "$TMP/state/musicgo.db")"
stage="$(python3 "$RESTORE" prepare --backup "$TMP/backup.sqlite3" --db "$TMP/state/musicgo.db")"
rollback_dir="$TMP/rollback-existing"
python3 "$RESTORE" commit --stage "$stage" --db "$TMP/state/musicgo.db" --rollback-dir "$rollback_dir" >/dev/null
check_db "$TMP/state/musicgo.db" "$expected_owner"
python3 "$RESTORE" cleanup --rollback-dir "$rollback_dir"

printf '== 原数据库不存在：继承数据目录属主 ==\n'
rm -f -- "$TMP/state/musicgo.db" "$TMP/state/musicgo.db-wal" "$TMP/state/musicgo.db-shm"
chown "$MUSICGO_TEST_OWNER" "$TMP/state"
expected_owner="$(stat -c '%u:%g' "$TMP/state")"
stage="$(python3 "$RESTORE" prepare --backup "$TMP/backup.sqlite3" --db "$TMP/state/musicgo.db")"
rollback_dir="$TMP/rollback-new"
python3 "$RESTORE" commit --stage "$stage" --db "$TMP/state/musicgo.db" --rollback-dir "$rollback_dir" >/dev/null
check_db "$TMP/state/musicgo.db" "$expected_owner"
python3 "$RESTORE" cleanup --rollback-dir "$rollback_dir"

printf 'PASS: root 恢复属主演练（%s；原库与数据目录两条路径）\n' "$MUSICGO_TEST_OWNER"
