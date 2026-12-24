"""DE25 HDMI+PR persona definition and source staging for ZX Spectrum (0xc0030006).

The Spectrum family owns this directory (ADR 0013): the persona wrapper, its
SDC and the tape store live here, not in the shell's hdmi_pr_shell directory.
The family's fes/core.toml names this module so the shell build finds it.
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
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT
load = _common.load

HERE = Path(__file__).resolve().parent

PERSONA_ID = "spectrum"
SPEC = {
    "hardware_id": 0xc0030006,
    "core_id": "fes.spectrum",
    "revision": "persona_spectrum_b2",
    "entity": "hdmi_pr_realcore_slot_spectrum",
    "capture": "de25-native",
}
SHELL_FILES = (
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/spectrum/hdmi_pr_persona",
        "boards/de25nano/spectrum/derive.py",
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/spectrum/fes_spectrum_firmware_rom.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/rtl/z80",
        "cores/fes-spectrum/rtl",
        "cores/fes-common/rtl/ay/zonx_ay.v",
    }


def retarget_spectrum_ula_100mhz(source: bytes) -> bytes:
    """Retarget ZX Spectrum 48K ULA from 52.224 MHz to exact 3.5 MHz on 100 MHz clk."""
    replacements = (
        (b"    reg [17:0] phase_add = 18'd875, phase_mod = 18'd13056;\n",
         b"    reg [17:0] phase_add = 18'd7, phase_mod = 18'd200;\n", 1),
        (b"        phase_add <= model == 2'd1 || model == 2'd2 ? 18'd11823 : 18'd875;\n",
         b"        phase_add <= 18'd7;\n", 1),
        (b"        phase_mod <= model == 2'd1 || model == 2'd2 ? 18'd174080 : 18'd13056;\n",
         b"        phase_mod <= 18'd200;\n", 1),
        (b"    reg [3:0] since_p = 4'd0;\n",
         b"    reg [4:0] since_p = 5'd0;\n", 1),
        (b"    wire slot_end = fast ? since_p == 4'd4 : wrap;\n",
         b"    wire slot_end = fast ? since_p == 5'd4 : wrap;\n", 1),
        (b"            since_p <= 4'd0;\n",
         b"            since_p <= 5'd0;\n", 2),
        (b"                if (since_p == (fast ? 4'd2 : 4'd6)) tick_n <= 1'b1;\n",
         b"                if (since_p == (fast ? 5'd2 : 5'd14)) tick_n <= 1'b1;\n", 1),
        (b"                if (since_p != 4'd15) since_p <= since_p + 4'd1;\n",
         b"                if (since_p != 5'd31) since_p <= since_p + 5'd1;\n", 1),
        (b"            end else if (since_p == 4'd2 && attr_due) begin\n",
         b"            end else if (since_p == 5'd2 && attr_due) begin\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"spectrum_ula 100 MHz retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived ZX Spectrum 48K RTL (100 MHz ULA + M20K tape/video) into project/fes_spectrum/."""
    del output
    dst = project / "fes_spectrum"
    dst.mkdir(parents=True, exist_ok=True)
    spec_derive = load(BOARD / "spectrum/derive.py", "explore_spectrum_derive")
    spec_rtl = ROOT / "sources/misteross/cores/fes-spectrum/rtl"

    for name in ("spectrum_machine.sv",):
        derived, _ = spec_derive.retarget_machine((spec_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    for name in ("spectrum_ram.v", "spectrum_tape.v"):
        derived, _ = spec_derive.retarget_ram(name, (spec_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    (dst / "spectrum_ula.sv").write_bytes(retarget_spectrum_ula_100mhz((spec_rtl / "spectrum_ula.sv").read_bytes()))
    pc386_derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (ROOT / "sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_engine.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_bus.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_nmos.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/ay/zonx_ay.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_de25_raw_capture.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        BOARD / "spectrum/fes_spectrum_firmware_rom.v",
        spec_rtl / "spectrum_bus.vh",
        spec_rtl / "spectrum_contention.sv",
        spec_rtl / "spectrum_snapshot.v",
        spec_rtl / "spectrum_beta.sv",
        spec_rtl / "spectrum_fdd.sv",
        spec_rtl / "spectrum_upd765.sv",
        spec_rtl / "spectrum_keyboard.v",
        spec_rtl / "spectrum_audio.v",
        HERE / "spectrum_pr_tape_store.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        HERE / "persona_spectrum_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_spectrum',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
    ]
    for sv in (
        "fes_z80_alu.sv",
        "fes_z80_engine.sv",
        "fes_z80_bus.sv",
        "fes_z80_nmos.sv",
        "spectrum_contention.sv",
        "spectrum_ula.sv",
        "spectrum_beta.sv",
        "spectrum_fdd.sv",
        "spectrum_upd765.sv",
        "spectrum_machine.sv",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_spectrum_firmware_rom.v",
        "spectrum_ram.v",
        "spectrum_tape.v",
        "spectrum_snapshot.v",
        "spectrum_keyboard.v",
        "spectrum_audio.v",
        "zonx_ay.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_spectrum/{sv}')
    for v in (
        "spectrum_pr_tape_store.v",
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "persona_spectrum_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_spectrum/{v}')
    return "\n".join(qsf_lines) + "\n"
