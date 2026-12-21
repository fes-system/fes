"""DE25 HDMI+PR persona definition and source staging for Apple II+ (0xc003000a)."""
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

PERSONA_ID = "apple2"
SPEC = {
    "hardware_id": 0xc003000a,
    "core_id": "fes.apple2",
    "revision": "persona_apple2_b2",
    "entity": "hdmi_pr_realcore_slot_apple2",
    "capture": "de25-native",
}
SHELL_FILES = (
    "apple2_pr_firmware_rom.v",
    "apple2_pr_disk_store.v",
    "apple2_pr_raw_capture.v",
    "persona_apple2_wrapper.v",
    "fes_pr_computer_mailbox.v",
    "fes_pr_firmware_upload.v",
)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "boards/de25nano/shared-rtl/fes_firmware_upload.v",
        "boards/de25nano/shared-rtl/generated/fes_firmware_upload.vh",
        "cores/fes-common/generated/fes_computer.vh",
        "cores/fes-common/rtl/cpu6502",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-apple2/rtl",
    }


def retarget_apple2_machine(source: bytes) -> bytes:
    """Replace apple2_rom with uploaded PR firmware RAM and add write ports."""
    replacements = (
        (b"    output wire        debug_bus_write\n);\n",
         b"    output wire        debug_bus_write,\n"
         b"    // Launch-time firmware (fes.fabric.firmware-upload), written while held.\n"
         b"    input  wire [15:0] firmware_write_addr,\n"
         b"    input  wire [15:0] firmware_write_data,\n"
         b"    input  wire [1:0]  firmware_write_enable\n);\n",
         1),
        (b"    apple2_rom rom (.clk(clk_sys), .address(rom_addr), .data(rom_q));\n",
         b"    apple2_pr_firmware_rom rom (\n"
         b"        .clk(clk_sys), .address(rom_addr), .data(rom_q),\n"
         b"        .write_addr(firmware_write_addr), .write_data(firmware_write_data),\n"
         b"        .write_enable(firmware_write_enable)\n"
         b"    );\n",
         1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"Apple II machine adaptation contract changed: {before!r}")
        out = out.replace(before, after)
    return out


def retarget_apple2_ram(source: bytes) -> bytes:
    """Retarget apple2_ram Cyclone V M10K hint to Agilex 5 M20K."""
    before = b'(* ramstyle = "M10K" *)'
    after = b'(* ramstyle = "M20K" *)'
    if source.count(before) != 1:
        raise ValueError("Apple II RAM adaptation contract changed")
    return source.replace(before, after)


def retarget_apple2_keyboard(source: bytes) -> bytes:
    """Widen apple2_keyboard repeat_timer from 25 to 26 bits for 100 MHz REPEAT_DELAY_CLOCKS."""
    replacements = (
        (b"    reg [24:0] repeat_timer = 25'd0;\n",
         b"    reg [25:0] repeat_timer = 26'd0;\n", 1),
        (b"            repeat_timer <= 25'd0;\n",
         b"            repeat_timer <= 26'd0;\n", 1),
        (b"                repeat_timer <= 25'(REPEAT_DELAY_CLOCKS);\n",
         b"                repeat_timer <= 26'(REPEAT_DELAY_CLOCKS);\n", 1),
        (b"                if (repeat_timer == 25'd0) begin\n",
         b"                if (repeat_timer == 26'd0) begin\n", 1),
        (b"                    repeat_timer <= 25'(REPEAT_RATE_CLOCKS);\n",
         b"                    repeat_timer <= 26'(REPEAT_RATE_CLOCKS);\n", 1),
        (b"                    repeat_timer <= repeat_timer - 25'd1;\n",
         b"                    repeat_timer <= repeat_timer - 26'd1;\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"Apple II keyboard adaptation contract changed: {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived Apple II+ RTL (100 MHz machine + FVI1 raw capture + M20K Disk II store) into project/fes_apple2/."""
    del output
    dst = project / "fes_apple2"
    dst.mkdir(parents=True, exist_ok=True)
    a2_rtl = ROOT / "sources/misteross/cores/fes-apple2/rtl"
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
    cpu_dir = common_rtl / "cpu6502"

    (dst / "apple2_machine.sv").write_bytes(retarget_apple2_machine((a2_rtl / "apple2_machine.sv").read_bytes()))
    (dst / "apple2_ram.v").write_bytes(retarget_apple2_ram((a2_rtl / "apple2_ram.v").read_bytes()))
    (dst / "apple2_keyboard.v").write_bytes(retarget_apple2_keyboard((a2_rtl / "apple2_keyboard.v").read_bytes()))
    pc386_derive = _common.load(BOARD / "pc386/derive.py", "explore_pc386_derive_apple2")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (common_rtl / "fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        cpu_dir / "cpu6502.v",
        cpu_dir / "cpu6502_alu.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_de25_raw_capture.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        a2_rtl / "apple2_bus.vh",
        a2_rtl / "apple2_font.vh",
        a2_rtl / "apple2_audio.v",
        a2_rtl / "apple2_disk2_card.v",
        a2_rtl / "apple2_disk2_drive.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "apple2_pr_firmware_rom.v",
        SHELL_RTL / "apple2_pr_disk_store.v",
        SHELL_RTL / "apple2_pr_raw_capture.v",
        SHELL_RTL / "persona_apple2_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_apple2',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
        'set_instance_assignment -name MAX_FANOUT 256 -to "slot_inst|machine_reset"',
    ]
    for sv in (
        "cpu6502_alu.v",
        "cpu6502.v",
        "apple2_keyboard.v",
        "apple2_audio.v",
        "apple2_disk2_card.v",
        "apple2_disk2_drive.v",
        "apple2_pr_firmware_rom.v",
        "apple2_pr_disk_store.v",
        "apple2_ram.v",
        "apple2_pr_raw_capture.v",
        "apple2_machine.sv",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "persona_apple2_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_apple2/{sv}')
    return "\n".join(qsf_lines) + "\n"
