"""OWNER-file expiry and protect-path helpers for Quartus and Verilator runs.

A finished run directory may carry an ``OWNER`` file. ``expires:`` is the
machine-readable release date: an ISO calendar date (kept through that UTC
day) or an ISO datetime. ``when:`` is free text and is not an expiry.
"""
from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import os
from pathlib import Path
import stat

OWNER_NAME = "OWNER"
# Unowned finished runs expire after this many hours unless a host overrides it.
DEFAULT_UNOWNED_MAX_AGE_HOURS = 6
# OWNER files with no expires: still expire after this many hours.
DEFAULT_OWNER_MAX_AGE_HOURS = 7 * 24
PROTECT_FILE_LIMIT = 1_000_000
PROTECT_ENV = "FES_RUN_PRUNE_PROTECT"


@dataclass(frozen=True)
class OwnerRecord:
    """Parsed OWNER file. ``expires_at`` is None when the field is missing or bad."""

    fields: dict[str, str]
    expires_at: float | None
    expires_raw: str | None
    invalid_expires: bool
    missing_expiry: bool


@dataclass(frozen=True)
class OwnerDecision:
    keep: bool
    reason: str
    missing_expiry: bool


def parse_expires(value: str) -> float | None:
    """Return the Unix time when ``expires`` stops protecting the folder.

    A calendar date is kept through that UTC day. A datetime is kept until
    that instant. Naive datetimes are UTC.
    """
    text = value.strip()
    if not text:
        return None
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        if len(text) == 10 and text[4] == "-" and text[7] == "-":
            day = datetime.strptime(text, "%Y-%m-%d").replace(tzinfo=timezone.utc)
            return (day + timedelta(days=1)).timestamp()
        parsed = datetime.fromisoformat(text)
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return parsed.timestamp()


def parse_owner_text(text: str) -> OwnerRecord:
    fields: dict[str, str] = {}
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or ":" not in line:
            continue
        key, value = line.split(":", 1)
        key = key.strip().lower()
        if key:
            fields[key] = value.strip()
    expires_raw = fields.get("expires")
    expires_at = parse_expires(expires_raw) if expires_raw else None
    invalid = bool(expires_raw) and expires_at is None
    missing = expires_at is None
    return OwnerRecord(fields, expires_at, expires_raw, invalid, missing)


def read_owner(directory: Path) -> OwnerRecord | None | str:
    """Parse ``directory/OWNER``.

    None means there is no OWNER file. A string is a skip reason: the file
    exists but cannot be trusted (symlink, unreadable, not a regular file).
    """
    path = directory / OWNER_NAME
    try:
        info = path.lstat()
    except FileNotFoundError:
        return None
    except OSError as error:
        return f"OWNER unreadable: {error}"
    if stat.S_ISLNK(info.st_mode) or not stat.S_ISREG(info.st_mode):
        return "OWNER is not a regular file"
    try:
        text = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as error:
        return f"OWNER unreadable: {error}"
    return parse_owner_text(text)


def owner_decision(record: OwnerRecord, *, finished_at: float, now: float,
                   owner_max_age: float | None) -> OwnerDecision:
    """Whether an OWNER-marked finished run is still inside its keep window."""
    if record.expires_at is not None:
        if now < record.expires_at:
            return OwnerDecision(True, "OWNER expires in the future", False)
        return OwnerDecision(False, "OWNER expires has passed", False)
    if owner_max_age is None:
        return OwnerDecision(True, "OWNER has no expires; age cap disabled", True)
    if now - finished_at <= owner_max_age:
        reason = ("OWNER expires is invalid; default owner age still holds"
                  if record.invalid_expires else
                  "OWNER has no expires; default owner age still holds")
        return OwnerDecision(True, reason, True)
    reason = ("OWNER expires is invalid and default owner age has passed"
              if record.invalid_expires else
              "OWNER has no expires and default owner age has passed")
    return OwnerDecision(False, reason, True)


def tree_bytes(root: Path) -> int:
    """Allocated size of a tree, without following symlinks."""
    total = 0
    pending = [root]
    while pending:
        current = pending.pop()
        try:
            info = current.lstat()
        except OSError:
            continue
        total += info.st_size
        if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
            continue
        try:
            pending.extend(current.iterdir())
        except OSError:
            continue
    return total


def format_bytes(count: int) -> str:
    value = float(count)
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if value < 1024 or unit == "TiB":
            if unit == "B":
                return f"{int(value)} {unit}"
            return f"{value:.1f} {unit}"
        value /= 1024
    return f"{count} B"


def process_open_paths(pid: int) -> list[Path]:
    """Readable open-file targets of one process. Unreadable fds are skipped."""
    found: list[Path] = []
    try:
        entries = list(Path(f"/proc/{pid}/fd").iterdir())
    except OSError:
        return found
    for entry in entries:
        try:
            target = os.readlink(entry)
        except OSError:
            continue
        if target.endswith(" (deleted)"):
            target = target[: -len(" (deleted)")]
        if target.startswith("/"):
            found.append(Path(target))
    return found


def protect_roots_from_env(extra: tuple[Path, ...] = ()) -> tuple[Path, ...]:
    roots = list(extra)
    raw = os.environ.get(PROTECT_ENV, "")
    for item in raw.split(":"):
        text = item.strip()
        if text:
            roots.append(Path(text))
    return tuple(roots)


def default_protect_roots(runs_root: Path) -> tuple[Path, ...]:
    parent = runs_root.parent
    return (parent / "retained", parent / "baseline")


def _iter_protect_files(root: Path):
    try:
        info = root.lstat()
    except OSError:
        return
    if stat.S_ISLNK(info.st_mode):
        return
    if stat.S_ISREG(info.st_mode):
        yield root
        return
    if not stat.S_ISDIR(info.st_mode):
        return
    pending = [root]
    while pending:
        current = pending.pop()
        try:
            children = list(current.iterdir())
        except OSError:
            continue
        for child in children:
            try:
                child_info = child.lstat()
            except OSError:
                continue
            if stat.S_ISLNK(child_info.st_mode):
                continue
            if stat.S_ISDIR(child_info.st_mode):
                pending.append(child)
            elif stat.S_ISREG(child_info.st_mode):
                yield child


def referenced_runs(runs_root: Path, run_dirs: list[Path],
                    protect_roots: tuple[Path, ...]) -> tuple[set[Path], str | None]:
    """Runs named by retained or baseline records.

    The second value is a fail-closed reason when a protect root exists but
    cannot be scanned. Missing protect roots are ignored.
    """
    if not run_dirs:
        return set(), None
    by_name = {path.name: path for path in run_dirs}
    resolved_root = runs_root.resolve()
    needles = []
    for path in run_dirs:
        needles.append((str(path), path))
        try:
            needles.append((str(path.resolve()), path))
        except OSError:
            pass
        needles.append((f"/runs/{path.name}", path))
    found: set[Path] = set()
    for root in protect_roots:
        try:
            info = root.lstat()
        except FileNotFoundError:
            continue
        except OSError as error:
            return set(), f"protect path unreadable: {root}: {error}"
        if stat.S_ISLNK(info.st_mode):
            try:
                target = root.resolve()
            except OSError as error:
                return set(), f"protect path unreadable: {root}: {error}"
            for path in run_dirs:
                try:
                    resolved = path.resolve()
                except OSError:
                    return set(), f"run path unreadable: {path}"
                if resolved == target or resolved in target.parents or target in resolved.parents:
                    found.add(path)
            continue
        try:
            resolved_protect = root.resolve()
        except OSError as error:
            return set(), f"protect path unreadable: {root}: {error}"
        if resolved_protect == resolved_root or resolved_root in resolved_protect.parents:
            for path in run_dirs:
                try:
                    resolved = path.resolve()
                except OSError:
                    return set(), f"run path unreadable: {path}"
                if (resolved == resolved_protect or resolved in resolved_protect.parents
                        or resolved_protect in resolved.parents):
                    found.add(path)
        if root.is_dir():
            try:
                for child in root.iterdir():
                    match = by_name.get(child.name)
                    if match is not None:
                        found.add(match)
            except OSError as error:
                return set(), f"protect path unreadable: {root}: {error}"
        for file_path in _iter_protect_files(root):
            try:
                size = file_path.stat().st_size
            except OSError as error:
                return set(), f"protect path unreadable: {file_path}: {error}"
            if size > PROTECT_FILE_LIMIT:
                continue
            try:
                text = file_path.read_text(encoding="utf-8", errors="ignore")
            except OSError as error:
                return set(), f"protect path unreadable: {file_path}: {error}"
            for needle, path in needles:
                if needle and needle in text:
                    found.add(path)
    return found, None
