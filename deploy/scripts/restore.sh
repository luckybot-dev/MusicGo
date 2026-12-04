#!/usr/bin/env bash
# 从在线备份恢复。先校验并生成安全备份，再停服务、原子替换、启动并健康检查。
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/common.sh"

usage() {
  printf '用法：%s BACKUP.sqlite3 --yes\n' "${0##*/}"
}

backup=""
confirmed=0
while (($#)); do
  case "$1" in
    --yes)
      confirmed=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*) die "未知参数：$1" ;;
    *)
      [[ -z "$backup" ]] || die "只能指定一个备份文件"
      backup="$1"
      shift
      ;;
  esac
done

[[ -n "$backup" ]] || { usage >&2; exit 2; }
[[ "$backup" = /* ]] || die "备份路径必须是绝对路径：$backup"
((confirmed == 1)) || die "恢复会覆盖当前数据库，请确认后加 --yes"
[[ -f "$backup" && ! -L "$backup" ]] || die "备份文件不存在或不是普通文件：$backup"

validate_paths
need python3 flock curl
acquire_lock "$MUSICGO_OPS_LOCK"

# 先校验目标备份并暂存；损坏备份不会触发安全备份或停服务。
stage="$(python3 "$SCRIPT_DIR/sqlite_restore.py" prepare --backup "$backup" --db "$MUSICGO_DB")"
rollback_dir="$MUSICGO_DATA_DIR/.restore-rollback-$(date -u +%Y%m%dT%H%M%SZ)-$$"
was_active=0
committed=0

on_exit() {
  local rc=$?
  if ((rc != 0)); then
    if ((committed == 1)); then
      log "恢复未完成，正在回滚数据库"
      service_stop || true
      python3 "$SCRIPT_DIR/sqlite_restore.py" rollback --db "$MUSICGO_DB" --rollback-dir "$rollback_dir" || true
    fi
    if ((was_active == 1)) && ! service_is_active; then
      log "恢复未完成，原服务当前未运行，尝试重新启动"
      if ! service_start; then
        log "警告：恢复失败后服务启动失败，请人工检查"
      fi
    fi
  fi
  if [[ -n "${stage:-}" && -f "$stage" ]]; then
    rm -f -- "$stage"
  fi
  return "$rc"
}
trap on_exit EXIT

safety_backup=""
if [[ -f "$MUSICGO_DB" ]]; then
  safety_backup="$(backup_database)"
else
  log "当前数据库不存在，跳过恢复前安全备份"
fi

if service_is_active; then
  was_active=1
fi
service_stop
python3 "$SCRIPT_DIR/sqlite_restore.py" commit --stage "$stage" --db "$MUSICGO_DB" --rollback-dir "$rollback_dir"
committed=1

if ((was_active == 1)); then
  service_start
  wait_for_health
fi

# 健康检查已通过后，数据库即视为恢复成功；清理失败不应回滚可能已产生的新写入。
committed=0
python3 "$SCRIPT_DIR/sqlite_restore.py" cleanup --rollback-dir "$rollback_dir"
trap - EXIT
if [[ -n "$safety_backup" ]]; then
  log "恢复完成；恢复前安全备份：$safety_backup"
  printf '%s\n' "$safety_backup"
else
  log "恢复完成；原数据库不存在，未生成恢复前安全备份"
fi
