#!/usr/bin/env bash
# 启动一个给界面测试用的 MusicGo：全新的数据库、一个用户、一个房间、一个测试音源。
# 用法：test-server.sh <空目录> [端口]。输出进入链接；进程号在 <目录>/pid，日志在 <目录>/log。
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
mkdir -p "$1"
dir="$(cd "$1" && pwd -P)"
port="${2:-8870}"
bin="$dir/musicgo"
export MUSICGO_DB="$dir/test.db" MUSICGO_SOURCES=tone
export MUSICGO_LYRICS_NETEASE=off MUSICGO_LYRICS_LRCLIB=off MUSICGO_LYRICS_QQ=off

(cd "$root/server" && CGO_ENABLED=0 go build -o "$bin" ./cmd/musicgo)

cp -R "$root/ios/testplugin" "$dir/tone-src"
python3 - "$dir/tone-src/tone.wav" <<'PY'
import math, struct, sys, wave
rate = 22050
one = b"".join(struct.pack("<h", int(6000 * math.sin(2 * math.pi * 440 * i / rate))) for i in range(rate))
with wave.open(sys.argv[1], "wb") as w:
    w.setnchannels(1); w.setsampwidth(2); w.setframerate(rate)
    w.writeframes(one * 120)
PY
# 服务端只播放插件自己目录里的文件，所以写安装后的路径。
sed -i.bak "s#__TONE__#$dir/plugins/tone/tone.wav#" "$dir/tone-src/index.js"
rm "$dir/tone-src/index.js.bak"
"$bin" plugin install "$dir/tone-src" >&2 <<<y

token="$("$bin" admin create-user --kind human --name 小明 | grep -o 'mgt_[0-9a-f]*')"
nohup "$bin" serve --port "$port" >"$dir/log" 2>&1 </dev/null &
echo $! >"$dir/pid"
curl -fsS --retry 30 --retry-delay 1 --retry-connrefused "http://127.0.0.1:$port/v1/time" >/dev/null
room="$(MUSICGO_TOKEN="$token" "$bin" room create --name 周五音乐房 --server "http://127.0.0.1:$port" | grep -o 'r_[0-9a-f]*' | head -n 1)"
echo "http://localhost:$port/rooms/$room#token=$token"
