#!/usr/bin/env bash
# 部署脚本共用配置。可由运维环境覆盖；默认值只用于新服务器。
set -euo pipefail
umask 077

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

MUSICGO_HOME="${MUSICGO_HOME:-/opt/musicgo}"
MUSICGO_DATA_DIR="${MUSICGO_DATA_DIR:-/var/lib/musicgo}"
MUSICGO_BACKUP_DIR="${MUSICGO_BACKUP_DIR:-/var/backups/musicgo}"
MUSICGO_RELEASES_DIR="${MUSICGO_RELEASES_DIR:-$MUSICGO_HOME/releases}"
MUSICGO_CURRENT_LINK="${MUSICGO_CURRENT_LINK:-$MUSICGO_HOME/current}"
MUSICGO_PREVIOUS_FILE="${MUSICGO_PREVIOUS_FILE:-$MUSICGO_HOME/previous}"
MUSICGO_DB="${MUSICGO_DB:-$MUSICGO_DATA_DIR/musicgo.db}"
MUSICGO_OPS_LOCK="${MUSICGO_OPS_LOCK:-$MUSICGO_DATA_DIR/.musicgo-ops.lock}"
MUSICGO_SERVICE="${MUSICGO_SERVICE:-musicgo.service}"
MUSICGO_SYSTEMCTL="${MUSICGO_SYSTEMCTL:-systemctl}"
MUSICGO_HEALTH_URL="${MUSICGO_HEALTH_URL:-http://127.0.0.1:${MUSICGO_PORT:-8870}/v1/time}"
MUSICGO_HEALTH_ATTEMPTS="${MUSICGO_HEALTH_ATTEMPTS:-30}"
MUSICGO_HEALTH_INTERVAL="${MUSICGO_HEALTH_INTERVAL:-1}"

log() {
  printf '[%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >&2
}

die() {
  log "错误：$*"
  exit 1
}

need() {
  local cmd
  for cmd in "$@"; do
    command -v "$cmd" >/dev/null 2>&1 || die "缺少命令：$cmd"
  done
}

validate_paths() {
  local name value
  for name in MUSICGO_HOME MUSICGO_DATA_DIR MUSICGO_BACKUP_DIR MUSICGO_RELEASES_DIR \
    MUSICGO_CURRENT_LINK MUSICGO_PREVIOUS_FILE MUSICGO_DB MUSICGO_OPS_LOCK; do
    value="${!name}"
    [[ "$value" = /* ]] || die "$name 必须是绝对路径，当前为：$value"
  done
  [[ "$MUSICGO_DB" == "$MUSICGO_DATA_DIR/"* ]] || \
    die "MUSICGO_DB 必须位于 MUSICGO_DATA_DIR 内，当前为：$MUSICGO_DB"
  [[ ! -L "$MUSICGO_DB" ]] || die "MUSICGO_DB 不能是符号链接：$MUSICGO_DB"
}

acquire_lock() {
  local lock_file="$1"
  mkdir -p -- "$(dirname -- "$lock_file")"
  exec 9>"$lock_file"
  flock -x 9
}

run_systemctl() {
  "$MUSICGO_SYSTEMCTL" "$@" 9>&-
}

service_is_active() {
  run_systemctl is-active --quiet "$MUSICGO_SERVICE"
}

service_stop() {
  if service_is_active; then
    run_systemctl stop "$MUSICGO_SERVICE"
  else
    log "服务当前未运行：$MUSICGO_SERVICE"
  fi
}

service_start() {
  run_systemctl start "$MUSICGO_SERVICE"
}

service_restart() {
  run_systemctl restart "$MUSICGO_SERVICE"
}

wait_for_health() {
  local url="${1:-$MUSICGO_HEALTH_URL}"
  local attempts="$MUSICGO_HEALTH_ATTEMPTS"
  local interval="$MUSICGO_HEALTH_INTERVAL"
  local i
  [[ "$attempts" =~ ^[1-9][0-9]*$ ]] || {
    log "MUSICGO_HEALTH_ATTEMPTS 必须是正整数"
    return 1
  }
  [[ "$interval" =~ ^[1-9][0-9]*$ ]] || {
    log "MUSICGO_HEALTH_INTERVAL 必须是正整数"
    return 1
  }
  for ((i = 1; i <= attempts; i++)); do
    if curl --fail --silent --show-error --max-time 2 "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep "$interval"
  done
  log "健康检查失败：$url（已尝试 $attempts 次）"
  return 1
}

best_effort_health_check() {
  if wait_for_health; then
    log "服务健康检查通过"
  else
    log "警告：服务健康检查失败，请人工检查"
  fi
  return 0
}

current_release() {
  local target
  [[ -L "$MUSICGO_CURRENT_LINK" ]] || die "current 不是符号链接：$MUSICGO_CURRENT_LINK"
  target="$(readlink -f -- "$MUSICGO_CURRENT_LINK")" || die "无法解析 current 链接"
  case "$target" in
    "$MUSICGO_RELEASES_DIR"/*) ;;
    *) die "current 指向 releases 目录之外：$target" ;;
  esac
  [[ -d "$target" ]] || die "current 指向的版本不存在：$target"
  printf '%s\n' "$target"
}

release_id() {
  local release_path="$1"
  local id="${release_path##*/}"
  [[ "$id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "非法版本 ID：$id"
  printf '%s\n' "$id"
}

read_previous() {
  [[ -f "$MUSICGO_PREVIOUS_FILE" ]] || return 1
  local id
  id="$(head -n 1 -- "$MUSICGO_PREVIOUS_FILE")"
  release_id "$id" >/dev/null
  printf '%s\n' "$id"
}

write_previous() {
  local id="${1:-}"
  local tmp="$MUSICGO_PREVIOUS_FILE.tmp.$$"
  if [[ -n "$id" ]]; then
    printf '%s\n' "$id" >"$tmp"
    mv -f -- "$tmp" "$MUSICGO_PREVIOUS_FILE"
  else
    rm -f -- "$MUSICGO_PREVIOUS_FILE"
  fi
}

switch_release() {
  local target="$1"
  local tmp="$MUSICGO_CURRENT_LINK.tmp.$$"
  [[ -d "$target" ]] || die "版本目录不存在：$target"
  ln -s -- "$target" "$tmp"
  mv -Tf -- "$tmp" "$MUSICGO_CURRENT_LINK"
}

backup_database() {
  MUSICGO_LOCK_ALREADY_HELD=1 "$SCRIPT_DIR/backup.sh"
}

verify_release_dir() {
  python3 "$SCRIPT_DIR/verify_release.py" verify "$1" >/dev/null
}
