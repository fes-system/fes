#!/usr/bin/env python3
"""Integrate the standard Atari 520ST into the managed DE25 GHRD (see ../machine/board.py)."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
CORE = "sources/misteross/cores/fes-atari-st/rtl/"
COMMON = "sources/misteross/cores/fes-common/"
CPU = COMMON + "rtl/m68000/"
SDRAM = "sources/misteross/cores/fes-ramtest/rtl/sdram_addon_port.v"
NAME = "Atari ST"
DIRECTORY = "atari-st"
CORE_ID = "fes.atari-st"
COMPONENT = "fes_de25_atari_st_standard"
SDC = BOARD + "atari-st/atari-st-clocks.sdc"
MODELS = {"520st": None}
WINDOW = True
MINIMAL_SCANOUT = True
# The exact TOS/EmuTOS image the upload endpoint takes.
FIRMWARE_BYTES = {"520st": 196608}
# Synthesis choices in unchanged DE10/shared sources that the signoff lint
# refuses: the machine reset register (core|machine_reset) fans out across the
# whole ST motherboard, tripping Design Assistant TMC-20602 unless duplicated
# with MAX_FANOUT 256; sdram_addon_port's sdram_a_r[10] is left out of its
# synchronous reset branch (LNT-30010), so force normal LUT gating on it.
# The 68000 keeps its data registers (multiplier, fpc, irn and others) out of the
# reset branch, and Quartus then uses the CPU reset as a clock enable there and
# as a synchronous clear elsewhere (LNT-30010 again). Cover the whole CPU: with
# only the multiplier covered the finding moved to fpc. Its decoder also got
# opcode bits on clear pins in both polarities (LNT-30023), so clears stay in LUTs.
ASSIGNMENTS = (
    ("MAX_FANOUT", "256", "core|machine_reset"),
    ("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "core|memory|controller|sdram_a_r[10]"),
    ("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "core|system|machine|cpu|cpu"),
    ("ALLOW_SYNCH_CTRL_USAGE", "OFF", "core|system|machine|cpu|cpu"),
)
# ST machine sources compiled as they are on the DE10.
MACHINE_FILES = ("st_cpu.sv", "st_mfp.sv", "st_acia.sv",
                 "st_ikbd.sv", "st_ym2149.sv", "st_ym_filter.sv", "st_ym_mixer.sv", "st_ym_mix_rom.sv",
                 "st_floppy.sv", "st_floppy_writer.sv", "st_media_writer.sv", "st_media_port.sv")
CPU_FILES = ("m68000_pkg.sv", "m68000_ucode.sv", "m68000_decode.sv", "m68000_alu.sv",
             "m68000_muldiv.sv", "m68000_bus.sv")
WINDOW_SHARED_FILES = ("fes_de25_hps_window_capture.v", "fes_de25_raw_capture_dyn.v",
                       "fes_de25_pcm_capture.v")
# The machine's own files, staged as they are.
LOCAL_RTL = ("fes_de25_atari_st_standard.v", "fes_de25_atari_st_standard_hw.tcl",
             "fes_atari_st_core.v", "fes_st_rom_sdram.v", "fes_st_med_high_capture.v")
LOCAL_FILES = LOCAL_RTL + ("atari-st-clocks.sdc", "signoff_bases.py", "derive.py", "build.py")
SOURCES = ({BOARD + "atari-st/" + name for name in LOCAL_FILES} |
           {BOARD + "shared-rtl/" + name for name in WINDOW_SHARED_FILES} |
           {CORE + name for name in MACHINE_FILES + ("st_native_low_video.sv",
                                                    "st_memory.sv", "st_system.sv", "st_machine.sv",
                                                    "st_io.sv")} |
           {CPU + name for name in CPU_FILES + ("m68000.sv",)} |
           {SDRAM, BOARD + "machine/sdram.py", BOARD + "machine/transport.py",
            BOARD + "shared-rtl/fes_de25_hps_window_control.v",
            BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
            COMMON + "rtl/fes_hps_ddr_guard.v",
            "sources/misteross/cores/fes-common/rtl/ay/zonx_ay.v"})


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_atari_st_machine_board")


def component_files(sources):
    """The machine's own component files; the board adds the shared shell."""
    derive = board.module(sources, BOARD + "atari-st/derive.py", "atari_st_selected_derive")
    sdram = board.module(sources, BOARD + "machine/sdram.py", "atari_st_selected_sdram")
    transport = board.module(sources, BOARD + "machine/transport.py", "atari_st_selected_transport")
    files, derived = {}, {}
    for name in LOCAL_RTL:
        files[name] = sources[BOARD + "atari-st/" + name]
    for name in WINDOW_SHARED_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    files["fes_de25_hps_window_control.v"] = sources[BOARD + "shared-rtl/fes_de25_hps_window_control.v"]
    files["fes_hps_ddr_guard.v"] = sources[COMMON + "rtl/fes_hps_ddr_guard.v"]
    files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"]
    for name in MACHINE_FILES:
        files[name] = sources[CORE + name]
    for name in CPU_FILES:
        files[name] = sources[CPU + name]
    files["zonx_ay.v"] = sources["sources/misteross/cores/fes-common/rtl/ay/zonx_ay.v"]
    files["st_native_low_video_de25.sv"], derived["st_native_low_video_de25.sv"] = derive.retarget_native_low_stream(
        sources[CORE + "st_native_low_video.sv"])
    files["st_system_de25.sv"], derived["st_system_de25.sv"] = derive.retarget_system(sources[CORE + "st_system.sv"])
    files["st_machine_de25.sv"], derived["st_machine_de25.sv"] = derive.retarget_machine(
        sources[CORE + "st_machine.sv"])
    files["st_io_de25.sv"], derived["st_io_de25.sv"] = derive.retarget_io(sources[CORE + "st_io.sv"])
    files["m68000_de25.sv"], derived["m68000_de25.sv"] = derive.retarget_cpu(sources[CPU + "m68000.sv"])
    files["st_memory_de25.sv"], derived["st_memory_de25.sv"] = derive.retarget_memory(sources[CORE + "st_memory.sv"])
    files["sdram_addon_port_de25.v"], derived["sdram_addon_port_de25.v"] = sdram.retarget_sdram(sources[SDRAM])
    files["fes_de25_computer_transport.v"], derived["fes_de25_computer_transport.v"] = transport.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    return files, derived


def project_files(sources):
    """The machine reads no file by name during elaboration."""
    return {}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
