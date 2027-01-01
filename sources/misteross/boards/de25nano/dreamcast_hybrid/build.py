#!/usr/bin/env python3
"""Integrate the DE25 fes.dreamcast-hybrid Format-6 silicon bring-up core."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
ROOT = "sources/misteross/"
COMMON = ROOT + "cores/fes-common/"
SH4_RTL = COMMON + "rtl/sh4/"
NAME = "Dreamcast Hybrid"
DIRECTORY = "dreamcast_hybrid"
CORE_ID = "fes.dreamcast-hybrid"
COMPONENT = "fes_de25_dreamcast_hybrid_standard"
SDC = BOARD + "dreamcast_hybrid/dreamcast-hybrid-clocks.sdc"
BOARD_SDRAM = False
WINDOW = False
MINIMAL_SCANOUT = True
COHERENT_ARENA = True
APPCORE_MMIO_COMPONENT = "fes_de25_sh4_hybrid_mmio"
MODELS = {"default": None}
ASSIGNMENTS = ()
LOCAL = (
    "fes_de25_dreamcast_hybrid_standard.v",
    "fes_de25_dreamcast_hybrid_standard_hw.tcl",
    "fes_de25_sh4_hybrid_mmio.sv",
    "fes_de25_sh4_hybrid_mmio_hw.tcl",
    "dreamcast-hybrid-clocks.sdc",
    "build.py",
    "signoff_bases.py",
)
SH4_FILES = (
    "fes_sh4_bridge.sv",
    "fes_sh4_sq_dma.sv",
    "fes_sh7091_tmu.sv",
    "fes_sh7091_intc.sv",
)
SOURCES = (
    {BOARD + "dreamcast_hybrid/" + name for name in LOCAL}
    | {SH4_RTL + name for name in SH4_FILES}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh"}
    | {BOARD + "appcore_bench/fes_de25_appcore_bench_video.v"}
    | {ROOT + "cores/fes-ramtest/rtl/ram_font.v"}
)


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_dreamcast_hybrid_machine_board")


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1"}


def component_files(sources):
    files, derived = {}, {}
    for name in (
        "fes_de25_dreamcast_hybrid_standard.v",
        "fes_de25_dreamcast_hybrid_standard_hw.tcl",
        "fes_de25_sh4_hybrid_mmio.sv",
        "fes_de25_sh4_hybrid_mmio_hw.tcl",
    ):
        files[name] = sources[BOARD + "dreamcast_hybrid/" + name]
    for name in SH4_FILES:
        files[name] = sources[SH4_RTL + name]
    files["fes_de25_appcore_bench_video.v"] = sources[BOARD + "appcore_bench/fes_de25_appcore_bench_video.v"]
    files["fes_core_mailbox.v"] = sources[COMMON + "rtl/fes_core_mailbox.v"]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    files["ram_font.v"] = sources[ROOT + "cores/fes-ramtest/rtl/ram_font.v"]
    return files, derived


def project_files(sources):
    return {}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
