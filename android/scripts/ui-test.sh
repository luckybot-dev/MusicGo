#!/usr/bin/env bash
# 在已连接的模拟器上跑界面测试。用法：ui-test.sh [截图目录]
# 需要 Go（启动测试服务端）和 adb。模拟器里的 10.0.2.2 就是本机。
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
shots="${1:-$root/android/app/build/ui-test}"
rm -rf "$shots"
work="$(mktemp -d)"
package=dev.luckybot.musicgo

link="$("$root/ios/scripts/test-server.sh" "$work" | tail -n 1)"
trap 'kill "$(cat "$work/pid")"; mkdir -p "$shots"; adb pull /sdcard/Download/musicgo-shots/. "$shots" >/dev/null 2>&1 || true; cp "$work/log" "$shots/server.log"; rm -rf "$work"' EXIT

cd "$root/android"
./gradlew --console=plain -q :app:assembleDebug :app:assembleDebugAndroidTest
adb install -r -t app/build/outputs/apk/debug/app-debug.apk
adb install -r -t app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
adb shell pm clear "$package" >/dev/null
# 慢的模拟器上系统应用会弹「没有响应」，挡住界面。
adb shell settings put global hide_error_dialogs 1
adb shell rm -rf /sdcard/Download/musicgo-shots

# am instrument 失败时也返回 0，要看输出。链接里有 # 和 &，要再加一层引号。
output="$(adb shell "am instrument -w -e link '${link/localhost/10.0.2.2}' $package.test/androidx.test.runner.AndroidJUnitRunner")"
echo "$output"
grep -q '^OK (' <<<"$output"
