"""DE25 HDMI+PR persona definition and source staging for IBM PC/AT 286 (0xc003000b).

The PC family owns this directory (ADR 0013), persona wrapper included. The
family's fes/core.toml names this module so the shell build finds it.
"""
from __future__ import annotations

import hashlib
import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tomllib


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

PERSONA_ID = "pc286"
SPEC = {
    "hardware_id": 0xc003000b,
    "core_id": "fes.pc286",
    "revision": "persona_pc286_b2",
    "entity": "hdmi_pr_realcore_slot_pc286",
    "capture": "de25-native",
}
SHELL_FILES = ()
# Its staging runs the locked Yosys from FES_TOOLCHAIN_CACHE_ROOT.
TOOLCHAIN_CACHE = True

_PC286_DIR = "cores/fes-pc286"
_PC386_DIR = "cores/fes-pc386"
_COMMON_DIR = "cores/fes-common"

_SYSTEM_PLANE_START = b"    wire [27:0] presenter_video;\n"
_SYSTEM_PLANE_END = b"    pc386_port2 port2 (\n"
_SYSTEM_PLANE_REPLACEMENT = (
    b"    // DE25 PR shell CPU-HDMI: raw capture owns DDR port 2; no fabric presenter or plane.\n"
    b"    assign video = 28'd0;\n"
    b"    assign present_buffer = (frame_buffer == 2'd0) ? 2'd2 :\n"
    b"                            (frame_buffer == 2'd1) ? 2'd0 : 2'd1;\n"
    b"    wire [28:0] present_address = 29'd0;\n"
    b"    wire [7:0] present_burstcount = 8'd0;\n"
    b"    wire present_read = 1'b0;\n"
    b"    wire present_waitrequest, present_readdatavalid;\n"
    b"    wire [28:0] bridge_address = 29'd0;\n"
    b"    wire [7:0] bridge_burstcount = 8'd0;\n"
    b"    wire bridge_read = 1'b0;\n"
    b"    wire bridge_waitrequest, bridge_readdatavalid;\n"
    b"    /* verilator lint_off UNUSEDSIGNAL */\n"
    b"    wire unused_plane = ^{pixel_clk, pixel_locked, frame_width, frame_height, frame_sequence,\n"
    b"                          present_waitrequest, present_readdatavalid,\n"
    b"                          bridge_waitrequest, bridge_readdatavalid};\n"
    b"    /* verilator lint_on UNUSEDSIGNAL */\n\n"
)


def _sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def source_roots() -> set[str]:
    _common.ensure_misteross_on_path()
    from scripts import source_closure

    return {
        "boards/de25nano/pc286/hdmi_pr_persona",
        f"{_PC286_DIR}/rtl",
        f"{_PC286_DIR}/firmware",
        f"{_PC286_DIR}/firmware.lock",
        f"{_PC286_DIR}/sim/bootstrap.S",
        f"{_PC286_DIR}/sim/ata_pio_read.inc",
        f"{_PC286_DIR}/sim/int15_loadall.inc",
        f"{_PC386_DIR}/firmware/fes_at",
        *source_closure.imports("test_fes_i386_test386", _common.MISTEROSS),
        f"{_PC386_DIR}/toolchain.lock",
        f"{_PC386_DIR}/rtl",
        "boards/de25nano/machine/window_guard.py",
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/pc386/pc386_de25_ata_paged.sv",
        "boards/de25nano/shared-rtl/generated/fes_de25_ata_paged.vh",
        "boards/de25nano/shared-rtl/fes_de25_hps_window.v",
        "boards/de25nano/shared-rtl/fes_de25_window_arbiter.v",
        "boards/de25nano/shared-rtl/fes_de25_window_unpack.v",
        "boards/de25nano/shared-rtl/generated/fes_de25_hps_window.vh",
        f"{_COMMON_DIR}/vendor/kf8253",
        f"{_COMMON_DIR}/vendor/kf8259",
        "boards/de25nano/shared-rtl/fes_computer_mailbox.v",
        f"{_COMMON_DIR}/rtl/fes_computer_storage.v",
        f"{_COMMON_DIR}/rtl/fes_hps_ddr_guard.v",
        f"{_COMMON_DIR}/generated/fes_computer.vh",
        f"{_COMMON_DIR}/generated/fes_application.vh",
        "scripts/pc286_diagnostic.py",
        "scripts/pc286_pipeline.py",
        *source_closure.imports("build_pc286_vgabios", _common.MISTEROSS),
        *source_closure.imports("build_pc386_firmware", _common.MISTEROSS),
        "scripts/yosys_netlist.py",
        "scripts/pc386_device_fit.py",
    }


def retarget_pc286_at(source: bytes) -> bytes:
    """Wire DE25 demand-paged ATA error and RTC translation into pc286_at."""
    replacements = (
        (b"    input wire [5:0] disk_spt,\n",
         b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
        (b"    output wire [23:0] disk_address,\n",
         b"    output wire [33:0] disk_address,\n", 1),
        (b"    input wire disk_ready, disk_rvalid,\n",
         b"    input wire disk_ready, disk_rvalid, disk_error,\n", 1),
        (b"        .disk_heads({3'd0, disk_heads}), .disk_spt({2'd0, disk_spt}),\n",
         b"        .disk_heads({3'd0, disk_heads}), .disk_spt({2'd0, disk_spt}), .disk_translation(disk_translation),\n", 1),
        (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
         b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"pc286_at adaptation anchor changed: {before!r}")
        out = out.replace(before, after)
    return out


def retarget_pc286_machine(source: bytes) -> bytes:
    """Widen ATA ports and wire disk_translation/disk_error through pc286_machine."""
    replacements = (
        (b"    input wire [5:0] disk_spt,\n",
         b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
        (b"    output wire [23:0] disk_address,\n",
         b"    output wire [33:0] disk_address,\n", 1),
        (b"    input wire disk_rvalid,\n",
         b"    input wire disk_rvalid, disk_error,\n", 1),
        (b"        .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders), .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
         b"        .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders), .disk_heads(disk_heads), .disk_spt(disk_spt),\n"
         b"        .disk_translation(disk_translation),\n", 1),
        (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata)\n",
         b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata)\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"pc286_machine adaptation anchor changed: {before!r}")
        out = out.replace(before, after)
    return out


def retarget_pr_computer_mailbox(source: bytes) -> bytes:
    """Enable synchronous PR-slot reset on fes_computer_mailbox_core_resettable."""
    return b"`define FES_MAILBOX_SYNC_RESET\n" + source + b"\n`undef FES_MAILBOX_SYNC_RESET\n"


def retarget_pc286_storage(source: bytes) -> bytes:
    """Reset the paged ATA endpoint on PR slot entry, independent of CPU reset."""
    port = b"    input  wire         exec_reset,"
    process = b"    always @(posedge clk) begin\n        response_valid <= 1'b0;"
    if source.count(port) != 1 or source.count(process) != 1:
        raise ValueError("pc286 paged storage reset boundary changed")
    source = source.replace(port, b"    input  wire         slot_reset, exec_reset,")
    # PR can retain the previous session's flops. Cancel any pending reply
    # and invalidate all staged words before the host reads DiskInfo.
    return source.replace(process, b"""    always @(posedge clk)
    if (slot_reset) begin
        response_valid <= 0; response_error <= 0; response_data <= 0;
        waiting <= W_NONE; replied <= 0; step <= 0;
        disk_state <= EMPTY; disk_frozen <= 0; frozen_saved <= 0;
        disk_dirty <= 0; disk_error <= 0; disk_epoch <= 0; disk_clear <= 0;
        disk_sectors <= 0; disk_cylinders <= 0; disk_heads <= 0; disk_spt <= 0;
        disk_translation <= 0; disk_crc <= 0; staged_count <= 0;
    end else begin
        response_valid <= 1'b0;""")


def retarget_pc286_system(source: bytes, *, rom_hex: str) -> bytes:
    """Drop DE10 display plane, swap demand-paged ATA, and bind ROM_HEX on pc286_system."""
    out = source
    if out.count(_SYSTEM_PLANE_START) != 1 or out.count(_SYSTEM_PLANE_END) != 1:
        raise ValueError("pc286_system display-plane boundary changed")
    start = out.index(_SYSTEM_PLANE_START)
    end = out.index(_SYSTEM_PLANE_END)
    if start > end:
        raise ValueError("pc286_system display-plane boundary inverted")
    out = out[:start] + _SYSTEM_PLANE_REPLACEMENT + out[end:]

    replacements = (
        (b"    parameter bit PROTECTED_ENTRY = 0\n",
         b"    parameter bit PROTECTED_ENTRY = 1\n", 1),
        (b"    input wire clk, pixel_clk, pixel_locked,\n",
         b"    input wire clk, slot_reset, pixel_clk, pixel_locked,\n", 1),
        (b"    fes_computer_mailbox_core #(\n",
         b"    fes_computer_mailbox_core_resettable #(\n        .ENABLE_HPS_DDR_WINDOW(1),\n", 1),
        (b"        .clk(clk), .gpo(gpo), .build_id(build_id), .gpi(gpi),\n",
         b"        .clk(clk), .reset(slot_reset), .gpo(gpo), .build_id(build_id), .gpi(gpi),\n", 1),
        (b"    // The plane's output, in pixel_clk\n    output wire [27:0] video,\n",
         b"    // The presenter's 720p word, in pixel_clk\n"
         b"    output wire [27:0] video,\n"
         b"    output wire display_request,\n"
         b"    output wire [6:0] display_opcode,\n"
         b"    output wire [7:0] display_index,\n"
         b"    output wire [15:0] display_argument,\n"
         b"    input wire display_response_valid, display_response_error,\n"
         b"    input wire [15:0] display_response_data,\n"
         b"    input wire display_quiesced,\n", 1),
        (b"    wire display_request, display_response_valid, display_response_error, display_quiesced;\n"
         b"    wire [6:0] display_opcode;\n"
         b"    wire [7:0] display_index;\n"
         b"    wire [15:0] display_argument, display_response_data;\n", b"", 1),
        (b"    fes_computer_storage #(.ENABLE_ATA_DISK(1)) storage (\n",
         b"    fes_computer_storage #(.ENABLE_ATA_DISK(1)) storage (\n        .slot_reset(slot_reset),\n", 1),
        (b"    wire [5:0] disk_spt;\n",
         b"    wire [5:0] disk_spt;\n    wire [1:0] disk_translation;\n", 1),
        (b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_crc(disk_crc),\n",
         b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation), .disk_crc(disk_crc),\n", 1),
        (b"    wire [23:0] disk_address;\n",
         b"    wire [33:0] disk_address;\n", 1),
        (b"    wire disk_valid, disk_write, disk_ready, disk_rvalid;\n",
         b"    wire disk_valid, disk_write, disk_ready, disk_rvalid, disk_error;\n", 1),
        (b"        .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
         b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation),\n", 1),
        (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
         b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 2),
        (b"    always @(posedge clk) begin\n"
         b"        drained <= exec_reset && (drained || (bus_held && memory_idle && !disk_writer_busy));\n"
         b"        machine_held <= drained && (machine_held || p0_reset);\n"
         b"        ddr_hold <= drained && !verifying;\n"
         b"        memory_reset <= machine_held || p0_reset || p1_reset || p2_reset;\n"
         b"        reset <= machine_held || p0_reset || p1_reset || p2_reset || !memory_ready;\n"
         b"    end\n",
         b"    // PR can retain the previous persona's registers. Seed the held\n"
         b"    // state while the slot is reset; otherwise drained=0 and the\n"
         b"    // reset CPU's low HLDA can keep the DDR ports held forever.\n"
         b"    always @(posedge clk) begin\n"
         b"        if (slot_reset) begin\n"
         b"            drained <= 1'b1;\n"
         b"            machine_held <= 1'b1;\n"
         b"            ddr_hold <= 1'b1;\n"
         b"            memory_reset <= 1'b1;\n"
         b"            reset <= 1'b1;\n"
         b"        end else begin\n"
         b"            drained <= exec_reset && (drained || (bus_held && memory_idle && !disk_writer_busy));\n"
         b"            machine_held <= drained && (machine_held || p0_reset);\n"
         b"            ddr_hold <= drained && !verifying;\n"
         b"            memory_reset <= machine_held || p0_reset || p1_reset || p2_reset;\n"
         b"            reset <= machine_held || p0_reset || p1_reset || p2_reset || !memory_ready;\n"
         b"        end\n"
         b"    end\n", 1),
        (b"    pc286_memory memory (\n",
         f'    pc286_memory #(.ROM_HEX("{rom_hex}")) memory (\n'.encode(), 1),
        (b"    pc386_disk disk (\n",
         b"    pc386_de25_ata_paged disk (\n", 1),
    )
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"pc286_system adaptation anchor changed: {before!r}")
        out = out.replace(before, after)
    return out


def build_pc286_firmware(fw_dir: Path) -> Path:
    """Build and verify pc286 VGA BIOS + AT BIOS + pc286-rom.hex against firmware.lock."""
    misteross_root = _common.MISTEROSS
    fw_dir.mkdir(parents=True, exist_ok=True)
    vga_bin = fw_dir / "vgabios.bin"
    bios_o = fw_dir / "bios.o"
    bios_bin = fw_dir / "bios.bin"
    rom_hex = fw_dir / "pc286-rom.hex"

    subprocess.run(
        [sys.executable, "-B", "scripts/build_pc286_vgabios.py", "--download", "--output", str(vga_bin)],
        cwd=misteross_root, check=True,
    )
    subprocess.run(
        [
            "as", "--32",
            f"-I{_PC286_DIR}/sim",
            f"-I{_PC286_DIR}/firmware/fes_at286",
            "--defsym", "PC286_ATA_DOS=1",
            "--defsym", "PC286_ATA_FIXED=1",
            "--defsym", "PC286_XMS=1",
            "--defsym", "PC286_ATA_WRITE=1",
            "--defsym", "PC286_SCREEN=1",
            "--defsym", "PC286_FES_BIOS=1",
            "--defsym", "PC286_AT_SYSTEM=1",
            "--defsym", "PC286_PROTECTED_RETURN=1",
            "-o", str(bios_o),
            f"{_PC286_DIR}/sim/bootstrap.S",
        ],
        cwd=misteross_root, check=True,
    )
    subprocess.run(
        ["objcopy", "-O", "binary", "-j", ".text", str(bios_o), str(bios_bin)],
        cwd=misteross_root, check=True,
    )

    vga = vga_bin.read_bytes()
    bios = bios_bin.read_bytes()
    if len(vga) != 32768 or len(bios) != 65536:
        raise ValueError(f"expected 32 KiB VGA and 64 KiB AT firmware, got {len(vga)} and {len(bios)}")
    data = vga + bios
    rom_hex.write_text("".join(data[i:i + 16][::-1].hex() + "\n" for i in range(0, len(data), 16)))

    expected = tomllib.loads((misteross_root / _PC286_DIR / "firmware.lock").read_text())
    actual = {
        "bios": _sha256(bios_bin),
        "vgabios": _sha256(vga_bin),
        "rom_hex": _sha256(rom_hex),
    }
    if actual != expected:
        raise RuntimeError(f"pc286 firmware.lock mismatch: actual={actual} expected={expected}")
    return rom_hex


def _machine_program(machine_srcs: tuple[str, ...]) -> str:
    includes = f"-I{_COMMON_DIR}/generated -Iboards/de25nano/shared-rtl/generated -I{_COMMON_DIR}/vendor/kf8259 -I{_COMMON_DIR}/vendor/kf8253"
    return (
        "read_json step.json; setattr -mod -unset top pc286_step; "
        f"read_verilog -sv -defer -DPC286_PIPELINE -DQUARTUS=1 {includes} "
        f"{_PC286_DIR}/rtl/pc286_pipeline.sv {' '.join(machine_srcs)}; "
        "hierarchy -check -top pc286_system; proc -norom; flatten; opt -purge; "
        "memory_collect; memory_map t:$mem_v2 r:WR_PORTS>1 %i a:ramstyle %d; "
        "select -assert-count 1 c:machine.display.vga.fifo.storage.g_mlab.memory t:$mem_v2 %i; "
        "memory_map c:machine.display.vga.fifo.storage.g_mlab.memory; "
        "techmap t:$bwmux; select -assert-none t:$bwmux; "
        "opt -purge; check -assert; scc -expect 0; stat; "
        "attrmap -remove src; attrmap -remove hdlname; rename -unescape; write_verilog"
    )


def retarget_pc286_vga(source: bytes) -> bytes:
    """Enable DE25 native raw-frame capture on pc286_vga with a local 64-bit clock counter."""
    replacements = (
        (b"    always_ff @(posedge clk) begin\n"
         b"        if (reset || rvalid) read_pending <= 0;\n"
         b"        else if (request && ready && !mem_write) read_pending <= 1;\n"
         b"    end\n",
         b"    reg [63:0] system_clocks;\n"
         b"    always_ff @(posedge clk) begin\n"
         b"        if (reset) system_clocks <= 64'd0;\n"
         b"        else system_clocks <= system_clocks + 64'd1;\n"
         b"        if (reset || rvalid) read_pending <= 0;\n"
         b"        else if (request && ready && !mem_write) read_pending <= 1;\n"
         b"    end\n", 1),
        (b"    pc386_vga #(.VBE(0)) vga (\n"
         b"        .clk(clk), .reset(reset), .system_clocks(64'd0),\n",
         b"    pc386_vga #(.NATIVE_CAPTURE(1), .VBE(0)) vga (\n"
         b"        .clk(clk), .reset(reset), .system_clocks(system_clocks),\n", 1),
        (b"        .cap_writedata(p2_writedata), .cap_waitrequest(p2_waitrequest),\n",
         b"        .cap_writedata(p2_writedata), .cap_waitrequest(p2_waitrequest),\n"
         b"        .compact_index8(1'b0), .beacon_valid(1'b0), .beacon_word(32'd0),\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"pc286_vga adaptation anchor changed: {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Elaborate DE25 PC/AT 286 pc286_system at 100 MHz via locked Yosys and stage into project/fes_pc286/."""
    misteross_root = _common.MISTEROSS
    _common.ensure_misteross_on_path()
    from scripts import pc286_diagnostic as diag
    from scripts import pc286_pipeline
    from scripts import yosys_netlist
    from scripts import pc386_device_fit as fit

    cache_root = os.environ.get("FES_TOOLCHAIN_CACHE_ROOT")
    if not cache_root:
        raise RuntimeError("stage-b2 requires FES_TOOLCHAIN_CACHE_ROOT for locked pc286 Yosys")
    yosys = yosys_netlist.authenticate(
        misteross_root, cache_root=Path(cache_root), gpu_router="OFF", lock=f"{_PC386_DIR}/toolchain.lock"
    )

    work = output / "yosys-pc286-work"
    shutil.rmtree(work, ignore_errors=True)
    work.mkdir(parents=True)
    rom_hex = build_pc286_firmware(output / "firmware-pc286")
    shutil.copyfile(rom_hex, work / "pc286-rom.hex")

    pc286_pipeline.build(yosys.path, misteross_root, work, diag.STEP_SOURCES, protected=True)
    # Place step.json and pc286-rom.hex in work and reference both from work or misteross_root.
    derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")
    storage_derived, _ = derive.retarget_storage((misteross_root / _COMMON_DIR / "rtl/fes_computer_storage.v").read_bytes())
    ata_derived, _ = derive.retarget_ata((misteross_root / _PC386_DIR / "rtl/pc386_ata.sv").read_bytes())
    rtc_derived, _ = derive.retarget_rtc((misteross_root / _PC386_DIR / "rtl/pc386_rtc.sv").read_bytes())
    vga_derived, _ = derive.retarget_vga((misteross_root / _PC386_DIR / "rtl/pc386_vga.sv").read_bytes())
    vga_scanout_derived, _ = derive.retarget_vga_scanout(
        (misteross_root / _PC386_DIR / "rtl/pc386_vga_scanout.sv").read_bytes()
    )

    derived_map = {
        f"{_COMMON_DIR}/rtl/fes_computer_mailbox.v": retarget_pr_computer_mailbox(
            (BOARD / "shared-rtl/fes_computer_mailbox.v").read_bytes()
        ),
        f"{_COMMON_DIR}/rtl/fes_computer_storage.v": retarget_pc286_storage(storage_derived),
        f"{_PC386_DIR}/rtl/pc386_ata.sv": ata_derived,
        f"{_PC386_DIR}/rtl/pc386_rtc.sv": rtc_derived,
        f"{_PC386_DIR}/rtl/pc386_vga.sv": vga_derived,
        f"{_PC386_DIR}/rtl/pc386_vga_scanout.sv": vga_scanout_derived,
        f"{_PC286_DIR}/rtl/pc286_at.sv": retarget_pc286_at((misteross_root / _PC286_DIR / "rtl/pc286_at.sv").read_bytes()),
        f"{_PC286_DIR}/rtl/pc286_vga.sv": retarget_pc286_vga((misteross_root / _PC286_DIR / "rtl/pc286_vga.sv").read_bytes()),
        f"{_PC286_DIR}/rtl/pc286_machine.sv": retarget_pc286_machine((misteross_root / _PC286_DIR / "rtl/pc286_machine.sv").read_bytes()),
        f"{_PC286_DIR}/rtl/pc286_system.sv": retarget_pc286_system(
            (misteross_root / _PC286_DIR / "rtl/pc286_system.sv").read_bytes(),
            rom_hex=(work / "pc286-rom.hex").as_posix(),
        ),
    }

    drop = {
        f"{_PC386_DIR}/rtl/pc386_presenter.sv",
        f"{_PC386_DIR}/rtl/pc386_plane_bridge.sv",
        f"{_PC386_DIR}/rtl/pc386_disk.sv",
        f"{_COMMON_DIR}/rtl/fes_display_plane.v",
        f"{_COMMON_DIR}/rtl/fes_display_cdc.v",
        "cores/fes-menu/rtl/fes_menu_control.v",
        "cores/fes-menu/rtl/fes_menu_video.v",
        "cores/fes-menu/rtl/fes_menu_reader.v",
    }
    machine_srcs: list[str] = []
    for path in diag.DE10_MACHINE:
        if path in drop:
            continue
        if path in derived_map:
            out_file = work / Path(path).name
            out_file.write_bytes(derived_map[path])
            machine_srcs.append(str(out_file))
        else:
            machine_srcs.append(path)
    machine_srcs.append("boards/de25nano/pc386/pc386_de25_ata_paged.sv")

    prog = _machine_program(tuple(machine_srcs)).replace("read_json step.json;", f"read_json {(work / 'step.json').as_posix()};", 1)
    netlist = work / "pc286_system.v"
    with netlist.open("wb") as board_out:
        subprocess.run([str(yosys.path), "-q", "-p", prog], stdout=board_out, check=True, cwd=misteross_root, timeout=600)

    net_txt, _ = fit.retarget_ram_attribute(netlist.read_bytes().decode())
    net_txt, _ = fit.drop_duplicate_attributes(net_txt)
    net_txt = net_txt.replace((work / "pc286-rom.hex").as_posix(), "pc286-rom.hex")

    dst = project / "fes_pc286"
    dst.mkdir(parents=True, exist_ok=True)
    (dst / "pc286_system.v").write_bytes(net_txt.encode())
    shutil.copyfile(rom_hex, dst / "pc286-rom.hex")
    shutil.copyfile(rom_hex, project / "pc286-rom.hex")

    window = load(BOARD / "machine/window_guard.py", "explore_window_guard")
    guard_derived, _ = window.retarget_window_guard(
        (misteross_root / _COMMON_DIR / "rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)
    for src_path in (
        BOARD / "shared-rtl/fes_de25_hps_window.v",
        BOARD / "shared-rtl/fes_de25_window_arbiter.v",
        BOARD / "shared-rtl/fes_de25_window_unpack.v",
        BOARD / "shared-rtl/generated/fes_de25_hps_window.vh",
        misteross_root / _COMMON_DIR / "generated/fes_application.vh",
        HERE / "persona_pc286_wrapper.v",
    ):
        shutil.copyfile(src_path, dst / src_path.name)

    qsf_lines = ['set_global_assignment -name SEARCH_PATH fes_pc286']
    for v in (
        "pc286_system.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window.v",
        "fes_de25_window_arbiter.v",
        "fes_de25_window_unpack.v",
        "persona_pc286_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pc286/{v}')
    return "\n".join(qsf_lines) + "\n"
