#!/usr/bin/env python3
"""Time the sealed fes.ramtest package's SDRAM pin window on nextpnr.

Feasibility replay for #2451 slice 4: no pack, place or route. It applies
the Quartus check build's window (scripts/ramtest_board_timing.tcl: the
de10-addon composite's tAC/tOH/tIS/tIH and declared flights C, D, R) to the
sealed routed checkpoint, with the fork's registered-pad profile on the DQ,
command and forwarder pads. nextpnr has no generated clock on an output pad,
so the forwarded clock's pad delay is measured first (probe) and folded into
each delay, as the slice 1 replay did. CPU replay: not seal evidence.

    replay_window.py --build BUILD_DIR --nextpnr NEXTPNR --clocks-sdc SDC --output OUT \
        [--flight LO HI]
"""
from __future__ import annotations

import argparse
import hashlib
import json
import subprocess
from pathlib import Path

PERIOD = 10.0
T_AC, T_OH, T_IS, T_IH = 6.0, 2.5, 1.5, 0.8
MEMORY = "ram_clock.clocks[0]"
CAPTURE = "ram_clock.clocks[1]"
COMMAND = ("SDRAM_A[*] SDRAM_BA[*] SDRAM_CKE SDRAM_nRAS SDRAM_nCAS SDRAM_nWE "
           "SDRAM_DQML SDRAM_DQMH SDRAM_nCS")
EXPECTED = {"read": 16, "write": 16, "command": 22}


def sha(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def replay(args, out: Path, name: str, data: dict | None, sdc: str | None, recipe: bool = False) -> dict:
    checkpoint = args.build / "routed.json"
    if data is not None:
        checkpoint = out / f"{name}-input.json"
        checkpoint.write_text(json.dumps(data))
    command = [str(args.nextpnr), "--device", "5CSEBA6U23I7", "--no-pack", "--no-place", "--no-route",
               "--compress-rbf", "--rbf", str(out / f"{name}.rbf"),
               "--report", str(out / f"{name}-timing.json"), "--detailed-timing-report"]
    if recipe:
        command += ["--sdc", str(args.clocks_sdc), "--freq", "74.25"]
    if sdc is not None:
        (out / f"{name}.sdc").write_text(sdc)
        command += ["--sdc", str(out / f"{name}.sdc")]
    command += ["--json", str(checkpoint)]
    log = out / f"{name}.log"
    with log.open("w") as stream:
        result = subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, timeout=900, check=False)
    if result.returncode != 0:
        raise SystemExit(f"{name}: nextpnr exit {result.returncode}; {log}")
    report = json.loads((out / f"{name}-timing.json").read_text())
    report["_rbf_sha256"] = sha(out / f"{name}.rbf")
    return report


LOAD = "30P"


def profiled(build: Path) -> tuple[dict, dict]:
    data = json.loads((build / "routed.json").read_text())
    cells = data["modules"]["top"]["cells"]
    forwarders = [c for c in cells.values()
                  if c["type"] == "MISTRAL_DDROUT" and c["attributes"].get("LOC") == "PIN_AD20"]
    if len(forwarders) != 1 or int(forwarders[0]["parameters"]["DDR_HIGH"], 2) != 0:
        raise SystemExit("expected one inverted SDRAM_CLK forwarder at AD20")
    pads = [c for c in cells.values() if c["type"] in ("MISTRAL_SDRIO", "MISTRAL_SDROUT")]
    census = {}
    for c in pads:
        census[c["type"]] = census.get(c["type"], 0) + 1
    for cell in (forwarders[0], *pads):
        cell["attributes"]["NEXTPNR_GPIO_TIMING_PROFILE"] = "QUARTUS_17_0_2_RAMTEST"
        cell["attributes"]["BOARD_MODEL_FAR_C"] = LOAD
    return data, census


def clock_at_pad(report: dict) -> list[float]:
    net = next(n for n in report["detailed_net_timings"] if n["net"] == "SDRAM_CLK")
    rise = [e for e in net["endpoints"] if e["port"] == "PAD$timing$write$rise$external"]
    if len(rise) != 1 or rise[0]["source"]["event"] != f"negedge {MEMORY}":
        raise SystemExit("forwarded-clock rise endpoint not found")
    return [round(x, 3) for x in rise[0]["delay"]]


def window_sdc(c_pad: list[float], c: tuple, d: tuple, r: tuple) -> tuple[str, dict]:
    # The chip's clock edge is the forwarder's pad rise (memory clock fall
    # plus c_pad) plus board flight C. A read word is valid from tOH to tAC
    # after the edge that launches it and returns over R; the capture is one
    # memory clock later than the nearest edge (the - PERIOD).
    lo_c, hi_c = c_pad[0] + c[0], c_pad[1] + c[1]
    delays = {
        "read": (round(lo_c + T_OH + r[0] - PERIOD, 3), round(hi_c + T_AC + r[1] - PERIOD, 3)),
        "out": (round(d[0] - hi_c - T_IH, 3), round(d[1] + T_IS - lo_c, 3)),
    }
    rmin, rmax = delays["read"]
    omin, omax = delays["out"]
    text = (f"set_input_delay -clock {{{MEMORY}}} -clock_fall -max {rmax:.3f} [get_ports {{SDRAM_DQ[*]}}]\n"
            f"set_input_delay -clock {{{MEMORY}}} -clock_fall -min {rmin:.3f} [get_ports {{SDRAM_DQ[*]}}]\n")
    for ports in ("SDRAM_DQ[*]", COMMAND):
        text += (f"set_output_delay -clock {{{MEMORY}}} -clock_fall -max {omax:.3f} [get_ports {{{ports}}}]\n"
                 f"set_output_delay -clock {{{MEMORY}}} -clock_fall -min {omin:.3f} [get_ports {{{ports}}}]\n")
    return text, delays


def reference_sdc(c: tuple, d: tuple, r: tuple) -> tuple[str, dict]:
    # The same window written against the forwarded clock as it leaves the
    # SDRAM_CLK pad (-reference_pin): nextpnr adds the forwarder's route and
    # pad arc itself, per corner where both pads are characterized.
    delays = {
        "read": (round(c[0] + T_OH + r[0] - PERIOD, 3), round(c[1] + T_AC + r[1] - PERIOD, 3)),
        "out": (round(d[0] - c[1] - T_IH, 3), round(d[1] + T_IS - c[0], 3)),
    }
    ref = "-reference_pin [get_ports {SDRAM_CLK}]"
    rmin, rmax = delays["read"]
    omin, omax = delays["out"]
    text = (f"set_input_delay -clock {{{MEMORY}}} -clock_fall {ref} -max {rmax:.3f} [get_ports {{SDRAM_DQ[*]}}]\n"
            f"set_input_delay -clock {{{MEMORY}}} -clock_fall {ref} -min {rmin:.3f} [get_ports {{SDRAM_DQ[*]}}]\n")
    for ports in ("SDRAM_DQ[*]", COMMAND):
        text += (f"set_output_delay -clock {{{MEMORY}}} -clock_fall {ref} -max {omax:.3f} [get_ports {{{ports}}}]\n"
                 f"set_output_delay -clock {{{MEMORY}}} -clock_fall {ref} -min {omin:.3f} [get_ports {{{ports}}}]\n")
    return text, delays


def groups(report: dict) -> dict:
    rows = {"read": [], "write": [], "command": []}
    for net in report["detailed_net_timings"]:
        name = net["net"]
        for e in net["endpoints"]:
            port = e.get("port", "")
            if not port.startswith("PAD$timing$"):
                continue
            if "$read$" in port:
                kind = "read"
            elif name.startswith("SDRAM_DQ") or "dq" in e["cell"].lower():
                kind = "write"
            elif name == "SDRAM_CLK":
                continue
            else:
                kind = "command"
            rows[kind].append({"net": name, "cell": e["cell"], "port": port,
                               "launch": e.get("launch_event"), "event": e.get("event"),
                               "setup_checked": e.get("setup_checked"), "setup_slack_ns": e.get("setup_slack_ns"),
                               "hold_checked": e.get("hold_checked"), "hold_slack_ns": e.get("hold_slack_ns")})
    return rows


def summary(rows: list[dict]) -> dict:
    checked = [r for r in rows if r["setup_checked"] and r["hold_checked"]]
    worst = lambda key: round(min(r[key] for r in checked), 3) if checked else None
    return {"endpoints": len(rows), "checked": len(checked), "cells": len({r["cell"] for r in rows}),
            "worst_setup_ns": worst("setup_slack_ns"), "worst_hold_ns": worst("hold_slack_ns")}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--build", type=Path, required=True)
    parser.add_argument("--nextpnr", type=Path, required=True)
    parser.add_argument("--clocks-sdc", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--flight", nargs=2, type=float, default=(0.1, 0.7))
    parser.add_argument("--reference-pin", action="store_true",
                        help="write the window against the SDRAM_CLK pad (nextpnr -reference_pin) instead of folding a probe")
    parser.add_argument("--load", default="30P", help="declared BOARD_MODEL_FAR_C on every profiled pad")
    args = parser.parse_args()
    global LOAD
    LOAD = args.load
    out = args.output.resolve()
    out.mkdir(parents=True, exist_ok=True)
    flight = tuple(args.flight)

    baseline = replay(args, out, "baseline", None, None, recipe=True)
    data, census = profiled(args.build)
    probe = replay(args, out, "probe", data,
                   "".join(f"set_output_delay -clock {{{MEMORY}}} -{b} 0 [get_ports {{SDRAM_CLK}}]\n"
                           for b in ("min", "max")))
    c_pad = clock_at_pad(probe)
    runs = {}
    for name, f in (("zero-flight", (0.0, 0.0)), ("declared-flight", flight)):
        sdc, delays = reference_sdc(f, f, f) if args.reference_pin else window_sdc(c_pad, f, f, f)
        report = replay(args, out, name, profiled(args.build)[0], sdc)
        rows = groups(report)
        runs[name] = {"flight_ns": f, "delays_ns": delays, "rbf_sha256": report["_rbf_sha256"],
                      "groups": {k: summary(v) for k, v in rows.items()}}
        (out / f"{name}-paths.json").write_text(json.dumps(rows, indent=1) + "\n")
    receipt = {
        "classification": "feasibility replay of the sealed checkpoint; CPU, no route; not seal evidence",
        "core_rbf_sha256": sha(args.build / "core.rbf"),
        "routed_json_sha256": sha(args.build / "routed.json"),
        "nextpnr_sha256": sha(args.nextpnr),
        "baseline_rbf_sha256": baseline["_rbf_sha256"],
        "baseline_fmax": baseline["fmax"],
        "pad_census": census,
        "clock_at_pad_ns": c_pad,
        "mode": "reference_pin" if args.reference_pin else "probe_fold",
        "declared_load": LOAD,
        "chip_ns": {"tAC": T_AC, "tOH": T_OH, "tIS": T_IS, "tIH": T_IH},
        "runs": runs,
        "script_sha256": sha(Path(__file__)),
    }
    (out / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
    print(json.dumps({k: receipt[k] for k in ("clock_at_pad_ns", "pad_census", "runs")}, indent=1))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
