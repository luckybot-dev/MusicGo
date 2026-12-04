#!/usr/bin/env bash
# 仅用于 tests/integration.sh：用真实后台进程模拟 systemctl，不调用宿主机 systemd。
set -euo pipefail

state="${MUSICGO_TEST_STATE_DIR:-}"
env_file="${MUSICGO_TEST_ENV_FILE:-}"
pid_file="${MUSICGO_TEST_PID_FILE:-$state/musicgo.pid}"
log_file="${MUSICGO_TEST_LOG:-$state/service.log}"
[[ -n "$state" && "$state" != / && -d "$state" ]] || {
  echo "MUSICGO_TEST_STATE_DIR 必须指向已存在的临时目录" >&2
  exit 2
}

is_running() {
  local pid status
  [[ -f "$pid_file" ]] || return 1
  pid="$(cat "$pid_file")"
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  status="$(ps -p "$pid" -o stat= 2>/dev/null || true)"
  [[ -n "$status" && "$status" != Z* ]]
}

start() {
  if is_running; then
    return 0
  fi
  [[ -n "$env_file" && -f "$env_file" ]] || {
    echo "MUSICGO_TEST_ENV_FILE 不存在" >&2
    return 1
  }
  set -a
  # shellcheck disable=SC1090
  source "$env_file"
  set +a
  local current="$MUSICGO_HOME/current"
  [[ -x "$current/bin/musicgo" ]] || {
    echo "当前版本不可执行：$current/bin/musicgo" >&2
    return 1
  }
  nohup "$current/bin/musicgo" serve >>"$log_file" 2>&1 &
  printf '%s\n' "$!" >"$pid_file"
}

stop() {
  if ! is_running; then
    rm -f -- "$pid_file"
    return 0
  fi
  local pid i
  pid="$(cat "$pid_file")"
  kill -TERM "$pid" 2>/dev/null || true
  for ((i = 0; i < 100; i++)); do
    if ! is_running; then
      rm -f -- "$pid_file"
      return 0
    fi
    sleep 0.1
  done
  kill -KILL "$pid" 2>/dev/null || true
  rm -f -- "$pid_file"
}

case "${1:-}" in
  start)
    [[ "${2:-}" == "musicgo.service" ]] || exit 2
    start
    ;;
  stop)
    [[ "${2:-}" == "musicgo.service" ]] || exit 2
    stop
    ;;
  restart)
    [[ "${2:-}" == "musicgo.service" ]] || exit 2
    stop
    start
    ;;
  is-active)
    [[ "${2:-}" == "--quiet" && "${3:-}" == "musicgo.service" ]] || exit 2
    is_running
    ;;
  daemon-reload)
    ;;
  *)
    echo "测试 systemctl shim 不支持：$*" >&2
    exit 2
    ;;
esac
