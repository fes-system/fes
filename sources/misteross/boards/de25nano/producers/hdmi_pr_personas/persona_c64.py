"""DE25 HDMI+PR persona definition and source staging for Commodore 64 PAL (0xc0030007)."""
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

PERSONA_ID = "c64"
SPEC = {
    "hardware_id": 0xc0030007,
    "core_id": "fes.c64",
    "revision": "persona_c64_b2",
    "entity": "hdmi_pr_realcore_slot_c64",
}
SHELL_FILES = (
    "c64_pr_disk_store.v",
    "persona_c64_wrapper.v",
    "persona_c64_b2.sdc",
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/c64/derive.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/fes_c64_firmware_rom.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-common/generated/fes_computer.vh",
        "cores/fes-common/rtl/cpu6502",
        "cores/fes-c64/rtl",
    }


def retarget_c64_drive_100mhz(source: bytes) -> bytes:
    """Propagate SYSTEM_CLOCK_HZ to c64_drive1541 and strip native raw-capture ports."""
    replacements = (
        (b"    c64_drive1541 drive (\n",
         b"    c64_drive1541 #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ)) drive (\n", 1),
        (b"    input  wire [1:0]  firmware_write_enable,\n"
         b"    // Direct raw-frame pixel capture (fes_de25_raw_capture).\n"
         b"    output wire        raw_pixel_valid,\n"
         b"    output wire [8:0]  raw_pixel_x,\n"
         b"    output wire [8:0]  raw_pixel_y,\n"
         b"    output wire [3:0]  raw_pixel_color,\n"
         b"    output wire        raw_frame_done\n);\n",
         b"    input  wire [1:0]  firmware_write_enable\n);\n", 1),
        (b"        .raster(), .irq(vic_irq),\n"
         b"        .raw_pixel_valid(raw_pixel_valid), .raw_pixel_x(raw_pixel_x),\n"
         b"        .raw_pixel_y(raw_pixel_y), .raw_pixel_color(raw_pixel_color),\n"
         b"        .raw_frame_done(raw_frame_done)\n    );\n",
         b"        .raster(), .irq(vic_irq)\n    );\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"c64_machine PR retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_c64_frame_store_held_capture(source: bytes) -> bytes:
    """Mark c64_frame_store.read_code as held CDC data (SYNCHRONIZER_IDENTIFICATION OFF)."""
    before = b"    (* preserve, dont_merge *) reg [1:0] read_code = 2'd0;\n"
    after = (
        b'    (* preserve, dont_merge, altera_attribute="-name SYNCHRONIZER_IDENTIFICATION OFF" *)\n'
        b"    reg [1:0] read_code = 2'd0;\n"
    )
    if source.count(before) != 1:
        raise ValueError(f"c64_frame_store PR retarget contract changed near {before!r}")
    return source.replace(before, after)


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived C64 PAL RTL (100 MHz machine + M20K D64/frame store) into project/fes_c64/."""
    del output
    dst = project / "fes_c64"
    dst.mkdir(parents=True, exist_ok=True)
    c64_derive = load(BOARD / "c64/derive.py", "explore_c64_derive")
    c64_rtl = ROOT / "sources/misteross/cores/fes-c64/rtl"
    cpu_dir = ROOT / "sources/misteross/cores/fes-common/rtl/cpu6502"

    derived_machine, _ = c64_derive.retarget_machine((c64_rtl / "c64_machine.sv").read_bytes())
    (dst / "c64_machine.sv").write_bytes(retarget_c64_drive_100mhz(derived_machine))
    for name in ("c64_ram.v", "c64_color_ram.v"):
        derived, _ = c64_derive.retarget_ram(name, (c64_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    derived_medium, _ = c64_derive.retarget_medium((c64_rtl / "c64_d64_medium.sv").read_bytes())
    (dst / "c64_d64_medium.sv").write_bytes(derived_medium)
    derived_frame, _ = c64_derive.retarget_frame_store((c64_rtl / "c64_frame_store.sv").read_bytes())
    (dst / "c64_frame_store.sv").write_bytes(retarget_c64_frame_store_held_capture(derived_frame))

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        cpu_dir / "cpu6502.v",
        cpu_dir / "cpu6502_alu.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_c64_firmware_rom.v",
        c64_rtl / "c64_bus.vh",
        c64_rtl / "c64_timing.vh",
        c64_rtl / "c64_sid_combined_waves.vh",
        c64_rtl / "c64_sid_8580_waves.vh",
        c64_rtl / "c64_sid_svf_tables.vh",
        c64_rtl / "c64_vic_graphics_pixels.sv",
        c64_rtl / "c64_vic_sprite_pixels.sv",
        c64_rtl / "c64_vic_collisions.sv",
        c64_rtl / "c64_vic_fetch.sv",
        c64_rtl / "c64_vic_sprite_fetch.sv",
        c64_rtl / "c64_vic.v",
        c64_rtl / "c64_sid.v",
        c64_rtl / "c64_sid_envelope.sv",
        c64_rtl / "c64_sid_oscillator.sv",
        c64_rtl / "c64_sid_wave_tables.sv",
        c64_rtl / "c64_sid_svf.sv",
        c64_rtl / "c64_cia.v",
        c64_rtl / "c64_drive1541.sv",
        c64_rtl / "c64_via.v",
        c64_rtl / "c64_gcr_read.v",
        c64_rtl / "c64_keyboard.v",
        SHELL_RTL / "c64_pr_disk_store.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "persona_c64_wrapper.v",
        SHELL_RTL / "persona_c64_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_c64',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to "slot_inst|machine|sid"',
    ]
    for sv in (
        "cpu6502.v",
        "cpu6502_alu.v",
        "c64_vic_graphics_pixels.sv",
        "c64_vic_sprite_pixels.sv",
        "c64_vic_collisions.sv",
        "c64_vic_fetch.sv",
        "c64_vic_sprite_fetch.sv",
        "c64_frame_store.sv",
        "c64_vic.v",
        "c64_sid_envelope.sv",
        "c64_sid_oscillator.sv",
        "c64_sid_wave_tables.sv",
        "c64_sid_svf.sv",
        "c64_sid.v",
        "c64_cia.v",
        "c64_via.v",
        "c64_drive1541.sv",
        "c64_gcr_read.v",
        "c64_d64_medium.sv",
        "c64_keyboard.v",
        "c64_ram.v",
        "c64_color_ram.v",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_c64_firmware_rom.v",
        "c64_machine.sv",
        "c64_pr_disk_store.v",
        "persona_c64_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_c64/{sv}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_c64/persona_c64_b2.sdc')
    return "\n".join(qsf_lines) + "\n"
