#!/usr/bin/env python3
"""Integrate the standard PC/XT DOS machine into the managed DE25 GHRD (see ../machine/board.py)."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
CORE = "sources/misteross/cores/fes-pcxt/"
COMMON = "sources/misteross/cores/fes-common/"
RAMTEST = "sources/misteross/cores/fes-ramtest/rtl/"
NAME = "PC/XT"
DIRECTORY = "pcxt"
CORE_ID = "fes.pcxt-dos"
COMPONENT = "fes_de25_pcxt_standard"
SDC = BOARD + "pcxt/pcxt-clocks.sdc"
MODELS = {"xt": None}
WINDOW = True
MINIMAL_SCANOUT = True
# The exact image the upload endpoint takes: the 64 KiB system ROM window
# (F0000-FFFFF), the 4 KiB CGA font, and the 4 KiB MDA font.
FIRMWARE_BYTES = {"xt": 73728}
# The DE10 machine's clocks: one 100 MHz for the CPU, motherboard and SDRAM,
# with the forwarded SDRAM clock +1.25 ns, the CAS-3 read-word handoff and
# the DQ capture clock beside it (fes_pcxt_top's memory PLL), and the audio
# master on the same PLL. The handoff is +9.25 ns, the nearest phase of this
# PLL to the DE10's +9.375 ns. The capture clock is +1.5 ns where the DE10's
# is phase 0: this board's pads return the word later. At the capture edge
# the handoff consumes, phase 0 missed setup by 1.0 ns and +4.0 ns misses
# hold by about 2.0 ns at the fast corner; +1.5 ns is predicted to leave
# about 0.4 to 0.5 ns of each (pcxt/README.md). It still samples in the same
# read window, 7.75 ns before the handoff.
MACHINE_HZ = 100000000
PLL_IP = BOARD + "pcxt/machine_pll.ip"
PLL_PARAMETERS = {"gui_number_of_clocks": "5", "gui_output_clock_frequency0": "100.0",
                  "gui_output_clock_frequency1": "12.295082", "gui_output_clock_frequency2": "100.0",
                  "gui_phase_shift2": "1250.0", "gui_output_clock_frequency3": "100.0",
                  "gui_phase_shift3": "9250.0", "gui_output_clock_frequency4": "100.0",
                  "gui_phase_shift4": "1500.0"}
SDRAM_CLOCKS = (("clk_forward", 2), ("clk_handoff", 3), ("clk_capture", 4))
PLL_COMMENT = """// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no
// second one: x 30, then /15 for the machine's 100 MHz and its three SDRAM
// phases, as the DE10 PC/XT board makes them, and /122 for the audio master
// clock (12.295082 MHz, +564 ppm, unrelated to the machine as on the DE10).
"""
# Synthesis choices in unchanged DE10/shared sources that the signoff lint
# refuses: the machine reset register (core|system|machine_reset) fans out across
# the whole PC/XT motherboard with Hercules enabled (>5400 endpoints), tripping
# Design Assistant TMC-20602 unless duplicated with MAX_FANOUT 256; the 8088 bus
# unit leaves 248 registers out of its reset branch and sdram_addon_port leaves
# sdram_a_r[10] out of its synchronous reset branch, so synthesis makes the
# reset net their clock enable alongside synchronous clears (LNT-30010). Force
# normal LUT gating on both so DE10/shared sources stay untouched.
ASSIGNMENTS = (
    ("MAX_FANOUT", "256", "core|system|machine_reset"),
    ("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "core|system|machine|cpu|cpu|u_biu_core"),
    ("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "core|system|storage|controller|sdram_a_r[10]"),
)
# PC/XT machine sources compiled as they are on the DE10 (less pcxt_system.sv,
# whose unused direct-video output is stripped in derive.strip_unused_video).
MACHINE_FILES = (
    "rtl/pcxt_isa_bridge.sv", "rtl/pcxt_isa_boundary.sv", "rtl/pcxt_isa_endpoint.sv",
    "expansions/pcxt_isa_probe.sv", "expansions/pcxt_6845.sv", "expansions/pcxt_display_card.sv",
    "expansions/pcxt_cga_card.sv", "expansions/pcxt_mda_card.sv", "expansions/pcxt_hercules_card.sv", "expansions/pcxt_fdc_card.sv",
    "rtl/pcxt_display_bus.sv", "vendor/kf8255/KF8255.sv", "vendor/kf8255/KF8255_Control_Logic.sv",
    "vendor/kf8255/KF8255_Group.sv", "vendor/kf8255/KF8255_Port.sv", "vendor/kf8255/KF8255_Port_C.sv",
    "rtl/pcxt_xtio.sv", "rtl/pcxt_xt_keyboard.sv", "rtl/pcxt_speaker.sv", "rtl/pcxt_motherboard.sv",
    "rtl/pcxt_logic_operand1_mux.sv", "vendor/mcl86/mcl86_adder.sv", "vendor/mcl86/mcl86_eu_core.sv",
    "vendor/mcl86/mcl86_biu_max.sv", "vendor/mcl86/mcl86_ucode.sv", "vendor/mcl86/i8088.sv",
    "rtl/pcxt_cpu_bus.sv", "rtl/pcxt_cpu.sv", "rtl/pcxt_memory.sv",
    "rtl/pcxt_machine.sv", "rtl/pcxt_machine_settings.sv", "rtl/pcxt_disk_loader.sv",
    "rtl/pcxt_sector_writer.sv", "rtl/pcxt_media_arbiter.sv",
    "rtl/pcxt_media_writer.sv", "rtl/pcxt_media.sv", "rtl/pcxt_boot_media_gate.sv",
    "rtl/pcxt_hid_keyboard.sv", "rtl/pcxt_xt_keyboard_bat.sv")
COMMON_FILES = (
    "vendor/kf8259/KF8259.sv", "vendor/kf8259/KF8259_Bus_Control_Logic.sv",
    "vendor/kf8259/KF8259_Control_Logic.sv", "vendor/kf8259/KF8259_In_Service.sv",
    "vendor/kf8259/KF8259_Interrupt_Request.sv", "vendor/kf8259/KF8259_Priority_Resolver.sv",
    "vendor/kf8253/KF8253.sv", "vendor/kf8253/KF8253_Control_Logic.sv", "vendor/kf8253/KF8253_Counter.sv",
    "rtl/fes_dma8237.sv")
UCODE = CORE + "vendor/mcl86/mcl86_ucode.mem"
# The vendored chips' own headers, included by name beside their sources.
HEADERS = (CORE + "vendor/kf8255/KF8255_Definitions.svh", COMMON + "vendor/kf8253/KF8253_Definitions.svh",
           COMMON + "vendor/kf8259/KF8259_Common_Package.svh")
SHARED_FILES = ("fes_pcxt_core.v", "fes_pcxt_firmware.v")
WINDOW_SHARED_FILES = ("fes_de25_hps_window_capture.v", "fes_de25_raw_capture_dyn.v", "fes_de25_pcm_capture.v")
LOCAL_FILES = ("fes_de25_pcxt_standard.v", "fes_de25_pcxt_standard_hw.tcl", "pcxt-clocks.sdc",
               "signoff_bases.py", "machine_pll.ip", "derive.py", "build.py")
SOURCES = ({BOARD + "pcxt/" + name for name in LOCAL_FILES} |
           {BOARD + "shared-rtl/" + name for name in SHARED_FILES + WINDOW_SHARED_FILES} |
           {CORE + name for name in MACHINE_FILES + ("rtl/pcxt_system.sv",)} |
           {COMMON + name for name in COMMON_FILES} |
           set(HEADERS) | {UCODE,
            COMMON + "generated/fes_pcxt_isa.vh",
            RAMTEST + "sdram_addon_port.v", RAMTEST + "sdram_cas3_capture.v",
            BOARD + "machine/sdram.py", BOARD + "machine/transport.py",
            BOARD + "shared-rtl/fes_de25_hps_window_control.v",
            BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
            COMMON + "rtl/fes_hps_ddr_guard.v"})


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_pcxt_machine_board")


def component_files(sources):
    """The machine's own component files; the board adds the shared shell."""
    derive = board.module(sources, BOARD + "pcxt/derive.py", "pcxt_selected_derive")
    sdram = board.module(sources, BOARD + "machine/sdram.py", "pcxt_selected_sdram")
    transport = board.module(sources, BOARD + "machine/transport.py", "pcxt_selected_transport")
    files, derived = {}, {}
    for name in ("fes_de25_pcxt_standard.v", "fes_de25_pcxt_standard_hw.tcl"):
        files[name] = sources[BOARD + "pcxt/" + name]
    for name in SHARED_FILES + WINDOW_SHARED_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    files["fes_de25_hps_window_control.v"] = sources[BOARD + "shared-rtl/fes_de25_hps_window_control.v"]
    files["fes_hps_ddr_guard.v"] = sources[COMMON + "rtl/fes_hps_ddr_guard.v"]
    files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"]
    for name in MACHINE_FILES:
        files[Path(name).name] = sources[CORE + name]
    for name in COMMON_FILES:
        files[Path(name).name] = sources[COMMON + name]
    files["sdram_cas3_capture.v"] = sources[RAMTEST + "sdram_cas3_capture.v"]
    for path in HEADERS:
        files[Path(path).name] = sources[path]
    files["generated/fes_pcxt_isa.vh"] = sources[COMMON + "generated/fes_pcxt_isa.vh"]
    files.update(derive.control_rom(sources[UCODE]))
    files["pcxt_system_de25.sv"], derived["pcxt_system_de25.sv"] = derive.strip_unused_video(
        sources[CORE + "rtl/pcxt_system.sv"])
    files["sdram_addon_port_de25.v"], derived["sdram_addon_port_de25.v"] = sdram.retarget_sdram(
        sources[RAMTEST + "sdram_addon_port.v"])
    files["fes_de25_computer_transport.v"], derived["fes_de25_computer_transport.v"] = transport.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    return files, derived


def project_files(sources):
    """The 8088 control ROM's byte lanes beside the project, where elaboration reads them by name."""
    derive = board.module(sources, BOARD + "pcxt/derive.py", "pcxt_selected_derive")
    return {name: data for name, data in derive.control_rom(sources[UCODE]).items() if name.endswith(".mem")}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
