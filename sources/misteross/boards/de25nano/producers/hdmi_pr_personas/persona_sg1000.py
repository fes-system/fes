"""DE25 HDMI+PR persona definition and source staging for Sega SG-1000 (0xc003000c)."""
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

PERSONA_ID = "sg1000"
SPEC = {
    "hardware_id": 0xc003000c,
    "core_id": "fes.sg1000",
    "revision": "persona_sg1000_b2",
    "entity": "hdmi_pr_realcore_slot_sg1000",
}
SHELL_FILES = ("persona_sg1000_wrapper.v",)


def source_roots() -> set[str]:
    return {
        "cores/fes-common/generated/fes_application.vh",
        "cores/fes-common/rtl/coleco_dpram.v",
        "cores/fes-common/rtl/coleco_vdp.sv",
        "cores/fes-common/rtl/coleco_video_720p.v",
        "cores/fes-common/rtl/coleco_video_dpram.v",
        "cores/fes-common/rtl/fes_application_gp.v",
        "cores/fes-common/rtl/fes_sn76489.sv",
        "cores/fes-common/rtl/fes_z80_ce.sv",
        "cores/fes-common/rtl/z80",
        "cores/fes-sg1000/rtl",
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


def retarget_sg1000_machine_100mhz(source: bytes) -> bytes:
    """Retarget sg1000_machine VDP raster and SN76489 PSG divider to 100 MHz."""
    replacements = (
        (b"        .SYSTEM_CLOCK_HZ(52_224_000)\n",
         b"        .SYSTEM_CLOCK_HZ(100_000_000)\n", 1),
        (b"    reg [25:0] psg_phase;\n"
         b"    wire [26:0] psg_phase_next = {1'b0, psg_phase} + 27'd3579545;\n"
         b"    wire psg_ce = psg_phase_next >= 27'd52224000;\n"
         b"    assign psg_ce_debug = psg_ce;\n"
         b"    wire [26:0] psg_phase_wrapped = psg_phase_next - 27'd52224000;\n"
         b"    wire psg_write = ce_cpu_n && !nIORQ && !nWR &&\n"
         b"                     cpu_addr[7:6] == 2'b01 && !psg_write_seen;\n"
         b"    assign psg_write_debug = psg_write;\n"
         b"    always @(posedge clk_sys) begin\n"
         b"        if (machine_reset) begin\n"
         b"            psg_phase <= 26'd0;\n"
         b"            psg_write_seen <= 1'b0;\n"
         b"        end else begin\n"
         b"            psg_phase <= psg_ce ? psg_phase_wrapped[25:0] :\n"
         b"                                  psg_phase_next[25:0];\n",
         b"    reg [26:0] psg_phase;\n"
         b"    wire [27:0] psg_phase_next = {1'b0, psg_phase} + 28'd3579545;\n"
         b"    wire psg_ce = psg_phase_next >= 28'd100000000;\n"
         b"    assign psg_ce_debug = psg_ce;\n"
         b"    wire [27:0] psg_phase_wrapped = psg_phase_next - 28'd100000000;\n"
         b"    wire psg_write = ce_cpu_n && !nIORQ && !nWR &&\n"
         b"                     cpu_addr[7:6] == 2'b01 && !psg_write_seen;\n"
         b"    assign psg_write_debug = psg_write;\n"
         b"    always @(posedge clk_sys) begin\n"
         b"        if (machine_reset) begin\n"
         b"            psg_phase <= 27'd0;\n"
         b"            psg_write_seen <= 1'b0;\n"
         b"        end else begin\n"
         b"            psg_phase <= psg_ce ? psg_phase_wrapped[26:0] :\n"
         b"                                  psg_phase_next[26:0];\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"sg1000_machine 100 MHz adaptation contract changed near {before!r}")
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


def retarget_sg1000_application_gp_sync_reset(source: bytes) -> bytes:
    """Wire PR-slot reset through sg1000_application_gp into fes_application_gp."""
    replacements = (
        (b"    input wire clk,\n",
         b"    input wire clk,\n    input wire reset,\n", 1),
        (b"        .clk(clk), .gpo(gpo),",
         b"        .clk(clk), .reset(reset), .gpo(gpo),", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"sg1000_application_gp sync-reset contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_sources(project: Path, output: Path) -> str:
    """Stage derived Sega SG-1000 RTL (100 MHz machine + M20K VDP/media RAM) into project/fes_sg1000/."""
    del output
    dst = project / "fes_sg1000"
    dst.mkdir(parents=True, exist_ok=True)
    common_rtl = ROOT / "sources/misteross/cores/fes-common/rtl"
    sg_rtl = ROOT / "sources/misteross/cores/fes-sg1000/rtl"

    (dst / "coleco_dpram.v").write_bytes(retarget_coleco_dpram_m20k((common_rtl / "coleco_dpram.v").read_bytes()))
    (dst / "coleco_video_dpram.v").write_bytes(
        retarget_coleco_video_dpram_m20k((common_rtl / "coleco_video_dpram.v").read_bytes())
    )
    (dst / "fes_z80_ce.sv").write_bytes(retarget_fes_z80_ce_100mhz((common_rtl / "fes_z80_ce.sv").read_bytes()))
    (dst / "sg1000_machine.sv").write_bytes(
        retarget_sg1000_machine_100mhz((sg_rtl / "sg1000_machine.sv").read_bytes())
    )
    (dst / "fes_application_gp.v").write_bytes(
        retarget_fes_application_gp_sync_reset((common_rtl / "fes_application_gp.v").read_bytes())
    )
    (dst / "sg1000_application_gp.v").write_bytes(
        retarget_sg1000_application_gp_sync_reset((sg_rtl / "sg1000_application_gp.v").read_bytes())
    )

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_application.vh",
        common_rtl / "z80/fes_z80_alu.sv",
        common_rtl / "z80/fes_z80_engine.sv",
        common_rtl / "z80/fes_z80_bus.sv",
        common_rtl / "z80/fes_z80_nmos.sv",
        common_rtl / "fes_sn76489.sv",
        common_rtl / "coleco_vdp.sv",
        common_rtl / "coleco_video_720p.v",
        SHELL_RTL / "persona_sg1000_wrapper.v",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_sg1000',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
    ]
    for sv in (
        "fes_z80_alu.sv",
        "fes_z80_engine.sv",
        "fes_z80_bus.sv",
        "fes_z80_nmos.sv",
        "fes_z80_ce.sv",
        "fes_sn76489.sv",
        "coleco_dpram.v",
        "coleco_video_dpram.v",
        "coleco_vdp.sv",
        "coleco_video_720p.v",
        "fes_application_gp.v",
        "sg1000_application_gp.v",
        "sg1000_machine.sv",
        "persona_sg1000_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_sg1000/{sv}')
    return "\n".join(qsf_lines) + "\n"
