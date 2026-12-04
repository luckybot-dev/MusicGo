#!/usr/bin/env bash
# 安装一个新发布目录，切换 current，重启并健康检查；失败自动回滚代码。
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/common.sh"

usage() {
  printf '用法：%s RELEASE_DIR [--id VERSION_ID]\n' "${0##*/}"
}

source_release=""
requested_id=""
while (($#)); do
  case "$1" in
    --id)
      requested_id="${2:?--id 需要版本 ID}"; shift 2 ;;
    -h|--help)
      usage; exit 0 ;;
    -*) die "未知参数：$1" ;;
    *)
      [[ -z "$source_release" ]] || die "只能指定一个发布目录"
      source_release="$1"; shift ;;
  esac
done
[[ -n "$source_release" ]] || { usage >&2; exit 2; }
[[ "$source_release" = /* ]] || die "发布目录路径必须是绝对路径：$source_release"

validate_paths
need python3 flock curl cp
acquire_lock "$MUSICGO_OPS_LOCK"
verify_release_dir "$source_release"
old_current="$(current_release)"
verify_release_dir "$old_current"

if [[ -z "$requested_id" ]]; then
  requested_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["version"])' "$source_release/release.json")"
fi
id="$(release_id "$requested_id")"
final="$MUSICGO_RELEASES_DIR/$id"
[[ ! -e "$final" ]] || die "版本 ID 已存在：$id"
old_previous="$(read_previous || true)"
was_active=0
switched=0
incoming=""

on_exit() {
  local rc=$?
  if ((rc != 0 && switched == 1)); then
    log "升级未完成，正在回滚到 $old_current"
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
  if [[ -d "$incoming" ]]; then
    rm -rf -- "$incoming"
  fi
  return "$rc"
}
trap on_exit EXIT

log "切换前在线备份数据库"
backup="$(backup_database)"
mkdir -p -- "$MUSICGO_RELEASES_DIR"
incoming="$MUSICGO_RELEASES_DIR/.incoming-$id-$$"
mkdir -p -- "$incoming"
cp -a -- "$source_release/." "$incoming/"
verify_release_dir "$incoming"
mv -T -- "$incoming" "$final"

if service_is_active; then
  was_active=1
fi

switch_release "$final"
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
log "升级完成：$id；数据库备份：$backup"
printf '%s\n' "$backup"
