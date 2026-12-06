#!/usr/bin/env python3
"""Build every slice 3 sweep point and rate diagnostic as a Quartus check build.

Run from sources/misteross with QUARTUS_ROOTDIR set. Each build holds the
Quartus lease itself (scripts/quartus_jobs.py) and writes its own
build/fes-ramtest-quartus-* directory; two run at a time. Prints one JSON
line per build and exits 1 if any build failed.

    python3 ../../docs/validation/2026-12-01-fes-sdram-phase-sweep/build_points.py [k ...]
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

RULE_PS = 14167
STEP_PS = 10000 / 24
RATES = ("50", "120", "133", "143", "167")


def sample(k: int) -> int:
    return RULE_PS + round(k * STEP_PS)


def build(job: tuple[str, dict]) -> dict:
    name, env = job
    log = Path("build") / f"sweep-{name}.log"
    log.parent.mkdir(exist_ok=True)
    with log.open("w") as stream:
        result = subprocess.run(
            [sys.executable, "scripts/quartus_jobs.py", "run", "--edition", "lite", "--",
             sys.executable, "scripts/build_fes_ramtest_quartus.py"],
            env={**{k: v for k, v in os.environ.items() if not k.startswith("RAMTEST_")}, **env},
            stdout=stream, stderr=subprocess.STDOUT, check=False)
    return {"point": name, **env, "exit": result.returncode, "log": str(log)}


def main() -> int:
    # Centre first, then outward, the order the kits walk.
    ks = [int(k) for k in sys.argv[1:]] or sorted(range(-12, 13), key=lambda k: (abs(k), k))
    jobs = [(f"k{k:+d}", {"RAMTEST_READ_SAMPLE_PS": str(sample(k))}) for k in ks]
    if not sys.argv[1:]:
        jobs += [(f"{mhz}mhz", {"RAMTEST_MHZ": mhz}) for mhz in RATES]
    failed = 0
    with ThreadPoolExecutor(max_workers=2) as pool:
        for record in pool.map(build, jobs):
            print(json.dumps(record), flush=True)
            failed += record["exit"] != 0
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
