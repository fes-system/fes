# SPDX-License-Identifier: MIT
"""Elaborate the native 286 for simulation, DE10 timing and the package producer."""

import argparse
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
if __package__ in (None, ""):
    sys.path.insert(0, str(ROOT))

from scripts import pc286_pipeline
from scripts.quartus_timing_summary import DESIGN_TNS, SUMMARY_ROW_RE, WORST_SLACK, validate_timing_report
from scripts.quartus_tools import load_quartus_lock

PC = "cores/fes-pc286"
AT = "cores/fes-pc386"
COMMON = "cores/fes-common"
INCLUDES = (f"{COMMON}/generated", f"{COMMON}/vendor/kf8259", f"{COMMON}/vendor/kf8253")
CPU = tuple(str(path.relative_to(ROOT)) for path in sorted(ROOT.glob(f"{PC}/rtl/native/*.sv")))
MACHINE = (
    *(str(path.relative_to(ROOT)) for glob in (
        f"{COMMON}/vendor/kf8253/KF8253*.sv", f"{COMMON}/vendor/kf8259/KF8259*.sv") for path in sorted(ROOT.glob(glob))),
    *(f"{AT}/rtl/pc386_{module}.sv" for module in (
        "rate", "ram", "pic", "sysctl", "kbc", "rtc", "ata", "vga", "vga_scanout",
        "presenter", "plane_bridge", "port2", "disk", "rom")),
    *(f"{COMMON}/rtl/fes_{module}.v" for module in (
        "display_plane", "display_cdc", "computer_mailbox", "computer_storage")),
    *(f"cores/fes-menu/rtl/fes_menu_{module}.v" for module in ("control", "video", "reader")),
    *(f"{PC}/rtl/pc286_{module}.sv" for module in (
        "native_cpu", "at_bus", "neat_io", "neat_refresh", "at", "vga", "machine", "memory", "system")),
)
SHELL = (
    *(f"{COMMON}/rtl/{module}.v" for module in (
        "pixel_pll", "fes_audio_pll", "fes_audio_output", "fes_audio_i2s", "fes_hps_ddr", "fes_hps_ddr_guard")),
    f"{PC}/rtl/top.sv",
)


def firmware(directory: Path, root: Path = ROOT) -> None:
    vga = (directory / "vgabios.bin").read_bytes()
    bios = (directory / "bios.bin").read_bytes()
    if len(vga) != 32768 or len(bios) != 65536:
        raise ValueError("expected 32 KiB VGA and 64 KiB AT firmware")
    data = vga + bios
    target = root / "build/firmware/pc286/pc286-rom.hex"
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text("".join(data[i:i+16][::-1].hex() + "\n" for i in range(0, len(data), 16)))


def qsf(*, build_id=None, seed=1, threads=4) -> str:
    lines = [
        'set_global_assignment -name FAMILY "Cyclone V"',
        "set_global_assignment -name DEVICE 5CSEBA6U23I7",
        "set_global_assignment -name TOP_LEVEL_ENTITY top",
        "set_global_assignment -name PROJECT_OUTPUT_DIRECTORY output_files",
        f"set_global_assignment -name NUM_PARALLEL_PROCESSORS {threads}",
        f"set_global_assignment -name SEED {seed}",
        "set_global_assignment -name OPTIMIZATION_TECHNIQUE SPEED",
        "set_global_assignment -name PHYSICAL_SYNTHESIS_COMBO_LOGIC ON",
        "set_global_assignment -name PHYSICAL_SYNTHESIS_REGISTER_DUPLICATION ON",
        "set_global_assignment -name PHYSICAL_SYNTHESIS_REGISTER_RETIMING ON",
        "set_global_assignment -name PHYSICAL_SYNTHESIS_EFFORT EXTRA",
        "set_global_assignment -name VERILOG_INPUT_VERSION SYSTEMVERILOG_2005",
        f'set_global_assignment -name SEARCH_PATH "{ROOT}/{INCLUDES[0]}"',
        f'set_global_assignment -name SDC_FILE "{ROOT}/{PC}/clocks.sdc"',
        "set_instance_assignment -name HPS_LOCATION HPSINTERFACEPERIPHERALI2C_X52_Y60_N111 -entity top -to hdmi_i2c",
        "set_global_assignment -name VERILOG_FILE pc286_system.v",
    ]
    if build_id is not None:
        if not re.fullmatch(r"[a-f0-9]{32}", build_id) or not int(build_id, 16):
            raise ValueError("invalid PC286 package design ID")
        # Quartus otherwise appends this assignment to the checked input.
        version = load_quartus_lock(ROOT, f"{PC}/quartus.lock").qsf_version
        lines += [
            f'set_global_assignment -name LAST_QUARTUS_VERSION "{version}"',
            "set_global_assignment -name GENERATE_RBF_FILE ON",
            f"set_global_assignment -name VERILOG_MACRO \"FES_PC286_BUILD_ID=128'h{build_id}\"",
        ]
    for source in SHELL:
        kind = "SYSTEMVERILOG_FILE" if source.endswith(".sv") else "VERILOG_FILE"
        lines.append(f'set_global_assignment -name {kind} "{ROOT}/{source}"')
    return "\n".join(lines) + "\n" + (ROOT / AT / "constraints-oss.qsf").read_text()


def check_timing(path: Path) -> list:
    # quartus_sh can return success with negative setup slack.
    text = path.read_text(encoding="utf-8", errors="replace")
    analyses = validate_timing_report(text, ValueError)
    clocks = re.findall(r"^; (\S+)\s*; Generated\s*; [0-9.]+\s*; ([0-9.]+) MHz\s*;", text, re.M)
    # The validated multicorner summary lists each PLL twice. Slack
    # precedes Design-wide TNS and per-clock TNS follows it. A TNS
    # value of zero cannot establish that a path was timed.
    rows = SUMMARY_ROW_RE.findall(text)
    labels = [row[0] for row in rows]
    split = labels.index(DESIGN_TNS)
    slack, tns = rows[labels.index(WORST_SLACK) + 1:split], rows[split + 1:]
    for pll, target, tolerance in (("system_clock", 100, .01), ("video_clock", 74.25, .03),
                                   ("sound_clock", 12.288, .01)):
        outputs = [(name, float(rate)) for name, rate in clocks
                   if name.startswith(pll + "|") and name.endswith("|divclk")]
        if len(outputs) != 1:
            raise ValueError(f"expected a single {pll} output clock")
        name, rate = outputs[0]
        if abs(target - rate) > tolerance:
            raise ValueError(f"unexpected {pll} frequency {rate} MHz")
        for group, section in (("slack", slack), ("TNS", tns)):
            coverage = [(setup, hold) for clock, setup, hold, *_ in section if clock == name]
            if len(coverage) != 1 or any(v == "N/A" or v.startswith("-") for v in coverage[0]):
                raise ValueError(f"missing or failed setup/hold {group} for {pll}")
    for analysis in analyses:
        print(analysis["type"], analysis["slack_ns"], "ns")
    return analyses


DE10_MACHINE = (*MACHINE, f"{AT}/rtl/pc386_fdc.sv")


def machine_program() -> str:
    # Import the exact scheduled graph checked by the lockstep bench.
    # Preserve the M10Ks for Quartus and expand small register arrays.
    includes = " ".join(f"-I{path}" for path in INCLUDES)
    # Keep project paths out of Yosys's command string. Even a change
    # in path length can reorder parameterized FIFOs during elaboration,
    # changing the names and statement order presented to the fitter.
    return (
        "read_json /dev/stdin; setattr -mod -unset top pc286_step; "
        f"read_verilog -sv -defer -DPC286_PIPELINE {includes} "
        f"{PC}/rtl/pc286_pipeline.sv {' '.join(DE10_MACHINE)}; "
        "hierarchy -check -top pc286_system -chparam PROTECTED_ENTRY 1; proc -norom; flatten; opt -purge; "
        "memory_collect; memory_map t:$mem_v2 r:WR_PORTS>1 %i a:ramstyle %d; "
        # A registered head keeps the 16-entry VGA request FIFO from
        # feeding planar writes through two M10Ks in a single clock.
        "select -assert-count 1 c:machine.display.vga.fifo.storage.g_mlab.memory t:$mem_v2 %i; "
        "memory_map c:machine.display.vga.fifo.storage.g_mlab.memory; "
        # Slang emits lane muxes which the Verilog backend leaves as cell instances.
        "techmap t:$bwmux; select -assert-none t:$bwmux; "
        "opt -purge; check -assert; scc -expect 0; stat; "
        "attrmap -remove src; attrmap -remove hdlname; rename -unescape; write_verilog"
    )


STEP_SOURCES = (f"{PC}/rtl/pc286_step.sv", *CPU)


def canonical_elaboration() -> str:
    return "\n".join((*pc286_pipeline.programs(Path("$PROJECT"), STEP_SOURCES, protected=True), machine_program())) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--firmware", type=Path)
    parser.add_argument("--protected-system", action="store_true",
                        help="simulate the protected AT from the firmware directory")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--project", type=Path)
    mode.add_argument("--file-list", type=Path, help="write the Verilator file list for system simulation")
    mode.add_argument("--check-timing", type=Path, help="check the diagnostic Multicorner TimeQuest report")
    parser.add_argument("--yosys", default="yosys")
    parser.add_argument("--build-id")
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()
    if args.check_timing:
        try:
            check_timing(args.check_timing)
        except (OSError, ValueError) as exc:
            parser.error(str(exc))
        return
    if not args.firmware:
        parser.error("--firmware is required for elaboration")
    if args.protected_system and not args.file_list:
        parser.error("--protected-system is simulation only")
    # Keep the diagnostic ROM separate from the board producer's input.
    firmware(args.firmware, args.firmware if args.protected_system else ROOT)
    if args.file_list:
        args.file_list.write_text("\n".join((*CPU, *DE10_MACHINE)) + "\n")
        return
    project = args.project.resolve()
    project.mkdir(parents=True, exist_ok=False)
    pc286_pipeline.build(args.yosys, ROOT, project, STEP_SOURCES, protected=True)
    with (project / "step.json").open("rb") as step, (project / "pc286_system.v").open("wb") as board:
        subprocess.run([args.yosys, "-q", "-p", machine_program()], stdin=step, stdout=board,
                       check=True, cwd=ROOT, timeout=600)
    (project / "top.qpf").write_text('PROJECT_REVISION = "top"\n')
    (project / "top.qsf").write_text(qsf(build_id=args.build_id, seed=args.seed, threads=args.threads))


if __name__ == "__main__":
    main()
