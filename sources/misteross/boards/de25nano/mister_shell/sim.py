#!/usr/bin/env python3
"""Simulate fes.mister-shell 1.1 with an upstream MiSTer core (Template_MiSTer).

The core's tree is an input, never part of FES: pass the checkout of the fork
(or of upstream at the commit under test) with --core. Its own sys/ is not
read; the shell's pinned sys/ files are compiled in its place, as a farm build
does. The bench is sim/shell_tb.cpp.

--sdram runs sim/sdram_tb.cpp instead, with the shell's own fixture core
(sim/sdram_probe) on a model of the board's SDRAM chip.

--pll runs sim/pll_retune: upstream's pll_cfg protocol, as NES drives it,
into the shell's stand-in and the module pll build.py generates for the
bench's retuned PLL (sim/pll_retune/port, NES's settings and an odd-C one),
with a model of the Agilex 5 HVIO IOPLL's reconfiguration port.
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
           "VARHIDDEN", "CASEX", "BLKSEQ", "MULTITOP", "IMPLICIT", "PINMISSING", "WIDTH",
           "UNDRIVEN", "LATCH", "MULTIDRIVEN", "COMBDLY", "INITIALDLY", "SELRANGE", "TIMESCALEMOD",
           "UNUSEDGENVAR", "GENUNNAMED", "VARHIDDEN", "ASCRANGE", "LITENDIAN", "PROCASSINIT", "PROCASSWIRE", "SIMILARNAME")
SHELL_RTL = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_gp_crossing.v",
             "fes_mister_hps_link.v", "fes_mister_scaler.v")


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


def run(core, bench="shell_tb.cpp"):
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix=core.name.lower() + "-", dir=parent))
    print(f"DE25 MiSTer shell simulation directory: {output}", flush=True)
    display = load(BOARD / "display/build.py", "de25_mister_shell_display_ram")
    reader = output / "fes_menu_reader_de25.v"
    reader.write_bytes(display.retarget_menu_ram((SHARED / "fes_menu_reader.v").read_bytes())[0])
    (output / "build_id.v").write_text('`define BUILD_DATE "000000"\n')
    sources = [*(HERE / name for name in SHELL_RTL), HERE / "sim/models.v", HERE / "sys/hps_io.sv",
               HERE / "sys/altddio_out.v", HERE / "sys/pll_cfg.v",
               SHARED / "fes_display_plane.v", SHARED / "fes_menu_control.v", SHARED / "fes_menu_video.v",
               reader, BOARD / "scanout/fes_de25_session_display.v", BOARD / "scanout/fes_de25_scanout.v",
               COMMON / "rtl/fes_display_cdc.v", *core_sources(core)]
    includes = [output, HERE, HERE / "sys", core, COMMON / "generated", COMMON / "rtl", SHARED / "generated",
                BOARD / "scanout", BOARD / "scanout/generated"]
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-O3", "-Wall", "--pins-inout-enables",
                    *["-Wno-" + name for name in WAIVERS],
                    "--top-module", "fes_de25_mister_shell", "--Mdir", str(output),
                    *["-I" + str(path) for path in includes], "-CFLAGS", "-O2",
                    *map(str, sources), str(HERE / "sim" / bench)], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vfes_de25_mister_shell")], cwd=output, check=True)


def run_pll():
    parent = ROOT / "build/sim/de25-mister-shell"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="pll-retune-", dir=parent))
    bench = HERE / "sim/pll_retune"
    build = load(HERE / "build.py", "de25_mister_shell_build")
    pll = build.port.core_pll(bench / "port")
    settings = build.port.pll_settings(bench / "port", pll)
    wrapper = output / "fes_mister_core_pll.v"
    wrapper.write_text(build.core_pll_retune(pll, settings, build.port.pll_counters(settings)))
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "-Wall",
                    *["-Wno-" + name for name in WAIVERS],
                    "--top-module", "pll_retune_bench", "--Mdir", str(output),
                    str(bench / "bench.v"), str(HERE / "sys/pll_cfg.v"), str(HERE / "fes_mister_pll_retune.v"),
                    str(wrapper),
                    str(bench / "bench.cpp")], cwd=ROOT, check=True)
    subprocess.run([str(output / "Vpll_retune_bench")], cwd=output, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    choice = parser.add_mutually_exclusive_group(required=True)
    choice.add_argument("--core", type=Path, help="checkout of Template_MiSTer (or a fork of it)")
    choice.add_argument("--sdram", action="store_true",
                        help="the SDRAM bench, with the shell's own fixture core")
    choice.add_argument("--pll", action="store_true", help="the PLL reconfiguration bench")
    args = parser.parse_args()
    if args.pll:
        run_pll()
    elif args.sdram:
        run(HERE / "sim/sdram_probe", "sdram_tb.cpp")
    else:
        run(args.core.resolve())


if __name__ == "__main__":
    main()
