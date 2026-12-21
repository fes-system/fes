"""DE25 HDMI+PR persona definition and source staging for ColecoVision (0xc003000d)."""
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
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT

PERSONA_ID = "coleco"
SPEC = {
    "hardware_id": 0xc003000d,
    "core_id": "fes.coleco",
    "revision": "persona_coleco_b2",
    "entity": "hdmi_pr_realcore_slot_coleco",
    "capture": "de25-native",
}
SHELL_FILES = ("persona_coleco_wrapper.v",)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "cores/fes-coleco/rtl",
        "cores/fes-common/generated/fes_application.vh",
        "cores/fes-common/rtl/coleco_dpram.v",
        "cores/fes-common/rtl/coleco_vdp.sv",
        "cores/fes-common/rtl/coleco_video_dpram.v",
        "cores/fes-common/rtl/fes_application_gp.v",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/rtl/fes_sn76489.sv",
        "cores/fes-common/rtl/fes_z80_ce.sv",
        "cores/fes-common/rtl/t80pa.v",
        "cores/fes-common/rtl/tv80",
    }


def retarget_coleco_dpram_m20k(source: bytes) -> bytes:
    """Use portable Agilex 5 M20K inference with synchronous reads for coleco_dpram."""
    marker = b"`ifdef QUARTUS\n"
    tail = b"`endif\n`endif\nendmodule\n"
    if source.count(marker) != 1 or not source.endswith(tail):
        raise ValueError("coleco_dpram M20K adaptation contract changed")
    head = source[:source.index(marker)]
    body = (
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [DATAWIDTH-1:0] ram [0:NUMWORDS-1];\n'
        b"    reg [DATAWIDTH-1:0] q_a_r;\n"
        b"    reg [DATAWIDTH-1:0] q_b_r;\n\n"
        b"    generate\n"
        b'        if (MEM_INIT_FILE != "") begin : g_init\n'
        b"            initial $readmemh(MEM_INIT_FILE, ram);\n"
        b"        end\n"
        b"    endgenerate\n\n"
        b"    always @(posedge clock) begin\n"
        b"        if (wren_a) begin\n"
        b"            ram[address_a] <= data_a;\n"
        b"            q_a_r <= data_a;\n"
        b"        end else\n"
        b"            q_a_r <= ram[address_a];\n"
        b"    end\n\n"
        b"    always @(posedge clock) begin\n"
        b"        if (wren_b) begin\n"
        b"            ram[address_b] <= data_b;\n"
        b"            q_b_r <= data_b;\n"
        b"        end else\n"
        b"            q_b_r <= ram[address_b];\n"
        b"    end\n\n"
        b"    assign q_a = q_a_r;\n"
        b"    assign q_b = q_b_r;\n"
        b"endmodule\n"
    )
    return head + body


def retarget_coleco_video_dpram_m20k(source: bytes) -> bytes:
    """Use dual-clock Agilex 5 M20K no_rw_check inference for coleco_video_dpram."""
    marker = b"`ifdef QUARTUS\n"
    tail = b"`endif\nendmodule\n"
    if source.count(marker) != 1 or not source.endswith(tail):
        raise ValueError("coleco_video_dpram M20K adaptation contract changed")
    head = source[:source.index(marker)]
    body = (
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [DATAWIDTH-1:0] ram [0:NUMWORDS-1];\n'
        b"    reg [DATAWIDTH-1:0] q_a_r;\n"
        b"    reg [DATAWIDTH-1:0] q_b_r;\n\n"
        b"    always @(posedge clock_a) begin\n"
        b"        if (wren_a)\n"
        b"            ram[address_a] <= data_a;\n"
        b"        q_a_r <= ram[address_a];\n"
        b"    end\n\n"
        b"    always @(posedge clock_b) begin\n"
        b"        if (wren_b)\n"
        b"            ram[address_b] <= data_b;\n"
        b"        q_b_r <= ram[address_b];\n"
        b"    end\n\n"
        b"    assign q_a = q_a_r;\n"
        b"    assign q_b = q_b_r;\n"
        b"endmodule\n"
    )
    return head + body


def retarget_fes_z80_ce_100mhz(source: bytes) -> bytes:
    """Retarget fes_z80_ce from 52.224 MHz negedge to 100 MHz posedge."""
    replacements = (
        (b"    parameter integer SYSTEM_CLOCK_HZ = 52_224_000,\n",
         b"    parameter integer SYSTEM_CLOCK_HZ = 100_000_000,\n", 1),
        (b"    always @(negedge clk) begin\n",
         b"    always @(posedge clk) begin\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"fes_z80_ce 100 MHz adaptation contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_coleco_machine_100mhz(source: bytes) -> bytes:
    """Retarget coleco_machine VDP raster, SN76489 PSG divider, and reset ROM init for DE25 PR."""
    replacements = (
        (b"        .SYSTEM_CLOCK_HZ(52_224_000)\n",
         b"        .SYSTEM_CLOCK_HZ(100_000_000)\n", 1),
        (b"    reg [25:0] psg_phase = 0;\n"
         b"    wire [26:0] psg_next = {1'b0, psg_phase} + 27'd3579545;\n"
         b"    wire psg_ce = psg_next >= 27'd52224000;\n"
         b"    always @(posedge clk_sys)\n"
         b"        if (machine_reset) psg_phase <= 0;\n"
         b"        else psg_phase <= psg_ce ? 26'(psg_next - 27'd52224000) : psg_next[25:0];\n",
         b"    reg [26:0] psg_phase = 0;\n"
         b"    wire [27:0] psg_next = {1'b0, psg_phase} + 28'd3579545;\n"
         b"    wire psg_ce = psg_next >= 28'd100000000;\n"
         b"    always @(posedge clk_sys)\n"
         b"        if (machine_reset) psg_phase <= 0;\n"
         b"        else psg_phase <= psg_ce ? 27'(psg_next - 28'd100000000) : psg_next[26:0];\n", 1),
        (b"`ifdef QUARTUS\n"
         b'    localparam RESET_ROM_INIT = "cores/fes-coleco/rtl/coleco_reset_rom.mif";\n'
         b"`elsif FES_COLECO_PRIVATE_BIOS\n"
         b'    localparam RESET_ROM_INIT = "build/fes-coleco-oss/private-bios.hex";\n'
         b"`else\n"
         b'    localparam RESET_ROM_INIT = "cores/fes-coleco/rtl/coleco_reset_rom.hex";\n'
         b"`endif\n",
         b'    localparam RESET_ROM_INIT = "coleco_reset_rom.hex";\n', 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"coleco_machine 100 MHz adaptation contract changed near {before!r}")
        out = out.replace(before, after)
    return out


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


def retarget_coleco_application_gp_sync_reset(source: bytes) -> bytes:
    """Wire PR-slot reset through coleco_application_gp into fes_application_gp."""
    replacements = (
        (b"    input wire clk,\n",
         b"    input wire clk,\n    input wire reset,\n", 1),
        (b"        .clk(clk), .gpo(gpo),",
         b"        .clk(clk), .reset(reset), .gpo(gpo),", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"coleco_application_gp sync-reset contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived ColecoVision RTL (100 MHz machine + FVI1 raw capture + M20K reset/media RAM) into project/fes_coleco/."""
    del output
    dst = project / "fes_coleco"
    dst.mkdir(parents=True, exist_ok=True)
    board_dir = _common.BOARD
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
    col_rtl = ROOT / "sources/misteross/cores/fes-coleco/rtl"

    (dst / "coleco_dpram.v").write_bytes(retarget_coleco_dpram_m20k((common_rtl / "coleco_dpram.v").read_bytes()))
    (dst / "coleco_video_dpram.v").write_bytes(
        retarget_coleco_video_dpram_m20k((common_rtl / "coleco_video_dpram.v").read_bytes())
    )
    (dst / "fes_z80_ce.sv").write_bytes(retarget_fes_z80_ce_100mhz((common_rtl / "fes_z80_ce.sv").read_bytes()))
    (dst / "coleco_machine.sv").write_bytes(
        retarget_coleco_machine_100mhz((col_rtl / "coleco_machine.sv").read_bytes())
    )
    (dst / "fes_application_gp.v").write_bytes(
        retarget_fes_application_gp_sync_reset((common_rtl / "fes_application_gp.v").read_bytes())
    )
    (dst / "coleco_application_gp.v").write_bytes(
        retarget_coleco_application_gp_sync_reset((col_rtl / "coleco_application_gp.v").read_bytes())
    )
    pc386_derive = _common.load(board_dir / "pc386/derive.py", "explore_pc386_derive_coleco")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (common_rtl / "fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    shutil.copyfile(col_rtl / "coleco_reset_rom.hex", dst / "coleco_reset_rom.hex")
    shutil.copyfile(col_rtl / "coleco_reset_rom.hex", project / "coleco_reset_rom.hex")

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_application.vh",
        common_rtl / "tv80/tv80_alu.v",
        common_rtl / "tv80/tv80_mcode.v",
        common_rtl / "tv80/tv80_reg.v",
        common_rtl / "tv80/tv80_core.v",
        common_rtl / "t80pa.v",
        common_rtl / "fes_sn76489.sv",
        common_rtl / "coleco_vdp.sv",
        board_dir / "shared-rtl/fes_de25_raw_capture.v",
        board_dir / "shared-rtl/fes_de25_hps_window_capture.v",
        SHELL_RTL / "persona_coleco_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_coleco',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1',
    ]
    for sv in (
        "tv80_alu.v",
        "tv80_mcode.v",
        "tv80_reg.v",
        "tv80_core.v",
        "t80pa.v",
        "fes_z80_ce.sv",
        "fes_sn76489.sv",
        "coleco_dpram.v",
        "coleco_video_dpram.v",
        "coleco_vdp.sv",
        "fes_application_gp.v",
        "coleco_application_gp.v",
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "coleco_machine.sv",
        "persona_coleco_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_coleco/{sv}')
    return "\n".join(qsf_lines) + "\n"
