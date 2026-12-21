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
    "capture": "de25-native",
}
SHELL_FILES = ("persona_riscv_wrapper.v",)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "cores/fes-riscv/rtl",
        "cores/fes-riscv/firmware",
        "cores/fes-common/rtl/riscv",
        "cores/fes-common/rtl/fes_application_gp.v",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/generated/fes_application.vh",
    }


def retarget_fes_application_gp_sync_reset(source: bytes) -> bytes:
    """Add synchronous PR-slot reset to fes_application_gp so Agilex 5 PR clears retained state."""
    replacements = (
        (b"    input  wire         clk,\n",
         b"    input  wire         clk,\n    input  wire         reset,\n", 1),
        (b"    always @(posedge clk) begin\n"
         b"        request_meta <= request_toggle;\n"
         b"        request_sync <= request_meta;\n",
         b"    always @(posedge clk) begin\n"
         b"        if (reset) begin\n"
         b"            request_meta <= 1'b0;\n"
         b"            request_sync <= 1'b0;\n"
         b"            acknowledged_toggle <= 1'b0;\n"
         b"            response_error <= 1'b0;\n"
         b"            response_data <= 16'h0000;\n"
         b"            exec_reset <= 1'b1;\n"
         b"            media_open <= 1'b0;\n"
         b"            media_ready <= 1'b0;\n"
         b"            media_size <= 0;\n"
         b"            media_ptr <= 15'd0;\n"
         b"            media_expected <= 15'd0;\n"
         b"            stream_active <= 1'b0;\n"
         b"            stream_begin_next <= 3'd0;\n"
         b"            stream_chunk_next <= 2'd0;\n"
         b"            stream_chunk_length <= 32'd0;\n"
         b"            stream_chunk_received <= 32'd0;\n"
         b"            stream_ordinal <= 9'd0;\n"
         b"            buttons <= 8'd0;\n"
         b"            controller_buttons <= 16'd0;\n"
         b"            controller_keypad <= 24'd0;\n"
         b"            menu_request <= 1'b0;\n"
         b"        end else begin\n"
         b"        request_meta <= request_toggle;\n"
         b"        request_sync <= request_meta;\n", 1),
        (b"            endcase\n        end\n    end\nendmodule\n",
         b"            endcase\n        end\n        end\n    end\nendmodule\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"fes_application_gp sync-reset contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_riscv_system_pr(source: bytes) -> bytes:
    """Expose framebuffer port B and external frame_tick in fes_riscv_system for raw capture."""
    replacements = (
        (b"    output wire [23:0] hdmi_rgb,\n"
         b"    output wire        hdmi_de,\n"
         b"    output wire        hdmi_hs,\n"
         b"    output wire        hdmi_vs,\n",
         b"    input  wire        frame_tick,\n"
         b"    input  wire [12:0] fb_rd_addr,\n"
         b"    output wire [31:0] fb_rd_data,\n", 1),
        (b"    // Fixed raster. Only its timing is used; pixels come from the framebuffer.\n"
         b"    wire [9:0] playfield_x, playfield_y;\n"
         b"    wire playfield_active, raster_de, raster_hs, raster_vs, frame_tick;\n"
         b"    /* verilator lint_off PINCONNECTEMPTY */\n"
         b"    fes_video_720p raster (\n"
         b"        .pixel_clk(pixel_clk), .game_red(8'd0), .game_green(8'd0), .game_blue(8'd0),\n"
         b"        .playfield_x(playfield_x), .playfield_y(playfield_y), .playfield_active(playfield_active),\n"
         b"        .red(), .green(), .blue(), .de(raster_de), .hsync(raster_hs), .vsync(raster_vs),\n"
         b"        .frame_tick(frame_tick)\n"
         b"    );\n"
         b"    /* verilator lint_on PINCONNECTEMPTY */\n\n",
         b"", 1),
        (b"    // Raster pipeline: address, memory read, lane select and colour expansion.\n"
         b"    wire [7:0] fb_x = playfield_x[8:1];\n"
         b"    wire [6:0] fb_y = playfield_y[7:1];\n"
         b"    reg [14:0] v_addr_q;\n"
         b"    reg [1:0] v_lane_q;\n"
         b"    reg [7:0] v_pixel_q;\n"
         b"    reg [2:0] v_active_d;\n"
         b"    reg [3:0] v_de_d, v_hs_d, v_vs_d;\n"
         b"    reg [23:0] v_rgb_q;\n"
         b"    wire [23:0] v_expanded = {v_pixel_q[7:5], v_pixel_q[7:5], v_pixel_q[7:6],\n"
         b"                              v_pixel_q[4:2], v_pixel_q[4:2], v_pixel_q[4:3],\n"
         b"                              {4{v_pixel_q[1:0]}}};\n\n",
         b"", 1),
        (b"                .a_we(fb_we[lane]), .a_q(fb_q[8*lane +: 8]), .b_addr(v_addr_q[14:2]),\n",
         b"                .a_we(fb_we[lane]), .a_q(fb_q[8*lane +: 8]), .b_addr(fb_rd_addr),\n", 1),
        (b"    wire [7:0] v_video_byte = v_lane_q == 2'd0 ? fb_video_q[7:0] : v_lane_q == 2'd1 ? fb_video_q[15:8] :\n"
         b"                              v_lane_q == 2'd2 ? fb_video_q[23:16] : fb_video_q[31:24];\n\n",
         b"    assign fb_rd_data = fb_video_q;\n\n", 1),
        (b"\n        // Raster: address (1), memory read (2), lane select (3) and colour\n"
         b"        // expansion (4) run four stages behind the shared raster counters;\n"
         b"        // the sync signals are delayed to match.\n"
         b"        v_addr_q <= {1'b0, fb_y, 7'd0} + {3'd0, fb_y, 5'd0} + {7'd0, fb_x};\n"
         b"        v_lane_q <= v_addr_q[1:0];\n"
         b"        v_pixel_q <= v_video_byte;\n"
         b"        v_active_d <= {v_active_d[1:0], playfield_active};\n"
         b"        v_de_d <= {v_de_d[2:0], raster_de};\n"
         b"        v_hs_d <= {v_hs_d[2:0], raster_hs};\n"
         b"        v_vs_d <= {v_vs_d[2:0], raster_vs};\n"
         b"        v_rgb_q <= v_active_d[2] ? v_expanded : 24'd0;\n",
         b"", 1),
        (b"    assign hdmi_rgb = v_rgb_q;\n"
         b"    assign hdmi_de = v_de_d[3];\n"
         b"    assign hdmi_hs = v_hs_d[3];\n"
         b"    assign hdmi_vs = v_vs_d[3];\n",
         b"", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"fes_riscv_system PR adaptation contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Verify and stage single-clock FES RV32I RTL + FVI1 raw capture into project/fes_riscv/."""
    del output
    fw_dir = ROOT / "sources/misteross/cores/fes-riscv/firmware"
    subprocess.run([sys.executable, str(fw_dir / "assemble.py"), "--check"], cwd=fw_dir.parent, check=True)

    dst = project / "fes_riscv"
    dst.mkdir(parents=True, exist_ok=True)
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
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
    (dst / "fes_application_gp.v").write_bytes(
        retarget_fes_application_gp_sync_reset((common_rtl / "fes_application_gp.v").read_bytes())
    )
    (dst / "fes_riscv_system.sv").write_bytes(
        retarget_riscv_system_pr((ROOT / "sources/misteross/cores/fes-riscv/rtl/fes_riscv_system.sv").read_bytes())
    )
    pc386_derive = _common.load(BOARD / "pc386/derive.py", "explore_pc386_derive_riscv")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (common_rtl / "fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    for rel in (
        common_rtl / "riscv/fes_rv32_alu.sv",
        common_rtl / "riscv/fes_rv32_csr.sv",
        common_rtl / "riscv/fes_rv32_cpu.sv",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_application.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/fes_de25_raw_capture.v",
        BOARD / "shared-rtl/fes_de25_hps_window_capture.v",
        SHELL_RTL / "persona_riscv_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_riscv',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
    ]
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
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "persona_riscv_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_riscv/{v}')
    return "\n".join(qsf_lines) + "\n"
