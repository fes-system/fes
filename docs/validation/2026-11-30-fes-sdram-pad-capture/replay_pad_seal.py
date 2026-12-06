#!/usr/bin/env python3
"""Replay the pad-capture fes.ramtest seal and time its DQ read window.

Diagnostic only: no pack, place or route, and every run must emit the
sealed core.rbf byte for byte. CPU replay; nothing here is seal evidence.
Unlike the f85abf29 replay (2026-11-30-fes-sdram-io-window), the DQ capture
registers are in the pads, so the fork's registered-pad profile times each
read at the pad with its input buffer: no buffer delay is borrowed.

    replay_sealed.py --build BUILD_DIR --nextpnr NEXTPNR --clocks-sdc SDC --output OUT
"""
from __future__ import annotations

import argparse
import hashlib
import json
import subprocess
from pathlib import Path

RBF_SHA256 = "4c9fae037aba92db167b4e199df489adf15096a7809c504cf997757baa384ac7"
NEXTPNR_SHA256 = "176964eebbd95d40bf0a324bb7d790ab2430e58c9819b5d3bc5d135fe01b0ee3"
PERIOD = 10.0
T_AC, T_OH = 6.0, 2.5
# The registered-pad profile includes the DQ input buffer.
IB_MIN, IB_MAX = 0.0, 0.0
MEMORY = "ram_clock.clocks[0]"
CAPTURE = "ram_clock.clocks[1]"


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
    if sha(out / f"{name}.rbf") != RBF_SHA256:
        raise SystemExit(f"{name}: replay changed the bitstream")
    report = json.loads((out / f"{name}-timing.json").read_text())
    if not report["timing_summary"]["final_analogue_model"]:
        raise SystemExit(f"{name}: no final analogue timing")
    return report


def profiled(build: Path) -> dict:
    data = json.loads((build / "routed.json").read_text())
    cells = data["modules"]["top"]["cells"]
    forwarders = [c for c in cells.values()
                  if c["type"] == "MISTRAL_DDROUT" and c["attributes"].get("LOC") == "PIN_AD20"]
    if len(forwarders) != 1 or int(forwarders[0]["parameters"]["DDR_HIGH"], 2) != 0:
        raise SystemExit("expected one inverted SDRAM_CLK forwarder at AD20")
    dq = [c for c in cells.values() if c["type"] == "MISTRAL_SDRIO"]
    if len(dq) != 16:
        raise SystemExit("expected 16 registered DQ pads")
    for cell in (forwarders[0], *dq):
        cell["attributes"]["NEXTPNR_GPIO_TIMING_PROFILE"] = "QUARTUS_17_0_2_RAMTEST"
        cell["attributes"]["BOARD_MODEL_FAR_C"] = "30P"
    return data


def clock_at_pad(report: dict) -> list[float]:
    net = next(n for n in report["detailed_net_timings"] if n["net"] == "SDRAM_CLK")
    rise = [e for e in net["endpoints"] if e["port"] == "PAD$timing$write$rise$external"]
    if len(rise) != 1 or rise[0]["source"]["event"] != f"negedge {MEMORY}":
        raise SystemExit("forwarded-clock rise endpoint not found")
    return [round(x, 3) for x in rise[0]["delay"]]


def reads(report: dict) -> list[dict]:
    rows = []
    for net in report["detailed_net_timings"]:
        for e in net["endpoints"]:
            if e.get("launch_event") == f"negedge {MEMORY}" and e.get("event") == f"posedge {CAPTURE}":
                rows.append({"net": net["net"], "cell": e["cell"], "setup_checked": e["setup_checked"],
                             "setup_slack_ns": e["setup_slack_ns"], "hold_checked": e["hold_checked"],
                             "hold_slack_ns": e["hold_slack_ns"]})
    return sorted(rows, key=lambda r: r["cell"])


def dq_sdc(maximum: float, minimum: float) -> str:
    return "".join(f"set_input_delay -clock {{{MEMORY}}} -clock_fall -{b} {v:.3f} [get_ports {{SDRAM_DQ[*]}}]\n"
                   for b, v in (("max", maximum), ("min", minimum)))


def summary(rows: list[dict]) -> dict:
    checked = [r for r in rows if r["setup_checked"] and r["hold_checked"]]
    if not checked:
        return {"paths": len(rows), "checked": 0, "worst_setup_ns": None, "worst_hold_ns": None}
    return {"paths": len(rows), "checked": len(checked),
            "worst_setup_ns": round(min(r["setup_slack_ns"] for r in checked), 3),
            "worst_hold_ns": round(min(r["hold_slack_ns"] for r in checked), 3)}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--build", type=Path, required=True)
    parser.add_argument("--nextpnr", type=Path, required=True)
    parser.add_argument("--clocks-sdc", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if sha(args.build / "core.rbf") != RBF_SHA256:
        raise SystemExit("build directory is not the 4087a26f seal")
    if sha(args.nextpnr) != NEXTPNR_SHA256:
        raise SystemExit("nextpnr is not the binary the seal recorded")
    out = args.output.resolve()
    out.mkdir(parents=True, exist_ok=True)
    (out / "receipt.json").unlink(missing_ok=True)

    baseline = replay(args, out, "baseline", None, None, recipe=True)
    probe = replay(args, out, "probe", profiled(args.build),
                   "".join(f"set_output_delay -clock {{{MEMORY}}} -{b} 0 [get_ports {{SDRAM_CLK}}]\n"
                           for b in ("min", "max")))
    c_min, c_max = clock_at_pad(probe)
    read_max = round(c_max + T_AC + IB_MAX - PERIOD, 3)
    read_min = round(c_min + T_OH + IB_MIN - PERIOD, 3)
    model = reads(replay(args, out, "read", profiled(args.build), dq_sdc(read_max, read_min)))
    base = summary(model)
    if not base["checked"] == 16 == base["paths"]:
        # Without every read path checked there is no slack to move: record
        # the coverage failure and stop.
        receipt = {"classification": "diagnostic replay of the sealed checkpoint; CPU, no route",
                   "rbf_sha256": RBF_SHA256, "clock_at_pad_ns": [c_min, c_max],
                   "gates": {"R1_integrity": "pass", "R2_coverage": "fail"},
                   "model": base, "model_paths": model, "script_sha256": sha(Path(__file__))}
        (out / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
        print(json.dumps(receipt["gates"], indent=2))
        return 1
    bite_max = round(read_max + base["worst_setup_ns"] + 0.1, 3)
    bite = summary(reads(replay(args, out, "bite", profiled(args.build), dq_sdc(bite_max, read_min))))
    late_min = round(c_max + T_OH + IB_MIN - PERIOD, 3)
    late = summary(reads(replay(args, out, "late-clock", profiled(args.build), dq_sdc(read_max, late_min))))

    receipt = {
        "classification": "diagnostic replay of the sealed checkpoint; CPU, no route; not seal or hardware evidence",
        "rbf_sha256": RBF_SHA256, "nextpnr_sha256": NEXTPNR_SHA256,
        "inputs_sha256": {"routed.json": sha(args.build / "routed.json"), "clocks.sdc": sha(args.clocks_sdc)},
        "baseline_fmax": baseline["fmax"],
        "read_run_fmax": json.loads((out / "read-timing.json").read_text())["fmax"],
        "clock_at_pad_ns": [c_min, c_max],
        "input_buffer_ns": [IB_MIN, IB_MAX],
        "input_delay_ns": {"model": [read_min, read_max], "bite": [read_min, bite_max], "late_clock": [late_min, read_max]},
        "gates": {
            "R1_integrity": "pass",
            "R2_coverage": "pass",
            "R3_bite": "pass" if bite["worst_setup_ns"] is not None and abs(bite["worst_setup_ns"] + 0.1) <= 0.005 else "fail",
            "R4_window_model": "pass" if min(base["worst_setup_ns"], base["worst_hold_ns"]) >= 0 else "fail",
        },
        "model": base, "model_paths": model, "bite": bite,
        "late_clock_outside_model": late,
        "tolerated_round_trip_ns": {"model": [-base["worst_hold_ns"], base["worst_setup_ns"]],
                                    "late_clock_outside_model": None if late["checked"] != 16 else
                                    [-late["worst_hold_ns"], late["worst_setup_ns"]]},
        "script_sha256": sha(Path(__file__)),
    }
    (out / "receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
    print(json.dumps({k: receipt[k] for k in ("gates", "model", "late_clock_outside_model", "baseline_fmax",
                                              "read_run_fmax", "clock_at_pad_ns")}, indent=2))
    # The receipt is written either way; the exit status says whether every
    # gate passed (R4 fails on the sealed package under the model).
    return 0 if all(result == "pass" for result in receipt["gates"].values()) else 1


if __name__ == "__main__":
    raise SystemExit(main())
