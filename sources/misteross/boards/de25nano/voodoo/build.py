"""Native FES DE25 SST-1 replay using the managed HDMI shell and FPGA LPDDR4 B."""
from pathlib import Path
import importlib.util

QUARTUS_NEEDS_VENDOR = "de25"
HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
COMMON = "sources/misteross/cores/fes-common/"
NAME = "Voodoo Graphics replay"
DIRECTORY = "voodoo"
CORE_ID = "fes.voodoo"
COMPONENT = "fes_de25_voodoo"
SDC = BOARD + "voodoo/voodoo-clocks.sdc"
BOARD_SDRAM = False
WINDOW = True
MINIMAL_SCANOUT = True
MODELS = {"default": None}
ASSIGNMENTS = ()
FPGA_DDR_REFERENCE = False
# Reserve the HVIO CLOCK1_50 input for the machine PLL. Sending that pin
# into fabric as well routes the PLL reference over the core clock network.
# Use the same board pin as Dreamcast for the 50 MHz AXI4-Lite interface.
FPGA_DDR_CONTROL50 = "CLOCK0_50"


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, HERE.parent / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


machine = load("machine/board.py", "voodoo_machine")
memory = load("mister_shell/fpga_ddr.py", "voodoo_emif")
board = memory.Board(machine, load("ramtest/build.py", "voodoo_ramtest"))
FPGA_DDR_HZ = machine.MACHINE_HZ

CARD = ("fes_sst1_pkg.sv", "fes_sst1_fifo.sv", "fes_sst1_plane.sv", "fes_sst1_texture.sv",
        "fes_sst1_raster.sv", "fes_sst1.sv", "fes_sst1_de25.sv", "fes_sst1_sequencer.sv",
        "fes_sst1_cartridge.sv", "fes_sst1_scanout.sv", "fes_sst1_managed.sv")
LOCAL = CARD + (COMPONENT + ".sv", COMPONENT + "_hw.tcl")
SHARED = ("fes_de25_raw_capture_dyn.v", "fes_de25_hps_window_capture.v")
SOURCES = (
    {BOARD + "voodoo/" + name for name in LOCAL + ("build.py", "signoff_bases.py")}
    | {BOARD + "shared-rtl/" + name for name in SHARED}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh",
       BOARD + "core_pilot/signoff_bases.py", BOARD + "pcxt/signoff_bases.py"}
    | (memory.SOURCES - {memory.SHELL + memory.SDC, memory.SHELL + memory.RTL})
)


def component_files(sources):
    files = {name: sources[BOARD + "voodoo/" + name] for name in LOCAL}
    for name in (*SHARED, "fes_de25_hps_window_control.v", "generated/fes_de25_hps_window.vh"):
        files[name] = sources[BOARD + "shared-rtl/" + name]
    for name in ("fes_core_mailbox.v", "fes_hps_ddr_guard.v"):
        files[name] = sources[COMMON + "rtl/" + name]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    return files, {}


def project_files(sources):
    return {}


def memory_port(source, ports):
    """Expose native AXI responses. Reset each port in its own clock domain."""
    checked = ports[:3] + (("port_reset_n", "Output", 1),) + ports[4:] + (
        ("bresp", "Input", 2), ("rresp", "Input", 2), ("rlast", "Input", 1))
    body = source.decode()
    # The ordinary MiSTer port uses CLOCK1_50 as its machine clock.
    # Here the calibration reader needs a separate local release on CLOCK0_50.
    body = body[:body.index("// The board")] + (
        "// SST-1, AXI reset shared with the managed machine, calibration on CLOCK0_50.\n"
    ) + body[body.index("module fes_mister_lpddr_board"):]
    for before, after in (
        ("input  wire         cal_reset_n,", "input  wire         port_reset_n,\n"
         "    output wire [1:0]   bresp, rresp,\n    output wire         rlast,"),
        ("wire port_reset_n;", "wire cal_reset_n;"),
        ("fes_de25_top_reset port_reset (", "fes_de25_top_reset cal_reset ("),
        (".clk(ddram_clk), .ninit_done(ninit_done)", ".clk(clock50), .ninit_done(ninit_done)"),
        (".reset_n(port_reset_n)", ".reset_n(cal_reset_n)"),
        ("wire [31:0] cal_rdata;", "wire [31:0] cal_rdata;\n    wire [1:0] cal_rresp;"),
        ("    wire [1:0] unused_bresp, unused_rresp;\n    wire unused_rlast;\n", ""),
        ("(unused_bresp)", "(bresp)"), ("(unused_rresp)", "(rresp)"), ("(unused_rlast)", "(rlast)"),
        ("axi4lite_rresp()", "axi4lite_rresp(cal_rresp)"),
        (".rdata_calibrated(cal_rdata[0])", ".rdata_calibrated(cal_rdata[0] && cal_rresp == 2'b00)"),
    ):
        body = machine.replace_once(body, before, after)
    return body.encode(), checked


def generate_ip(project, quartus):
    board.generate_system(project, quartus)
    return {"fpga_ddr": memory.SYSTEM, "clock_hz": FPGA_DDR_HZ}


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1",
            "window_purpose": "raw-video", "render_memory": "fpga-lpddr4-b",
            "frame_format": "FV56", "frame_width": 640, "frame_height": 480,
            "replay_words": 8192}
