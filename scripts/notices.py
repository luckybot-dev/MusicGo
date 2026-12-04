#!/usr/bin/env python3
"""生成 third_party/：实际编进服务端、MCP 和网页的依赖，以及它们的许可全文。

用法：make notices（依赖变化后运行）。需要 Go，以及已安装依赖的 web/node_modules。
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "third_party"
LICENSE_FILE = re.compile(r"^(LICEN[SC]E|COPYING|NOTICE|PATENTS)", re.I)
# 模块里没有许可文件、但源文件头部写明许可的，用这里的全文。
FALLBACK = {"github.com/yanmingcao/opencc-go": OUT / "Apache-2.0.txt"}


def license_texts(directory: Path) -> list[tuple[str, str]]:
    files = [f for f in sorted(directory.iterdir()) if f.is_file() and LICENSE_FILE.match(f.name) and f.suffix != ".go"]
    return [(f.name, f.read_text(encoding="utf-8", errors="replace").strip()) for f in files]


def write(name: str, title: str, parts: list[tuple[str, list[tuple[str, str]]]]) -> None:
    lines = [title, "由 scripts/notices.py 生成，请不要手改。", ""]
    lines += [f"- {what}" for what, _ in parts]
    for what, texts in parts:
        for filename, text in texts:
            lines += ["", "=" * 78, f"{what} — {filename}", "=" * 78, "", text]
    (OUT / name).write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"third_party/{name}：{len(parts)} 项")


def go_component(component: str, package: str, targets: list[str], title: str) -> None:
    modules: dict[str, tuple[str, Path]] = {}
    for target in targets:
        goos, goarch = target.split("/")
        env = {**os.environ, "CGO_ENABLED": "0", "GOOS": goos, "GOARCH": goarch}
        listed = subprocess.run(
            ["go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", package],
            cwd=ROOT / component, env=env, check=True, capture_output=True, text=True,
        ).stdout
        for line in filter(None, listed.splitlines()):
            path, version, directory = line.split("\t")
            if path.startswith("github.com/luckybot-dev/MusicGo/"):
                continue  # 仓库自己的模块
            modules[path] = (version, Path(directory))
    go = subprocess.run(["go", "env", "GOROOT", "GOVERSION"], cwd=ROOT / component, check=True, capture_output=True, text=True)
    goroot, goversion = go.stdout.split()
    go_license = next((p for p in (Path(goroot) / "LICENSE", Path("/usr/share/licenses/go/LICENSE")) if p.is_file()), None)
    if go_license is None:
        raise SystemExit("没有找到 Go 标准库的许可文件")
    parts = [(f"Go 标准库 {goversion}", [("LICENSE", go_license.read_text(encoding="utf-8").strip())])]
    for path, (version, directory) in sorted(modules.items()):
        texts = license_texts(directory)
        if not texts and path in FALLBACK:
            texts = [("Apache-2.0", FALLBACK[path].read_text(encoding="utf-8").strip())]
        if not texts:
            raise SystemExit(f"{path} {version} 没有许可文件，请人工核对后写进 FALLBACK")
        parts.append((f"{path} {version}", texts))
    write(f"{component}.txt", title, parts)


def web_component() -> None:
    modules = ROOT / "web/node_modules"
    todo = list(json.loads((ROOT / "web/package.json").read_text(encoding="utf-8"))["dependencies"])
    found: dict[str, tuple[str, list[tuple[str, str]]]] = {}
    while todo:
        name = todo.pop()
        if name in found:
            continue
        package = json.loads((modules / name / "package.json").read_text(encoding="utf-8"))
        texts = license_texts(modules / name)
        if not texts:
            raise SystemExit(f"{name} 没有许可文件，请人工核对")
        found[name] = (f"{name} {package['version']}（{package.get('license', '未注明')}）", texts)
        todo += list(package.get("dependencies", {}))
    write("web.txt", "MusicGo 网页包含的第三方代码", [found[name] for name in sorted(found)])


def main() -> None:
    OUT.mkdir(exist_ok=True)
    go_component("server", "./cmd/musicgo", ["linux/amd64", "linux/arm64"], "MusicGo 服务端包含的第三方代码")
    go_component("mcp", "./cmd/musicgo-mcp", ["linux/amd64", "darwin/arm64", "windows/amd64"], "MusicGo MCP 包含的第三方代码")
    web_component()


if __name__ == "__main__":
    main()
