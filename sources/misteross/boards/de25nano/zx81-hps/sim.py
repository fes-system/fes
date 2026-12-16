#!/usr/bin/env python3
"""Exercise DE25 computer MMIO, real HID/CRC mailbox and ZX81 ROM together."""
from pathlib import Path
import argparse
import subprocess
import sys
import tempfile
import time

from build import load, retarget_ram, retarget_tape

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402
ZX81 = ROOT / "cores/fes-zx81/rtl"
SHARED_RTL = ROOT / "boards/de25nano/shared-rtl"
COMMON = ROOT / "cores/fes-common"
Z80 = COMMON / "rtl/z80"


def prepare(bench, output=None):
    if output is None:
        parent = ROOT / "build/sim/de25-zx81-hps"
        parent.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix=bench + "-", dir=parent))
    else:
        output = Path(output).resolve()
        output.mkdir(parents=True, exist_ok=False)
    print(f"DE25 computer simulation directory: {output}", flush=True)
    adapted = []
    for filename, derive in (("zx81_dpram.v", retarget_ram),
                             ("zx81_tape_store.v", retarget_tape)):
        path = output / filename
        path.write_bytes(derive((ZX81 / filename).read_bytes())[0])
        adapted.append(path)
    firmware = load(HERE.parent / "zx81/firmware.py", "de25_sim_firmware")
    captured = {name: (ROOT.parents[1] / name).read_bytes() for name in firmware.INPUTS}
    generated, record = firmware.generate(captured, output / "firmware")
    (output / "zx8x.hex").write_bytes(generated["zx8x.hex"])
    (output / "zx81_firmware.hpp").write_bytes(firmware.simulation_header(record))
    runtime = ROOT.parent / "libmister-runtime/src/native/generated/fes_computer.hpp"
    (output / "fes_computer.hpp").write_bytes(runtime.read_bytes())
    sources = [HERE / "fes_de25_computer.v", HERE / "video.v",
               SHARED_RTL / "fes_computer_mailbox.v",
               ZX81 / "zx81_keyboard.v", SHARED_RTL / "zx81_machine_clock.v",
               SHARED_RTL / "zx81_machine.sv", *adapted]
    sources += [Z80 / (name + ".sv") for name in
                ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos")]
    return output, sources


def run(bench):
    if bench == "standard-expansion":
        from standard_expansion_sim import run as expansion
        expansion()
        return
    if bench == "standard":
        run_standard()
        return
    if bench == "min-standard":
        run_min_standard()
        return
    if bench == "board":
        run_board()
        return
    output, sources = prepare(bench)
    # These benches drive top-level pins and only read internal RTL state.
    # Writable internal visibility needlessly makes every signal an input to eval.
    observers = output / "read-only-observers.vlt"
    observers.write_text('`verilator_config\npublic_flat_rd -module "*" -var "*"\n')
    parameters = ["-GBUILD_ID=128'h00112233445566778899aabbccddeeff"] if bench == "endpoint" else []
    testbench = HERE / ("endpoint_tb.cpp" if bench == "endpoint" else "computer_tb.cpp")
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "2",
                    str(observers), "-O3", "--top-module", "fes_de25_computer",
                    "-Wno-UNOPTFLAT", "-Wno-CASEINCOMPLETE", "-Wno-WIDTHTRUNC",
                    "-Wno-WIDTHEXPAND", "-Wno-PINCONNECTEMPTY", "-Wno-IMPLICITSTATIC",
                    "-Wno-CASEX", "-I" + str(HERE), "-I" + str(HERE / "generated"),
                    "-I" + str(COMMON / "generated"), "-I" + str(ZX81), "-I" + str(Z80),
                    "-MAKEFLAGS", "OPT_FAST=-O3",
                    "-CFLAGS", "-O3 -I" + str(output) + " -I" + str(HERE) + " -I" + str(HERE / "generated"),
                    "--Mdir", str(output), *parameters, *map(str, sources), str(testbench)],
                   cwd=ROOT, check=True)
    started = time.monotonic()
    subprocess.run([str(output / "Vfes_de25_computer")], cwd=output, check=True)
    print(f"DE25 computer {bench} simulation elapsed: {time.monotonic() - started:.3f} seconds; output {output}", flush=True)


def run_board():
    parent = ROOT / "build/sim/de25-zx81-hps"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="board-", dir=parent))
    print(f"DE25 board simulation directory: {output}", flush=True)
    board = HERE / "board.v"
    display_models = ROOT / "boards/de25nano/display/sim_models.v"
    reset = ROOT / "boards/de25nano/hps/fes_de25_top_reset.v"
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-O2",
                    "--public-flat-rw", "-Wno-DECLFILENAME",
                    "--top-module", "fes_de25_zx81_board", "--Mdir", str(output),
                    str(board), str(display_models), str(reset), str(HERE / "board_tb.cpp")],
                   cwd=ROOT, check=True)
    subprocess.run([str(output / "Vfes_de25_zx81_board")], cwd=output, check=True)


def run_standard():
    output, sources = prepare("standard")
    scanout = HERE.parent / "scanout"
    display = load(HERE.parent / "display/build.py", "standard_session_display_ram")
    reader = output / "fes_menu_reader_de25.v"
    reader.write_bytes(display.retarget_menu_ram((SHARED_RTL / "fes_menu_reader.v").read_bytes())[0])
    # DI; marker=5a at5000; continuously increment5001 without firmware services.
    program = bytes.fromhex("f3 31 ff 7f 3e 5a 32 00 50 3a 01 50 3c 32 01 50 c3 09 00")
    (output / "standard-session-rom.hex").write_text("".join(f"{b:02x}\n" for b in program + bytes(8192-len(program))))
    sources += [HERE / "fes_de25_zx81_standard.v", HERE / "standard_session_harness.v",
        SHARED_RTL / "fes_zx81_core.v", ZX81 / "zx81_video_720p.v",
        scanout / "fes_de25_session_display.v", scanout / "fes_de25_scanout.v",
        SHARED_RTL / "fes_display_plane.v", COMMON / "rtl/fes_display_cdc.v",
        SHARED_RTL / "fes_menu_control.v", SHARED_RTL / "fes_menu_video.v", reader]
    waivers = ("UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "WIDTHTRUNC",
        "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME", "IMPLICITSTATIC", "VARHIDDEN", "CASEX", "BLKSEQ")
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "2", "--public-flat-rw",
        "-O3", "-Wall", *["-Wno-" + name for name in waivers],
        "--top-module", "fes_de25_standard_session_harness", "--Mdir", str(output),
        "-I" + str(HERE), "-I" + str(COMMON / "generated"), "-I" + str(ZX81),
        "-I" + str(Z80), "-I" + str(scanout),
        "-CFLAGS", "-O2 -DFES_DE25_STANDARD_CORE -I" + str(scanout),
        *map(str, sources), str(scanout / "session_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vfes_de25_standard_session_harness")], cwd=output, check=True)


def run_min_standard():
    output, _ = prepare("min-standard")
    adapted = [output / "zx81_dpram.v", output / "zx81_tape_store.v"]
    scanout = HERE.parent / "scanout"
    pc386 = HERE.parent / "pc386"
    # 1. Unit-test fes_zx81_raw_capture (PAL 270, NTSC 254->270 pad, FAST skip).
    raw_dir = output / "raw-capture"
    raw_dir.mkdir()
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-O3", "-Wall",
                    "--top-module", "fes_zx81_raw_capture", "--Mdir", str(raw_dir),
                    str(SHARED_RTL / "fes_zx81_raw_capture.v"), str(HERE / "raw_capture_tb.cpp"),
                    "-CFLAGS", "-O2 -std=c++17"], cwd=ROOT, check=True)
    subprocess.run([str(raw_dir / "Vfes_zx81_raw_capture")], cwd=raw_dir, check=True)

    # 2. Full-system simulation of fes_de25_zx81_min_standard with real OpenROM.
    sources = [
        HERE / "fes_de25_zx81_min_standard.v",
        HERE / "fes_de25_computer.v",
        SHARED_RTL / "fes_zx81_min_core.v",
        SHARED_RTL / "fes_zx81_raw_capture.v",
        SHARED_RTL / "fes_computer_mailbox.v",
        SHARED_RTL / "fes_display_plane.v",
        SHARED_RTL / "fes_menu_control.v",
        SHARED_RTL / "fes_de25_raw_capture_dyn.v",
        SHARED_RTL / "fes_de25_hps_window_capture.v",
        pc386 / "fes_de25_hps_window_control.v",
        COMMON / "rtl/fes_hps_ddr_guard.v",
        COMMON / "rtl/fes_display_cdc.v",
        scanout / "fes_de25_min_session_display.v",
        scanout / "fes_de25_min_scanout.v",
        ZX81 / "zx81_keyboard.v",
        SHARED_RTL / "zx81_machine_clock.v",
        SHARED_RTL / "zx81_machine.sv",
        *adapted,
        *(Z80 / (name + ".sv") for name in ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos")),
    ]
    waivers = ("UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "WIDTHTRUNC",
               "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME", "IMPLICITSTATIC",
               "VARHIDDEN", "CASEX", "BLKSEQ")
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "2", "--public-flat-rw",
                    "-O3", "-Wall", *["-Wno-" + name for name in waivers],
                    "-GBUILD_ID=128'h00112233445566778899aabbccddeeff",
                    '-GFIRMWARE_INIT="zx8x.hex"',
                    "--top-module", "fes_de25_zx81_min_standard", "--Mdir", str(output),
                    "-I" + str(HERE), "-I" + str(HERE / "generated"),
                    "-I" + str(COMMON / "generated"), "-I" + str(ZX81), "-I" + str(Z80),
                    "-I" + str(scanout), "-I" + str(scanout / "generated"), "-I" + str(pc386), "-I" + str(pc386 / "generated"),
                    "-CFLAGS", "-O3 -std=c++17 -I" + str(output),
                    *map(str, sources), str(HERE / "min_standard_tb.cpp")], cwd=ROOT, check=True)
    started = time.monotonic()
    subprocess.run([str(output / "Vfes_de25_zx81_min_standard")], cwd=output, check=True)
    print(f"DE25 ZX81 min-standard simulation elapsed: {time.monotonic() - started:.3f} seconds; output {output}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bench", choices=("all", "endpoint", "machine", "board", "standard", "min-standard", "standard-expansion"), default="all")
    selected = parser.parse_args().bench
    for bench in (("endpoint", "machine", "board", "standard", "min-standard", "standard-expansion") if selected == "all" else (selected,)):
        run(bench)


if __name__ == "__main__":
    main()
