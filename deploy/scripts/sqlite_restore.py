#!/usr/bin/env python3
"""校验、暂存、原子替换和回滚 SQLite 单文件备份。"""
from __future__ import annotations

import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import sqlite3
import sys
import tempfile
from urllib.parse import quote

SIDECAR_RE = re.compile(r"^([0-9a-f]{64}) [ *](.+)$")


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


def ownership(path: Path) -> tuple[int, int]:
    info = path.stat(follow_symlinks=False)
    return info.st_uid, info.st_gid


def apply_ownership(path: Path, owner: tuple[int, int]) -> None:
    if ownership(path) != owner:
        os.chown(path, owner[0], owner[1], follow_symlinks=False)


def verify_backup(backup: Path) -> None:
    if backup.is_symlink() or not backup.is_file():
        raise RuntimeError(f"备份不是普通文件：{backup}")
    sidecar = Path(str(backup) + ".sha256")
    if sidecar.is_symlink() or not sidecar.is_file():
        raise RuntimeError(f"缺少普通文件校验文件：{sidecar}")
    lines = [line for line in sidecar.read_text(encoding="utf-8").splitlines() if line.strip()]
    if len(lines) != 1:
        raise RuntimeError("校验文件必须只有一行")
    match = SIDECAR_RE.fullmatch(lines[0])
    if not match:
        raise RuntimeError("校验文件格式错误")
    expected, name = match.groups()
    if name != backup.name:
        raise RuntimeError(f"校验文件中的文件名不匹配：{name} != {backup.name}")
    actual = sha256(backup)
    if actual != expected:
        raise RuntimeError("备份 SHA-256 校验失败")


def prepare(args: argparse.Namespace) -> str:
    backup = args.backup.absolute()
    db = args.db.absolute()
    verify_backup(backup)
    if db.is_symlink():
        raise RuntimeError(f"数据库不能是符号链接：{db}")
    db.parent.mkdir(parents=True, exist_ok=True)

    source = connect_readonly(backup)
    descriptor, temp_name = tempfile.mkstemp(prefix=".musicgo-restore-", dir=db.parent)
    os.close(descriptor)
    stage = Path(temp_name)
    destination = None
    try:
        check_integrity(source)
        destination = sqlite3.connect(stage, timeout=10, isolation_level=None)
        destination.execute("PRAGMA synchronous=FULL")
        source.backup(destination, pages=256, sleep=0.05)
        destination.execute("PRAGMA journal_mode=DELETE")
        check_integrity(destination)
        destination.close()
        destination = None
        source.close()
        source = None
        os.chmod(stage, 0o600)
        with stage.open("rb") as handle:
            os.fsync(handle.fileno())
        fsync_dir(db.parent)
    except Exception:
        stage.unlink(missing_ok=True)
        raise
    finally:
        if destination is not None:
            destination.close()
        if source is not None:
            source.close()
    return str(stage)


def commit(args: argparse.Namespace) -> str:
    stage = args.stage.absolute()
    db = args.db.absolute()
    rollback_dir = args.rollback_dir.absolute()
    if stage.is_symlink() or not stage.is_file():
        raise RuntimeError(f"暂存数据库不存在：{stage}")
    if stage.parent != db.parent:
        raise RuntimeError("暂存数据库必须与目标数据库位于同一目录")
    if db.is_symlink():
        raise RuntimeError(f"数据库不能是符号链接：{db}")
    # 替换会改变 inode，必须显式继承属主：优先原数据库，新服务器则继承数据目录。
    owner = ownership(db if db.exists() else db.parent)
    if rollback_dir.exists():
        raise RuntimeError(f"回滚目录已存在：{rollback_dir}")
    rollback_dir.mkdir(mode=0o700)

    moved: list[Path] = []
    installed = False
    try:
        for name in (db.name, db.name + "-wal", db.name + "-shm"):
            old = db.parent / name
            if old.exists() or old.is_symlink():
                saved = rollback_dir / name
                os.replace(old, saved)
                moved.append(saved)
        os.replace(stage, db)
        installed = True
        os.chmod(db, 0o600)
        apply_ownership(db, owner)
        with db.open("rb") as handle:
            os.fsync(handle.fileno())
        fsync_dir(db.parent)
        fsync_dir(rollback_dir)
    except Exception:
        if installed:
            db.unlink(missing_ok=True)
            for name in (db.name + "-wal", db.name + "-shm"):
                (db.parent / name).unlink(missing_ok=True)
        for saved in reversed(moved):
            os.replace(saved, db.parent / saved.name)
        fsync_dir(db.parent)
        rollback_dir.rmdir()
        raise
    return str(rollback_dir)


def rollback(args: argparse.Namespace) -> None:
    db = args.db.absolute()
    rollback_dir = args.rollback_dir.absolute()
    if rollback_dir.is_symlink() or not rollback_dir.is_dir():
        raise RuntimeError(f"回滚目录不存在或为符号链接：{rollback_dir}")
    allowed = {db.name, db.name + "-wal", db.name + "-shm"}
    saved_files = list(rollback_dir.iterdir())
    for saved in saved_files:
        if saved.name not in allowed or saved.is_symlink() or not saved.is_file():
            raise RuntimeError(f"回滚目录含未知或非普通文件：{saved}")
    for name in (db.name, db.name + "-wal", db.name + "-shm"):
        (db.parent / name).unlink(missing_ok=True)
    for saved in saved_files:
        os.replace(saved, db.parent / saved.name)
    fsync_dir(db.parent)
    rollback_dir.rmdir()


def cleanup(args: argparse.Namespace) -> None:
    rollback_dir = args.rollback_dir.absolute()
    if not rollback_dir.is_dir():
        raise RuntimeError(f"回滚目录不存在：{rollback_dir}")
    shutil.rmtree(rollback_dir)
    fsync_dir(rollback_dir.parent)


def main() -> int:
    parser = argparse.ArgumentParser()
    subparsers = parser.add_subparsers(dest="command", required=True)

    prepare_parser = subparsers.add_parser("prepare")
    prepare_parser.add_argument("--backup", required=True, type=Path)
    prepare_parser.add_argument("--db", required=True, type=Path)
    prepare_parser.set_defaults(func=prepare)

    commit_parser = subparsers.add_parser("commit")
    commit_parser.add_argument("--stage", required=True, type=Path)
    commit_parser.add_argument("--db", required=True, type=Path)
    commit_parser.add_argument("--rollback-dir", required=True, type=Path)
    commit_parser.set_defaults(func=commit)

    rollback_parser = subparsers.add_parser("rollback")
    rollback_parser.add_argument("--db", required=True, type=Path)
    rollback_parser.add_argument("--rollback-dir", required=True, type=Path)
    rollback_parser.set_defaults(func=rollback)

    cleanup_parser = subparsers.add_parser("cleanup")
    cleanup_parser.add_argument("--rollback-dir", required=True, type=Path)
    cleanup_parser.set_defaults(func=cleanup)

    args = parser.parse_args()
    result = args.func(args)
    if isinstance(result, str):
        print(result)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:
        print(f"恢复操作失败：{exc}", file=sys.stderr)
        raise SystemExit(1)
