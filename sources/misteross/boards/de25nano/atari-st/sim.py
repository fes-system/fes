#!/usr/bin/env python3
"""Simulate the DE25 Atari 520ST standard component on Option 2 CPU-HDMI capture.

Verifies `st_native_low_video_de25` + `fes_st_med_high_capture` video streams
(Low 416x276 PAL / 416x255 NTSC, Medium 640x200, High 640x400) and then runs
the full `fes_de25_atari_st_standard` Verilator simulation against the SDRAM
model and HPS DDR FV56 capture window.
"""
from pathlib import Path
import importlib.util
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent
ROOT = BOARD.parents[1]
SHARED = BOARD / "shared-rtl"
ST = ROOT / "cores/fes-atari-st/rtl"
COMMON = ROOT / "cores/fes-common"
CPU = COMMON / "rtl/m68000"
CPU_PARTS = ("m68000_pkg.sv", "m68000_ucode.sv", "m68000_decode.sv", "m68000_alu.sv",
             "m68000_muldiv.sv", "m68000_bus.sv")
sys.path.insert(0, str(ROOT / "scripts"))
import verilator_config  # noqa: E402
from verilator_waivers import lint_config  # noqa: E402
WAIVERS = ("WIDTH", "TIMESCALEMOD", "MULTIDRIVEN", "INITIALDLY", "ALWCOMBORDER", "UNOPTFLAT",
           "BLKANDNBLK", "CASEINCOMPLETE", "CASEOVERLAP", "PINCONNECTEMPTY", "DECLFILENAME",
           "UNUSEDSIGNAL", "UNUSEDPARAM", "SYNCASYNCNET", "IMPLICITSTATIC", "VARHIDDEN", "CASEX",
           "BLKSEQ", "MULTITOP", "PINMISSING", "UNDRIVEN", "GENUNNAMED")
MACHINE = ("st_cpu.sv", "st_mfp.sv", "st_acia.sv", "st_ikbd.sv", "st_ym2149.sv",
           "st_ym_filter.sv", "st_ym_mixer.sv", "st_ym_mix_rom.sv",
           "st_floppy.sv", "st_floppy_writer.sv", "st_media_writer.sv", "st_media_port.sv")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sources(output):
    """The compiled source set: DE10 machine files as they are, plus the DE25 derivations."""
    derive = load(HERE / "derive.py", "de25_atari_st_derive")
    shared_sdram = load(BOARD / "machine/sdram.py", "de25_atari_st_sdram")
    shared_transport = load(BOARD / "machine/transport.py", "de25_atari_st_transport")
    (output / "generated").mkdir(exist_ok=True)
    (output / "generated/fes_de25_hps_window.vh").write_bytes(
        (BOARD / "shared-rtl/generated/fes_de25_hps_window.vh").read_bytes()
    )
    sdram = output / "sdram_addon_port_de25.v"
    sdram.write_bytes(shared_sdram.retarget_sdram((ROOT / "cores/fes-ramtest/rtl/sdram_addon_port.v").read_bytes())[0])
    native = output / "st_native_low_video_de25.sv"
    native.write_bytes(derive.retarget_native_low_stream((ST / "st_native_low_video.sv").read_bytes())[0])
    memory = output / "st_memory_de25.sv"
    memory.write_bytes(derive.retarget_memory((ST / "st_memory.sv").read_bytes())[0])
    system = output / "st_system_de25.sv"
    system.write_bytes(derive.retarget_system((ST / "st_system.sv").read_bytes())[0])
    machine = output / "st_machine_de25.sv"
    machine.write_bytes(derive.retarget_machine((ST / "st_machine.sv").read_bytes())[0])
    io = output / "st_io_de25.sv"
    io.write_bytes(derive.retarget_io((ST / "st_io.sv").read_bytes())[0])
    cpu = output / "m68000_de25.sv"
    cpu.write_bytes(derive.retarget_cpu((CPU / "m68000.sv").read_bytes())[0])
    transport = output / "fes_de25_computer_transport.v"
    transport.write_bytes(shared_transport.transport((BOARD / "zx81-hps/fes_de25_computer.v").read_bytes())[0])
    return [*(CPU / name for name in CPU_PARTS), HERE / "fes_de25_atari_st_standard.v", transport, sdram, native, memory, system, machine, io, cpu,
            HERE / "fes_atari_st_core.v", HERE / "fes_st_med_high_capture.v",
            SHARED / "fes_gp_crossing.v", SHARED / "fes_firmware_upload.v",
            HERE / "fes_st_rom_sdram.v", SHARED / "fes_computer_mailbox.v",
            SHARED / "fes_menu_control.v",
            SHARED / "fes_de25_hps_window_capture.v", SHARED / "fes_de25_raw_capture_dyn.v",
            SHARED / "fes_de25_pcm_capture.v",
            BOARD / "shared-rtl/fes_de25_hps_window_control.v", COMMON / "rtl/fes_hps_ddr_guard.v",
            BOARD / "scanout/fes_de25_min_session_display.v", BOARD / "scanout/fes_de25_min_scanout.v",
            COMMON / "rtl/fes_display_cdc.v",
            ROOT / "cores/fes-common/rtl/ay/zonx_ay.v",
            *(ST / name for name in MACHINE)]


def includes(output=None):
    base = [COMMON / "generated", COMMON / "rtl", SHARED / "generated", BOARD / "zx81-hps",
            BOARD / "scanout", BOARD / "scanout/generated", BOARD / "pc386", CPU]
    return [output, *base] if output is not None else base


def run_video_streams():
    parent = ROOT / "build/sim/de25-atari-st"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="stream-", dir=parent))
    derive = load(HERE / "derive.py", "de25_atari_st_derive")
    native = output / "st_native_low_video_de25.sv"
    native.write_bytes(derive.retarget_native_low_stream((ST / "st_native_low_video.sv").read_bytes())[0])
    top_sv = output / "st_stream_capture_sim_top.sv"
    top_sv.write_text(
        "module st_stream_capture_sim_top(\n"
        "    input wire clk, reset, hold, native_vblank, native_display,\n"
        "    input wire [8:0] native_line, native_cycle,\n"
        "    input wire native_pixel_ce, native_lookup_ce,\n"
        "    input wire [7:0] sync_mode, input wire [23:0] screen_base,\n"
        "    input wire [1:0] resolution, input wire [143:0] palette,\n"
        "    output wire mh_memory_req, output wire [18:1] mh_memory_addr,\n"
        "    input wire mh_memory_ready, input wire [15:0] mh_memory_data,\n"
        "    output wire mh_active, mh_line_we, mh_frame_done,\n"
        "    output wire [9:0] mh_line_y, mh_frame_width, mh_frame_height,\n"
        "    output wire [6:0] mh_line_beat, mh_frame_beats, output wire [127:0] mh_line_data,\n"
        "    output wire low_memory_req, output wire [18:1] low_memory_addr,\n"
        "    input wire low_memory_ready, input wire [15:0] low_memory_data,\n"
        "    output wire low_stream_we, low_stream_pal, low_frame_done,\n"
        "    output wire [8:0] low_stream_x, low_stream_y, low_stream_rgb\n"
        ");\n"
        "    /* verilator lint_off PINCONNECTEMPTY */\n"
        "    fes_st_med_high_capture mh(\n"
        "        .clk(clk), .reset(reset), .hold(hold), .native_vblank(native_vblank),\n"
        "        .resolution(resolution), .screen_base(screen_base), .palette(palette),\n"
        "        .memory_req(mh_memory_req), .memory_addr(mh_memory_addr),\n"
        "        .memory_ready(mh_memory_ready), .memory_data(mh_memory_data),\n"
        "        .active(mh_active), .line_we(mh_line_we), .line_y(mh_line_y),\n"
        "        .line_beat(mh_line_beat), .line_data(mh_line_data), .frame_done(mh_frame_done),\n"
        "        .frame_width(mh_frame_width), .frame_height(mh_frame_height),\n"
        "        .frame_beats(mh_frame_beats), .frame_meta()\n"
        "    );\n"
        "    st_native_low_video low(\n"
        "        .clk_sys(clk), .reset_sys(reset), .hold(hold),\n"
        "        .native_vblank(native_vblank), .native_display(native_display),\n"
        "        .native_short_line(1'b0), .native_blank(1'b0), .native_word_loss(9'd0),\n"
        "        .native_line(native_line), .native_cycle(native_cycle),\n"
        "        .native_pixel_ce(native_pixel_ce), .native_lookup_ce(native_lookup_ce),\n"
        "        .sync_mode(sync_mode), .screen_base(screen_base),\n"
        "        .resolution(resolution), .palette(palette),\n"
        "        .memory_req(low_memory_req), .memory_addr(low_memory_addr),\n"
        "        .memory_ready(low_memory_ready), .memory_data(low_memory_data),\n"
        "        .ram_write_committed(1'b0), .ram_write_addr(18'd0),\n"
        "        .ram_write_data(16'd0), .ram_write_lanes(2'd0),\n"
        "        .stream_we(low_stream_we), .stream_x(low_stream_x), .stream_y(low_stream_y),\n"
        "        .stream_rgb(low_stream_rgb), .stream_pal(low_stream_pal), .stream_frame_done(low_frame_done),\n"
        "        .debug_frames(), .debug_skipped(), .debug_underruns()\n"
        "    );\n"
        "    /* verilator lint_on PINCONNECTEMPTY */\n"
        "endmodule\n"
    )
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "-O2",
                    "-Wall", "-Wno-DECLFILENAME", "-Wno-UNUSEDSIGNAL",
                    "--top-module", "st_stream_capture_sim_top", "--Mdir", str(output),
                    str(top_sv), str(HERE / "fes_st_med_high_capture.v"), str(native),
                    str(HERE / "stream_capture_tb.cpp")], check=True)
    subprocess.run([str(output / "Vst_stream_capture_sim_top")], cwd=output, check=True)


def run():
    diagnostic = ROOT / "build/diagnostics/fes-atari-st"
    subprocess.run([sys.executable, str(ROOT / "cores/fes-atari-st/diagnostic/firmware.py"),
                    "--out", str(diagnostic)], check=True)
    parent = ROOT / "build/sim/de25-atari-st"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="standard-", dir=parent))
    subprocess.run(["verilator", "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3",
                    *["-Wno-" + name for name in WAIVERS if verilator_config.knows("verilator", name)],
                    "--top-module", "fes_de25_atari_st_standard", "--Mdir", str(output),
                    "-GBUILD_ID=128'h00112233445566778899aabbccddeeff",
                    *["-I" + str(path) for path in includes(output)],
                    "-CFLAGS", "-O2 -std=c++17", *map(str, sources(output)),
                    str(HERE / "standard_tb.cpp")], check=True, cwd=ROOT)
    subprocess.run([str(output / "Vfes_de25_atari_st_standard"), str(diagnostic / "firmware.rom")],
                   check=True, cwd=output)


if __name__ == "__main__":
    run_video_streams()
    run()
