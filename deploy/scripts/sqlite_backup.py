#!/usr/bin/env python3
"""使用 SQLite Online Backup API 创建一致、完整、已校验的单文件备份。"""
from __future__ import annotations

import argparse
import hashlib
import os
from pathlib import Path
import sqlite3
import sys
import tempfile
from urllib.parse import quote


def fsync_dir(path: Path) -> None:
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def connect_readonly(path: Path) -> sqlite3.Connection:
    uri = "file:" + quote(str(path), safe="/") + "?mode=ro"
    connection = sqlite3.connect(uri, uri=True, timeout=10, isolation_level=None)
    connection.execute("PRAGMA busy_timeout=10000")
    connection.execute("PRAGMA query_only=ON")
    return connection


def check_integrity(connection: sqlite3.Connection) -> None:
    rows = connection.execute("PRAGMA integrity_check").fetchall()
    if rows != [("ok",)]:
        raise RuntimeError(f"SQLite integrity_check 失败：{rows!r}")


def link_new_file(source: Path, destination: Path) -> None:
    """同文件系统原子创建，不覆盖已有文件。"""
    try:
        os.link(source, destination)
    except FileExistsError as exc:
        raise RuntimeError(f"目标已存在：{destination}") from exc
    source.unlink()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--db", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    db = args.db.absolute()
    output = args.output.absolute()
    if db.is_symlink() or not db.is_file():
        raise RuntimeError(f"数据库不是普通文件：{db}")
    if output.exists() or Path(str(output) + ".sha256").exists():
        raise RuntimeError(f"备份目标已存在：{output}")
    output.parent.mkdir(parents=True, exist_ok=True)

    descriptor, temp_name = tempfile.mkstemp(prefix=".musicgo-backup-", dir=output.parent)
    os.close(descriptor)
    temp = Path(temp_name)
    source = destination = None
    output_created = False
    sidecar_created = False
    try:
        source = connect_readonly(db)
        destination = sqlite3.connect(temp, timeout=10, isolation_level=None)
        destination.execute("PRAGMA synchronous=FULL")
        source.backup(destination, pages=256, sleep=0.05)
        destination.execute("PRAGMA journal_mode=DELETE")
        check_integrity(destination)
        destination.close()
        destination = None
        source.close()
        source = None

        os.chmod(temp, 0o600)
        with temp.open("rb") as handle:
            os.fsync(handle.fileno())
        digest = sha256(temp)

        link_new_file(temp, output)
        output_created = True
        fsync_dir(output.parent)

        sidecar = Path(str(output) + ".sha256")
        descriptor, sidecar_temp_name = tempfile.mkstemp(prefix=".musicgo-sha256-", dir=output.parent)
        sidecar_temp = Path(sidecar_temp_name)
        try:
            with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
                handle.write(f"{digest}  {output.name}\n")
                handle.flush()
                os.fsync(handle.fileno())
            os.chmod(sidecar_temp, 0o600)
            link_new_file(sidecar_temp, sidecar)
            sidecar_created = True
            fsync_dir(output.parent)
        finally:
            sidecar_temp.unlink(missing_ok=True)
    except Exception:
        if output_created and not sidecar_created:
            output.unlink(missing_ok=True)
            Path(str(output) + ".sha256").unlink(missing_ok=True)
            fsync_dir(output.parent)
        raise
    finally:
        if destination is not None:
            destination.close()
        if source is not None:
            source.close()
        temp.unlink(missing_ok=True)

    print(f"备份完成：{output}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:
        print(f"备份失败：{exc}", file=sys.stderr)
        raise SystemExit(1)
