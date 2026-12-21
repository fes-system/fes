"""DE25 HDMI+PR persona definition and source staging for Sega Master System (0xc003000e)."""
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

PERSONA_ID = "sms"
SPEC = {
    "hardware_id": 0xc003000e,
    "core_id": "fes.sms",
    "revision": "persona_sms_b2",
    "entity": "hdmi_pr_realcore_slot_sms",
    "capture": "de25-native",
}
SHELL_FILES = ("persona_sms_wrapper.v",)


def source_roots() -> set[str]:
    return {
        "boards/de25nano/pc386/derive.py",
        "boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v",
        "boards/de25nano/shared-rtl/fes_de25_raw_capture.v",
        "cores/fes-common/rtl/coleco_dpram.v",
        "cores/fes-common/rtl/coleco_vdp.sv",
        "cores/fes-common/rtl/coleco_video_dpram.v",
        "cores/fes-common/rtl/fes_computer_gp.v",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/rtl/fes_z80_ce.sv",
        "cores/fes-common/rtl/t80pa.v",
        "cores/fes-common/rtl/tv80",
        "cores/fes-sms/generated/fes_simple_computer.vh",
        "cores/fes-sms/rtl",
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


def retarget_sms_machine_100mhz(source: bytes) -> bytes:
    """Retarget sms_machine VDP rasters (TMS + Mode 4) to 100 MHz posedge."""
    replacements = (
        (b"        .SYSTEM_CLOCK_HZ(52_224_000)\n",
         b"        .SYSTEM_CLOCK_HZ(100_000_000)\n", 1),
        (b"    always @(negedge clk_sys) begin\n"
         b"        ce_counter <= ce_counter + 1'b1;\n"
         b"        ce_vdp <= !ce_counter[3:0];\n"
         b"    end\n",
         b"    always @(posedge clk_sys) begin\n"
         b"        ce_counter <= ce_counter + 1'b1;\n"
         b"        ce_vdp <= !ce_counter[4:0];\n"
         b"    end\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"sms_machine 100 MHz adaptation contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_fes_computer_gp_sync_reset(source: bytes) -> bytes:
    """Add synchronous PR-slot reset and HPS DDR capability bit to fes_computer_gp for PR capture."""
    replacements = (
        (b"    input  wire         clk,\n",
         b"    input  wire         clk,\n    input  wire         reset,\n", 1),
        (b"        ((ENABLE_AUDIO != 0) ?\n"
         b"         `FES_SIMPLE_COMPUTER_INTERFACE_AUDIO_PCM_S16_STEREO_48K_CAPABILITY_MASK :\n"
         b"         32'h00000000);\n",
         b"        ((ENABLE_AUDIO != 0) ?\n"
         b"         `FES_SIMPLE_COMPUTER_INTERFACE_AUDIO_PCM_S16_STEREO_48K_CAPABILITY_MASK :\n"
         b"         32'h00000000) |\n"
         b"        `FES_SIMPLE_COMPUTER_INTERFACE_MEMORY_HPS_DDR_CAPABILITY_MASK;\n", 1),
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
         b"            for (row = 0; row < 8; row = row + 1)\n"
         b"                key_rows[row] <= KEYBOARD_NEUTRAL[4:0];\n"
         b"        end else begin\n"
         b"        request_meta <= request_toggle;\n"
         b"        request_sync <= request_meta;\n", 1),
        (b"            endcase\n        end\n    end\nendmodule\n",
         b"            endcase\n        end\n        end\n    end\nendmodule\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"fes_computer_gp sync-reset contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived SMS RTL (100 MHz machine + FVI1 raw capture + M20K media RAM) into project/fes_sms/."""
    del output
    dst = project / "fes_sms"
    dst.mkdir(parents=True, exist_ok=True)
    board_dir = _common.BOARD
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
    sms_rtl = ROOT / "sources/misteross/cores/fes-sms/rtl"

    (dst / "coleco_dpram.v").write_bytes(retarget_coleco_dpram_m20k((common_rtl / "coleco_dpram.v").read_bytes()))
    (dst / "coleco_video_dpram.v").write_bytes(
        retarget_coleco_video_dpram_m20k((common_rtl / "coleco_video_dpram.v").read_bytes())
    )
    (dst / "fes_z80_ce.sv").write_bytes(retarget_fes_z80_ce_100mhz((common_rtl / "fes_z80_ce.sv").read_bytes()))
    (dst / "sms_machine.sv").write_bytes(retarget_sms_machine_100mhz((sms_rtl / "sms_machine.sv").read_bytes()))
    (dst / "fes_computer_gp.v").write_bytes(
        retarget_fes_computer_gp_sync_reset((common_rtl / "fes_computer_gp.v").read_bytes())
    )
    pc386_derive = _common.load(board_dir / "pc386/derive.py", "explore_pc386_derive_sms")
    guard_derived, _ = pc386_derive.retarget_window_guard(
        (common_rtl / "fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)

    for rel in (
        ROOT / "sources/misteross/cores/fes-sms/generated/fes_simple_computer.vh",
        common_rtl / "tv80/tv80_alu.v",
        common_rtl / "tv80/tv80_mcode.v",
        common_rtl / "tv80/tv80_reg.v",
        common_rtl / "tv80/tv80_core.v",
        common_rtl / "t80pa.v",
        common_rtl / "coleco_vdp.sv",
        sms_rtl / "sms_vdp.sv",
        sms_rtl / "sms_psg.sv",
        board_dir / "shared-rtl/fes_de25_raw_capture.v",
        board_dir / "shared-rtl/fes_de25_hps_window_capture.v",
        SHELL_RTL / "persona_sms_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_sms',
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
        "coleco_dpram.v",
        "coleco_video_dpram.v",
        "coleco_vdp.sv",
        "sms_vdp.sv",
        "sms_psg.sv",
        "fes_computer_gp.v",
        "fes_de25_raw_capture.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window_capture.v",
        "sms_machine.sv",
        "persona_sms_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_sms/{sv}')
    return "\n".join(qsf_lines) + "\n"
