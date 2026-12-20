"""DE25 HDMI+PR persona definition and source staging for Pong (0xc0030004)."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import shutil


def _load_common():
    path = Path(__file__).resolve().parent / "_common.py"
    spec = importlib.util.spec_from_file_location("de25_hdmi_pr_personas_common", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_common = _load_common()
BOARD = _common.BOARD
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT

PERSONA_ID = "pong"
SPEC = {
    "hardware_id": 0xc0030004,
    "core_id": "fes.pong",
    "revision": "persona_pong_b2",
    "entity": "hdmi_pr_realcore_slot_pong",
}
SHELL_FILES = ("persona_pong_wrapper.v", "persona_pong_b2.sdc")


def source_roots() -> set[str]:
    return {
        "cores/pong/rtl/pong_game.sv",
        "cores/fes-pong/rtl/fes_gp.v",
        "cores/fes-pong/generated/fes_gp.vh",
        "cores/fes-common/rtl/fes_video_720p.v",
        "boards/de25nano/shared-rtl/fes_gp_crossing.v",
    }


def stage_sources(project: Path, output: Path) -> str:
    """Stage Pong RTL + fes_gp + fes_gp_crossing into project/fes_pong/."""
    del output
    dst = project / "fes_pong"
    dst.mkdir(parents=True, exist_ok=True)
    for rel in (
        ROOT / "sources/misteross/cores/pong/rtl/pong_game.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_720p.v",
        ROOT / "sources/misteross/cores/fes-pong/rtl/fes_gp.v",
        ROOT / "sources/misteross/cores/fes-pong/generated/fes_gp.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/fes_gp_crossing.v",
        SHELL_RTL / "persona_pong_wrapper.v",
        SHELL_RTL / "persona_pong_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_pong',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/pong_game.sv',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/fes_gp.v',
    ]
    for v in (
        "fes_video_720p.v",
        "fes_gp_crossing.v",
        "persona_pong_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pong/{v}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_pong/persona_pong_b2.sdc')
    return "\n".join(qsf_lines) + "\n"
