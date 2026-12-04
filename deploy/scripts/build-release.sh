#!/usr/bin/env bash
# 从一个 Git 提交构建发布目录：CGO_ENABLED=0 的服务端、网页和许可文件。不包含未提交的改动。
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/common.sh"

usage() {
  printf '%s\n' \
    '用法：build-release.sh --version ID [--ref REF] [--output DIR]' \
    '示例：build-release.sh --version v1.0.0 --ref main --output /tmp/musicgo-v1.0.0'
}

repo="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
version=""
output=""
ref="HEAD"
goos="${MUSICGO_BUILD_GOOS:-linux}"
goarch="${MUSICGO_BUILD_GOARCH:-amd64}"

while (($#)); do
  case "$1" in
    --version)
      version="${2:?--version 需要版本 ID}"; shift 2 ;;
    --output)
      output="${2:?--output 需要路径}"; shift 2 ;;
    --ref)
      ref="${2:?--ref 需要 Git 引用}"; shift 2 ;;
    -h|--help)
      usage; exit 0 ;;
    *) die "未知参数：$1" ;;
  esac
done

[[ -n "$version" ]] || { usage >&2; exit 2; }
[[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "非法版本 ID：$version"
[[ "$goos" =~ ^[a-z0-9]+$ && "$goarch" =~ ^[a-z0-9]+$ ]] || die "非法 GOOS/GOARCH"
need git go bun python3 tar find chmod cp
commit="$(git -C "$repo" rev-parse --verify --end-of-options "$ref^{commit}")" || die "无法解析 Git 引用：$ref"

if [[ -z "$output" ]]; then
  output="/tmp/musicgo-release-$version-$goos-$goarch"
fi
[[ "$output" = /* ]] || die "输出路径必须是绝对路径：$output"
[[ ! -e "$output" ]] || die "输出目录已存在：$output"
mkdir -p -- "$(dirname -- "$output")"
work="$(mktemp -d "$(dirname -- "$output")/.musicgo-release.XXXXXX")"
trap 'rm -rf -- "$work"' EXIT
src="$work/src"
stage="$work/stage"
mkdir -p -- "$src" "$stage/bin" "$stage/web"
git -C "$repo" archive --format=tar "$commit" | tar -xf - -C "$src"

log "构建 $version（source=$commit, CGO_ENABLED=0, $goos/$goarch）"
(
  cd -- "$src/server"
  env CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' \
    -o "$stage/bin/musicgo" ./cmd/musicgo
)
(
  cd -- "$src/web"
  bun install --frozen-lockfile
  bun run build
) >&2
cp -a -- "$src/web/dist" "$stage/web/dist"
cp -a -- "$src/LICENSE" "$src/THIRD_PARTY_NOTICES.md" "$src/third_party" "$stage/"
find "$stage" -type d -exec chmod 0755 {} +
find "$stage" -type f -exec chmod 0644 {} +
chmod 0755 "$stage/bin/musicgo"

python3 - "$stage/release.json" "$version" "$commit" "$goos" "$goarch" <<'PY'
import datetime
import json
import os
from pathlib import Path
import sys

path, version, commit, goos, goarch = sys.argv[1:]
metadata = {
    "format": 1,
    "version": version,
    "source_commit": commit,
    "built_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
    "goos": goos,
    "goarch": goarch,
    "cgo_enabled": False,
}
Path(path).write_text(json.dumps(metadata, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
os.chmod(path, 0o644)
PY

python3 "$SCRIPT_DIR/verify_release.py" manifest "$stage"
python3 "$SCRIPT_DIR/verify_release.py" verify "$stage"
mv -T -- "$stage" "$output"
log "发布目录已生成：$output"
printf '%s\n' "$output"
