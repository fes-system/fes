#!/usr/bin/env python3
"""The RAM tester's SDRAM pin window on a retained Quartus 17.0.2 fit.

Runs scripts/ramtest_board_timing.tcl over build/fes-ramtest-quartus-100
(make build-fes-ramtest-quartus) with the de10-addon composite's datasheet
window and declared board flights. It authenticates the locked Quartus and
takes the Quartus lease itself:

    QUARTUS_ROOTDIR=... python3 scripts/ramtest_board_timing.py OUTPUT_DIR

It does not refit, and it changes no producer input. Flights are
assumptions, not measurements.
"""
from __future__ import annotations

import argparse
import csv
import hashlib
import json
import math
import os
import re
import subprocess
import sys
from pathlib import Path

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.quartus_tools import load_quartus_lock, locate_quartus
from scripts.ramtest_sdram_window import DECLARED_FLIGHT_NS, T_AC_NS, T_IH_NS, T_IS_NS, T_OH_NS

ROOT = Path(__file__).resolve().parents[1]
PROJECT = ROOT / "build/fes-ramtest-quartus-100/project"
TCL = ROOT / "scripts/ramtest_board_timing.tcl"
TOP = ROOT / "cores/fes-ramtest/rtl/top.v"
QUARTUS_LOCK = "cores/fes-ramtest/quartus.lock"

# 100 MHz, CAS latency 2. The chip window and declared flights are in
# scripts/ramtest_sdram_window.py, shared with the producer's read-hold gate.
CLK_PS = 10000
CAS = 2
# Paths each group must time: 16 DQ reads, 16 write data, 16 write
# enables, 21 command/address pins (A[12:0], BA[1:0], CKE, nRAS, nCAS, nWE,
# DQML, DQMH) and nCS.
EXPECTED_PATHS = {"read": 16, "write_data": 16, "write_oe": 16, "command": 21, "ncs": 1}
GROUPS = tuple(EXPECTED_PATHS)
CORNERS = 4
PORT_ROW = re.compile(r"^; ([A-Za-z_][A-Za-z0-9_]*(?:\[\d+\])?)\s*; No (?:input|output) delay", re.M)


def read_binding(clk_ps: int, read_sample_ps: int) -> int:
    """Capture edges from the chip edge that launches a word to the pad
    capture (TimeQuest's setup multicycle): the capture-clock edges after the
    launch, up to and including the one READ_SAMPLE_PS after it."""
    return -(-read_sample_ps // clk_ps)


def tester_binding() -> int:
    text = TOP.read_text(encoding="utf-8")
    match = re.search(r"RAM_RATE_MHZ == 100 \? (\d+) :", text[text.index("RAM_READ_SAMPLE_PS ="):])
    if match is None:
        raise SystemExit("top.v: the 100 MHz RAM_READ_SAMPLE_PS not found")
    return read_binding(CLK_PS, int(match.group(1)))


def run_sta(out: Path, read_mc: int, c: tuple[float, float], d: tuple[float, float],
            r: tuple[float, float]) -> dict:
    out.mkdir(parents=True, exist_ok=True)
    # locate_quartus authenticates the locked Quartus and takes the lease.
    _root, shell, _version = locate_quartus(os.environ.get("QUARTUS_ROOTDIR", ""), ROOT,
                                            load_quartus_lock(ROOT, QUARTUS_LOCK))
    # quartus_sta sits beside the authenticated quartus_sh, whichever root
    # form QUARTUS_ROOTDIR took.
    sta = shell.with_name("quartus_sta")
    args = [str(out.resolve()), str(read_mc), *(f"{v:g}" for v in (T_AC_NS, T_OH_NS, T_IS_NS, T_IH_NS, *c, *d, *r))]
    log = out / "quartus_sta.log"
    with log.open("w", encoding="utf-8") as handle:
        result = subprocess.run([str(sta), "-t", str(TCL), *args],
                                cwd=PROJECT, stdout=handle, stderr=subprocess.STDOUT, check=False)
    if result.returncode != 0:
        raise SystemExit(f"quartus_sta failed (exit {result.returncode}); log: {log}")
    return parse(out)


def parse(out: Path) -> dict:
    rows: dict = {}
    with (out / "groups.tsv").open(encoding="utf-8") as handle:
        for row in csv.DictReader(handle, delimiter="\t"):
            key = (row["corner"], row["group"], row["kind"])
            if key in rows:
                raise SystemExit(f"duplicate row {key}")
            rows[key] = {"paths": int(row["paths"]),
                         "slack_ns": float(row["slack_ns"]) if row["slack_ns"] else None,
                         "from": row["from"], "to": row["to"]}
    corners = sorted({key[0] for key in rows})
    if len(corners) != CORNERS:
        raise SystemExit(f"expected {CORNERS} corners, got {corners}")
    for corner in corners:
        for group in GROUPS:
            for kind in ("setup", "hold"):
                if (corner, group, kind) not in rows:
                    raise SystemExit(f"missing {corner} {group} {kind}")
    unconstrained = set()
    reports = sorted(out.glob("ucp-*.rpt"))
    if len(reports) != CORNERS:
        raise SystemExit(f"expected {CORNERS} unconstrained-path reports, got {len(reports)}")
    for report in reports:
        text = report.read_text(encoding="utf-8", errors="replace")
        ports = set(PORT_ROW.findall(text))
        # The HDMI outputs carry no output delay, so a parse that finds
        # none of them is not reading the report.
        if not any(port.startswith("HDMI_TX_") for port in ports):
            raise SystemExit(f"{report}: unconstrained port list not found")
        unconstrained.update(port for port in ports if port.startswith("SDRAM_"))
    return {"corners": corners, "rows": rows, "unconstrained_sdram": sorted(unconstrained)}


def worst(result: dict, group: str, kind: str) -> tuple[float, str]:
    slacks = [(result["rows"][(corner, group, kind)]["slack_ns"], corner) for corner in result["corners"]]
    return min(slacks)


def covered(result: dict) -> bool:
    return not result["unconstrained_sdram"] and all(
        result["rows"][(c, g, k)]["paths"] == EXPECTED_PATHS[g]
        for c in result["corners"] for g in GROUPS for k in ("setup", "hold"))


def table(result: dict) -> dict:
    return {f"{corner} | {group} | {kind}": value
            for (corner, group, kind), value in sorted(result["rows"].items())}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("output", type=Path)
    for name in ("clock", "out", "return"):
        parser.add_argument(f"--{name}-flight", nargs=2, type=float, default=DECLARED_FLIGHT_NS,
                            metavar=("MIN", "MAX"),
                            help=f"declared {name} flight in ns for gate 4 (default {DECLARED_FLIGHT_NS[0]} "
                                 f"to {DECLARED_FLIGHT_NS[1]})")
    args = parser.parse_args()
    for name in ("clock", "out", "return"):
        lo, hi = getattr(args, f"{name}_flight")
        if not (math.isfinite(lo) and math.isfinite(hi) and 0 <= lo <= hi):
            raise SystemExit(f"--{name}-flight must be finite, nonnegative and ordered")
    out = args.output.resolve()
    rbf = PROJECT / "output_files/top.rbf"
    if not rbf.is_file():
        raise SystemExit(f"no retained fit at {PROJECT}; run make build-fes-ramtest-quartus")
    kept = tester_binding()
    (out / "result.json").unlink(missing_ok=True)
    zero = (0.0, 0.0)
    flights = {name: tuple(getattr(args, f"{name}_flight")) for name in ("clock", "out", "return")}

    base = run_sta(out / "zero-flight", kept, zero, zero, zero)
    early = run_sta(out / "one-edge-early", kept - 1, zero, zero, zero)
    def coverage_failure(runs: dict) -> int:
        # A run missing a group has no slack to move or judge, so the later
        # gates cannot be computed: record the coverage failure and stop.
        record = {"read_multicycle": kept, "gates": {"1_coverage": "fail"},
                  "unconstrained_sdram_ports": {name: result["unconstrained_sdram"] for name, result in runs.items()},
                  "runs": {name: table(result) for name, result in runs.items()}}
        out.mkdir(parents=True, exist_ok=True)
        (out / "result.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        print(json.dumps(record["gates"], indent=2))
        return 1

    if not (covered(base) and covered(early)):
        return coverage_failure({"zero_flight": base, "one_edge_early": early})
    read_slack, read_corner = worst(base, "read", "setup")
    write_slack, write_corner = worst(base, "write_data", "setup")
    bump_r, bump_d = read_slack + 0.1, write_slack + 0.1
    bite = run_sta(out / "bite", kept, zero, (0.0, bump_d), (0.0, bump_r))
    window = run_sta(out / "declared-flight", kept, flights["clock"], flights["out"], flights["return"])

    if not (covered(bite) and covered(window)):
        return coverage_failure({"zero_flight": base, "one_edge_early": early, "bite": bite,
                                 "declared_flight": window})
    coverage_ok = True
    read_bite = bite["rows"][(read_corner, "read", "setup")]["slack_ns"]
    write_bite = bite["rows"][(write_corner, "write_data", "setup")]["slack_ns"]
    bite_ok = abs(read_bite + 0.1) <= 0.005 and abs(write_bite + 0.1) <= 0.005

    def interval(result: dict, group: str, corner: str) -> list[float]:
        # Flight that adds to the path (C + R for reads, D - C for writes)
        # moves setup slack down and hold slack up one for one.
        return [-result["rows"][(corner, group, "hold")]["slack_ns"],
                result["rows"][(corner, group, "setup")]["slack_ns"]]

    windows = {corner: {group: interval(base, group, corner) for group in GROUPS} for corner in base["corners"]}
    early_windows = {corner: interval(early, "read", corner) for corner in early["corners"]}
    binding_ok = all(hi < 0.0 or lo > 2.0 for lo, hi in early_windows.values())
    timed = ("read", "write_data", "write_oe", "command")
    window_ok = all(window["rows"][(c, g, k)]["slack_ns"] >= 0
                    for c in window["corners"] for g in timed for k in ("setup", "hold"))
    ncs_room = {corner: window["rows"][(corner, "ncs", "setup")]["slack_ns"] for corner in window["corners"]}

    record = {
        "fit": {"project": str(PROJECT.relative_to(ROOT)),
                "rbf_sha256": hashlib.sha256(rbf.read_bytes()).hexdigest(),
                "sta_report_sha256": hashlib.sha256((PROJECT / "output_files/top.sta.rpt").read_bytes()).hexdigest()},
        "chip_ns": {"tAC": T_AC_NS, "tOH": T_OH_NS, "tIS": T_IS_NS, "tIH": T_IH_NS},
        "read_multicycle": kept,
        "gates": {
            "1_coverage": "pass" if coverage_ok else "fail",
            "2_constraints_bite": {"result": "pass" if bite_ok else "fail",
                                   "read": {"corner": read_corner, "raised_rmax_ns": bump_r, "setup_slack_ns": read_bite},
                                   "write_data": {"corner": write_corner, "raised_dmax_ns": bump_d,
                                                  "setup_slack_ns": write_bite}},
            "3_word_binding_control": {"result": "pass" if binding_ok else "fail",
                                       "one_edge_early_round_trip_ns": early_windows},
            "4_declared_flight_window": {"result": "pass" if window_ok else "fail",
                                         "flights_ns": flights,
                                         "ncs_inverter_allowance_ns": ncs_room},
        },
        "tolerated_flight_ns": {"note": "read: C + R; writes, command and nCS: D - C; zero-flight run",
                                "by_corner": windows},
        "unconstrained_sdram_ports": {name: r["unconstrained_sdram"] for name, r in
                                      (("zero", base), ("early", early), ("bite", bite), ("declared", window))},
        "runs": {"zero_flight": table(base), "one_edge_early": table(early), "bite": table(bite),
                 "declared_flight": table(window)},
    }
    (out / "result.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(json.dumps(record["gates"], indent=2, sort_keys=True))
    return 0 if coverage_ok and bite_ok and binding_ok and window_ok else 1


if __name__ == "__main__":
    sys.exit(main())
