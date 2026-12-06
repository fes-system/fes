#!/usr/bin/env python3
"""Print misteross toolchain cache directories pinned by a checkout's locks.

The burst sync copies ``tools/<tool>/<key>`` only. A directory is pinned when
its ``ready.json`` records the same pin ``resolve_ready`` reads from a
``toolchain.lock`` (repo and commit, plus the Mistral pin a nextpnr install
was built against). Legacy ``slots/`` are never selected. Schema, host,
recipe and GPU lane stay in the published manifest; they do not decide the
copy set, so a pin built for another host is still transferred.

Prints one cache-relative path per line. Exits non-zero, and prints nothing,
when the checkout has no toolchain.lock or none of them yields a pin.
"""
from __future__ import annotations

import argparse
import sys
from pathlib import Path

_SKIP_PARTS = frozenset({".git", "out", "__pycache__"})
_KEY_LENGTH = 64


class PinSelectionError(RuntimeError):
    """No lock pins are available, so a sync must not copy or prune."""


def _modules():
    """Load the misteross cache modules the resolver already uses."""
    misteross = Path(__file__).resolve().parents[2] / "sources" / "misteross"
    misteross_text = str(misteross)
    if misteross_text not in sys.path:
        sys.path.insert(0, misteross_text)
    import scripts as scripts_pkg

    portion = str(misteross / "scripts")
    namespace = getattr(scripts_pkg, "__path__", None)
    if namespace is not None and portion not in list(namespace):
        namespace.append(portion)
    from scripts import toolchain_cache, toolchain_cache_maintenance
    return toolchain_cache, toolchain_cache_maintenance


def find_lock_files(repo: Path) -> list[Path]:
    """Every ``toolchain.lock`` in *repo*, excluding build and VCS trees."""
    repo = Path(repo)
    found: list[Path] = []
    if not repo.is_dir():
        return found
    for path in repo.rglob("toolchain.lock"):
        try:
            relative = path.relative_to(repo)
        except ValueError:
            continue
        if any(part in _SKIP_PARTS for part in relative.parts):
            continue
        if path.is_symlink() or not path.is_file():
            continue
        found.append(path)
    return sorted(found)


def pin_identities(repo: Path) -> set[tuple[str, bytes]]:
    """``(tool, canonical pin)`` pairs every toolchain.lock in *repo* selects.

    The canonical form is the one ``toolchain_cache_maintenance`` compares
    with a published ``ready.json``. Raises ``PinSelectionError`` when no
    lock file is present, and ``CacheError`` when a lock does not validate.
    """
    locks = find_lock_files(repo)
    if not locks:
        raise PinSelectionError(f"no toolchain.lock found under {repo}; refusing to copy or prune")
    toolchain_cache, maintenance = _modules()
    misteross = Path(__file__).resolve().parents[2] / "sources" / "misteross"
    module = toolchain_cache._lockfile_module(misteross)
    identities: set[tuple[str, bytes]] = set()
    for lock in locks:
        pins = toolchain_cache._pins_from_lock(module, lock)
        for tool in toolchain_cache.TOOLS:
            identities.add((tool, toolchain_cache._canonical(maintenance._install_pins(tool, pins))))
    if not identities:
        raise PinSelectionError("toolchain locks yielded no pins; refusing to copy or prune")
    return identities


def _valid_relative(relative: str, tools: tuple[str, ...]) -> tuple[str, str] | None:
    parts = Path(relative).parts
    if len(parts) != 3 or parts[0] != "tools" or parts[1] not in tools:
        return None
    key = parts[2]
    if len(key) != _KEY_LENGTH or any(character not in "0123456789abcdef" for character in key):
        return None
    if Path(relative).is_absolute() or ".." in parts:
        return None
    return parts[1], key


def _pinned(cache: Path, relative: str, identities: set[tuple[str, bytes]],
            toolchain_cache, maintenance) -> bool:
    parsed = _valid_relative(relative, toolchain_cache.TOOLS)
    if parsed is None:
        return False
    tool, key = parsed
    ready = cache / "tools" / tool / key / "ready.json"
    if ready.is_symlink() or not ready.is_file():
        return False
    try:
        manifest = toolchain_cache.read_manifest(ready)
    except toolchain_cache.CacheError:
        return False
    if manifest.tool != tool or manifest.key != key:
        return False
    return (tool, maintenance._manifest_pins(manifest)) in identities


def classify(cache: Path, identities: set[tuple[str, bytes]],
             extra_dirs: list[str] | None = None) -> tuple[list[str], list[str]]:
    """Split ``tools/<tool>/<key>`` directories into pinned and unpinned.

    *extra_dirs* adds candidates that are not necessarily present under
    *cache* (a remote listing whose ``ready.json`` files were copied here).
    ``slots/`` and any other shape are ignored, so they are neither copied
    nor pruned by this selection.
    """
    toolchain_cache, maintenance = _modules()
    candidates: set[str] = set()
    tools_root = Path(cache) / "tools"
    if tools_root.is_dir() and not tools_root.is_symlink():
        for tool in toolchain_cache.TOOLS:
            parent = tools_root / tool
            if parent.is_symlink() or not parent.is_dir():
                continue
            for directory in parent.iterdir():
                if directory.is_symlink() or not directory.is_dir():
                    continue
                relative = f"tools/{tool}/{directory.name}"
                if _valid_relative(relative, toolchain_cache.TOOLS) is not None:
                    candidates.add(relative)
    for relative in extra_dirs or ():
        if _valid_relative(relative, toolchain_cache.TOOLS) is not None:
            candidates.add(relative)
    pinned: list[str] = []
    unpinned: list[str] = []
    for relative in sorted(candidates):
        if _pinned(Path(cache), relative, identities, toolchain_cache, maintenance):
            pinned.append(relative)
        else:
            unpinned.append(relative)
    return pinned, unpinned


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, required=True)
    parser.add_argument("--cache", type=Path, required=True)
    parser.add_argument("--unpinned", action="store_true",
                        help="print tools/<tool>/<key> directories that are not pinned")
    parser.add_argument("--dirs-from", type=Path,
                        help="extra tools/<tool>/<key> candidates, one relative path per line")
    args = parser.parse_args(argv)
    toolchain_cache, _maintenance = _modules()
    try:
        identities = pin_identities(args.repo)
        extra: list[str] = []
        if args.dirs_from is not None:
            extra = [line.strip() for line in args.dirs_from.read_text(encoding="utf-8").splitlines()
                     if line.strip()]
        pinned, unpinned = classify(args.cache, identities, extra)
    except PinSelectionError as error:
        print(f"pinned-cache: {error}", file=sys.stderr)
        return 1
    except toolchain_cache.CacheError as error:
        print(f"pinned-cache: {error}", file=sys.stderr)
        return 1
    except OSError as error:
        print(f"pinned-cache: {error}", file=sys.stderr)
        return 1
    for relative in (unpinned if args.unpinned else pinned):
        print(relative)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
