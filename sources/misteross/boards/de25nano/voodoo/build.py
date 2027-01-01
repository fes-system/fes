"""Native FES DE25 SST-1 replay using the managed HDMI shell and FPGA LPDDR4 B."""
from pathlib import Path
import importlib.util
import subprocess

QUARTUS_NEEDS_VENDOR = "de25"
HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
COMMON = "sources/misteross/cores/fes-common/"
IA32 = (tuple(COMMON + "rtl/i386/fes_x87_" + unit + ".sv"
              for unit in ("pkg", "fast", "slow", "core", "round"))
        + tuple(BOARD + "voodoo/ia32/fes_ia32" + unit + ".sv"
                for unit in ("_pkg", "_decode", "_fetch", "_cache", "_alu", "_divide",
                             "_fdiv53", "_real53", "_float", "_cd", "",
                             "_fifo", "_link", "_host", "_ring")))
NAME = "Voodoo Graphics replay"
DIRECTORY = "voodoo"
CORE_ID = "fes.voodoo"
COMPONENT = "fes_de25_voodoo"
SDC = BOARD + "voodoo/voodoo-clocks.sdc"
BOARD_SDRAM = True
IP_FILES = ("fes_tmu_pll.ip",)
WINDOW = True
FEED_OFFSET = 0x10340
MINIMAL_SCANOUT = True
MODELS = {"default": None}
# Local copies keep reset and credit gating near their raster consumers.
ASSIGNMENTS = (("MAX_FANOUT", "64", "replay|card_reset"),
               ("MAX_FANOUT", "64", "replay|card_ready"))
FPGA_DDR_REFERENCE = True
# Reserve the HVIO reference pin for the machine PLL. Use its output for
# both the 256-bit AXI port and the calibration status reader.
FPGA_DDR_SHARED_CLOCK = True


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, HERE.parent / path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


machine = load("machine/board.py", "voodoo_machine")
memory = load("mister_shell/fpga_ddr.py", "voodoo_emif")


class Board(memory.Board):
    def compile_board(self, spec, output, scanout, hps, display, tool):
        with machine.quartus_lease():
            artifact = super().compile_board(spec, output, scanout, hps, display, tool)
            clocks = load("voodoo/guest_clocks.py", "voodoo_guest_clocks")
            clocks.collect(output, Path(tool).with_name("quartus_sta"))
        return artifact


board = Board(machine, load("ramtest/build.py", "voodoo_ramtest"))
# Keep the FPGA memory controller and its calibration port synchronous
# with the renderer. The HDMI clock and both SDRAM phases are independent.
MACHINE_HZ = 62666667
FPGA_DDR_HZ = MACHINE_HZ
PLL_IP = BOARD + "voodoo/machine_pll.ip"
PLL_PARAMETERS = {"gui_number_of_clocks": "2", "gui_output_clock_frequency0": "62.666667",
                  "gui_output_clock_frequency1": "12.287582"}
SDRAM_CLOCKS = ()
PLL_COMMENT = """// One PLL on CLOCK1_50. The 188/3 MHz machine clock and the
// 12.287582 MHz audio master clock share a 51:10 frequency ratio.
"""

CARD = ("fes_sst1_pkg.sv", "fes_sst1_fifo.sv", "fes_sst1_plane.sv", "fes_sst1_spans.sv", "fes_sst1_slice.sv", "fes_sst1_p8.sv", "fes_sst1_texture.sv",
        "fes_sst1_raster.sv", "fes_sst1.sv", "fes_sst1_de25.sv", "fes_sst1_sequencer.sv",
        "fes_sst1_cartridge.sv", "fes_sst1_dma.sv", "fes_sst1_stream.sv", "fes_sst1_scanout.sv", "fes_sst1_managed.sv")
SDRAM = ("fes_sdram.v", "fes_sdram_de25.v")
LOCAL = CARD + ("fes_sst1_sdram.sv", COMPONENT + ".sv", COMPONENT + "_hw.tcl")
SHARED = ("fes_de25_raw_capture_dyn.v", "fes_de25_hps_window_capture.v")
SOURCES = (
    {BOARD + "voodoo/" + name for name in LOCAL + ("build.py", "signoff_bases.py",
                                                   "guest_clocks.py", "guest_clocks.tcl")}
    | set(IA32)
    | {COMMON + "rtl/sdram/" + name for name in SDRAM}
    | {BOARD + "shared-rtl/" + name for name in SHARED}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh",
       BOARD + "core_pilot/signoff_bases.py", BOARD + "pcxt/signoff_bases.py"}
    | (memory.SOURCES - {memory.SHELL + memory.SDC, memory.SHELL + memory.RTL})
)


def component_files(sources):
    files = {name: sources[BOARD + "voodoo/" + name] for name in LOCAL}
    for path in IA32:
        files[Path(path).name] = sources[path]
    for name in SDRAM:
        files[name] = sources[COMMON + "rtl/sdram/" + name]
    for name in (*SHARED, "fes_de25_hps_window_control.v", "generated/fes_de25_hps_window.vh"):
        files[name] = sources[BOARD + "shared-rtl/" + name]
    for name in ("fes_core_mailbox.v", "fes_hps_ddr_guard.v"):
        files[name] = sources[COMMON + "rtl/" + name]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    return files, {}


def project_files(sources):
    return {}


def memory_port(source, ports):
    """Expose native AXI responses. Both ports use the machine clock and reset."""
    checked = ports[:3] + (("port_reset_n", "Output", 1),) + ports[4:] + (
        ("bresp", "Input", 2), ("rresp", "Input", 2), ("rlast", "Input", 1))
    body = source.decode()
    body = body[:body.index("// The board")] + (
        "// SST-1, AXI4 and AXI4-Lite share the machine clock and reset.\n"
    ) + body[body.index("module fes_mister_lpddr_board"):]
    for before, after in (
        ("    input  wire         clock50,\n", ""),
        ("    input  wire         ninit_done,\n", ""),
        ("input  wire         cal_reset_n,", "input  wire         port_reset_n,\n"
         "    output wire [1:0]   bresp, rresp,\n    output wire         rlast,"),
        ("    wire port_reset_n;\n    fes_de25_top_reset port_reset (\n"
         "        .clk(ddram_clk), .ninit_done(ninit_done), .pll_locked(1'b1), .reset_n(port_reset_n)\n    );\n", ""),
        (".clk(clock50), .reset_n(cal_reset_n)", ".clk(ddram_clk), .reset_n(port_reset_n)"),
        (".control50_clk(clock50)", ".control50_clk(ddram_clk)"),
        ("axi4lite_reset_n_reset_n(cal_reset_n)", "axi4lite_reset_n_reset_n(port_reset_n)"),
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
    # Direct LPDDR4 B reference, independent of the 62.67 MHz machine PLL.
    # 3 GHz VCO. SDRAM divide by 30, application CPU divide by 24.
    params = dict(gui_reference_clock_frequency="166.666667", gui_use_coreclk="true",
                  gui_pll_mode="Integer-N PLL", gui_operation_mode="direct", gui_number_of_clocks="3",
                  gui_use_locked="true", gui_en_adv_params="true", gui_divide_factor_n="1",
                  gui_multiply_factor="18", gui_divide_factor_c0="30", gui_divide_factor_c1="30",
                  gui_ps_units0="ps", gui_phase_shift0="0.0", gui_duty_cycle0="50.0",
                  gui_ps_units1="ps", gui_phase_shift1="583.0", gui_duty_cycle1="50.0",
                  gui_divide_factor_c2="24", gui_ps_units2="ps", gui_phase_shift2="0.0",
                  gui_duty_cycle2="50.0")
    tool = Path(quartus).resolve().parents[2] / "qsys/bin/ip-deploy"
    subprocess.run([str(tool), "--component-name=altera_iopll", "--output-name=fes_tmu_pll",
                    "--family=Agilex 5", "--part=A5EB013BB23BE4SCS", "--output-directory=" + str(project),
                    *[f"--component-parameter={k}={v}" for k, v in params.items()]], cwd=project, check=True)
    return {"fpga_ddr": memory.SYSTEM, "clock_hz": FPGA_DDR_HZ, "tmu_pll": params}


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1",
            "window_purpose": "raw-video-sst1-dma-and-ia32",
            "application_hz": 125000000, "guest_memory_offset": 0x06000000,
            "guest_memory_bytes": 32 << 20, "posting_fifo_words": 1024,
            "posting_ring_offset": 0x08000000, "posting_ring_bytes": 2 << 20,
            "posting_ring_swaps": 2, "posting_ring_start_draws": 9,
            "posting_ring_spill_cycles": (125000000 // 60) * 9 // 16,
            "posting_ring_spill_draws": 8, "operand_probe_terms": 2,
            "command_offset": 0x04000000, "command_bytes": 64 << 20, "command_burst_beats": 32,
            "render_memory": "fpga-lpddr4-b", "card_read_credits": 4,
            "depth_cache_bytes": 16 << 10, "depth_lookahead_rows": 11,
            "span_queue_entries": 16, "span_queue_usable": 15,
            "texture_memory": "board-sdram", "tmu_hz": 100000000, "tmu_cas": 3,
            "frame_format": "FV56", "frame_width": 640, "frame_height": 480,
            "replay_words": 8192, "feed_offset": FEED_OFFSET, "feed_words": 2048}
