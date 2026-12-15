#!/usr/bin/env python3
"""Age and open-file checks for unpinned toolchain cache installs.

``probe`` and ``delete`` run on the burst host. ``select`` runs on the caller
against the probe's records. A directory is eligible only when it is older
than the minimum age and no other process has it open: current directory, a
file descriptor, or a mapped file. That is the question lsof or fuser answer;
this check reads /proc so it does not depend on either command.
"""
from __future__ import annotations

import argparse
import base64
import os
from pathlib import Path
import re
import shutil
import stat
import sys

TOOLS = ("yosys", "mistral", "nextpnr", "verilator", "openfpgaloader")
KEY = re.compile(r"[0-9a-f]{64}")
RELATIVE = re.compile(
    r"tools/(?:yosys|mistral|nextpnr|verilator|openfpgaloader)/[0-9a-f]{64}")
def cache_root() -> Path:
    return Path.home() / "fes-toolchain-cache"


def newest_mtime(root: Path) -> float | None:
    """Newest mtime under root. Symlinks are not followed. None if a stat fails."""
    latest: float | None = None
    pending = [root]
    while pending:
        current = pending.pop()
        try:
            info = current.lstat()
        except OSError:
            return None
        latest = info.st_mtime if latest is None else max(latest, info.st_mtime)
        if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
            continue
        try:
            pending.extend(current.iterdir())
        except OSError:
            return None
    return latest


def _under(target: str, root: str) -> bool:
    if target.endswith(" (deleted)"):
        target = target[: -len(" (deleted)")]
    if not target.startswith("/"):
        return False
    try:
        target = os.path.realpath(target)
    except OSError:
        return False
    return target == root or target.startswith(root + os.sep)


def path_in_use(root: Path) -> bool | None:
    """True when another process has root open. None if /proc cannot be listed.

    The calling process is ignored: the probe lists the tree itself.
    """
    try:
        resolved = os.path.realpath(root)
    except OSError:
        return None
    try:
        entries = [entry for entry in os.listdir("/proc") if entry.isdigit()]
    except OSError:
        return None
    me = str(os.getpid())
    for pid in entries:
        if pid == me:
            continue
        base = Path("/proc") / pid
        for name in ("cwd", "exe", "root"):
            try:
                link = os.readlink(base / name)
            except OSError:
                continue
            if _under(link, resolved):
                return True
        fd_dir = base / "fd"
        try:
            fds = list(fd_dir.iterdir())
        except OSError:
            fds = []
        for fd in fds:
            try:
                link = os.readlink(fd)
            except OSError:
                continue
            if _under(link, resolved):
                return True
        try:
            maps = (base / "maps").read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        for line in maps.splitlines():
            parts = line.split()
            if len(parts) >= 6 and _under(parts[-1], resolved):
                return True
    return False


def parse_records(text: str) -> dict[str, tuple[float | None, bool | None]]:
    """Parse probe lines ``relative<TAB>mtime<TAB>busy``.

    A missing busy column is unknown (not safe to delete). ``busy`` is 0 or 1.
    """
    records: dict[str, tuple[float | None, bool | None]] = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        parts = line.split("\t")
        relative = parts[0].strip()
        if not relative:
            continue
        mtime: float | None = None
        busy: bool | None = None
        if len(parts) >= 2 and parts[1].strip():
            try:
                mtime = float(parts[1])
            except ValueError:
                mtime = None
        if len(parts) >= 3 and parts[2].strip() in {"0", "1"}:
            busy = parts[2].strip() == "1"
        records[relative] = (mtime, busy)
    return records


def select_prunable(candidates: list[str], records: dict[str, tuple[float | None, bool | None]],
                    *, now: float, min_age_days: float) -> tuple[list[str], list[tuple[str, str]]]:
    """Return paths older than min_age_days that are not in use, and the rest with reasons."""
    if min_age_days < 0:
        raise ValueError("min age must be non-negative")
    horizon = min_age_days * 86400
    delete: list[str] = []
    kept: list[tuple[str, str]] = []
    for relative in candidates:
        record = records.get(relative)
        if record is None:
            kept.append((relative, "not in the remote probe"))
            continue
        mtime, busy = record
        if busy is None:
            kept.append((relative, "open state unknown"))
            continue
        if busy:
            kept.append((relative, "in use"))
            continue
        if mtime is None:
            kept.append((relative, "age unknown"))
            continue
        age = now - mtime
        if age <= horizon:
            kept.append((relative, f"{age / 86400:.1f} days old (min age {min_age_days:g})"))
            continue
        delete.append(relative)
    return delete, kept


def _writable(path: Path) -> None:
    for current, directories, _files in os.walk(path, followlinks=False):
        os.chmod(current, 0o700)
        for name in directories:
            child = Path(current) / name
            if not child.is_symlink():
                os.chmod(child, 0o700)


def probe() -> int:
    tools = cache_root() / "tools"
    try:
        if tools.is_symlink() or not tools.is_dir():
            return 0
    except OSError as error:
        print(f"cache-prune: {error}", file=sys.stderr)
        return 1
    for tool in TOOLS:
        parent = tools / tool
        try:
            if parent.is_symlink() or not parent.is_dir():
                continue
            names = sorted(child.name for child in parent.iterdir())
        except OSError as error:
            print(f"cache-prune: {error}", file=sys.stderr)
            return 1
        for name in names:
            if KEY.fullmatch(name) is None:
                continue
            path = parent / name
            try:
                if path.is_symlink() or not path.is_dir():
                    continue
            except OSError as error:
                print(f"cache-prune: {error}", file=sys.stderr)
                return 1
            busy = path_in_use(path)
            if busy is None:
                print(f"cache-prune: cannot tell whether {path} is in use; refusing to prune",
                      file=sys.stderr)
                return 1
            mtime = newest_mtime(path)
            stamp = "" if mtime is None else f"{mtime:.6f}"
            print(f"tools/{tool}/{name}\t{stamp}\t{1 if busy else 0}")
    return 0


def _select_main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(prog="cache_prune_probe.py select")
    parser.add_argument("--min-age-days", type=float, required=True)
    parser.add_argument("--now", type=float, required=True)
    parser.add_argument("--records", type=Path, required=True)
    parser.add_argument("--candidates", type=Path, required=True)
    args = parser.parse_args(argv)
    if args.min_age_days < 0:
        print("cache-prune: min age must be non-negative", file=sys.stderr)
        return 2
    candidates = [line.strip() for line in args.candidates.read_text(encoding="utf-8").splitlines()
                  if line.strip()]
    records = parse_records(args.records.read_text(encoding="utf-8"))
    delete, kept = select_prunable(candidates, records, now=args.now, min_age_days=args.min_age_days)
    for relative, reason in kept:
        print(f"kept: {relative}: {reason}", file=sys.stderr)
    for relative in delete:
        print(relative)
    return 0


def _paths_to_delete() -> list[str]:
    raw = os.environ.get("FES_PRUNE_PATHS", "")
    if not raw:
        return []
    try:
        text = base64.b64decode(raw).decode("utf-8")
    except (ValueError, UnicodeDecodeError) as error:
        print(f"cache-prune: path list: {error}", file=sys.stderr)
        raise SystemExit(1) from error
    return [line.strip() for line in text.splitlines() if line.strip()]


def delete_paths(paths: list[str], *, min_age_days: float, now: float) -> int:
    root = cache_root()
    for rel in paths:
        if RELATIVE.fullmatch(rel) is None or rel.startswith("/") or ".." in rel.split("/"):
            print("refusing unexpected prune path: " + rel, file=sys.stderr)
            return 1
        path = root / rel
        try:
            if path.is_symlink():
                print("refusing to prune a symlink: " + rel, file=sys.stderr)
                return 1
            if not path.is_dir():
                continue
        except OSError as error:
            print(f"kept: {rel}: {error}")
            continue
        real_root = os.path.realpath(root)
        real_path = os.path.realpath(path)
        if os.path.commonpath((real_root, real_path)) != real_root:
            print("refusing path outside the toolchain cache: " + rel, file=sys.stderr)
            return 1
        busy = path_in_use(path)
        if busy is None:
            print(f"kept: {rel}: open state unknown")
            continue
        if busy:
            print(f"kept: {rel}: in use")
            continue
        mtime = newest_mtime(path)
        if mtime is None or (now - mtime) <= min_age_days * 86400:
            print(f"kept: {rel}: not older than {min_age_days:g} days")
            continue
        _writable(path)
        shutil.rmtree(path)
        print("removed: " + rel)
    return 0


def main(argv: list[str] | None = None) -> int:
    args = list(sys.argv[1:] if argv is None else argv)
    if not args or args[0] == "probe":
        return probe()
    if args[0] == "select":
        return _select_main(args[1:])
    if args[0] == "delete":
        if len(args) != 3:
            print("cache-prune: delete needs <min-age-days> <now>", file=sys.stderr)
            return 2
        try:
            min_age = float(args[1])
            now = float(args[2])
        except ValueError:
            print("cache-prune: delete ages must be numbers", file=sys.stderr)
            return 2
        if min_age < 0:
            print("cache-prune: min age must be non-negative", file=sys.stderr)
            return 2
        return delete_paths(_paths_to_delete(), min_age_days=min_age, now=now)
    print(f"cache-prune: unknown mode {args[0]!r}", file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
