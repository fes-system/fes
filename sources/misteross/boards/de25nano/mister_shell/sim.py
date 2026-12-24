#!/usr/bin/env python3
"""Simulate fes.mister-shell 1.6 with an upstream MiSTer core (Template_MiSTer).

The core's tree is an input, never part of FES: pass the checkout of the fork
(or of upstream at the commit under test) with --core. Its own sys/ is not
read; the shell's pinned sys/ files are compiled in its place, as a farm build
does. The bench is sim/shell_tb.cpp.

--sdram runs sim/sdram_tb.cpp instead, with the shell's own fixture core
(sim/sdram_probe) on a model of the board's SDRAM chip.

--capture runs sim/capture_tb.cpp: the capture fixture's controller
(sim/sdram_capture) reading through sys/fes_sdram_capture.v at its real clock
phases, against a chip model that answers when a real one would; then it
elaborates the whole fixture behind the shell.

--file runs sim/file_tb.cpp: the transport, GP crossing, file burst (1.6)
and HPS link in front of the shell's hps_io, sending files word by word and
by burst, WIDE and 8-bit, against a core whose ioctl_wait stalls at random,
the keyboard commands against ps2_key and the PS/2 lines, and mounts and
sectors on an SD slot.

--ddram runs sim/ddram_tb.cpp: the shell's DDRAM path (fes_mister_ddram and
fes_mister_window) between a randomised core and a model of the HPS window,
then sim/ddram_probe_tb.cpp: the DDRAM probe fixture's work on the same path.

--fpga-ddr runs sim/lpddr_tb.cpp: fes_mister_lpddr (a port with fes/ddram.toml)
between a randomised core and an AXI4 memory that reorders all it may; then
sim/lpddr_calibration_tb.cpp: the calibration status reader against a status
register that answers when it likes; then it elaborates the shell fpga_ddr.py
derives for such a port, with the DDRAM probe.

--audio runs sim/dc_tb.cpp: the DC blocker on constant levels, a tone and a
full-scale step, then sim/audio_tb.cpp: the low-pass filter's response, and both
together on a core's first step; then sim/iir_tb.cpp: upstream's core-side
filter, its coefficients as real parameters against the same ones on its ports.
"""
from pathlib import Path
import argparse
import importlib.util
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
ROOT = BOARD.parents[1]
SHARED = BOARD / "shared-rtl"
COMMON = ROOT / "cores/fes-common"
WAIVERS = ("UNUSEDSIGNAL", "UNUSEDPARAM", "UNOPTFLAT", "CASEINCOMPLETE", "CASEOVERLAP", "WIDTHTRUNC",
           "WIDTHEXPAND", "SYNCASYNCNET", "PINCONNECTEMPTY", "DECLFILENAME", "IMPLICITSTATIC",
           "VARHIDDEN", "CASEX", "BLKSEQ", "BLKANDNBLK", "MULTITOP", "IMPLICIT", "PINMISSING", "WIDTH",
           "UNDRIVEN", "LATCH", "MULTIDRIVEN", "COMBDLY", "INITIALDLY", "SELRANGE", "TIMESCALEMOD",
           "UNUSEDGENVAR", "GENUNNAMED", "VARHIDDEN", "ASCRANGE", "LITENDIAN", "PROCASSWIRE", "REALCVT")
OPTIONAL_WAIVERS = ("PROCASSINIT", "SIMILARNAME")
SHELL_RTL = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_uart_rx.v", "fes_mister_audio_lowpass.v", "fes_mister_dc_blocker.v", "fes_mister_gp_crossing.v",
             "fes_mister_hps_link.v", "fes_mister_file_burst.v", "fes_mister_capture.v", "fes_mister_aspect.v", "fes_mister_ddram.v", "fes_mister_window.v")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def core_sources(core):
    """The core's own HDL from its files.qip, without upstream sys/ and without its PLL."""
    shell = load(HERE / "port.py", "mister_shell_port")
    return shell.core_sources(core)


def optional_waivers():
    return [w for w in OPTIONAL_WAIVERS
            if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]


def shell_sources(core, output):
    """The shell's sources and includes with `core`'s, writing its build_id.v into `output`."""
    (output / "build_id.v").write_text('`define BUILD_DATE "000000"\n')
    sources = [*(HERE / name for name in SHELL_RTL), HERE / "sim/models.v", HERE / "sys/hps_io.sv",
               HERE / "sys/altddio_out.v", HERE / "sys/arcade_video.v",
               SHARED / "fes_menu_control.v", SHARED / "fes_de25_hps_window_capture.v",
               SHARED / "fes_de25_raw_capture_dyn.v",
               BOARD / "shared-rtl/fes_de25_hps_window_control.v",
               COMMON / "rtl/fes_hps_ddr_guard.v",
               COMMON / "rtl/fes_audio_capture_fifo.v",
               BOARD / "scanout/fes_de25_min_session_display.v",
               BOARD / "scanout/fes_de25_min_scanout.v",
               COMMON / "rtl/fes_display_cdc.v", *core_sources(core)]
    includes = [output, HERE, HERE / "sys", core, COMMON, COMMON / "generated", COMMON / "rtl",
                SHARED, SHARED / "generated", BOARD / "pc386", BOARD / "pc386/generated",
                BOARD / "scanout", BOARD / "scanout/generated"]
    return sources, includes


def run(core, bench="shell_tb.cpp", sdram_chips=1):
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix=core.name.lower() + "-", dir=parent))
    print(f"DE25 MiSTer shell simulation directory: {output}", flush=True)
    sources, includes = shell_sources(core, output)
    extra = optional_waivers()
    shell = load(HERE / "port.py", "mister_shell_port")
    sources_list = core_sources(core)
    rotates = any(shell.screen_rotate(path) for path in sources_list)
    port_macros = sorted({macro for path in sources_list for macro in shell.verilog_macros(path)})
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", "--pins-inout-enables",
                    *["-Wno-" + name for name in (*WAIVERS, *extra)],
                    *(["+define+MISTER_FB=1"] if rotates else []),
                    *[f"+define+{macro}" for macro in port_macros],
                    "--top-module", "fes_de25_mister_shell", f"-GSDRAM_CHIPS={sdram_chips}", "--Mdir", str(output),
                    *["-I" + str(path) for path in includes], "-CFLAGS", "-O2",
                    "-CFLAGS", f"-DFES_SDRAM_CHIPS={sdram_chips}",
                    *map(str, sources), str(HERE / "sim" / bench)], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vfes_de25_mister_shell")], cwd=output, check=True)


def run_fpga_ddr():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="fpga-ddr-", dir=parent))
    print(f"DE25 MiSTer shell FPGA DDR simulation directory: {output}", flush=True)
    waivers = ["-Wno-" + name for name in (*WAIVERS, *optional_waivers())]
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", *waivers,
                    "--top-module", "fes_mister_lpddr", "--Mdir", str(output / "lpddr"), "-CFLAGS", "-O2",
                    str(HERE / "fes_mister_lpddr.v"), str(HERE / "sim/lpddr_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "lpddr/Vfes_mister_lpddr")], cwd=output, check=True)
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", *waivers,
                    "--top-module", "fes_mister_lpddr_calibration", "--Mdir", str(output / "calibration"),
                    "-CFLAGS", "-O2", str(HERE / "fes_mister_lpddr_calibration.v"),
                    str(HERE / "sim/lpddr_calibration_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "calibration/Vfes_mister_lpddr_calibration")], cwd=output, check=True)
    derived = output / "fes_de25_mister_shell.v"
    derived.write_bytes(load(HERE / "fpga_ddr.py", "mister_shell_fpga_ddr").shell_rtl(
        (HERE / "fes_de25_mister_shell.v").read_bytes()))
    sources, includes = shell_sources(HERE / "sim/ddram_probe", output)
    sources = [derived if path.name == derived.name else
               HERE / "fes_mister_lpddr.v" if path.name == "fes_mister_ddram.v" else path for path in sources]
    lint = subprocess.run(["verilator", "--lint-only", "-Wall", "-Wno-fatal",
                           *(name for name in waivers if name not in ("-Wno-PINMISSING", "-Wno-IMPLICIT", "-Wno-WIDTH",
                                                                      "-Wno-WIDTHTRUNC", "-Wno-WIDTHEXPAND")),
                           "--top-module", "fes_de25_mister_shell", *("-I" + str(path) for path in includes),
                           *map(str, sources)], cwd=ROOT, stderr=subprocess.PIPE, text=True)
    # A pin the derivation left out, misnamed or missized is an error, in that file alone.
    found = [line for line in lint.stderr.splitlines() if line.startswith("%Error") or
             line.startswith("%Warning") and derived.name in line]
    if lint.returncode or found:
        raise SystemExit("the derived shell does not elaborate cleanly:\n" + "\n".join(found or [lint.stderr]))
    print("the shell with the FPGA's own DDR elaborates", flush=True)


def run_ddram():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="ddram-", dir=parent))
    print(f"DE25 MiSTer shell DDRAM simulation directory: {output}", flush=True)
    sources = [HERE / "sim/ddram_bench.v", HERE / "fes_mister_ddram.v", HERE / "fes_mister_window.v",
               COMMON / "rtl/fes_hps_ddr_guard.v"]
    extra = [w for w in OPTIONAL_WAIVERS
             if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall",
                    *["-Wno-" + name for name in (*WAIVERS, *extra)],
                    "--top-module", "ddram_bench", "--Mdir", str(output), "-CFLAGS", "-O2",
                    *map(str, sources), str(HERE / "sim/ddram_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vddram_bench")], cwd=output, check=True)
    probe = output / "probe"
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall",
                    *["-Wno-" + name for name in (*WAIVERS, *extra)],
                    "--top-module", "ddram_probe_bench", "--Mdir", str(probe), "-CFLAGS", "-O2",
                    "-CFLAGS", "-I" + str(HERE / "sim"),
                    str(HERE / "sim/ddram_probe_bench.v"), str(HERE / "sim/ddram_probe/rtl/probe.sv"),
                    *map(str, sources[1:]), str(HERE / "sim/ddram_probe_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(probe / "Vddram_probe_bench")], cwd=probe, check=True)


def run_file():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    extra = [w for w in OPTIONAL_WAIVERS
             if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]
    sources = [HERE / "sim/file_bench.v", HERE / "fes_mister_transport.v", HERE / "fes_mister_gp_crossing.v",
               HERE / "fes_mister_file_burst.v", HERE / "fes_mister_hps_link.v", HERE / "sys/hps_io.sv"]
    for wide in (1, 0):
        output = Path(tempfile.mkdtemp(prefix=f"file-{'wide' if wide else 'narrow'}-", dir=parent))
        print(f"DE25 MiSTer shell file simulation directory: {output}", flush=True)
        subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", "--pins-inout-enables",
                        *["-Wno-" + name for name in (*WAIVERS, *extra)],
                        "--top-module", "file_bench", f"-GWIDE={wide}", "--Mdir", str(output),
                        "-I" + str(HERE), "-I" + str(HERE / "sys"), "-CFLAGS", "-O2",
                        *map(str, sources), str(HERE / "sim/file_tb.cpp")], cwd=ROOT, check=True)
        subprocess.run([str(output / "Vfile_bench"), *([] if wide else ["--narrow"])], cwd=output, check=True)


def run_arcade():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="arcade-", dir=parent))
    print(f"DE25 MiSTer shell arcade video simulation directory: {output}", flush=True)
    extra = [w for w in OPTIONAL_WAIVERS
             if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", "--pins-inout-enables",
                    *["-Wno-" + name for name in (*WAIVERS, *extra)],
                    "--top-module", "arcade_bench", "--Mdir", str(output), "-CFLAGS", "-O2",
                    str(HERE / "sim/arcade_bench.v"), str(HERE / "sys/arcade_video.v"),
                    str(HERE / "fes_mister_aspect.v"), str(HERE / "sim/arcade_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "Varcade_bench")], cwd=output, check=True)


def run_capture():
    """The read capture bench, then the capture fixture's emu elaborated behind the shell."""
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="capture-", dir=parent))
    print(f"DE25 MiSTer shell capture simulation directory: {output}", flush=True)
    fixture = HERE / "sim/sdram_capture"
    extra = [w for w in OPTIONAL_WAIVERS
             if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]
    waivers = ["-Wno-" + name for name in (*WAIVERS, *extra)]
    # The clock cell a capture port is built with (build.py stages it as sys/altddio_out.v).
    sources = [HERE / "sim/capture_bench.v", fixture / "rtl/scan.sv", HERE / "sys/fes_sdram_capture.v",
               HERE / "sys/altddio_out_cell.v"]
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", "--pins-inout-enables",
                    *waivers, "--top-module", "capture_bench", "--Mdir", str(output), "-CFLAGS", "-O2",
                    *map(str, sources), str(HERE / "sim/capture_tb.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vcapture_bench")], cwd=output, check=True)
    subprocess.run([str(output / "Vcapture_bench"), "--late"], cwd=output, check=True)
    (output / "build_id.v").write_text('`define BUILD_DATE "000000"\n')
    shell = [*(HERE / name for name in SHELL_RTL), HERE / "sim/models.v", HERE / "sys/hps_io.sv",
             HERE / "sys/altddio_out_cell.v", HERE / "sys/fes_sdram_capture.v",
             SHARED / "fes_menu_control.v", SHARED / "fes_de25_hps_window_capture.v",
             SHARED / "fes_de25_raw_capture_dyn.v",
             BOARD / "shared-rtl/fes_de25_hps_window_control.v",
             COMMON / "rtl/fes_hps_ddr_guard.v",
             BOARD / "scanout/fes_de25_min_session_display.v",
             BOARD / "scanout/fes_de25_min_scanout.v",
             COMMON / "rtl/fes_display_cdc.v", *core_sources(fixture)]
    includes = [output, HERE, HERE / "sys", fixture, COMMON, COMMON / "generated", COMMON / "rtl",
                SHARED, SHARED / "generated", BOARD / "pc386", BOARD / "pc386/generated",
                BOARD / "scanout", BOARD / "scanout/generated"]
    subprocess.run(["verilator", "--lint-only", "-Wall", *waivers, "--top-module", "fes_de25_mister_shell",
                    *["-I" + str(path) for path in includes], *map(str, shell)], cwd=ROOT, check=True)
    print("DE25 MiSTer shell capture fixture: elaborates behind the shell", flush=True)


def run_audio():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    extra = [w for w in OPTIONAL_WAIVERS
             if subprocess.run(["verilator", f"-Wno-{w}", "--version"],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0]
    benches = (("fes_mister_dc_blocker", ("fes_mister_dc_blocker.v", "sim/dc_tb.cpp")),
               ("audio_bench", ("fes_mister_audio_lowpass.v", "fes_mister_dc_blocker.v", "sim/audio_bench.v",
                                "sim/audio_tb.cpp")),
               ("iir_bench", ("sys/iir_filter.v", "sim/iir_bench.v", "sim/iir_tb.cpp")))
    for top, sources in benches:
        output = Path(tempfile.mkdtemp(prefix="audio-", dir=parent))
        print(f"DE25 MiSTer shell audio simulation directory: {output}", flush=True)
        subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall",
                        *["-Wno-" + name for name in (*WAIVERS, *extra)],
                        "--top-module", top, "--Mdir", str(output), "-CFLAGS", "-O2",
                        *[str(HERE / name) for name in sources]], cwd=ROOT, check=True)
        subprocess.run([str(output / f"V{top}")], cwd=output, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    choice = parser.add_mutually_exclusive_group(required=True)
    choice.add_argument("--core", type=Path, help="checkout of Template_MiSTer (or a fork of it)")
    choice.add_argument("--sdram", action="store_true",
                        help="the SDRAM bench, with the shell's own fixture core, one chip then two")
    choice.add_argument("--capture", action="store_true",
                        help="the SDRAM read capture bench, with the shell's capture fixture")
    choice.add_argument("--ddram", action="store_true", help="the DDRAM path bench")
    choice.add_argument("--fpga-ddr", action="store_true", help="the DDRAM path bench on the FPGA-only LPDDR4")
    choice.add_argument("--file", action="store_true", help="the file transfer bench (GP and 1.6 burst)")
    choice.add_argument("--arcade", action="store_true",
                        help="the stand-ins for upstream's arcade_video and screen_rotate")
    choice.add_argument("--audio", action="store_true", help="the sound path benches")
    args = parser.parse_args()
    if args.fpga_ddr:
        run_fpga_ddr()
    elif args.capture:
        run_capture()
    elif args.ddram:
        run_ddram()
    elif args.arcade:
        run_arcade()
    elif args.file:
        run_file()
    elif args.audio:
        run_audio()
    elif args.sdram:
        for chips in (1, 2):
            run(HERE / "sim/sdram_probe", "sdram_tb.cpp", sdram_chips=chips)
    else:
        run(args.core.resolve())


if __name__ == "__main__":
    main()
