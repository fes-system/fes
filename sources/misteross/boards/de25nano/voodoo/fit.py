#!/usr/bin/env python3
"""Measure just the SST-1 RTL on the DE25 device. Never assemble or program."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parents[3]))
from boards.de25nano import build as board
from boards.de25nano.voodoo.run import HERE, PLAYER, RTL
from scripts.quartus_tools import held_quartus_lease

TOP = "fes_sst1_de25"
ROM_TOP = "fes_sst1_rom_de25"
HOST = ("host_valid", "host_ready", "host_addr[*]", "host_data[*]")
VIRTUAL = ("status[*]", "fault", "mem_fault", "fault_addr[*]", "awaddr[*]",
           "araddr[*]", "awlen[*]", "arlen[*]", "awvalid", "wvalid", "wlast", "arvalid",
           "rready", "bready", "wdata[*]", "wstrb[*]", "awready", "wready", "arready",
           "rvalid", "rlast", "bvalid", "bresp[*]", "rresp[*]", "rdata[*]")


def prepare(out, rom=None):
    top = ROM_TOP if rom else TOP
    rtl = RTL + PLAYER if rom else RTL
    pins = ("reset", "memory_ready", "vblank") + (("done",) if rom else HOST) + VIRTUAL
    if rom:
        with rom.open("rb") as src:
            image = src.read(8192 * 15 + 1)
        if not re.fullmatch(rb"(?:[a-f0-9]{5}[048c][a-f0-9]{8}\n){1,8192}", image):
            raise ValueError("expected 1 to 8192 aligned 56-bit replay words from --rom-out")
    out.mkdir(parents=True, exist_ok=False)
    (out / "OWNER").write_text("owner: FES / DE25 Voodoo / fit.py\n"
                               "purpose: internal timing and utilization measurement\n"
                               "when: measurement recorded\n")
    sources = []
    for name in rtl:
        data = (HERE / name).read_bytes()
        (out / name).write_bytes(data)
        sources.append(f"{hashlib.sha256(data).hexdigest()}  {name}\n")
    if rom:
        # Match the ROM's address width (at least one bit) while keeping
        # the logical replay length and the original trace digest intact.
        words = len(image) // 15
        capacity = 1 << max(1, (words - 1).bit_length())
        padded = image + b"00000000000000\n" * (capacity - words)
        for name, data in (("replay.hex", image), ("replay_init.hex", padded)):
            (out / name).write_bytes(data)
            sources.append(f"{hashlib.sha256(data).hexdigest()}  {name}\n")
    (out / "rtl.sha256").write_text("".join(sources))
    series = board.quartus_metadata()["series"]
    (out / f"{top}.qpf").write_text(f'QUARTUS_VERSION = "{series}"\nPROJECT_REVISION = "{top}"\n')
    settings = [("FAMILY", '"Agilex 5"'), ("DEVICE", board.DEVICE), ("TOP_LEVEL_ENTITY", top),
                ("PROJECT_OUTPUT_DIRECTORY", "output_files"), ("NUM_PARALLEL_PROCESSORS", "4"),
                ("SEED", "1"), ("SDC_FILE", "clocks.sdc")]
    settings.extend(("SYSTEMVERILOG_FILE", name) for name in rtl)
    qsf = "".join(f"set_global_assignment -name {k} {v}\n" for k, v in settings)
    if rom:
        qsf += f"set_parameter -name WORDS {words}\n"
    qsf += 'set_instance_assignment -name IO_STANDARD "1.1-V" -to clk\n'
    qsf += "".join(f"set_instance_assignment -name VIRTUAL_PIN ON -to {{{p}}}\n" for p in pins)
    (out / f"{top}.qsf").write_text(qsf)
    (out / "clocks.sdc").write_text(
        "create_clock -name card -period 10.000 [get_ports clk]\n"
        "derive_clock_uncertainty\n"
        "set data_inputs [remove_from_collection [all_inputs] [get_ports clk]]\n"
        "set_input_delay -clock card -max 0.000 $data_inputs\n"
        "set_input_delay -clock card -min 0.000 $data_inputs\n"
        "set_output_delay -clock card -max 0.000 [all_outputs]\n"
        "set_output_delay -clock card -min 0.000 [all_outputs]\n")
    return top


def check_reports(out, top):
    if top == ROM_TOP:
        log = (out / "syn.log").read_text(errors="replace")
        if ("readmemh: reading from file 'replay_init.hex'" not in log or
                re.search(r"Warning \((?:127004|113027|113028)\)", log)):
            raise ValueError("missing, incomplete or truncated replay ROM initialization")
    prefix = out / "output_files" / top
    fit = prefix.with_suffix(".fit.summary").read_text()
    summary = prefix.with_suffix(".sta.summary").read_text()
    report = prefix.with_suffix(".sta.rpt").read_text(errors="replace")
    print(fit, summary)
    if not re.search(r"^Total pins : 1 /", fit, re.M):
        raise ValueError("the primary clock must be the only physical pin")
    if not re.search(r"^; card\s+; Base ; 10\.000 ;", report, re.M):
        raise ValueError("missing 100 MHz clock")
    for item in ("Illegal Clocks", "Unconstrained Clocks", "Unconstrained Input Ports",
                 "Unconstrained Output Ports"):
        if not re.search(rf"^; {item}\s+;\s+0\s+;\s+0\s+;", report, re.M):
            raise ValueError(f"missing or nonzero {item}")
    for kind in ("Setup", "Hold", "Minimum Pulse Width"):
        row = re.search(rf"Type\s*: {kind} 'card'\s+Slack : ([-.\d]+)\s+TNS\s+: ([-.\d]+)", summary)
        if not row or float(row[1]) < 0 or float(row[2]) != 0:
            raise ValueError(f"missing or failing {kind} timing")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path, help="fresh project directory")
    parser.add_argument("--rom", type=Path, help="fit the optional replay source with this trace ROM")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args()
    if not held_quartus_lease("pro"):
        parser.error("run through scripts/quartus_jobs.py with a Quartus Pro lease")
    tool, version = board.locate_quartus(args.quartus_root)
    out = args.output.resolve()
    top = prepare(out, args.rom)
    print(f"{version} / virtual pins / {out}", flush=True)
    for stage in ("syn", "fit", "sta"):
        if shutil.disk_usage(out).free < 30 * 1024**3:
            raise ValueError("less than 30 GiB free")
        cmd = [tool.with_name("quartus_" + stage)]
        if stage == "sta":
            cmd.append("--multicorner")
        with (out / (stage + ".log")).open("w") as log:
            subprocess.run([*cmd, top], cwd=out, check=True, stdout=log, stderr=subprocess.STDOUT)
    check_reports(out, top)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        sys.exit(f"SST-1 fit failed: {error}")
