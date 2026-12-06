"""The DE10 SDRAM addon's pin window, and fes.ramtest's nextpnr read-hold gate.

The datasheet numbers and the declared board flights live here once: the
Quartus check build's window (ramtest_board_timing.py) and the producer's
read-hold gate both read them.

The gate (#2451 slice 4) replays a routed checkpoint without packing,
placing or routing. It applies the fork's registered-pad profile
(DeanoC/nextpnr #340: the AD20 forwarder's early bound) to the forwarder and
the 16 DQ pads, measures the forwarded clock at its pad, then times every
read against the chip's guaranteed hold (tOH) at the declared flights. It
gates read hold only. Read setup is reported at the declared load, not gated:
at 0 pF it is 0.48 ns more optimistic than the Quartus check build, which
keeps gating it, as it does the write and command windows (DeanoC/nextpnr#341,
docs/validation/2026-12-02-fes-sdram-zero-load).
"""
from __future__ import annotations

import copy
from decimal import Decimal, ROUND_CEILING, ROUND_FLOOR
import hashlib
import json
import math
from pathlib import Path
from typing import Callable

# 100 MHz, CAS latency 2, the de10-addon composite (parts.toml; Etron
# EM63B165TS Rev. 2.4 and Alliance AS4C32M16SB Rev. 1.4, Table 16, -6/-7).
T_AC_NS, T_OH_NS, T_IS_NS, T_IH_NS = 6.0, 2.5, 1.5, 0.8
# Declared flight per leg (clock, out, return), ns: C + R of 0.2 to 1.4 ns,
# as Deano set it for #2451 slice 1 (30 November 2026). Not measured.
DECLARED_FLIGHT_NS = (0.1, 0.7)

PERIOD_NS = 10.0
PROFILE = "QUARTUS_17_0_2_RAMTEST"
# The addon's declared load, as Deano set it on 2 December 2026: 0 pF, as
# the Quartus check build times the pins (no board model). Not measured. At
# exactly 0 pF the profile takes the unloaded late bounds (DeanoC/nextpnr#343);
# the early bound the gate uses is the same at every load. "0P", not "0":
# nextpnr's JSON reader takes a bare "0" as a bit constant.
LOAD = "0P"
MEMORY = "ram_clock.clocks[0]"
CAPTURE = "ram_clock.clocks[1]"
DQ_PADS = 16


class WindowError(ValueError):
    """The routed design or its replay cannot be gated as the tester."""


def profiled_design(design: dict) -> dict:
    """A copy with the profile on the AD20 forwarder and the 16 DQ pads."""
    data = copy.deepcopy(design)
    try:
        cells = data["modules"]["top"]["cells"]
    except (KeyError, TypeError) as exc:
        raise WindowError("routed design lacks the top module's cells") from exc
    forwarders = [c for c in cells.values()
                  if c.get("type") == "MISTRAL_DDROUT" and c.get("attributes", {}).get("LOC") == "PIN_AD20"]
    if len(forwarders) != 1 or int(str(forwarders[0].get("parameters", {}).get("DDR_HIGH", "x")), 2) != 0:
        raise WindowError("expected one inverted SDRAM_CLK forwarder at AD20")
    dq = [c for c in cells.values() if c.get("type") == "MISTRAL_SDRIO"]
    if len(dq) != DQ_PADS:
        raise WindowError(f"expected {DQ_PADS} registered DQ pads, got {len(dq)}")
    for cell in (forwarders[0], *dq):
        cell.setdefault("attributes", {})
        cell["attributes"]["NEXTPNR_GPIO_TIMING_PROFILE"] = PROFILE
        cell["attributes"]["BOARD_MODEL_FAR_C"] = LOAD
    return data


def clock_at_pad(report: dict) -> tuple[float, float]:
    """The forwarded clock's rise at the AD20 pad after the memory clock's fall."""
    nets = [n for n in report.get("detailed_net_timings", []) if n.get("net") == "SDRAM_CLK"]
    rises = [e for n in nets for e in n.get("endpoints", [])
             if e.get("port") == "PAD$timing$write$rise$external"]
    if len(rises) != 1 or rises[0].get("source", {}).get("event") != f"negedge {MEMORY}":
        raise WindowError("forwarded-clock rise endpoint not found")
    low, high = rises[0]["delay"]
    return float(low), float(high)


def read_delays(c_pad: tuple[float, float], flight=DECLARED_FLIGHT_NS) -> tuple[float, float]:
    """Input delay on DQ, referred to the memory clock's fall, for the read
    window at the declared flights. The capture is one clock after the
    nearest edge, hence the period."""
    c_pad_min, c_pad_max = map(lambda value: Decimal(str(value)), c_pad)
    flight_in, flight_out = map(lambda value: Decimal(str(value)), flight)
    low = c_pad_min + flight_in + Decimal(str(T_OH_NS)) + flight_in - Decimal(str(PERIOD_NS))
    high = c_pad_max + flight_out + Decimal(str(T_AC_NS)) + flight_out - Decimal(str(PERIOD_NS))
    # SDC has 1 ps resolution: round both bounds outwards after the full sum.
    picosecond = Decimal("0.001")
    return (float(low.quantize(picosecond, rounding=ROUND_FLOOR)),
            float(high.quantize(picosecond, rounding=ROUND_CEILING)))


def read_sdc(delays: tuple[float, float]) -> str:
    low, high = delays
    return (f"set_input_delay -clock {{{MEMORY}}} -clock_fall -max {high:.3f} [get_ports {{SDRAM_DQ[*]}}]\n"
            f"set_input_delay -clock {{{MEMORY}}} -clock_fall -min {low:.3f} [get_ports {{SDRAM_DQ[*]}}]\n")


PROBE_SDC = "".join(f"set_output_delay -clock {{{MEMORY}}} -{bound} 0 [get_ports {{SDRAM_CLK}}]\n"
                    for bound in ("min", "max"))


def read_rows(report: dict) -> list[dict]:
    rows = []
    for net in report.get("detailed_net_timings", []):
        for e in net.get("endpoints", []):
            if e.get("launch_event") == f"negedge {MEMORY}" and e.get("event") == f"posedge {CAPTURE}":
                rows.append({"net": net.get("net"), "cell": e.get("cell"),
                             "hold_checked": e.get("hold_checked") is True,
                             "hold_slack_ns": e.get("hold_slack_ns"),
                             "setup_checked": e.get("setup_checked") is True,
                             "setup_slack_ns": e.get("setup_slack_ns")})
    return sorted(rows, key=lambda r: str(r["cell"]))


def finite(value) -> bool:
    """A real, finite slack: not a bool, NaN or infinity."""
    return type(value) in (int, float) and math.isfinite(value)


def verdict(rows: list[dict], bitstream_matches: bool) -> dict:
    """Pass only if every DQ read is hold-checked with a finite slack >= 0
    and the replay emitted the routed bitstream unchanged."""
    reasons = []
    cells = {r["cell"] for r in rows}
    if len(rows) != DQ_PADS or len(cells) != DQ_PADS:
        reasons.append(f"expected {DQ_PADS} DQ read paths, got {len(rows)}")
    unchecked = [r["cell"] for r in rows if not r["hold_checked"] or not finite(r["hold_slack_ns"])]
    if unchecked:
        reasons.append(f"read hold not checked with a finite slack at {unchecked}")
    checked = [r for r in rows if r["hold_checked"] and finite(r["hold_slack_ns"])]
    worst = min((r["hold_slack_ns"] for r in checked), default=None)
    if worst is not None and worst < 0:
        reasons.append(f"read hold slack {worst:.3f} ns is negative")
    if not bitstream_matches:
        reasons.append("the replay changed the bitstream")
    setups = [r["setup_slack_ns"] for r in rows if r["setup_checked"] and finite(r["setup_slack_ns"])]
    return {"result": "fail" if reasons else "pass", "reasons": reasons, "paths": len(rows),
            "worst_hold_ns": None if worst is None else round(worst, 3),
            "worst_setup_ns_not_gated": round(min(setups), 3) if setups else None}


def sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run_gate(design: dict, core_rbf: Path, workdir: Path, nextpnr_command: Callable[[list[str], Path], None],
             device: str, flight=DECLARED_FLIGHT_NS) -> dict:
    """Probe the forwarded clock, then time the reads. nextpnr_command runs
    one nextpnr argv and writes its log to the given path."""
    workdir.mkdir(parents=True, exist_ok=True)
    checkpoint = workdir / "profiled.json"
    checkpoint.write_text(json.dumps(profiled_design(design)))

    def replay(name: str, sdc: str) -> dict:
        (workdir / f"{name}.sdc").write_text(sdc)
        nextpnr_command(["--device", device, "--no-pack", "--no-place", "--no-route",
                         "--compress-rbf", "--rbf", str(workdir / f"{name}.rbf"),
                         "--report", str(workdir / f"{name}-timing.json"), "--detailed-timing-report",
                         "--sdc", str(workdir / f"{name}.sdc"), "--json", str(checkpoint)],
                        workdir / f"{name}.log")
        return json.loads((workdir / f"{name}-timing.json").read_text())

    c_pad = clock_at_pad(replay("probe", PROBE_SDC))
    delays = read_delays(c_pad, flight)
    report = replay("read", read_sdc(delays))
    result = verdict(read_rows(report), sha256(workdir / "read.rbf") == sha256(core_rbf))
    result.update({"profile": PROFILE, "declared_load": LOAD, "flight_ns": list(flight),
                   "chip_ns": {"tAC": T_AC_NS, "tOH": T_OH_NS},
                   "clock_at_pad_ns": list(c_pad), "input_delay_ns": list(delays),
                   "classification": "nextpnr read hold only; read setup, writes and commands are gated "
                                     "by the Quartus check build"})
    return result
