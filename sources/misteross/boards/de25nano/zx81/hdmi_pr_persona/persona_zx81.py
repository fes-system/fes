"""DE25 HDMI+PR persona definition and source staging for ZX81 (0xc0030002).

The ZX81 family owns this directory (ADR 0013), persona wrapper included. The
family's fes/core.toml names this module so the shell build finds it.
"""
from __future__ import annotations

import importlib.util
from pathlib import Path
import shutil

def _load_common():
    path = Path(__file__).resolve().parents[2] / "producers/hdmi_pr_personas/_common.py"
    spec = importlib.util.spec_from_file_location("de25_hdmi_pr_personas_common", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_common = _load_common()
BOARD = _common.BOARD
ROOT = _common.ROOT
load = _common.load

HERE = Path(__file__).resolve().parent

PERSONA_ID = "zx81"
SPEC = {
    "hardware_id": 0xc0030002,
    "core_id": "fes.zx81",
    "revision": "persona_zx81_b2",
    "entity": "hdmi_pr_realcore_slot_zx81",
    "capture": "de25-native",
}
SHELL_FILES = ()


def source_roots() -> set[str]:
    _common.ensure_misteross_on_path()
    from boards.de25nano.producers import build_zx81_package as zx81_pkg
    from boards.de25nano.zx81 import firmware as zx81_firmware

    roots = set(zx81_pkg.SOURCE_ROOTS)
    roots.update(("boards/de25nano/zx81", "boards/de25nano/zx81-hps", "cores/fes-zx81/openrom"))
    roots.update(_common.repo_rel(path) for path in zx81_firmware.INPUTS)
    roots.update((
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_zx81_min_core.v",
        "boards/de25nano/shared-rtl/fes_zx81_raw_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture_dyn.v",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/rtl/fes_machine_model.sv",
    ))
    return roots


def stage_sources(project: Path, output: Path) -> str:
    """Assemble ZX81 openROM and copy derived DE25 ZX81 RTL into project/fes_zx81/."""
    dst = project / "fes_zx81"
    dst.mkdir(parents=True, exist_ok=True)
    fw = load(BOARD / "zx81/firmware.py", "explore_zx81_fw")
    zx81_bld = load(BOARD / "zx81/build.py", "explore_zx81_build")
    fw_sources = {name: (ROOT / name).read_bytes() for name in fw.INPUTS}
    fw_files, _ = fw.generate(fw_sources, output / "firmware_zx81")
    for fname, data in fw_files.items():
        (dst / fname).write_bytes(data)
        if fname == "zx8x.mif":
            (project / "zx8x.mif").write_bytes(data)

    for rel in (
        BOARD / "shared-rtl/fes_zx81_min_core.v",
        BOARD / "shared-rtl/fes_zx81_raw_capture.v",
        BOARD / "shared-rtl/fes_de25_raw_capture_dyn.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_machine.sv",
        BOARD / "shared-rtl/zx81_machine_clock.v",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_keyboard.v",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_model.vh",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_bus_pack.vh",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_machine_model.sv",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_de25_computer.vh",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_engine.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_bus.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_nmos.sv",
    ):
        shutil.copyfile(rel, dst / rel.name)

    pc386_derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (ROOT / "sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)
    shutil.copyfile(BOARD / "zx81-hps/tape_store.v", dst / "zx81_tape_store.v")
    dpram_derived, _ = zx81_bld.retarget_ram((ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_dpram.v").read_bytes())
    (dst / "zx81_dpram.v").write_bytes(dpram_derived)
    shutil.copyfile(HERE / "persona_zx81_wrapper.v", dst / "persona_zx81_wrapper.v")

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_zx81',
        'set_global_assignment -name MIF_FILE fes_zx81/zx8x.mif',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
    ]
    for sv in ("fes_z80_alu.sv", "fes_z80_engine.sv", "fes_z80_bus.sv", "fes_z80_nmos.sv", "zx81_machine.sv",
               "fes_machine_model.sv", "fes_computer_mailbox.v"):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_zx81/{sv}')
    for v in (
        "zx81_machine_clock.v", "zx81_keyboard.v",
        "zx81_tape_store.v", "zx81_dpram.v",
        "fes_zx81_raw_capture.v", "fes_de25_raw_capture_dyn.v",
        "fes_hps_ddr_guard.v", "fes_de25_hps_window_capture.v",
        "fes_zx81_min_core.v", "persona_zx81_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_zx81/{v}')
    return "\n".join(qsf_lines) + "\n"
