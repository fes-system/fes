#!/usr/bin/env python3
"""Quartus SDRAM and HPS DDR diagnostic at one memory rate.

RAMTEST_MHZ selects the rate: 50, 100 (the default), 120, 133, 143 or 167.
RAMTEST_READ_SAMPLE_PS, at 100 MHz only, builds a diagnostic sweep point
whose read sample time differs from top.v's (#2451 slice 3): the build
compiles patched copies of top.v and ram_pll.v from its project directory,
so the sealed tester's sources never change. Each build writes a comparison package, RBF and TimeQuest report in its own
directory. It compiles the same RTL as the OSS seal, including the three
fes.memory.hps-ddr ports on the memory clock. Quartus is authenticated
against cores/fes-ramtest/quartus.lock, and every version string comes
from that lock.
"""
from __future__ import annotations

import hashlib
import json
import math
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.core_package import encode_manifest, read_package
from scripts.export_core_package import _archive_bytes
from scripts.quartus_tools import QuartusLock, load_quartus_lock, locate_quartus


ROOT = Path(__file__).resolve().parents[1]
TARGET = "5CSEBA6U23I7"
TOP = "top"
# Each rate and the frequency TimeQuest prints for its PLL output.
RATES = {"50": "50.0", "100": "100.0", "120": "120.0", "133": "133.33",
         "143": "142.86", "167": "166.67"}
MHZ = os.environ.get("RAMTEST_MHZ", "100")
if MHZ not in RATES:
    raise ValueError(f"RAMTEST_MHZ must be one of {', '.join(RATES)}")
# 100 MHz sweep geometry: CL2, and the capture phase is the sample time
# after the word's launch (2.5 clocks after the READ edge) modulo a clock.
SWEEP_CLK_PS, SWEEP_CAS = 10000, 2
READ_SAMPLE_PS = os.environ.get("RAMTEST_READ_SAMPLE_PS")
if READ_SAMPLE_PS is not None:
    if MHZ != "100" or not READ_SAMPLE_PS.isdigit() or not 2500 <= int(READ_SAMPLE_PS) <= 30000:
        raise ValueError("RAMTEST_READ_SAMPLE_PS must be 2500 to 30000 ps at RAMTEST_MHZ=100")
    READ_SAMPLE_PS = int(READ_SAMPLE_PS)
OUTPUT_RELATIVE = Path(f"build/fes-ramtest-quartus-{MHZ}" +
                       ("" if READ_SAMPLE_PS is None else f"-s{READ_SAMPLE_PS}"))
QSF_PINS = "cores/fes-ramtest/constraints.qsf"
QSF_PADS = "cores/fes-ramtest/sdram-pads.qsf"
QUARTUS_LOCK = "cores/fes-ramtest/quartus.lock"
I2C_SITE = "HPSINTERFACEPERIPHERALI2C_X52_Y60_N111"
VERILOG_SOURCES = (
    "cores/fes-pong/rtl/pixel_pll.v",
    "cores/fes-common/rtl/fes_application_gp.v",
    "cores/fes-common/rtl/fes_video_720p.v",
    "cores/fes-common/rtl/fes_hps_ddr.v",
    "cores/fes-common/rtl/fes_hps_ddr_guard.v",
    "cores/fes-ramtest/rtl/mem_channel.v",
    "cores/fes-ramtest/rtl/sdram_byte_lane.v",
    "cores/fes-ramtest/rtl/pattern_latch.v",
    "cores/fes-ramtest/rtl/ram_font.v",
    "cores/fes-ramtest/rtl/ram_display.v",
    "cores/fes-ramtest/rtl/ram_pll.v",
    "cores/fes-common/rtl/sdram/fes_sdram.v",
    "cores/fes-common/rtl/sdram/fes_sdram_de10.v",
    "cores/fes-ramtest/rtl/ddr_rates.v",
    "cores/fes-ramtest/rtl/ddr_channel.v",
    "cores/fes-ramtest/rtl/lat_stats.v",
    "cores/fes-ramtest/rtl/lat_monitor.v",
    "cores/fes-ramtest/rtl/top.v",
)
# The memory clock and the capture clock come from one PLL, half a period
# apart, and the captured read word crosses from one to the other, so they
# are one related group. Their generate-block name depends on the rate.
MEMORY_CLOCK = "ram_clock|*general[0].gpll~PLL_OUTPUT_COUNTER|divclk"
CAPTURE_CLOCK = "ram_clock|*general[1].gpll~PLL_OUTPUT_COUNTER|divclk"
PROJECT_SDC = (
    "# 50 MHz reference, video PLL, and the memory PLL's memory and capture clocks.\n"
    "# Cross-domain button and reset bits are synchronised.\n"
    "create_clock -name FPGA_CLK1_50 -period 20.000 [get_ports {FPGA_CLK1_50}]\n"
    "derive_pll_clocks\n"
    "derive_clock_uncertainty\n"
    "set_clock_groups -asynchronous \\\n"
    "    -group [get_clocks FPGA_CLK1_50] \\\n"
    "    -group [get_clocks {video_clock|pll|general[0].gpll~PLL_OUTPUT_COUNTER|divclk}] \\\n"
    f"    -group [get_clocks {{{MEMORY_CLOCK} {CAPTURE_CLOCK}}}]\n"
)
# Stamped into the bitstream and the comparison package. The kit probe
# rejects a load when these differ. It covers every compiled input.
BUILD_ID = hashlib.sha256(json.dumps({
    "sources": {name: hashlib.sha256((ROOT / name).read_bytes()).hexdigest()
                for name in (*VERILOG_SOURCES, QSF_PINS, QSF_PADS, QUARTUS_LOCK,
                             "scripts/build_fes_ramtest_quartus.py")},
    "mhz": MHZ, "sdc": PROJECT_SDC,
    **({} if READ_SAMPLE_PS is None else {"read_sample_ps": READ_SAMPLE_PS}),
}, sort_keys=True).encode()).hexdigest()[:32]
# Registers on a clock TimeQuest cannot analyse are in no slack row.
UNANALYSED_CLOCKS = ("Illegal Clocks", "Unconstrained Clocks")
UNANALYSED_ROW_RE = re.compile(r"^; (Illegal Clocks|Unconstrained Clocks)\s*; (\d+)\s*; (\d+)\s*;", re.M)
TIMING_CORNERS = ("Slow 1100mV 100C", "Slow 1100mV -40C",
                  "Fast 1100mV 100C", "Fast 1100mV -40C")


class BuildError(ValueError):
    """Raised when the Quartus RAM-tester comparison cannot be compiled."""


TOP_V = "cores/fes-ramtest/rtl/top.v"
PLL_V = "cores/fes-ramtest/rtl/ram_pll.v"
TOP_ANCHOR = "RAM_RATE_MHZ == 100 ? {} :"


def capture_phase_ps(sample_ps: int) -> int:
    return ((2 * SWEEP_CAS + 1) * SWEEP_CLK_PS // 2 + sample_ps) % SWEEP_CLK_PS


def _replace_once(text: str, old: str, new: str, name: str) -> str:
    if text.count(old) != 1:
        raise BuildError(f"{name}: expected one {old!r}, found {text.count(old)}")
    return text.replace(old, new)


def sweep_sources(top: str, pll: str, sample_ps: int) -> tuple[str, str]:
    """top.v and ram_pll.v with the 100 MHz read sample and capture phase
    set to sample_ps. Each anchor must appear exactly once."""
    tables = re.findall(r"localparam integer RAM_READ_SAMPLE_PS =([^;]*);", top)
    if len(tables) != 1:
        raise BuildError(f"top.v: expected one RAM_READ_SAMPLE_PS table, found {len(tables)}")
    found = re.findall(r"RAM_RATE_MHZ == 100 \? (\d+) :", tables[0])
    if len(found) != 1:
        raise BuildError(f"top.v: expected one 100 MHz read sample, found {len(found)}")
    rule = int(found[0])
    old_phase, new_phase = capture_phase_ps(rule), capture_phase_ps(sample_ps)
    table = _replace_once(tables[0], TOP_ANCHOR.format(rule), TOP_ANCHOR.format(sample_ps), "top.v")
    top = _replace_once(top, tables[0], table, "top.v")
    block = pll.split("`elsif RAM_MHZ_100\n", 1)
    if len(block) != 2 or pll.count("`elsif RAM_MHZ_100\n") != 1:
        raise BuildError("ram_pll.v: expected one RAM_MHZ_100 block")
    body, rest = block[1].split("`endif", 1)
    body = _replace_once(body, f'`define RAM_PLL_CAPTURE "{old_phase} ps"\n',
                         f'`define RAM_PLL_CAPTURE "{new_phase} ps"\n', "ram_pll.v")
    body = _replace_once(body, f"`define RAM_PLL_CAPTURE_PS {old_phase}\n",
                         f"`define RAM_PLL_CAPTURE_PS {new_phase}\n", "ram_pll.v")
    return top, block[0] + "`elsif RAM_MHZ_100\n" + body + "`endif" + rest


def sweep_capture_ps() -> int | None:
    """A sweep point's capture phase: its patched ram_pll.v, not the source's."""
    return None if READ_SAMPLE_PS is None else capture_phase_ps(READ_SAMPLE_PS)


def write_sweep_sources(root: Path, project: Path) -> dict[str, Path]:
    if READ_SAMPLE_PS is None:
        return {}
    top, pll = sweep_sources((root / TOP_V).read_text(encoding="utf-8"),
                             (root / PLL_V).read_text(encoding="utf-8"), READ_SAMPLE_PS)
    patched = project / "sweep"
    patched.mkdir()
    (patched / "top.v").write_text(top, encoding="utf-8")
    (patched / "ram_pll.v").write_text(pll, encoding="utf-8")
    return {TOP_V: patched / "top.v", PLL_V: patched / "ram_pll.v"}


def project_qsf(root: Path, project: Path, lock: QuartusLock, patched: dict[str, Path] | None = None) -> str:
    rel = Path(os.path.relpath(root, project)).as_posix()

    def assignment(kind: str, relative: str) -> str:
        return f'set_global_assignment -name {kind} "{rel}/{relative}"'

    lines = [
        'set_global_assignment -name FAMILY "Cyclone V"',
        f"set_global_assignment -name DEVICE {TARGET}",
        f"set_global_assignment -name TOP_LEVEL_ENTITY {TOP}",
        'set_global_assignment -name PROJECT_OUTPUT_DIRECTORY "output_files"',
        "set_global_assignment -name GENERATE_RBF_FILE ON",
        "set_global_assignment -name IGNORE_PARTITIONS ON",
        "set_global_assignment -name NUM_PARALLEL_PROCESSORS ALL",
        "set_global_assignment -name SEED 1",
        "set_global_assignment -name VERILOG_INPUT_VERSION SYSTEMVERILOG_2005",
        f'set_global_assignment -name LAST_QUARTUS_VERSION "{lock.qsf_version}"',
        f'set_global_assignment -name SEARCH_PATH "{rel}/cores/fes-common/generated"',
        'set_global_assignment -name VERILOG_MACRO "QUARTUS"',
        f'set_global_assignment -name VERILOG_MACRO "RAM_MHZ={MHZ}"',
        f'set_global_assignment -name VERILOG_MACRO "RAM_MHZ_{MHZ}"',
        f'set_global_assignment -name VERILOG_MACRO "RAMTEST_BUILD_ID=128\'h{BUILD_ID}"',
        'set_global_assignment -name SDC_FILE "clocks.sdc"',
        (
            "set_instance_assignment -name HPS_LOCATION "
            f"{I2C_SITE} -entity {TOP} -to hdmi_i2c"
        ),
    ]
    lines.extend(
        f"set_instance_assignment -name FAST_OUTPUT_REGISTER ON -to {pin}"
        for pin in ("SDRAM_CKE", "SDRAM_nCS", "SDRAM_nRAS", "SDRAM_nCAS",
                    "SDRAM_nWE", "SDRAM_BA*", "SDRAM_A*")
    )
    patched = patched or {}
    lines.extend(
        f'set_global_assignment -name VERILOG_FILE "{Path(os.path.relpath(patched[source], project)).as_posix()}"'
        if source in patched else assignment("VERILOG_FILE", source)
        for source in VERILOG_SOURCES)
    # The shared pin file, then the tester's pad registers (every DQ and DQM
    # register in its IO cell, as in the nextpnr build), which override it.
    pins = (root / QSF_PINS).read_text(encoding="utf-8")
    pads = (root / QSF_PADS).read_text(encoding="utf-8")
    return "\n".join(lines) + "\n\n" + pins + "\n" + pads + "\n"


def write_project(root: Path, output: Path, lock: QuartusLock) -> Path:
    project = output / "project"
    if project.exists():
        shutil.rmtree(project)
    project.mkdir(parents=True)
    (project / "top.qpf").write_text(
        f'QUARTUS_VERSION = "{lock.series}";\nPROJECT_REVISION = "top";\n',
        encoding="utf-8",
    )
    (project / "clocks.sdc").write_text(PROJECT_SDC, encoding="utf-8")
    patched = write_sweep_sources(root, project)
    (project / "top.qsf").write_text(project_qsf(root, project, lock, patched), encoding="utf-8")
    return project


def check_slack(domain: str, kind: str, line: str) -> None:
    text = line.split(";")[2].strip()
    try:
        slack = float(text)
    except ValueError:
        raise BuildError(f"{domain} {kind} slack {text} is not a number: {line.strip()}") from None
    print(f"{domain} {kind} slack {slack:.3f} ns")
    # TimeQuest prints a sub-picosecond miss as -0.000, which float() reads
    # as zero, so the printed sign also fails the gate.
    if not math.isfinite(slack) or slack < 0 or text.startswith("-"):
        raise BuildError(f"{domain} {kind} slack is {text} ns: {line.strip()}")


def requested_capture_ps(root: Path | None = None) -> int:
    """The capture clock phase ram_pll.v asks for at this build's rate."""
    pll = ((root or ROOT) / "cores/fes-ramtest/rtl/ram_pll.v").read_text(encoding="utf-8")
    found = re.findall(rf"RAM_MHZ_{MHZ}\n(?:`define RAM_PLL_\w+ [^\n]*\n)*?"
                       rf"`define RAM_PLL_CAPTURE_PS (\d+)\n", pll)
    if len(found) != 1:
        raise BuildError(f"ram_pll.v has no single {MHZ} MHz capture phase")
    return int(found[0])


def check_capture_phase(sta_text: str, requested_ps: int) -> None:
    # Quartus fits a PLL phase it can make or refuses it, but check the
    # clock table anyway: the PHY's read latency assumes this phase.
    rises = re.findall(
        r"^; ram_clock\|pll\|general\[1\]\.gpll~PLL_OUTPUT_COUNTER\|divclk\s*; Generated\s*;"
        r"[^;]*;[^;]*; *([\d.]+) *;", sta_text, re.M)
    if not rises and requested_ps == 0:
        # At zero phase Quartus drives the capture registers from the
        # memory clock's own counter and reports no separate capture clock.
        print("capture phase 0 ps: on the memory clock (requested 0 ps)")
        return
    if len(rises) != 1:
        raise BuildError("timing report lacks a unique capture clock row")
    realised_ps = float(rises[0]) * 1000
    print(f"capture phase {realised_ps:.0f} ps (requested {requested_ps} ps)")
    # The table prints nanoseconds to three places.
    if abs(realised_ps - requested_ps) > 1:
        raise BuildError(f"capture clock phase is {rises[0]} ns, ram_pll.v asks for {requested_ps} ps")


def validate_timing(sta_text: str, capture_ps: int | None = None) -> None:
    for needle in ("74.27 MHz",):
        if needle not in sta_text:
            raise BuildError(f"timing report does not mention {needle}")
    if re.search(rf"\b{re.escape(RATES[MHZ])}\d* MHz", sta_text) is None:
        raise BuildError(f"timing report does not mention {RATES[MHZ]} MHz")
    check_capture_phase(sta_text, requested_capture_ps() if capture_ps is None else capture_ps)
    # A constrained crossing can fail hold while every setup path passes.
    # Require setup and hold inventories at every reported device corner;
    # the forwarding-only clock need not have an endpoint slack row.
    expected_clocks = None
    for corner in TIMING_CORNERS:
        for kind in ("setup", "hold"):
            summaries = re.findall(
                rf"^; {re.escape(corner)} Model {kind.title()} Summary\s*;[^\n]*\n(.*?)(?=\n\n|\Z)",
                sta_text, re.M | re.S,
            )
            if len(summaries) != 1:
                raise BuildError(f"timing report lacks a unique {corner} {kind} summary")
            rows = [line for line in summaries[0].splitlines()
                    if "divclk" in line and ("ram_clock" in line or "video_clock" in line)]
            names = [line.split(";")[1].strip() for line in rows]
            memory = [name for name in names if name.startswith("ram_clock|")]
            pixel = [name for name in names if name.startswith("video_clock|")]
            if not memory or len(pixel) != 1 or len(names) != len(set(names)):
                raise BuildError(f"timing report has incomplete or duplicate {corner} {kind} clock rows")
            if expected_clocks is None:
                expected_clocks = set(names)
                # The controller's clock has endpoints. The capture registers
                # take only the pads, so their transfer to the controller is
                # timed here, under the memory clock, as one related group.
                regex = ".*".join(re.escape(part) for part in MEMORY_CLOCK.split("*"))
                if not any(re.fullmatch(regex, name) for name in memory):
                    raise BuildError("timing report lacks required memory endpoint clocks")
            if set(names) != expected_clocks:
                raise BuildError(f"timing report has incomplete {corner} {kind} clock inventory")
            for line in rows:
                check_slack("memory" if "ram_clock" in line else "pixel", kind, line)
    unanalysed = UNANALYSED_ROW_RE.findall(sta_text)
    if sorted(row[0] for row in unanalysed) != sorted(UNANALYSED_CLOCKS):
        raise BuildError("timing report lacks the unconstrained paths summary")
    for row, setup_count, hold_count in unanalysed:
        if int(setup_count) or int(hold_count):
            raise BuildError(f"timing report has {row.lower()}: {setup_count} setup, {hold_count} hold")


def compile(root: Path | None = None) -> Path:
    root = (root or ROOT).resolve()
    lock = load_quartus_lock(root, QUARTUS_LOCK)
    quartus_root, quartus_sh, version = locate_quartus(os.environ.get("QUARTUS_ROOTDIR", ""), root, lock)
    output = root / OUTPUT_RELATIVE
    output.mkdir(parents=True, exist_ok=True)
    project = write_project(root, output, lock)
    env = os.environ.copy()
    env["QUARTUS_ROOTDIR"] = str(quartus_root)
    log = output / "quartus.log"
    runner = root / "scripts" / "run_logged.sh"
    result = subprocess.run(
        [str(runner), str(log), str(quartus_sh), "--flow", "compile", TOP],
        cwd=project,
        env=env,
        check=False,
    )
    if result.returncode != 0:
        raise BuildError(f"Quartus compile failed (exit {result.returncode}); log: {log}")
    sta_built = project / "output_files" / "top.sta.rpt"
    rbf_built = project / "output_files" / "top.rbf"
    if not sta_built.is_file() or not rbf_built.is_file():
        raise BuildError("Quartus compile did not write the timing report and RBF")
    sta_text = sta_built.read_text(encoding="utf-8", errors="replace")
    validate_timing(sta_text, sweep_capture_ps())
    shutil.copyfile(sta_built, output / "top.sta.rpt")
    shutil.copyfile(rbf_built, output / "core.rbf")
    (output / "quartus-version.log").write_text(version + "\n", encoding="utf-8")
    package = write_package(root, output / "core.rbf", output / "comparison.fcore", lock)
    print(version)
    print(f"rbf: {output / 'core.rbf'}")
    print(f"timing: {output / 'top.sta.rpt'}")
    print(f"package: {package}")
    return output


def write_package(root: Path, rbf_path: Path, archive_path: Path, lock: QuartusLock) -> Path:
    """Publish a comparison package whose build id matches the bitstream."""

    rbf = rbf_path.read_bytes()
    revision = subprocess.check_output(
        ["git", "-C", str(root.parents[1]), "rev-parse", "HEAD"], text=True
    ).strip()
    recipe = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
    manifest = encode_manifest({
        "format": 2,
        "core": {
            "id": "fes.ramtest",
            "name": "FES RAM Tester",
            "description": f"Quartus comparison that pattern-tests the SDRAM addon and the HPS DDR window at {MHZ} MHz"
                           + ("" if READ_SAMPLE_PS is None else f", read sample {READ_SAMPLE_PS} ps (sweep point)"),
            "version": "1.1.0",
        },
        "target": {"platform": "de10_nano", "device": TARGET, "programming_profile": "fes-gp-v1"},
        "payload": {"file": "core.rbf", "size": len(rbf), "sha256": hashlib.sha256(rbf).hexdigest()},
        "abi": {"id": "fes.application", "major": 1, "minor": 0},
        "interfaces": [
            {"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": True},
            {"id": "fes.gamepad", "major": 1, "minor": 0, "required": True},
            {"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": True},
        ],
        "build": {
            "id": BUILD_ID,
            "repository": "https://github.com/fes-system/fes",
            "revision": revision,
            "recipe_sha256": recipe,
            "toolchain": f"quartus {lock.release}",
        },
        "source": {
            "license": "GPL-2.0-or-later",
            "repository": "https://github.com/fes-system/fes",
            "revision": revision,
            "notice": "\n\n".join((
                "FES RAM Tester RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).",
                f"Corresponding source for this build: https://github.com/fes-system/fes/tree/{revision}",
                f"Download the exact source archive: https://github.com/fes-system/fes/archive/{revision}.tar.gz",
                f"Package build recipe: https://github.com/fes-system/fes/blob/{revision}/sources/misteross/scripts/build_fes_ramtest_quartus.py",
                f"Full GNU GPL version 2 text: https://github.com/fes-system/fes/blob/{revision}/image/licenses/fes.ramtest/COPYING",
                f"Full GNU GPL version 3 text: https://github.com/fes-system/fes/blob/{revision}/LICENSE",
            )),
        },
    })
    archive_path.write_bytes(_archive_bytes(manifest, rbf))
    if read_package(archive_path).fields["build"]["id"] != BUILD_ID:
        raise BuildError("comparison package build id does not match the bitstream")
    return archive_path


def main() -> None:
    compile()


if __name__ == "__main__":
    main()
