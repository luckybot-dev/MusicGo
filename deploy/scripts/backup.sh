#!/usr/bin/env bash
# SQLite 在线备份：服务可保持运行，输出一致的单文件数据库与 SHA-256 校验文件。
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/common.sh"

usage() {
  printf '用法：%s [--output FILE]\n' "${0##*/}"
}

output=""
while (($#)); do
  case "$1" in
    --output)
      [[ $# -ge 2 ]] || die "--output 需要文件路径"
      output="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *) die "未知参数：$1" ;;
  esac
done

validate_paths
need python3 flock
[[ -f "$MUSICGO_DB" ]] || die "数据库不存在：$MUSICGO_DB"

if [[ "${MUSICGO_LOCK_ALREADY_HELD:-0}" != 1 ]]; then
  acquire_lock "$MUSICGO_OPS_LOCK"
fi

mkdir -p -- "$MUSICGO_BACKUP_DIR"
if [[ -z "$output" ]]; then
  output="$MUSICGO_BACKUP_DIR/musicgo-$(date -u +%Y%m%dT%H%M%SZ)-$$.sqlite3"
fi
[[ "$output" = /* ]] || die "备份输出路径必须是绝对路径：$output"
[[ ! -e "$output" && ! -e "$output.sha256" ]] || die "备份文件已存在：$output"

python3 "$SCRIPT_DIR/sqlite_backup.py" --db "$MUSICGO_DB" --output "$output"
printf '%s\n' "$output"
