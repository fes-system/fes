#!/usr/bin/env python3
"""Actual endpoint/video RTL tests; no hardware, fake production mapping or HPS model."""
from pathlib import Path
import argparse
import subprocess
import sys
import time
from build import load

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[2]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from scripts.verilator_waivers import lint_config  # noqa: E402
DISPLAY = load(HERE.parent / "display/build.py", "scanout_sim_display")
ROOT = MISTEROSS / "build/sim/de25-scanout"


def run(case, top, rtl, bench, extra=(), shared=True, arguments=(), run_timeout=120):
    output = ROOT / case; output.mkdir(parents=True, exist_ok=True)
    reader, _ = DISPLAY.retarget_menu_ram((MISTEROSS / "boards/de25nano/shared-rtl/fes_menu_reader.v").read_bytes())
    adapted = output / "fes_menu_reader_de25.v"; adapted.write_bytes(reader)
    build_start = time.monotonic()
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3", "-Wall",
        "-Wno-PINCONNECTEMPTY", "-Wno-UNUSEDSIGNAL", "-Wno-DECLFILENAME", "--top-module", top,
        # Qualification can assert between independent domain clock edges.
        "-Wno-SYNCASYNCNET",
        "--Mdir", str(output), "-I" + str(HERE), "-CFLAGS", "-O3 -I" + str(HERE),
        *extra, *([str(adapted), str(MISTEROSS / "boards/de25nano/shared-rtl/fes_menu_video.v")] if shared else []),
        *map(str, rtl), str(HERE / bench)], check=True, timeout=180)
    build_s = time.monotonic() - build_start
    run_start = time.monotonic()
    try:
        subprocess.run([str(output / ("V" + top)), *arguments], check=True, timeout=run_timeout)
    except subprocess.TimeoutExpired:
        print(f"scanout sim {case}: build={build_s:.2f}s run=timed out after {run_timeout}s",
              file=sys.stderr, flush=True)
        raise
    run_s = time.monotonic() - run_start
    print(f"scanout sim {case}: build={build_s:.2f}s run={run_s:.2f}s", flush=True)


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--case", choices=("frame-ack", "endpoint", "early-ack", "latency", "board", "guard", "session", "min-scanout", "min-session", "raw-capture", "raw-capture-dyn", "raw-capture-dyn-rgb565", "all"), default="all")
parser.add_argument("--output-root", type=Path, default=ROOT,
                    help="private simulation build directory (default: normal ignored build/sim path)")
args = parser.parse_args()
ROOT = args.output_root.resolve()
if args.case in ("frame-ack", "all"):
    run("frame-ack", "fes_menu_video", [MISTEROSS / "cores/fes-menu/rtl/fes_menu_pattern_memory.v"],
        "frame_ack_tb.cpp", ("-GTEST_PATTERN=1'b1", "-GCOMPLETE_FRAME_ACK=1'b1"))
if args.case in ("endpoint", "all"):
    run("endpoint", "fes_de25_scanout", [HERE / "fes_de25_scanout.v"], "endpoint_tb.cpp", ("-GBUILD_ID=128'h0123456789abcdeffedcba9876543210",))
if args.case in ("early-ack", "all"):
    run("early-ack", "fes_de25_scanout", [HERE / "fes_de25_scanout.v"], "endpoint_tb.cpp",
        ("-GBUILD_ID=128'h0123456789abcdeffedcba9876543210", "-GCOMPLETE_FRAME_ACK=1'b0"), arguments=("--early-ack",))
if args.case in ("latency", "all"):
    identity = ("-GBUILD_ID=128'h0123456789abcdeffedcba9876543210",)
    run("latency-old-window", "fes_de25_scanout", [HERE / "fes_de25_scanout.v"], "endpoint_tb.cpp",
        (*identity, "-GMAX_BURST_BEATS=8'd16", "-GMAX_OUTSTANDING_BEATS=9'd256"), arguments=("--latency-old",))
    if args.case == "latency":
        run("latency-new-window", "fes_de25_scanout", [HERE / "fes_de25_scanout.v"], "endpoint_tb.cpp",
            identity, arguments=("--latency-new",))
if args.case in ("board", "all"):
    run("board", "fes_de25_scanout_board", [HERE / "fes_de25_scanout_board.v",
        HERE / "board_sim_models.v",
        HERE.parent / "display/sim_models.v", HERE.parent / "hps/fes_de25_top_reset.v"], "board_tb.cpp", shared=False)

if args.case in ("guard", "all"):
    run("guard", "fes_de25_scanout_guard", [HERE / "fes_de25_scanout_guard.v"],
        "guard_tb.cpp", ("-GTIMEOUT_CYCLES=16",), shared=False)

if args.case in ("session", "all"):
    common = MISTEROSS / "cores/fes-common"
    run("session", "fes_de25_session_display", [HERE / "fes_de25_session_display.v",
        HERE / "fes_de25_scanout.v", MISTEROSS / "boards/de25nano/shared-rtl/fes_display_plane.v",
        common / "rtl/fes_display_cdc.v", MISTEROSS / "boards/de25nano/shared-rtl/fes_menu_control.v"],
        "session_tb.cpp", ("-I" + str(common / "generated"),))

if args.case in ("min-scanout", "all"):
    run("min-scanout", "fes_de25_min_scanout", [HERE / "fes_de25_min_scanout.v"], "min_scanout_tb.cpp",
        ("-GBUILD_ID=128'h0123456789abcdeffedcba9876543210",), shared=False)

if args.case in ("min-session", "all"):
    common = MISTEROSS / "cores/fes-common"
    run("min-session", "fes_de25_min_session_display", [HERE / "fes_de25_min_session_display.v",
        HERE / "fes_de25_min_scanout.v", common / "rtl/fes_display_cdc.v",
        MISTEROSS / "boards/de25nano/shared-rtl/fes_menu_control.v"],
        "min_session_tb.cpp",
        ("-GPICTURE_LEFT=16'd160", "-GPICTURE_TOP=16'd0", "-GPICTURE_WIDTH=16'd960", "-GPICTURE_HEIGHT=16'd720",
         "-I" + str(common / "generated")), shared=False)

if args.case in ("raw-capture", "all"):
    shared = MISTEROSS / "boards/de25nano/shared-rtl"
    common = MISTEROSS / "cores/fes-common"
    wrapper = output_dir = ROOT / "raw-capture"
    output_dir.mkdir(parents=True, exist_ok=True)
    top_sv = output_dir / "raw_capture_top.sv"
    top_sv.write_text(
        "module raw_capture_top(\n"
        "    input wire clk, reset_n, hold, grant_valid, fault_clear,\n"
        "    input wire [31:0] grant_base,\n"
        "    output wire [2:0] fault_port, output wire fault_no_grant, fault_outside, window_idle,\n"
        "    input wire line_we, input wire [9:0] line_y, input wire [5:0] line_beat,\n"
        "    input wire [127:0] line_data, input wire frame_done,\n"
        "    output wire [5:0] pal_beat, input wire [127:0] pal_data,\n"
        "    input wire beacon_valid, input wire [31:0] beacon_word, input wire [63:0] clocks,\n"
        "    output wire [31:0] win_address, output wire [7:0] win_burstcount,\n"
        "    output wire win_read, win_write, output wire [127:0] win_writedata,\n"
        "    output wire [15:0] win_byteenable, input wire win_waitrequest, input wire win_writeresponsevalid\n"
        ");\n"
        "    wire p0_reset, p0_drained, p0_write, p0_waitrequest;\n"
        "    wire [27:0] p0_address; wire [7:0] p0_burstcount;\n"
        "    wire [127:0] p0_writedata; wire [15:0] p0_byteenable;\n"
        "    fes_de25_raw_capture capture(\n"
        "        .clk(clk), .reset(p0_reset), .line_we(line_we), .line_y(line_y),\n"
        "        .line_beat(line_beat), .line_data(line_data), .frame_done(frame_done),\n"
        "        .pal_beat(pal_beat), .pal_data(pal_data), .beacon_valid(beacon_valid),\n"
        "        .beacon_word(beacon_word), .clocks(clocks),\n"
        "        .avm_address(p0_address), .avm_burstcount(p0_burstcount),\n"
        "        .avm_write(p0_write), .avm_writedata(p0_writedata),\n"
        "        .avm_byteenable(p0_byteenable), .avm_waitrequest(p0_waitrequest)\n"
        "    );\n"
        "    fes_de25_hps_window_capture window(\n"
        "        .reset_n(reset_n), .hold(hold), .grant_valid(grant_valid), .grant_base(grant_base),\n"
        "        .fault_clear(fault_clear), .fault_port(fault_port), .fault_no_grant(fault_no_grant),\n"
        "        .fault_outside(fault_outside), .p0_clk(clk), .p0_reset(p0_reset), .p0_drained(p0_drained),\n"
        "        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),\n"
        "        .p0_write(p0_write), .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable),\n"
        "        .win_address(win_address), .win_burstcount(win_burstcount), .win_read(win_read),\n"
        "        .win_write(win_write), .win_writedata(win_writedata), .win_byteenable(win_byteenable),\n"
        "        .win_waitrequest(win_waitrequest), .win_writeresponsevalid(win_writeresponsevalid),\n"
        "        .window_idle(window_idle)\n"
        "    );\n"
        "endmodule\n"
    )
    run("raw-capture", "raw_capture_top", [top_sv, shared / "fes_de25_raw_capture.v",
        shared / "fes_de25_hps_window_capture.v", common / "rtl/fes_hps_ddr_guard.v"],
        "raw_capture_tb.cpp", shared=False)

if args.case in ("raw-capture-dyn", "all"):
    shared = MISTEROSS / "boards/de25nano/shared-rtl"
    common = MISTEROSS / "cores/fes-common"
    output_dir = ROOT / "raw-capture-dyn"
    output_dir.mkdir(parents=True, exist_ok=True)
    top_sv = output_dir / "raw_capture_dyn_top.sv"
    top_sv.write_text(
        "module raw_capture_dyn_top(\n"
        "    input wire clk, reset_n, hold, grant_valid, fault_clear,\n"
        "    input wire [31:0] grant_base,\n"
        "    output wire [2:0] fault_port, output wire fault_no_grant, fault_outside, window_idle,\n"
        "    input wire line_we, input wire [9:0] line_y, input wire [5:0] line_beat,\n"
        "    input wire [127:0] line_data, input wire frame_done,\n"
        "    input wire [9:0] frame_width, input wire [9:0] frame_height, input wire [5:0] frame_beats,\n"
        "    input wire [3:0] frame_meta, output wire [3:0] active_meta,\n"
        "    output wire [5:0] pal_beat, input wire [127:0] pal_data,\n"
        "    input wire beacon_valid, input wire [31:0] beacon_word, input wire [63:0] clocks,\n"
        "    output wire [31:0] win_address, output wire [7:0] win_burstcount,\n"
        "    output wire win_read, win_write, output wire [127:0] win_writedata,\n"
        "    output wire [15:0] win_byteenable, input wire win_waitrequest, input wire win_writeresponsevalid\n"
        ");\n"
        "    wire p0_reset, p0_drained, p0_write, p0_waitrequest;\n"
        "    wire [27:0] p0_address; wire [7:0] p0_burstcount;\n"
        "    wire [127:0] p0_writedata; wire [15:0] p0_byteenable;\n"
        "    fes_de25_raw_capture_dyn capture(\n"
        "        .clk(clk), .reset(p0_reset), .line_we(line_we), .line_y(line_y),\n"
        "        .line_beat(line_beat), .line_data(line_data), .frame_done(frame_done),\n"
        "        .frame_width(frame_width), .frame_height(frame_height), .frame_beats(frame_beats),\n"
        "        .frame_meta(frame_meta), .active_meta(active_meta),\n"
        "        .pal_beat(pal_beat), .pal_data(pal_data), .beacon_valid(beacon_valid),\n"
        "        .beacon_word(beacon_word), .clocks(clocks),\n"
        "        .avm_address(p0_address), .avm_burstcount(p0_burstcount),\n"
        "        .avm_write(p0_write), .avm_writedata(p0_writedata),\n"
        "        .avm_byteenable(p0_byteenable), .avm_waitrequest(p0_waitrequest)\n"
        "    );\n"
        "    fes_de25_hps_window_capture window(\n"
        "        .reset_n(reset_n), .hold(hold), .grant_valid(grant_valid), .grant_base(grant_base),\n"
        "        .fault_clear(fault_clear), .fault_port(fault_port), .fault_no_grant(fault_no_grant),\n"
        "        .fault_outside(fault_outside), .p0_clk(clk), .p0_reset(p0_reset), .p0_drained(p0_drained),\n"
        "        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),\n"
        "        .p0_write(p0_write), .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable),\n"
        "        .win_address(win_address), .win_burstcount(win_burstcount), .win_read(win_read),\n"
        "        .win_write(win_write), .win_writedata(win_writedata), .win_byteenable(win_byteenable),\n"
        "        .win_waitrequest(win_waitrequest), .win_writeresponsevalid(win_writeresponsevalid),\n"
        "        .window_idle(window_idle)\n"
        "    );\n"
        "endmodule\n"
    )
    run("raw-capture-dyn", "raw_capture_dyn_top", [top_sv, shared / "fes_de25_raw_capture_dyn.v",
        shared / "fes_de25_hps_window_capture.v", common / "rtl/fes_hps_ddr_guard.v"],
        "raw_capture_dyn_tb.cpp", shared=False)

if args.case in ("raw-capture-dyn-rgb565", "all"):
    shared = MISTEROSS / "boards/de25nano/shared-rtl"
    common = MISTEROSS / "cores/fes-common"
    output_dir = ROOT / "raw-capture-dyn-rgb565"
    output_dir.mkdir(parents=True, exist_ok=True)
    top_sv = output_dir / "raw_capture_dyn_rgb565_top.sv"
    top_sv.write_text(
        "module raw_capture_dyn_rgb565_top(\n"
        "    input wire clk, reset_n, hold, grant_valid, fault_clear,\n"
        "    input wire [31:0] grant_base,\n"
        "    output wire [2:0] fault_port, output wire fault_no_grant, fault_outside, window_idle,\n"
        "    input wire line_we, input wire [9:0] line_y, input wire [6:0] line_beat,\n"
        "    input wire [127:0] line_data, input wire frame_done,\n"
        "    input wire [9:0] frame_width, input wire [9:0] frame_height, input wire [6:0] frame_beats,\n"
        "    input wire [3:0] frame_meta, output wire [3:0] active_meta,\n"
        "    output wire [5:0] pal_beat, input wire [127:0] pal_data,\n"
        "    input wire beacon_valid, input wire [31:0] beacon_word, input wire [63:0] clocks,\n"
        "    output wire [31:0] win_address, output wire [7:0] win_burstcount,\n"
        "    output wire win_read, win_write, output wire [127:0] win_writedata,\n"
        "    output wire [15:0] win_byteenable, input wire win_waitrequest, input wire win_writeresponsevalid\n"
        ");\n"
        "    wire p0_reset, p0_drained, p0_write, p0_waitrequest;\n"
        "    wire [27:0] p0_address; wire [7:0] p0_burstcount;\n"
        "    wire [127:0] p0_writedata; wire [15:0] p0_byteenable;\n"
        "    fes_de25_raw_capture_dyn #(\n"
        "        .STRIDE_WORDS(16'd100), .PALETTE_WORDS(7'd0),\n"
        "        .LINE_BEAT_BITS(7), .FORMAT_MAGIC(32'h36355646)\n"
        "    ) capture (\n"
        "        .clk(clk), .reset(p0_reset), .line_we(line_we), .line_y(line_y),\n"
        "        .line_beat(line_beat), .line_data(line_data), .frame_done(frame_done),\n"
        "        .frame_width(frame_width), .frame_height(frame_height), .frame_beats(frame_beats),\n"
        "        .frame_meta(frame_meta), .active_meta(active_meta),\n"
        "        .pal_beat(pal_beat), .pal_data(pal_data), .beacon_valid(beacon_valid),\n"
        "        .beacon_word(beacon_word), .clocks(clocks),\n"
        "        .avm_address(p0_address), .avm_burstcount(p0_burstcount),\n"
        "        .avm_write(p0_write), .avm_writedata(p0_writedata),\n"
        "        .avm_byteenable(p0_byteenable), .avm_waitrequest(p0_waitrequest)\n"
        "    );\n"
        "    fes_de25_hps_window_capture window(\n"
        "        .reset_n(reset_n), .hold(hold), .grant_valid(grant_valid), .grant_base(grant_base),\n"
        "        .fault_clear(fault_clear), .fault_port(fault_port), .fault_no_grant(fault_no_grant),\n"
        "        .fault_outside(fault_outside), .p0_clk(clk), .p0_reset(p0_reset), .p0_drained(p0_drained),\n"
        "        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),\n"
        "        .p0_write(p0_write), .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable),\n"
        "        .win_address(win_address), .win_burstcount(win_burstcount), .win_read(win_read),\n"
        "        .win_write(win_write), .win_writedata(win_writedata), .win_byteenable(win_byteenable),\n"
        "        .win_waitrequest(win_waitrequest), .win_writeresponsevalid(win_writeresponsevalid),\n"
        "        .window_idle(window_idle)\n"
        "    );\n"
        "endmodule\n"
    )
    run("raw-capture-dyn-rgb565", "raw_capture_dyn_rgb565_top", [top_sv, shared / "fes_de25_raw_capture_dyn.v",
        shared / "fes_de25_hps_window_capture.v", common / "rtl/fes_hps_ddr_guard.v"],
        "raw_capture_dyn_rgb565_tb.cpp", shared=False)
