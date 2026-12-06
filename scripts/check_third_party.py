#!/usr/bin/env python3
"""Check that vendored third-party code is licensed and recorded.

Every directory named ``vendor`` or ``third_party`` holds one subdirectory per
upstream component. Each component needs a licence file (or, where upstream
keeps its licence in a source header, a file carrying that licence grant) and a
row in docs/licensing/README.md. Every path a row names must exist.
"""
from __future__ import annotations

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DOC = Path("docs/licensing/README.md")
VENDOR_DIRS = {"vendor", "third_party"}
LICENCE_NAMES = re.compile(r"^(LICEN[CS]E|COPYING)", re.IGNORECASE)
FIRST_CELL = re.compile(r"^\|([^|]*)\|")
QUOTED = re.compile(r"`([^`]+)`")
LICENCE_GRANT = re.compile(
    rb"SPDX-License-Identifier:|Permission is (hereby )?granted|"
    rb"GNU (Lesser )?General Public License|Redistribution and use in source"
)


def tracked_files(root: Path) -> list[Path]:
    out = subprocess.run(
        ["git", "-C", str(root), "ls-files", "-z"],
        check=True,
        capture_output=True,
    ).stdout
    return [Path(p) for p in out.decode().split("\0") if p]


def vendored_components(files: list[Path]) -> set[Path]:
    components = set()
    for f in files:
        parts = f.parts
        for i, part in enumerate(parts[:-2]):
            if part in VENDOR_DIRS:
                components.add(Path(*parts[: i + 2]))
                break
    return components


def documented_paths(doc_text: str) -> set[str]:
    paths = set()
    for line in doc_text.splitlines():
        m = FIRST_CELL.match(line)
        if m:
            for p in QUOTED.findall(m.group(1)):
                paths.add(p.strip())
    return paths


def check(root: Path) -> list[str]:
    errors = []
    files = tracked_files(root)
    tracked = {str(f) for f in files}
    tracked_dirs = {str(p) for f in files for p in f.parents}
    doc_path = root / DOC
    if not doc_path.is_file():
        return [f"{DOC} is missing"]
    documented = documented_paths(doc_path.read_text())

    for comp in sorted(vendored_components(files)):
        members = [f for f in files if f.parent == comp]
        has_file = any(LICENCE_NAMES.match(f.name) for f in members)
        has_grant = any(
            LICENCE_GRANT.search((root / f).read_bytes()[:4096]) for f in members
        )
        if not (has_file or has_grant):
            errors.append(f"{comp}: no LICENSE or COPYING file")
        if str(comp) not in documented:
            errors.append(f"{comp}: no row in {DOC}")

    for p in sorted(documented):
        base = p.split(" (")[0]
        if base not in tracked and base not in tracked_dirs:
            errors.append(f"{DOC} names {base}, which is not tracked")
    return errors


def main() -> int:
    errors = check(ROOT)
    for e in errors:
        print(e, file=sys.stderr)
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
