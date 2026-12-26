#!/usr/bin/env python3
"""Integrate the DE25 fes.core 2.0 Format 6 multi-media pilot (see ../machine/board.py)."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
ROOT = "sources/misteross/"
COMMON = ROOT + "cores/fes-common/"
NAME = "Core Pilot"
DIRECTORY = "core_pilot"
CORE_ID = "fes.core-pilot"
COMPONENT = "fes_de25_core_pilot_standard"
SDC = BOARD + "core_pilot/core-pilot-clocks.sdc"
BOARD_SDRAM = False
WINDOW = False
MINIMAL_SCANOUT = True
MODELS = {"default": None}
ASSIGNMENTS = ()
LOCAL = (
    "fes_de25_core_pilot_standard.v",
    "fes_de25_core_pilot_standard_hw.tcl",
    "fes_de25_core_pilot_video.v",
    "core-pilot-clocks.sdc",
    "build.py",
    "signoff_bases.py",
)
SOURCES = (
    {BOARD + "core_pilot/" + name for name in LOCAL}
    | {BOARD + "machine/transport.py"}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh"}
    | {ROOT + "cores/fes-ramtest/rtl/ram_font.v"}
)


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_core_pilot_machine_board")


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1"}


def component_files(sources):
    transport = board.module(sources, BOARD + "machine/transport.py", "core_pilot_transport")
    files, derived = {}, {}
    for name in (
        "fes_de25_core_pilot_standard.v",
        "fes_de25_core_pilot_standard_hw.tcl",
        "fes_de25_core_pilot_video.v",
    ):
        files[name] = sources[BOARD + "core_pilot/" + name]
    files["fes_core_mailbox.v"] = sources[COMMON + "rtl/fes_core_mailbox.v"]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    files["ram_font.v"] = sources[ROOT + "cores/fes-ramtest/rtl/ram_font.v"]
    files["fes_de25_computer_transport.v"], derived["fes_de25_computer_transport.v"] = transport.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"]
    )
    return files, derived


def project_files(sources):
    return {}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
