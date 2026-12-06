#!/usr/bin/env python3
"""Replay a sealed fes.ramtest checkpoint through the slice 4 read-hold gate
at a given declared load (#2451). Runs the producer's own gate code
(scripts/ramtest_sdram_window.run_gate) with its LOAD replaced; no pack,
place or route. CPU replay: not seal evidence.

    replay_load.py --build BUILD_DIR --nextpnr NEXTPNR --load 0P --output OUT
"""
from __future__ import annotations

import argparse
import hashlib
import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3] / "sources" / "misteross"
sys.path.insert(0, str(ROOT))
from scripts import ramtest_sdram_window as window  # noqa: E402


def sha(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--build", type=Path, required=True)
    parser.add_argument("--nextpnr", type=Path, required=True)
    parser.add_argument("--load", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    out = args.output.resolve()

    def run(argv: list[str], log: Path) -> None:
        with log.open("w") as stream:
            result = subprocess.run([str(args.nextpnr), *argv], stdout=stream, stderr=subprocess.STDOUT,
                                    timeout=1800, check=False)
        if result.returncode:
            raise SystemExit(f"nextpnr exit {result.returncode}; {log}")

    window.LOAD = args.load
    design = json.loads((args.build / "routed.json").read_text())
    result = window.run_gate(design, args.build / "core.rbf", out, run, "5CSEBA6U23I7")
    receipt = {"classification": "CPU replay of a sealed checkpoint through the slice 4 gate code; not seal evidence",
               "core_rbf_sha256": sha(args.build / "core.rbf"),
               "routed_json_sha256": sha(args.build / "routed.json"),
               "nextpnr_sha256": sha(args.nextpnr),
               "replay_rbf_sha256": sha(out / "read.rbf"),
               "gate_module_sha256": sha(Path(window.__file__)),
               "script_sha256": sha(Path(__file__)),
               "gate": result}
    (out / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
    print(json.dumps(result, indent=1))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
