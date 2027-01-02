#!/usr/bin/env python3
"""Make recipe shell that queues Verilator simulation lines on fleet hosts.

GNU Make runs each recipe line as `SHELL -c LINE`. On a listed build host a
line that compiles or runs a Verilator simulation takes a slot for that line.
`--version` probes, Quartus recipes, and every command on a machine that is
not a build host pass straight through to bash. Nested lines inherit the
ancestor slot and do not take a second one.
"""
from __future__ import annotations

import os
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import verilator_tools as vt  # noqa: E402

SIM_MARKERS = (
    "verilator",
    "scripts/sim_",
    "sim_fes_",
    "build/sim",
    "/sim/",
    "obj_dir",
    "Vfes",
)


def is_sim_line(command: str) -> bool:
    text = command.strip()
    if not text or text.startswith("@if ") or "require_local_sim" in text:
        return False
    lowered = text.lower()
    # Helper scripts whose names contain "verilator" are not simulation jobs.
    if any(name in lowered for name in (
            "verilator_waivers", "verilator_config", "verilator_jobs",
            "verilator_make_shell", "verilator_tools")):
        if "--cc" not in lowered and "--build" not in lowered and "scripts/sim_" not in lowered:
            return False
    if "verilator" in lowered and any(flag in lowered for flag in ("--version", " --help")):
        if "--cc" not in lowered and "--build" not in lowered and "--binary" not in lowered:
            return False
    return any(marker.lower() in lowered for marker in SIM_MARKERS)


_MAKE_ARG_FLAGS = frozenset("ICfloWE")


def is_make_dry_run(makeflags: str | None = None) -> bool:
    """True when GNU Make MAKEFLAGS carries --dry-run / -n before `--`."""
    raw = os.environ.get("MAKEFLAGS", "") if makeflags is None else makeflags
    flags_part = raw.partition(" -- ")[0]
    for index, tok in enumerate(flags_part.split()):
        if tok in {"--dry-run", "--just-print", "--recon"}:
            return True
        if tok.startswith("--"):
            continue
        if tok.startswith("-"):
            letters = tok[1:]
        elif index == 0 and "=" not in tok:
            letters = tok
        else:
            continue
        for ch in letters:
            if ch == "n":
                return True
            if ch in _MAKE_ARG_FLAGS:
                break
    return False


def main(argv: list[str] | None = None) -> int:
    args = list(sys.argv[1:] if argv is None else argv)
    if not args:
        os.execvp("bash", ["bash"])
    # Make invokes: verilator_make_shell.py -c 'recipe'
    if args[0] in {"-c", "-ec", "-ce"} and len(args) >= 2:
        command = args[1]
        rest = args[2:]
        if (vt.lease_required() and is_sim_line(command)
                and not is_make_dry_run()
                and vt.held_verilator_lease() is None):
            jobs = os.environ.get("FES_VERILATOR_MAKE_JOBS")
            wrapper = [sys.executable, str(ROOT / "scripts" / "verilator_jobs.py"),
                       "run", "--stay", "--label", "make-sim"]
            if jobs:
                wrapper.extend(["--jobs", jobs])
            wrapper.extend(["--", "bash", "-c", command, *rest])
            os.execv(sys.executable, wrapper)
        os.execvp("bash", ["bash", args[0], command, *rest])
    os.execvp("bash", ["bash", *args])
    return 127


if __name__ == "__main__":
    raise SystemExit(main())
