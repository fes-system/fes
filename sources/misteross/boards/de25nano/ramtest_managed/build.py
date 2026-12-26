#!/usr/bin/env python3
"""Integrate a bounded SDRAM test with the managed DE25 machine shell."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
ROOT = "sources/misteross/"
COMMON = ROOT + "cores/fes-common/rtl/sdram/"
NAME = "RAM Tester"
DIRECTORY = "ramtest_managed"
CORE_ID = "fes.ramtest"
COMPONENT = "fes_de25_ramtest_standard"
SDC = BOARD + "ramtest/managed/ramtest-clocks.sdc"
MINIMAL_SCANOUT = True
SIGNOFF_POLICY = "de25-pc386-reviewed-signoff-findings-v1"
MODELS = {"sdram": None, "sdram100c2": None, "sdram100c3": None, "sdram133c3": None,
          "sweep100c2": None, "sweep100c3": None,
          "sweep112c3": None, "fixed126c3": None}
# The board SDRAM's read window, the fitted IS42VM16320G-6 (ISSI IS42/45VM16320G
# Rev. 0A, Table 11; parts.toml's de25-board entry, which
# tests/test_fes_sdram_de25.py keeps equal): access time tAC per CAS latency
# and output hold tOH, in ps.
READ_WINDOW_PS = {2: (8000, 2500), 3: (5500, 2500)}
# The chips' power-up wait at every rate: 10500 clocks of the 52.222 MHz
# machine clock (19148 ps), at least 100 us.
POWERUP_PS = 10500 * 19148
ASSIGNMENTS = ()
LOCAL = ("fes_de25_ramtest_standard.v", "fes_de25_ramtest_standard_hw.tcl",
         "scan_control.v", "hold_guard.v", "status_video.v", "sweep_control.v", "capture_step.v",
         "ramtest-clocks.sdc")
SOURCES = ({BOARD + "ramtest/managed/" + name for name in LOCAL} |
           {BOARD + "ramtest/scan.v"} |
           {COMMON + name for name in ("fes_sdram.v", "fes_sdram_de25.v", "fes_sdram_de25_sweep.v",
                                        "fes_sdram_de25_avalon.v")} |
           {BOARD + "ramtest_managed/" + name for name in ("build.py", "model_clocks.py", "signoff_bases.py")} |
           {BOARD + "machine/transport.py", ROOT + "cores/fes-ramtest/rtl/ram_font.v"})


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_ramtest_machine_board")
CLOCKS = load(HERE / "model_clocks.py", "de25_ramtest_model_clocks")


def selected(model):
    model = model or next(iter(MODELS))
    if model not in MODELS or model not in CLOCKS.MODEL_CLOCKS:
        raise ValueError("RAM Tester has no model " + str(model))
    return model


def model_clock(model=None):
    """One model's machine clock, as machine/board.py's clocks() and the parent check take it:
    its rate, PLL IP and parameters, SDRAM clocks, the board top's PLL comment and the reviewed
    parent digest (model_clocks.py)."""
    model = selected(model)
    entry = CLOCKS.MODEL_CLOCKS[model]
    capture = CLOCKS.CAPTURE_OUTPUT
    return {"model": model, "hz": entry["hz"], "mhz": entry["mhz"],
            "pll_ip": BOARD + "ramtest_managed/" + entry["pll_ip"],
            "pll_parameters": {"gui_number_of_clocks": "3", "gui_output_clock_frequency0": entry["mhz"],
                               "gui_output_clock_frequency1": entry["audio_mhz"],
                               f"gui_output_clock_frequency{capture}": entry["mhz"],
                               f"gui_phase_shift{capture}": f"{entry['capture_ps']}.0",
                               f"gui_ps_units{capture}": "ps",
                               **({"gui_en_hvio_reconf": "true"} if "sweep" in entry else {})},
            "sdram_clocks": (("cap_clk", capture),),
            "pll_reconf": "sweep" in entry,
            "pll_outputs": entry["pll_outputs"],
            "pll_comment": ("// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no\n"
                            f"// second one: the {model} model's {entry['mhz']} MHz machine clock (output 0,\n"
                            f"// inverted on DRAM_CLK), the {entry['audio_mhz']} MHz audio master clock (output 1)\n" +
                            (f"// and the SDRAM read-capture clock (output {capture}), {entry['capture_ps']} ps after the\n"
                             "// machine clock, which also clocks the PLL's reconfiguration bus; nothing moves it.\n"
                             if "fixed" in entry else
                             "// and the SDRAM read-capture clock (output {capture}), which also clocks the PLL's\n"
                             "// reconfiguration bus that the sweep moves it through.\n" if "sweep" in entry else
                             f"// and the SDRAM read-capture clock, {entry['capture_ps']} ps after the machine clock\n"
                             f"// (output {capture}).\n")),
            "parent_sha256": entry["parent_sha256"]}


def sdram_timing(model=None):
    """One model's controller parameters and the read window its SDRAM inputs are constrained to."""
    entry = CLOCKS.MODEL_CLOCKS[selected(model)]
    if "sweep" in entry:
        sweep = entry["sweep"]
        fixed = entry.get("fixed")
        if (not 2 <= sweep["phase_steps"] <= 32 or
                sweep["clock_min"] < entry["cas"] or sweep["clock_max"] - sweep["clock_min"] > 3 or
                bool(entry["capture_ps"]) != bool(fixed)):
            raise ValueError(f"RAM Tester {model}: sweep settings out of range")
        clk, steps = entry["clk_ps"], sweep["phase_steps"]
        if fixed:
            # The PHY's cell and the IP's phase must be one capture edge: the
            # stepper's phase n is n VCO periods (clk / steps) after the machine clock.
            if (not sweep["clock_min"] <= fixed["clock"] <= sweep["clock_max"] or
                    not 0 <= fixed["phase"] < steps or
                    abs(entry["capture_ps"] * steps - fixed["phase"] * clk) > steps):
                raise ValueError(f"RAM Tester {model}: fixed capture cell is not its PLL phase")
            # Where the cell samples, as sweep_control.v reports a chosen cell: ps after
            # the DRAM_CLK edge that launches the word, CAS - 0.5 clocks after the READ.
            fixed = dict(fixed, sample_ps=(fixed["clock"] * clk * 2 * steps - (2 * entry["cas"] - 1) * clk * steps +
                                           fixed["phase"] * clk * 2) // (2 * steps), step_ps=clk // steps)
        access, hold = READ_WINDOW_PS[entry["cas"]]
        return {"clk_ps": clk, "cas": entry["cas"], "read_sample_ps": None, "capture_ps": 0,
                "powerup_cycles": -(-POWERUP_PS // clk), "access_ps": access, "hold_ps": hold,
                "sweep": dict(sweep), "fixed": fixed}
    clk, cas, sample, phase = entry["clk_ps"], entry["cas"], entry["read_sample_ps"], entry["capture_ps"]
    # The sample's phase after the machine clock: the chip edge that launches the word is
    # CAS - 0.5 clocks after the controller registers the READ.
    if ((2 * cas - 1) * clk // 2 + sample) % clk != phase:
        raise ValueError(f"RAM Tester {model}: capture phase {phase} ps is not its read sample's")
    access, hold = READ_WINDOW_PS[cas]
    # The setup check's capture edge: the first capture edge after a DRAM_CLK
    # edge (the inverted machine clock) is the default; the sample is that many
    # clocks later.
    first = (phase - clk // 2) % clk or clk
    if (sample - first) % clk or sample < first:
        raise ValueError(f"RAM Tester {model}: read sample {sample} ps is not on a capture edge")
    return {"clk_ps": clk, "cas": cas, "read_sample_ps": sample, "capture_ps": phase,
            "powerup_cycles": -(-POWERUP_PS // clk), "access_ps": access, "hold_ps": hold,
            "setup_multicycle": (sample - first) // clk + 1}


def sdram_label(model=None):
    """The screen's 14-character rate and CAS latency, in whole MHz: the RAM tester font has no point."""
    entry = CLOCKS.MODEL_CLOCKS[selected(model)]
    return f"{round(entry['hz'] / 1e6):>3} MHZ CAS {entry['cas']}".ljust(14)


def sdram_header(model=None):
    timing = sdram_timing(model)
    sweep = timing.get("sweep")
    fixed = timing.get("fixed")
    return (f"// The {selected(model)} model's SDRAM timing (ramtest_managed/build.py, model_clocks.py).\n"
            f"`define FES_RAMTEST_SDRAM_CLK_PS {timing['clk_ps']}\n"
            f"`define FES_RAMTEST_SDRAM_CAS {timing['cas']}\n"
            # A sweep model has no fixed sample; its PHY ignores this.
            f"`define FES_RAMTEST_SDRAM_READ_SAMPLE_PS {timing['read_sample_ps'] or timing['clk_ps']}\n"
            f"`define FES_RAMTEST_SDRAM_CAPTURE_PS {timing['capture_ps']}\n"
            f"`define FES_RAMTEST_SDRAM_POWERUP_CYCLES {timing['powerup_cycles']}\n"
            f"`define FES_RAMTEST_SDRAM_LABEL \"{sdram_label(model)}\"\n" +
            (f"`define FES_RAMTEST_SDRAM_SWEEP 1\n"
             f"`define FES_RAMTEST_SWEEP_PHASE_STEPS {sweep['phase_steps']}\n"
             f"`define FES_RAMTEST_SWEEP_CLOCK_MIN {sweep['clock_min']}\n"
             f"`define FES_RAMTEST_SWEEP_CLOCK_MAX {sweep['clock_max']}\n" if sweep else "") +
            (f"`define FES_RAMTEST_FIXED_CLOCK {fixed['clock']}\n"
             f"`define FES_RAMTEST_FIXED_PHASE {fixed['phase']}\n"
             f"`define FES_RAMTEST_FIXED_SAMPLE_BCD 20'h{fixed['sample_ps']:05d}\n"
             f"`define FES_RAMTEST_FIXED_STEP_BCD 20'h{fixed['step_ps']:05d}\n" if fixed else "")).encode()


def sdram_constraints(model=None):
    """The model's SDRAM read constraints, which ramtest-clocks.sdc sources: the DQ input delays
    for its CAS latency and the capture registers' read window."""
    timing = sdram_timing(model)
    if timing.get("sweep"):
        return sweep_constraints(model, timing)
    return f"""# The {selected(model)} model's SDRAM read path (ramtest_managed/build.py).
# ISSI IS42/45VM16320G Rev. 0A, Table 11, the fitted -6 grade (parts.toml's
# de25-board): at CAS latency {timing['cas']}, access time tAC <= {timing['access_ps'] / 1000:.3f} ns and
# data-out hold tOH >= {timing['hold_ps'] / 1000:.3f} ns, against the DRAM_CLK edge that launches the word.
# The fixed PHY inverts the machine clock in the fabric onto DRAM_CLK.
create_generated_clock -name DRAM_CLK -source $machine_clock_source -invert [get_ports {{DRAM_CLK}}]
set_input_delay -clock DRAM_CLK -max {timing['access_ps'] / 1000:.3f} $sdram_data
set_input_delay -clock DRAM_CLK -min {timing['hold_ps'] / 1000:.3f} $sdram_data
# The capture clock (PLL output {CLOCKS.CAPTURE_OUTPUT}, {timing['capture_ps']} ps after the machine clock) samples the
# word {timing['read_sample_ps']} ps after the DRAM_CLK edge that launches it: setup is
# checked at that capture edge, the setup multicycle's {timing['setup_multicycle']}. The word of the next
# DRAM_CLK edge must not reach that same capture edge: the hold multicycle of 0
# (the default, stated so Design Assistant's TMC-20019 sees the pair) keeps the
# hold check there.
set sdram_capture_clock [get_pins {{fes_machine_pll|machine_pll|tennm_ph2_iopll|out_clk[{CLOCKS.CAPTURE_OUTPUT}]}}]
if {{[get_collection_size $sdram_capture_clock] != 1}} {{error "DE25 RAM Tester SDRAM capture clock changed"}}
set sdram_capture [get_registers "${{base}}|sdram|*phy|dq_capture\\[*\\]"]
if {{[get_collection_size $sdram_capture] != 16}} {{error "DE25 RAM Tester SDRAM capture registers changed"}}
set_multicycle_path -setup -end {timing['setup_multicycle']} -from [get_clocks DRAM_CLK] -to $sdram_capture
set_multicycle_path -hold -end 0 -from [get_clocks DRAM_CLK] -to $sdram_capture
""".encode()


def sweep_constraints(model, timing):
    """A sweep model's SDRAM read path: the read inputs are measured on the kit, not checked
    here; the capture clock's handoff into the machine clock and the sweep's result crossing
    into the pixel clock are."""
    sweep = timing["sweep"]
    cells = (sweep["clock_max"] - sweep["clock_min"] + 1) * sweep["phase_steps"]
    half = timing["clk_ps"] / 2000
    fixed = timing.get("fixed")
    how = (f"""# samples at one fixed cell, never moved: the capture clock (output {CLOCKS.CAPTURE_OUTPUT} of the
# machine PLL) is {CLOCKS.MODEL_CLOCKS[selected(model)]['capture_ps']} ps after the machine clock in the IP, and the PHY takes
# clock {fixed['clock']}, phase {fixed['phase']}: {fixed['sample_ps']} ps after the launching DRAM_CLK edge. It keeps the
# sweep models' capture path, stepper and constraints.
""" if fixed else f"""# sweeps its read sample at run time (sweep_control.v): the capture clock
# (output {CLOCKS.CAPTURE_OUTPUT} of the machine PLL) starts in phase with the machine clock and
# moves live by whole VCO periods (capture_step.v).
""")
    return f"""# The {model} model's SDRAM read path (ramtest_managed/build.py). It
{how}# DRAM_CLK leaves through the sweep PHY's DDIO output (ramtest-clocks.sdc).
set dram_clk_ddio [get_pins -compatibility_mode {{*dram_clk_ddio|clk}}]
if {{[get_collection_size $dram_clk_ddio] != 1}} {{error "DE25 RAM Tester DRAM_CLK DDIO changed"}}
create_generated_clock -name DRAM_CLK -source $dram_clk_ddio -invert [get_ports {{DRAM_CLK}}]
# The DQ pins carry the chip's real read window (ISSI IS42/45VM16320G Rev. 0A,
# Table 11, -6 grade): at CAS latency {timing['cas']}, tAC <= {timing['access_ps'] / 1000:.3f} ns and tOH >= {timing['hold_ps'] / 1000:.3f} ns.
set_input_delay -clock DRAM_CLK -max {timing['access_ps'] / 1000:.3f} $sdram_data
set_input_delay -clock DRAM_CLK -min {timing['hold_ps'] / 1000:.3f} $sdram_data
set sdram_capture_clock [get_pins {{fes_machine_pll|machine_pll|tennm_ph2_iopll|out_clk[{CLOCKS.CAPTURE_OUTPUT}]}}]
if {{[get_collection_size $sdram_capture_clock] != 1}} {{error "DE25 RAM Tester SDRAM capture clock changed"}}
set sdram_capture [get_registers "${{base}}|sdram|*phy|dq_capture\\[*\\]"]
if {{[get_collection_size $sdram_capture] != 16}} {{error "DE25 RAM Tester SDRAM capture registers changed"}}
# Exempt by the owner's decision (2026-12-19), for the RAM Tester's sweep
# models only and never for a core: the DQ pins' read timing into the capture
# registers is not checked. Where the read word can be sampled is what the
# sweep measures, on each kit, at every capture phase.
set_false_path -from $sdram_data -to $sdram_capture
# The capture registers hand the word to the machine clock (fes_sdram_de25_sweep):
# for each phase the PHY takes it at a machine-clock edge between half a clock
# and a whole clock after the capture edge. The tool sees the capture clock at
# its starting phase only, so each handoff path is held to half a clock, which
# it then meets at every phase (owner's decision, 2026-12-20: the sweep models
# only, at 100 MHz), and its hold to the latest edge, which is the next capture
# edge.
set sdram_handoff [get_registers "${{base}}|sdram|*phy|rise_q\\[*\\] ${{base}}|sdram|*phy|fall_q\\[*\\]"]
if {{[get_collection_size $sdram_handoff] != 32}} {{error "DE25 RAM Tester SDRAM handoff registers changed"}}
set_max_delay -from $sdram_capture -to $sdram_handoff {half:.3f}
set_min_delay -from $sdram_capture -to $sdram_handoff 0.000
# The capture stepper (fes_de25_capture_step) runs on the capture clock, whose
# phase against the machine clock moves at run time: the PLL's lock and the two
# requests into it, and the three levels back, each cross through a two-stage
# synchronizer whose first D pin alone is cut.
foreach sync {{lock_sync step_sync home_sync step_ack_sync home_ack_sync ready_sync}} {{
    set first [get_pins -compatibility_mode -nocase "${{base}}|capture_phase|${{sync}}\\[0\\]|d"]
    if {{[get_collection_size $first] != 1}} {{error "DE25 RAM Tester capture stepper $sync changed"}}
    set_false_path -to $first
}}
# The sweep's result: a level into a two-stage pixel-clock synchronizer whose
# first D pin alone is cut, and a {2 * cells + 61}-bit result held from that level's
# rise until reset, kept to the held-bundle bounds of ramtest-clocks.sdc.
set launch [get_registers "${{base}}|sweep_result_valid"]
set first [get_pins -compatibility_mode -nocase "${{base}}|status_video|*sweep_sync\\[0\\]|d"]
set next [get_registers "${{base}}|status_video|*sweep_sync\\[1\\]"]
if {{[get_collection_size $launch] != 1 || [get_collection_size $first] != 1 ||
    [get_collection_size $next] != 1}} {{error "DE25 RAM Tester sweep crossing changed"}}
set_false_path -from $launch -to $first
set launch [get_registers "${{base}}|sweep_result\\[*\\]"]
set captures [get_registers "${{base}}|status_video|*sweep\\[*\\]"]
if {{[get_collection_size $launch] != {2 * cells + 61} || [get_collection_size $captures] != {2 * cells + 61}}} {{
    error "DE25 RAM Tester sweep result endpoints changed"
}}
set_net_delay -max 10.000 -from $launch -to $captures
set_data_delay 10.000 -from $launch -to $captures
set_max_skew 10.000 -from $launch -to $captures
set_max_delay 10.000 -from $launch -to $captures
set_min_delay 0.000 -from $launch -to $captures
""".encode()


# A sweep model's component also carries the PLL's reconfiguration bus and lock,
# as roles of its SDRAM conduit (machine/board.py wires them to the PLL).
SWEEP_CONDUIT = """
# The sweep model's machine PLL reconfiguration bus and lock (ramtest_managed/build.py).
foreach {port role direction width} {pll_avl_address pll_address Output 9 pll_avl_read pll_read Output 1
    pll_avl_write pll_write Output 1 pll_avl_writedata pll_writedata Output 8
    pll_avl_readdata pll_readdata Input 8 pll_locked pll_locked Input 1} {
    add_interface_port sdram $port $role $direction $width
}
foreach file {fes_de25_ramtest_sweep.v fes_de25_capture_step.v fes_sdram_de25_sweep.v} {
    add_fileset_file $file VERILOG PATH $file
}
"""


def component_files(sources, model=None):
    model = selected(model)
    transport = board.module(sources, BOARD + "machine/transport.py", "ramtest_selected_transport")
    local = BOARD + "ramtest/managed/"
    files = {name: sources[local + name] for name in
             ("fes_de25_ramtest_standard.v", "fes_de25_ramtest_standard_hw.tcl")}
    for dest, source in {
        "fes_de25_managed_ram_scan.v": local + "scan_control.v",
        "fes_de25_ramtest_hold_guard.v": local + "hold_guard.v",
        "fes_de25_ramtest_video.v": local + "status_video.v",
        "fes_de25_ram_scan.v": BOARD + "ramtest/scan.v",
        "fes_sdram.v": COMMON + "fes_sdram.v",
        "fes_sdram_de25.v": COMMON + "fes_sdram_de25.v",
        "fes_sdram_de25_avalon.v": COMMON + "fes_sdram_de25_avalon.v",
        "ram_font.v": ROOT + "cores/fes-ramtest/rtl/ram_font.v",
    }.items():
        files[dest] = sources[source]
    if "sweep" in CLOCKS.MODEL_CLOCKS[model]:
        files["fes_de25_ramtest_sweep.v"] = sources[local + "sweep_control.v"]
        files["fes_de25_capture_step.v"] = sources[local + "capture_step.v"]
        files["fes_sdram_de25_sweep.v"] = sources[COMMON + "fes_sdram_de25_sweep.v"]
        files["fes_de25_ramtest_standard_hw.tcl"] += SWEEP_CONDUIT.encode()
    files["fes_de25_ramtest_sdram.vh"] = sdram_header(model)
    files["ramtest-sdram.sdc"] = sdram_constraints(model)
    files["fes_de25_computer_transport.v"], record = transport.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    return files, {"fes_de25_computer_transport.v": record}


def project_files(sources):
    return {}


def record_parameters(root, model=None):
    timing = sdram_timing(model)
    return {"sdram_clock_ps": timing["clk_ps"], "sdram_cas": timing["cas"],
            "sdram_read_sample_ps": timing["read_sample_ps"] if timing["read_sample_ps"] else "sweep", "sdram_test_base": 0,
            "sdram_test_bytes": 128 * 1024 * 1024, "untested_banks": "hps-lpddr4,fpga-lpddr4",
            "signoff_findings_review_policy": SIGNOFF_POLICY}


if __name__ == "__main__":
    board.main(sys.modules[__name__])
