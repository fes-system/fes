#!/usr/bin/env python3
"""Compare the committed DE25 combined client proof receipt with this tree.

The receipt (tests/fixtures/de25-combined-proof.json) records every source the
native and AArch64 clients were proved from. The nightly runs this as part of
the de25-combined simulation family, so a stale receipt holds back only the
cells that depend on that family. Refresh it by rerunning
boards/de25nano/link-proof/zx81-computer/proof.py with both clients.
"""
import hashlib
import importlib.util
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[3]
RECEIPT = "sources/misteross/tests/fixtures/de25-combined-proof.json"


def current(root):
    """The capture set is declared once, in scripts/test_policy.py."""
    spec = importlib.util.spec_from_file_location("fes_test_policy", root / "scripts/test_policy.py")
    policy = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(policy)
    return {path.relative_to(root).as_posix(): hashlib.sha256(path.read_bytes()).hexdigest()
            for path in policy.de25_combined_proof_paths(root)}


def stale(recorded, sources):
    """Every path that is missing from either side or whose bytes differ."""
    return sorted(name for name in set(recorded) | set(sources) if recorded.get(name) != sources.get(name))


def main(root=ROOT):
    receipt = json.loads((root / RECEIPT).read_text())
    if receipt["status"] != "passed":
        print(f"{RECEIPT}: the recorded proof did not pass", file=sys.stderr)
        return 1
    changed = stale(receipt["test_runtime_source_sha256"], current(root))
    for name in changed:
        print(f"{RECEIPT} is stale: {name} changed since the proof ran", file=sys.stderr)
    if not changed:
        print(f"{RECEIPT} matches this tree")
    return bool(changed)


if __name__ == "__main__":
    sys.exit(main())
