#!/usr/bin/env python3
"""生成并校验发布目录清单，拒绝符号链接、越界路径和未清单文件。"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import sys

MANIFEST_NAME = "SHA256SUMS"
SAFE_ID = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")
MANIFEST_LINE = re.compile(r"^([0-9a-f]{64})  (\./.+)$")


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def release_files(root: Path) -> list[Path]:
    files: list[Path] = []
    for directory, dirnames, filenames in os.walk(root, followlinks=False):
        directory_path = Path(directory)
        for name in list(dirnames):
            candidate = directory_path / name
            if candidate.is_symlink():
                raise RuntimeError(f"发布目录不能含符号链接：{candidate}")
        for name in filenames:
            candidate = directory_path / name
            if candidate.is_symlink():
                raise RuntimeError(f"发布目录不能含符号链接：{candidate}")
            if name == MANIFEST_NAME and candidate.parent == root:
                continue
            if not candidate.is_file():
                raise RuntimeError(f"发布目录含非普通文件：{candidate}")
            files.append(candidate)
    return sorted(files, key=lambda path: path.relative_to(root).as_posix())


def validate_metadata(root: Path) -> None:
    metadata_path = root / "release.json"
    if not metadata_path.is_file():
        raise RuntimeError("缺少 release.json")
    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
    if metadata.get("format") != 1:
        raise RuntimeError("release.json format 必须为 1")
    version = metadata.get("version")
    if not isinstance(version, str) or not SAFE_ID.fullmatch(version):
        raise RuntimeError("release.json version 非法")
    if metadata.get("cgo_enabled") is not False:
        raise RuntimeError("release.json cgo_enabled 必须为 false")
    for key in ("goos", "goarch", "source_commit", "built_at"):
        if not isinstance(metadata.get(key), str) or not metadata[key]:
            raise RuntimeError(f"release.json 缺少 {key}")
    if not re.fullmatch(r"[0-9a-f]{7,64}", metadata["source_commit"]):
        raise RuntimeError("release.json source_commit 非法")


def write_manifest(root: Path) -> None:
    if root.is_symlink() or not root.is_dir():
        raise RuntimeError(f"发布目录不存在或为符号链接：{root}")
    validate_metadata(root)
    lines = []
    for path in release_files(root):
        relative = "./" + path.relative_to(root).as_posix()
        if "\n" in relative or "\\" in relative or "\r" in relative:
            raise RuntimeError(f"文件名不能含换行或反斜杠：{relative}")
        lines.append(f"{sha256(path)}  {relative}\n")
    manifest = root / MANIFEST_NAME
    temporary = root / (MANIFEST_NAME + ".tmp")
    temporary.write_text("".join(lines), encoding="utf-8")
    os.chmod(temporary, 0o644)
    os.replace(temporary, manifest)


def verify(root: Path) -> None:
    if root.is_symlink() or not root.is_dir():
        raise RuntimeError(f"发布目录不存在或为符号链接：{root}")
    validate_metadata(root)
    manifest = root / MANIFEST_NAME
    if not manifest.is_file():
        raise RuntimeError("缺少 SHA256SUMS")

    expected: dict[str, str] = {}
    for line in manifest.read_text(encoding="utf-8").splitlines():
        match = MANIFEST_LINE.fullmatch(line)
        if not match:
            raise RuntimeError(f"清单格式错误：{line!r}")
        digest, relative = match.groups()
        if relative in expected:
            raise RuntimeError(f"清单路径重复：{relative}")
        expected[relative] = digest

    required = {"./bin/musicgo", "./web/dist/index.html", "./release.json"}
    missing = required - expected.keys()
    if missing:
        raise RuntimeError(f"清单缺少必要文件：{sorted(missing)}")

    actual: dict[str, str] = {}
    for path in release_files(root):
        relative = "./" + path.relative_to(root).as_posix()
        actual[relative] = sha256(path)
    if set(actual) != set(expected):
        unlisted = sorted(set(actual) - set(expected))
        absent = sorted(set(expected) - set(actual))
        raise RuntimeError(f"清单与文件集合不一致；未清单={unlisted}；缺失={absent}")
    for relative, digest in expected.items():
        if actual[relative] != digest:
            raise RuntimeError(f"SHA-256 校验失败：{relative}")
    binary = root / "bin/musicgo"
    if not os.access(binary, os.X_OK):
        raise RuntimeError("bin/musicgo 不可执行")


def main() -> int:
    parser = argparse.ArgumentParser()
    subparsers = parser.add_subparsers(dest="command", required=True)
    for command in ("manifest", "verify"):
        subparser = subparsers.add_parser(command)
        subparser.add_argument("directory", type=Path)
        subparser.set_defaults(command=command)
    args = parser.parse_args()
    root = args.directory.absolute()
    if args.command == "manifest":
        write_manifest(root)
    else:
        verify(root)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:
        print(f"发布目录校验失败：{exc}", file=sys.stderr)
        raise SystemExit(1)
