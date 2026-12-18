"""DE25 HDMI+PR persona definition and source staging for RISC-V (0xc0030005)."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import shutil
import subprocess
import sys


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

PERSONA_ID = "riscv"
SPEC = {
    "hardware_id": 0xc0030005,
    "core_id": "fes.riscv",
    "revision": "persona_riscv_b2",
    "entity": "hdmi_pr_realcore_slot_riscv",
}
SHELL_FILES = ("persona_riscv_wrapper.v", "persona_riscv_b2.sdc")


def source_roots() -> set[str]:
    return {
        "cores/fes-riscv/rtl",
        "cores/fes-riscv/firmware",
        "cores/fes-common/rtl/riscv",
        "cores/fes-common/rtl/fes_video_720p.v",
        "cores/fes-common/rtl/fes_application_gp.v",
        "cores/fes-common/generated/fes_application.vh",
        "boards/de25nano/shared-rtl/fes_gp_crossing.v",
    }


def stage_sources(project: Path, output: Path) -> str:
    """Verify and stage FES RV32I RTL + padded M20K RAM init hex into project/fes_riscv/."""
    del output
    fw_dir = ROOT / "sources/misteross/cores/fes-riscv/firmware"
    subprocess.run([sys.executable, str(fw_dir / "assemble.py"), "--check"], cwd=fw_dir.parent, check=True)

    dst = project / "fes_riscv"
    dst.mkdir(parents=True, exist_ok=True)
    for idx in range(4):
        raw_lines = (fw_dir / f"firmware.lane{idx}.hex").read_text().splitlines()
        if len(raw_lines) > 8192:
            raise RuntimeError(f"RISC-V firmware lane {idx} exceeds 8192 bytes ({len(raw_lines)})")
        padded = "\n".join([*raw_lines, *(["00"] * (8192 - len(raw_lines)))]) + "\n"
        (dst / f"riscv_lane{idx}.hex").write_text(padded)
        (project / f"riscv_lane{idx}.hex").write_text(padded)

    lane_ram_src = (ROOT / "sources/misteross/cores/fes-riscv/rtl/fes_riscv_lane_ram.sv").read_text()
    m10k_attr = '(* ram_style = "m10k_tdp" *)'
    if lane_ram_src.count(m10k_attr) != 1:
        raise RuntimeError("fes_riscv_lane_ram.sv ram_style contract changed")
    (dst / "fes_riscv_lane_ram.sv").write_text(lane_ram_src.replace(m10k_attr, '(* ramstyle = "M20K" *)'))

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_csr.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_cpu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_720p.v",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_application_gp.v",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_application.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        ROOT / "sources/misteross/cores/fes-riscv/rtl/fes_riscv_system.sv",
        BOARD / "shared-rtl/fes_gp_crossing.v",
        SHELL_RTL / "persona_riscv_wrapper.v",
        SHELL_RTL / "persona_riscv_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = ['set_global_assignment -name SEARCH_PATH fes_riscv']
    for sv in (
        "fes_rv32_alu.sv",
        "fes_rv32_csr.sv",
        "fes_rv32_cpu.sv",
        "fes_riscv_lane_ram.sv",
        "fes_riscv_system.sv",
        "fes_application_gp.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_riscv/{sv}')
    for v in (
        "fes_video_720p.v",
        "fes_gp_crossing.v",
        "persona_riscv_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_riscv/{v}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_riscv/persona_riscv_b2.sdc')
    return "\n".join(qsf_lines) + "\n"
