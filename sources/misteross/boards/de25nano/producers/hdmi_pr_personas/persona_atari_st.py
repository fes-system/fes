"""DE25 HDMI+PR persona definition and source staging for Atari 520ST (0xc0030009)."""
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
load = _common.load

PERSONA_ID = "atari_st"
SPEC = {
    "hardware_id": 0xc0030009,
    "core_id": "fes.atari-st",
    "revision": "persona_atari_st_b2",
    "entity": "hdmi_pr_realcore_slot_atari_st",
}
SHELL_FILES = (
    "atari_st_pr_window_memory.v",
    "persona_atari_st_wrapper.v",
    "persona_atari_st_b2.sdc",
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/atari-st/derive.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/fes_st_rom_sdram.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-common/generated/fes_computer.vh",
        "cores/fes-common/generated/fes_video_part.vh",
        "cores/fes-common/rtl/fes_video_part_direct.v",
        "cores/fes-common/rtl/fx68k",
        "cores/fes-atari-st/rtl",
        "cores/fes-zx81/expansions/zonx_ay.v",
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


def retarget_atari_st_video_adapter_m20k(source: bytes) -> bytes:
    """Force dual-clock M20K inference without rw-check timing arcs for st_video_adapter line caches."""
    before = (
        b"    reg [15:0] cache0 [0:79];\n"
        b"    reg [15:0] cache1 [0:79];\n"
    )
    after = (
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [15:0] cache0 [0:79];\n'
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [15:0] cache1 [0:79];\n'
    )
    if source.count(before) != 1:
        raise ValueError("st_video_adapter M20K retarget contract changed")
    return source.replace(before, after)


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived Atari 520ST RTL (100 MHz machine + HPS DDR window + st_video_adapter) into project/fes_atari_st/."""
    del output
    dst = project / "fes_atari_st"
    dst.mkdir(parents=True, exist_ok=True)
    st_derive = load(BOARD / "atari-st/derive.py", "explore_atari_st_derive")
    st_rtl = ROOT / "sources/misteross/cores/fes-atari-st/rtl"
    fx_dir = ROOT / "sources/misteross/cores/fes-common/rtl/fx68k"

    sys_derived, _ = st_derive.retarget_system((st_rtl / "st_system.sv").read_bytes())
    (dst / "st_system.sv").write_bytes(retarget_atari_st_system_100mhz(sys_derived))
    mach_derived, _ = st_derive.retarget_machine((st_rtl / "st_machine.sv").read_bytes())
    (dst / "st_machine.sv").write_bytes(mach_derived)
    io_derived, _ = st_derive.retarget_io((st_rtl / "st_io.sv").read_bytes())
    (dst / "st_io.sv").write_bytes(retarget_atari_st_io_100mhz(io_derived))
    cpu_derived, _ = st_derive.retarget_cpu((fx_dir / "fx68k.sv").read_bytes())
    (dst / "fx68k.sv").write_bytes(cpu_derived)
    (dst / "st_video_adapter.sv").write_bytes(
        retarget_atari_st_video_adapter_m20k((st_rtl / "st_video_adapter.sv").read_bytes())
    )

    # Quartus reads 68000 microcode/nanocode ROM images by bare filename during elaboration.
    for mem_name in ("microrom.mem", "nanorom.mem"):
        shutil.copyfile(fx_dir / mem_name, dst / mem_name)
        shutil.copyfile(fx_dir / mem_name, project / mem_name)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_video_part.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        fx_dir / "fx68kAlu.sv",
        fx_dir / "uaddrPla.sv",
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
        st_rtl / "st_video.sv",
        ROOT / "sources/misteross/cores/fes-zx81/expansions/zonx_ay.v",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_part_direct.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_st_rom_sdram.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "atari_st_pr_window_memory.v",
        SHELL_RTL / "persona_atari_st_wrapper.v",
        SHELL_RTL / "persona_atari_st_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_atari_st',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_instance_assignment -name MAX_FANOUT 256 -to "slot_inst|machine_reset"',
        'set_instance_assignment -name ALLOW_SYNCH_CTRL_USAGE OFF -to "slot_inst|system|machine|cpu|cpu|excUnit|alu|row[*]"',
    ]
    for sync_pat in (
        "hold_meta",
        "hold_sync",
        "config_req_meta",
        "config_req_sync",
        "config_ack_meta",
        "config_ack_sync",
        "job_req_meta[*]",
        "job_req_sync[*]",
        "job_done_meta[*]",
        "job_done_sync[*]",
    ):
        qsf_lines.append(
            f'set_instance_assignment -name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS -to "slot_inst|video_adapter|{sync_pat}"'
        )
    for sv in (
        "fx68kAlu.sv",
        "uaddrPla.sv",
        "fx68k.sv",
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
        "st_video.sv",
        "st_video_adapter.sv",
        "fes_video_part_direct.v",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_st_rom_sdram.v",
        "atari_st_pr_window_memory.v",
        "persona_atari_st_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_atari_st/{sv}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_atari_st/persona_atari_st_b2.sdc')
    return "\n".join(qsf_lines) + "\n"
