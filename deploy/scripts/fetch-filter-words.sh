#!/usr/bin/env bash
# MusicGo 外部内容拦截词表下载与校验脚本
# 说明：来源地址、固定提交（40 位 SHA）与文件名均由管理员在仓库外的配置文件中填写，
#       本脚本与仓库不内置任何词表地址、文件清单或词条内容，也不向终端打印词表正文。
set -euo pipefail

usage() {
  cat <<'EOF'
用法：
  fetch-filter-words.sh --config /path/to/filter-words.conf [--check-only]

配置文件（shell 键值，见 deploy/config/filter-words.conf.example）需定义：
  SOURCE_BASE_URL  远端基础地址（不含尾部斜杠），支持占位 {commit} 与 {file}
                   例如：https://example.invalid/org/repo/raw/{commit}/{file}
  SOURCE_COMMIT    固定的 40 位十六进制提交哈希（禁止浮动分支名）
  TARGET_DIR       服务端外部词表目录（不得位于 git 仓库内）
  FILES            待下载文件数组，每项为 "远端路径" 或 "远端路径:sha256"
EOF
}

CONFIG_FILE="${MUSICGO_FILTER_FETCH_CONFIG:-}"
CHECK_ONLY=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --config)
      CONFIG_FILE="${2:-}"
      shift 2
      ;;
    --check-only)
      CHECK_ONLY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "未知参数: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ -z "${CONFIG_FILE}" || ! -r "${CONFIG_FILE}" ]]; then
  echo "错误：请通过 --config 或 MUSICGO_FILTER_FETCH_CONFIG 指定可读配置文件" >&2
  exit 1
fi

SOURCE_BASE_URL=""
SOURCE_COMMIT=""
TARGET_DIR=""
FILES=()

# shellcheck disable=SC1090
source "${CONFIG_FILE}"

if [[ -z "${SOURCE_BASE_URL}" ]]; then
  echo "错误：配置缺少 SOURCE_BASE_URL" >&2
  exit 1
fi
if [[ ! "${SOURCE_COMMIT}" =~ ^[0-9a-fA-F]{40}$ ]]; then
  echo "错误：SOURCE_COMMIT 必须为固定的 40 位十六进制提交哈希" >&2
  exit 1
fi
if [[ -z "${TARGET_DIR}" ]]; then
  echo "错误：配置缺少 TARGET_DIR" >&2
  exit 1
fi
if [[ ${#FILES[@]} -eq 0 ]]; then
  echo "错误：配置缺少 FILES 文件清单" >&2
  exit 1
fi

# 防止误把词表下载到 git 仓库内部（沿父目录向上找到最近已存在目录检查）
check_dir="${TARGET_DIR}"
while [[ ! -d "${check_dir}" && "${check_dir}" != "/" && "${check_dir}" != "." ]]; do
  check_dir="$(dirname "${check_dir}")"
done
if [[ -d "${check_dir}" ]] && git -C "${check_dir}" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "错误：TARGET_DIR 不得位于 git 仓库工作区内（${TARGET_DIR}）" >&2
  exit 1
fi

if [[ "${CHECK_ONLY}" -eq 1 ]]; then
  echo "配置校验通过：commit=${SOURCE_COMMIT:0:12} files=${#FILES[@]} target=${TARGET_DIR}"
  exit 0
fi

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

downloaded=0
total_lines=0

for entry in "${FILES[@]}"; do
  rel_path="${entry%%:*}"
  expected_sha=""
  if [[ "${entry}" == *:* ]]; then
    expected_sha="${entry##*:}"
  fi
  if [[ -z "${rel_path}" || "${rel_path}" == /* || "${rel_path}" == *..* ]]; then
    echo "错误：非法文件条目" >&2
    exit 1
  fi

  url="${SOURCE_BASE_URL//\{commit\}/${SOURCE_COMMIT}}"
  url="${url//\{file\}/${rel_path}}"

  base_name="$(basename "${rel_path}")"
  if [[ "${base_name,,}" != *.txt ]]; then
    base_name="${base_name}.txt"
  fi
  dest="${tmp_dir}/${base_name}"
  if [[ -e "${dest}" ]]; then
    dest="${tmp_dir}/$(printf '%03d_%s' "${downloaded}" "${base_name}")"
  fi

  curl -fsSL --proto '=https' --max-time 30 -o "${dest}" "${url}"

  if [[ -n "${expected_sha}" ]]; then
    if [[ ! "${expected_sha}" =~ ^[0-9a-fA-F]{64}$ ]]; then
      echo "错误：配置中的 SHA-256 摘要格式无效" >&2
      exit 1
    fi
    actual_sha="$(sha256sum "${dest}" | awk '{print $1}')"
    if [[ "${actual_sha,,}" != "${expected_sha,,}" ]]; then
      echo "错误：下载文件校验失败（SHA-256 不匹配）" >&2
      exit 1
    fi
  fi

  # 仅校验非空与行数，绝不向终端打印任何词条内容
  lines="$(grep -cve '^[[:space:]]*$' "${dest}" || true)"
  if [[ "${lines}" -le 0 ]]; then
    echo "错误：下载文件无有效词条" >&2
    exit 1
  fi
  chmod 0640 "${dest}"
  downloaded=$((downloaded + 1))
  total_lines=$((total_lines + lines))
done

mkdir -p "${TARGET_DIR}"
chmod 0750 "${TARGET_DIR}"
rm -f "${TARGET_DIR}"/*.txt
mv "${tmp_dir}"/*.txt "${TARGET_DIR}/"

echo "词表下载与校验完成：files=${downloaded} non_empty_lines=${total_lines} commit=${SOURCE_COMMIT:0:12}"
