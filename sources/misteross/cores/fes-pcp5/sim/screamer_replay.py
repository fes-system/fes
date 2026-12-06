#!/usr/bin/env python3
"""Replay a private race trace through the U/V RTL and independent Bochs 5 reference."""
import argparse
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

import bochs5


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("trace", type=Path)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--jobs", type=int, default=4)
    parser.add_argument("--negative-controls", action="store_true", help="check rejection of wrong HUD and store values")
    args = parser.parse_args()
    here = Path(__file__).resolve().parent
    reference, objects = bochs5.oracle(args.jobs, False)
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    subprocess.run([os.environ.get("VERILATOR", "verilator"), "--cc", "--exe", "--build", "-j", str(args.jobs),
                    "--top-module", "pcp5_uv", "--Mdir", str(out), "-CFLAGS",
                    f"-I{bochs5.shared.SIM} -I{reference}/bochs -I{reference}/bochs/instrument/fes",
                    "-LDFLAGS", shlex.join([str(p) for p in objects]), str(here.parent/"rtl/pcp5_uv.sv"),
                    str(here/"screamer_replay.cpp"), str(here/"bochs5_platform.cpp")], check=True)
    binary = out/"Vpcp5_uv"
    result = subprocess.run([binary, args.trace.resolve()], check=True, capture_output=True, text=True)
    print(result.stdout, end="")
    stats = [dict((k, int(v)) for k, v in (field.split("=") for field in line.split()))
             for line in result.stdout.splitlines() if line.startswith("window=")]
    if len(stats) != 3:
        raise RuntimeError("missing race-window result")
    negative = []
    if args.negative_controls:
        lines = args.trace.read_text().splitlines()
        with tempfile.TemporaryDirectory(dir=out) as temp:
            bad = Path(temp)/"altered.txt"
            for kind in ("wrong_countdown", "wrong_store_value"):
                changed = []
                for line in lines:
                    fields = line.split()
                    if kind == "wrong_countdown" and fields[:2] == ["HUD", "14"]:
                        fields[1] = "9"
                    if kind == "wrong_store_value" and fields[:1] == ["I"] and fields[-2] == "1":
                        fields[-1] = f"{int(fields[-1], 16)^1:x}"
                    changed.append(" ".join(fields))
                bad.write_text("\n".join(changed)+"\n")
                run = subprocess.run([binary, bad], capture_output=True, text=True)
                reason = "countdown sequence" if kind == "wrong_countdown" else "disagrees with the execution references"
                if run.returncode != 1 or reason not in run.stderr:
                    raise RuntimeError(f"negative control {kind} failed: {run.stdout} {run.stderr}")
                negative.append(kind)
    receipt = {"trace_sha256": bochs5.digest(args.trace), "windows": stats, "negative_controls": negative,
               "reference_revision": bochs5.shared.BOCHS_REVISION, "reference_build_key": reference.name,
               "reference_inputs": {p.name: bochs5.digest(p) for p in objects},
               "rtl_sha256": bochs5.digest(here.parent/"rtl/pcp5_uv.sv"),
               "replay_sha256": bochs5.digest(here/"screamer_replay.cpp"),
               "platform_sha256": bochs5.digest(here/"bochs5_platform.cpp")}
    (out/"screamer-replay.json").write_text(json.dumps(receipt, indent=2)+"\n")


if __name__ == "__main__":
    main()
