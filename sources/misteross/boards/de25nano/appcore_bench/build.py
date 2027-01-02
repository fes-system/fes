#!/usr/bin/env python3
"""Integrate the DE25 fes.appcore-bench hybrid reference and Tier B benchmark core."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
ROOT = "sources/misteross/"
COMMON = ROOT + "cores/fes-common/"
NAME = "AppCore Bench"
DIRECTORY = "appcore_bench"
CORE_ID = "fes.appcore-bench"
COMPONENT = "fes_de25_appcore_bench_standard"
SDC = BOARD + "appcore_bench/appcore-bench-clocks.sdc"
BOARD_SDRAM = False
WINDOW = False
MINIMAL_SCANOUT = True
COHERENT_ARENA = True
MODELS = {"default": None}
ASSIGNMENTS = ()
LOCAL = (
    "fes_de25_appcore_bench_standard.v",
    "fes_de25_appcore_bench_standard_hw.tcl",
    "fes_de25_appcore_bench_video.v",
    "appcore-bench-clocks.sdc",
    "build.py",
    "signoff_bases.py",
)
SOURCES = (
    {BOARD + "appcore_bench/" + name for name in LOCAL}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh"}
    | {ROOT + "cores/fes-ramtest/rtl/ram_font.v"}
)


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_appcore_bench_machine_board")


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1"}


def component_files(sources):
    files, derived = {}, {}
    for name in (
        "fes_de25_appcore_bench_standard.v",
        "fes_de25_appcore_bench_standard_hw.tcl",
        "fes_de25_appcore_bench_video.v",
    ):
        files[name] = sources[BOARD + "appcore_bench/" + name]
    files["fes_core_mailbox.v"] = sources[COMMON + "rtl/fes_core_mailbox.v"]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    files["ram_font.v"] = sources[ROOT + "cores/fes-ramtest/rtl/ram_font.v"]
    return files, derived


def project_files(sources):
    return {}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
