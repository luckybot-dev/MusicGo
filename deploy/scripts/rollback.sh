#!/usr/bin/env bash
# 切回 previous 记录的版本；只回滚代码，不自动恢复数据库。
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/common.sh"

usage() {
  printf '用法：%s [--id VERSION_ID]\n' "${0##*/}"
}

requested_id=""
while (($#)); do
  case "$1" in
    --id)
      requested_id="${2:?--id 需要版本 ID}"; shift 2 ;;
    -h|--help)
      usage; exit 0 ;;
    *) die "未知参数：$1" ;;
  esac
done

validate_paths
need python3 flock curl
acquire_lock "$MUSICGO_OPS_LOCK"
old_current="$(current_release)"
verify_release_dir "$old_current"
old_previous="$(read_previous || true)"
id="${requested_id:-$old_previous}"
[[ -n "$id" ]] || die "没有可回滚版本；请用 --id 指定"
id="$(release_id "$id")"
target="$MUSICGO_RELEASES_DIR/$id"
[[ "$target" != "$old_current" ]] || die "回滚目标与当前版本相同：$id"
verify_release_dir "$target"

log "回滚前在线备份数据库"
backup="$(backup_database)"
was_active=0
switched=0
if service_is_active; then
  was_active=1
fi

on_exit() {
  local rc=$?
  if ((rc != 0 && switched == 1)); then
    log "回滚未完成，正在恢复到 $old_current"
    service_stop || true
    switch_release "$old_current" || true
    write_previous "$old_previous" || true
    if ((was_active == 1)); then
      if service_start; then
        best_effort_health_check
      else
        log "警告：自动回滚后服务启动失败，请人工检查"
      fi
    fi
  fi
  return "$rc"
}
trap on_exit EXIT

switch_release "$target"
switched=1
write_previous "$(release_id "$old_current")"
if ((was_active == 1)); then
  service_restart
else
  service_start
fi
wait_for_health

switched=0
trap - EXIT
log "代码回滚完成：$id；数据库未自动恢复；备份：$backup"
printf '%s\n' "$backup"
