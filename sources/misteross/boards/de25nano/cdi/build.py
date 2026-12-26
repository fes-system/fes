#!/usr/bin/env python3
"""Integrate the CD-i 490 player into the managed DE25 GHRD (see ../machine/board.py)."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
CORE = "sources/misteross/cores/fes-cdi/rtl/"
CPU = "sources/misteross/cores/fes-common/rtl/m68070/"
COMMON = "sources/misteross/cores/fes-common/"
NAME = "CD-i"
DIRECTORY = "cdi"
CORE_ID = "fes.cdi"
COMPONENT = "fes_de25_cdi_standard"
SDC = BOARD + "cdi/cdi-clocks.sdc"
MODELS = {"cdi490": None}
WINDOW = True
MINIMAL_SCANOUT = True
STEREO_AUDIO = True
# The 490's ROMs, as one image of the exact size the upload endpoint takes:
# its 512 KiB system ROM, then its FMV board's 128 KiB ROM.
FIRMWARE_BYTES = {"cdi490": 655360}
# One PLL on CLOCK1_50: the player's 30 MHz (output 0), the audio master
# (output 1), the SDRAM controller's 90 MHz (output 2, rising edges on output
# 0's) and its read-capture clock (output 3), all from one VCO.
MACHINE_HZ = 30000000
PLL_IP = BOARD + "cdi/machine_pll.ip"
PLL_PARAMETERS = {"gui_number_of_clocks": "4", "gui_output_clock_frequency0": "30.0",
                  "gui_output_clock_frequency1": "12.289156", "gui_output_clock_frequency2": "90.0",
                  "gui_output_clock_frequency3": "90.0", "gui_phase_shift2": "0.0",
                  "gui_phase_shift3": "10008.0", "gui_ps_units3": "ps"}
SDRAM_CLOCKS = (("mem_clk", 2), ("cap_clk", 3))
PLL_COMMENT = """// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no
// second one: the CD-i's 30 MHz machine clock (output 0), the 12.289 MHz audio
// master clock (output 1), the SDRAM controller's 90 MHz (output 2, inverted
// on DRAM_CLK) and its read-capture clock 10.008 ns after it (output 3).
"""
# Quartus put the sound record's CRC_BITS state on the synchronous clears of
# crc_shift and, inverted, of bit_index (LNT-30023). Their zeros go through
# the LUTs instead, as pc386's x87 product's do.
ASSIGNMENTS = (("ALLOW_SYNCH_CTRL_USAGE", "OFF", "record|crc_shift[*]"),
               ("ALLOW_SYNCH_CTRL_USAGE", "OFF", "record|bit_index[*]"))
MACHINE_FILES = ("cdi_490.sv", "cdi_core.sv", "cdi_memory.sv", "cdi_machine.sv", "cdi_mcd212.sv", "cdi_mcd212_control.sv",
                 "cdi_mcd212_picture.sv", "cdi_slave.sv", "cdi_pointer.sv", "cdi_hc05i8_host.sv", "cdi_m48t08.sv",
                 "cdi_drive.sv", "cdi_mcd221.sv", "cdi_adpcm.sv",
                 "cdi_fmv_memory.sv", "cdi_fmv_board.sv", "cdi_fmv_regs.sv", "cdi_fmv_wordq.sv", "cdi_fmv_video.sv",
                 "cdi_fmv_demux.sv", "cdi_fmv_ctrl.sv", "cdi_fmv_fifo.sv", "cdi_fmv_parse.sv", "cdi_fmv_recon.sv",
                 "cdi_fmv_idct.sv", "cdi_fmv_window.sv", "cdi_fmv_audio.sv", "cdi_fmv_mp2.sv",
                 "cdi_disc_ring.sv")
CPU_FILES = ("fes_68070.sv", "fes_68070_onchip.sv", "fes_68070_dma.sv", "fes_68070_i2c.sv",
             "fes_68070_uart.sv", "fes_68070_timer.sv", "fes_68070_cpu.sv")
SDRAM_FILES = ("fes_sdram.v", "fes_sdram_de25.v")
SHARED_FILES = ("fes_cdi_core.sv", "fes_de25_hps_window_capture.v", "fes_de25_raw_capture_dyn.v")
# The window's ports are pc386's window and arbiter (its guards with the DE25
# reset, as pc386 derives them), and the CD drive's unit and the sound's
# record in the window are pc386's.
WINDOW_FILES = ("fes_de25_hps_window.v", "fes_de25_window_arbiter.v", "fes_de25_window_unpack.v")
CD_UNIT = "sources/misteross/cores/fes-pc386/rtl/pc386_atapi_media.sv"
RECORD = "sources/misteross/cores/fes-pc386/rtl/pc386_native_pcm.sv"
LOCAL_FILES = ("fes_de25_cdi_standard.v", "fes_de25_cdi_standard_hw.tcl", "cdi-clocks.sdc",
               "machine_pll.ip", "signoff_bases.py", "build.py")
SOURCES = ({BOARD + "cdi/" + name for name in LOCAL_FILES} |
           {BOARD + "shared-rtl/" + name for name in SHARED_FILES} |
           {CORE + name for name in MACHINE_FILES} |
           {CPU + name for name in CPU_FILES} |
           {COMMON + "rtl/sdram/" + name for name in SDRAM_FILES} |
           {BOARD + "pc386/" + name for name in WINDOW_FILES} |
           {CD_UNIT, RECORD, BOARD + "pc386/derive.py", COMMON + "generated/fes_pc386_atapi_cd.vh"} |
           {BOARD + "machine/transport.py",
            BOARD + "shared-rtl/fes_de25_hps_window_control.v",
            BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
            COMMON + "rtl/fes_hps_ddr_guard.v"})


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_cdi_machine_board")


def component_files(sources):
    """The machine's own component files; the board adds the shared shell."""
    shell = board.module(sources, BOARD + "machine/transport.py", "cdi_selected_transport")
    window = board.module(sources, BOARD + "pc386/derive.py", "cdi_selected_window_guard")
    files = {name: sources[BOARD + "cdi/" + name] for name in
             ("fes_de25_cdi_standard.v", "fes_de25_cdi_standard_hw.tcl")}
    for name in SHARED_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    for name in MACHINE_FILES:
        files[name] = sources[CORE + name]
    for name in CPU_FILES:
        files[name] = sources[CPU + name]
    for name in SDRAM_FILES:
        files[name] = sources[COMMON + "rtl/sdram/" + name]
    files["fes_de25_hps_window_control.v"] = sources[BOARD + "shared-rtl/fes_de25_hps_window_control.v"]
    for name in WINDOW_FILES:
        files[name] = sources[BOARD + "pc386/" + name]
    files["pc386_atapi_media.sv"] = sources[CD_UNIT]
    files["pc386_native_pcm.sv"] = sources[RECORD]
    files["generated/fes_pc386_atapi_cd.vh"] = sources[COMMON + "generated/fes_pc386_atapi_cd.vh"]
    files["fes_hps_ddr_guard.v"], guard = window.retarget_window_guard(sources[COMMON + "rtl/fes_hps_ddr_guard.v"])
    files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"]
    files["fes_de25_computer_transport.v"], record = shell.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    return files, {"fes_de25_computer_transport.v": record, "fes_hps_ddr_guard.v": guard}


def project_files(sources):
    return {}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
