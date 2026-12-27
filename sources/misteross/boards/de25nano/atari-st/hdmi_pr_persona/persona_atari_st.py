"""DE25 HDMI+PR persona definition and source staging for Atari 520ST (0xc0030009).

The Atari ST family owns this directory (ADR 0013): the persona wrapper and its
window memory live here, not in the shell's hdmi_pr_shell directory. The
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
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT
load = _common.load

HERE = Path(__file__).resolve().parent

PERSONA_ID = "atari_st"
SPEC = {
    "hardware_id": 0xc0030009,
    "core_id": "fes.atari-st",
    "revision": "persona_atari_st_b2",
    "entity": "hdmi_pr_realcore_slot_atari_st",
    "capture": "de25-native",
}
SHELL_FILES = (
    "fes_pr_window_capture_arbiter.v",
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/atari-st/hdmi_pr_persona",
        "boards/de25nano/atari-st/derive.py",
        "boards/de25nano/atari-st/fes_st_med_high_capture.v",
        "boards/de25nano/atari-st/fes_st_rom_sdram.v",
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture_dyn.v",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-common/generated/fes_computer.vh",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/rtl/m68000",
        "cores/fes-atari-st/rtl",
        "cores/fes-common/rtl/ay/zonx_ay.v",
    }


def retarget_atari_st_system_100mhz(source: bytes) -> bytes:
    """Parameterize st_system SYSTEM_CLOCK_HZ for 100 MHz PR slot operation."""
    replacements = (
        (b"module st_system #(\n",
         b"module st_system #(\n    parameter integer SYSTEM_CLOCK_HZ = 52_224_000,\n", 1),
        (b"    st_machine #(.CPU_CLOCK_HZ(CPU_CLOCK_HZ),",
         b"    st_machine #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ), .CPU_CLOCK_HZ(CPU_CLOCK_HZ),", 1),
        (b"    st_io #(.CPU_CLOCK_HZ(CPU_CLOCK_HZ),",
         b"    st_io #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ), .CPU_CLOCK_HZ(CPU_CLOCK_HZ),", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"st_system 100 MHz retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_atari_st_io_100mhz(source: bytes) -> bytes:
    """Propagate SYSTEM_CLOCK_HZ to st_floppy inside st_io."""
    before = b"    st_floppy #(.ENABLE_WRITE(ENABLE_FLOPPY_WRITE)) floppy (\n"
    after = b"    st_floppy #(.ENABLE_WRITE(ENABLE_FLOPPY_WRITE), .SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ)) floppy (\n"
    if source.count(before) != 1:
        raise ValueError("st_io 100 MHz st_floppy retarget contract changed")
    return source.replace(before, after)


def retarget_atari_st_machine_hps_ddr(source: bytes) -> bytes:
    """Suppress the 8 us bus timeout on valid ST RAM/ROM backed by shared HPS DDR."""
    before = (
        b"                    end else if (phi1 || phi2)\n"
        b"                        timeout_halves <= timeout_halves + 1'b1;\n"
    )
    after = (
        b"                    end else if ((phi1 || phi2) && target != RAM && target != ROM)\n"
        b"                        timeout_halves <= timeout_halves + 1'b1;\n"
    )
    if source.count(before) != 1:
        raise ValueError("st_machine HPS DDR bus timeout retarget contract changed")
    return source.replace(before, after)


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived Atari 520ST RTL (100 MHz machine + HPS DDR window + raw FV56 capture) into project/fes_atari_st/."""
    del output
    dst = project / "fes_atari_st"
    dst.mkdir(parents=True, exist_ok=True)
    st_derive = load(BOARD / "atari-st/derive.py", "explore_atari_st_derive")
    st_rtl = ROOT / "sources/misteross/cores/fes-atari-st/rtl"
    cpu_dir = ROOT / "sources/misteross/cores/fes-common/rtl/m68000"

    sys_derived, _ = st_derive.retarget_system((st_rtl / "st_system.sv").read_bytes())
    (dst / "st_system.sv").write_bytes(retarget_atari_st_system_100mhz(sys_derived))
    mach_derived, _ = st_derive.retarget_machine((st_rtl / "st_machine.sv").read_bytes())
    (dst / "st_machine.sv").write_bytes(retarget_atari_st_machine_hps_ddr(mach_derived))
    io_derived, _ = st_derive.retarget_io((st_rtl / "st_io.sv").read_bytes())
    (dst / "st_io.sv").write_bytes(retarget_atari_st_io_100mhz(io_derived))
    cpu_derived, _ = st_derive.retarget_cpu((cpu_dir / "m68000.sv").read_bytes())
    (dst / "m68000.sv").write_bytes(cpu_derived)
    low_derived, _ = st_derive.retarget_native_low_stream((st_rtl / "st_native_low_video.sv").read_bytes())
    (dst / "st_native_low_video.sv").write_bytes(low_derived)
    pc386_derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (ROOT / "sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        cpu_dir / "m68000_pkg.sv",
        cpu_dir / "m68000_ucode.sv",
        cpu_dir / "m68000_decode.sv",
        cpu_dir / "m68000_alu.sv",
        cpu_dir / "m68000_muldiv.sv",
        cpu_dir / "m68000_bus.sv",
        st_rtl / "st_cpu.sv",
        st_rtl / "st_mfp.sv",
        st_rtl / "st_acia.sv",
        st_rtl / "st_ikbd.sv",
        st_rtl / "st_ym2149.sv",
        st_rtl / "st_ym_filter.sv",
        st_rtl / "st_ym_mixer.sv",
        st_rtl / "st_ym_mix_rom.sv",
        st_rtl / "st_floppy.sv",
        st_rtl / "st_floppy_writer.sv",
        st_rtl / "st_media_writer.sv",
        st_rtl / "st_media_port.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/ay/zonx_ay.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "atari-st/fes_st_rom_sdram.v",
        BOARD / "atari-st/fes_st_med_high_capture.v",
        BOARD / "shared-rtl/fes_de25_raw_capture_dyn.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        HERE / "atari_st_pr_window_memory.v",
        SHELL_RTL / "fes_pr_window_capture_arbiter.v",
        HERE / "persona_atari_st_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_atari_st',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
        'set_instance_assignment -name MAX_FANOUT 256 -to "slot_inst|machine_reset"',
        'set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to "slot_inst|system|machine|cpu|cpu"',
        'set_instance_assignment -name ALLOW_SYNCH_CTRL_USAGE OFF -to "slot_inst|system|machine|cpu|cpu"',
    ]
    for sv in (
        "m68000_pkg.sv",
        "m68000_ucode.sv",
        "m68000_decode.sv",
        "m68000_alu.sv",
        "m68000_muldiv.sv",
        "m68000_bus.sv",
        "m68000.sv",
        "st_cpu.sv",
        "st_mfp.sv",
        "st_acia.sv",
        "st_ikbd.sv",
        "zonx_ay.v",
        "st_ym_mix_rom.sv",
        "st_ym_mixer.sv",
        "st_ym_filter.sv",
        "st_ym2149.sv",
        "st_floppy_writer.sv",
        "st_floppy.sv",
        "st_media_writer.sv",
        "st_media_port.sv",
        "st_io.sv",
        "st_machine.sv",
        "st_system.sv",
        "st_native_low_video.sv",
        "fes_st_med_high_capture.v",
        "fes_de25_raw_capture_dyn.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_st_rom_sdram.v",
        "atari_st_pr_window_memory.v",
        "fes_pr_window_capture_arbiter.v",
        "persona_atari_st_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_atari_st/{sv}')
    return "\n".join(qsf_lines) + "\n"
