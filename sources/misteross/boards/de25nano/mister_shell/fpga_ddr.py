"""The core's DDRAM_* on the board's FPGA-only LPDDR4, for a port that asks for it.

A port opts in with a reviewed fes/ddram.toml in its fork. Every other port's
DDRAM_* stays in the HPS DDR window, and nothing here is in its build: not
these files, not the memory's pins, not its constraints.

With it, fes_mister_lpddr takes the place of fes_mister_ddram and of the
window engine's DDRAM port in the shell, the component gains an AXI4 conduit
(fpga_ddr), and the board top instantiates fes_mister_lpddr_board: the bank B
controller, which ../ip/lpddr4b.tcl makes, a reader of its calibration status
and the controller's reset. The conduit reaches the controller with no
interconnect, and carries the shell's machine reset to the status reader.

The HPS cannot read or write this memory, so a core whose host loads files
straight into DDRAM may not opt in.

The memory brings a second clock pin with it, its own 166.67 MHz reference.
Where that takes the core's `pll` closer to its clocks than the board's 50 MHz
(build.core_clocks), the conduit carries it to emu and the PLL runs from it.
"""
from __future__ import annotations

from pathlib import Path
import json
import re
import tomllib

BOARD = "sources/misteross/boards/de25nano/"
SHELL = BOARD + "mister_shell/"
# The port's table:
#   version = 1
#   memory = "fpga"   the board's 1 GiB of LPDDR4 on the FPGA's own pins
#   clock = N         the core PLL output that is DDRAM_CLK; the memory
#                     controller's port runs on it, so it is never retuned
TABLE = "fes/ddram.toml"
KEYS = {"version", "memory", "clock"}
RTL = "fes_mister_lpddr.v"
BOARD_RTL = "fes_mister_lpddr_board.v"
CALIBRATION_RTL = "fes_mister_lpddr_calibration.v"
SDC = "fpga-ddr.sdc"
SYSTEM = "fes_mister_emif_b"
DIRECTORY = "fes_fpga_ddr"
SOURCES = {SHELL + "fpga_ddr.py", SHELL + RTL, SHELL + BOARD_RTL, SHELL + CALIBRATION_RTL, SHELL + SDC,
           BOARD + "ip/lpddr4b.py", BOARD + "ip/lpddr4b.tcl"}
RECORD = "fpga_ddr"
# (port, conduit role, direction, width), as the shell component exports them.
CONDUIT = (("clk", "Output", 1), ("calibrated", "Input", 1), ("controller_ready", "Input", 1),
           ("cal_reset_n", "Output", 1),
           ("awvalid", "Output", 1), ("awready", "Input", 1), ("awaddr", "Output", 30), ("awlen", "Output", 8),
           ("wvalid", "Output", 1), ("wready", "Input", 1), ("wdata", "Output", 256), ("wstrb", "Output", 32),
           ("wlast", "Output", 1), ("bvalid", "Input", 1), ("bready", "Output", 1),
           ("arvalid", "Output", 1), ("arready", "Input", 1), ("araddr", "Output", 30), ("arlen", "Output", 8),
           ("rvalid", "Input", 1), ("rready", "Output", 1), ("rdata", "Input", 256))
PINS = ("CS_n", "CA", "CKE", "DQ", "DQS", "DQS_n", "DM", "CK", "CK_n", "RESET_n", "RZQ", "REFCLK_p")
# The memory's reference, a clock of the board on a pin of its own. It is on
# the conduit only when the core's `pll` runs from it: emu then has the input
# REFERENCE_PORT, and the PLL's instance takes that in place of CLK_50M.
REFERENCE_HZ = 500_000_000 / 3
REFERENCE_PIN = "LPDDR4B_REFCLK_p"
REFERENCE_CONDUIT = ("refclk", "Input", 1)
REFERENCE_PORT = "FES_FPGA_DDR_REFCLK"
EMU_PORTS = "port/sys/emu_ports.vh"


def table(tree):
    """(bytes, table) of a port's fes/ddram.toml, or None. ValueError says what is wrong with it."""
    path = Path(tree) / TABLE
    if path.is_symlink():
        raise ValueError(f"{TABLE} is a link")
    if not path.is_file():
        return None
    data = path.read_bytes()
    try:
        values = tomllib.loads(data.decode())
    except (UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise ValueError(f"{TABLE}: {error}") from error
    if set(values) != KEYS:
        raise ValueError(f"{TABLE} has the keys {', '.join(sorted(KEYS))}")
    for name in sorted(set(values) - {"memory"}):
        if isinstance(values[name], bool) or not isinstance(values[name], int):
            raise ValueError(f"{TABLE}: {name} is a whole number")
    if values["version"] != 1:
        raise ValueError(f"{TABLE}: version 1 is the only one")
    if values["memory"] != "fpga":
        raise ValueError(f'{TABLE}: memory is "fpga"; a port without this file has the HPS DDR window')
    if values["clock"] < 0:
        raise ValueError(f"{TABLE}: clock is a core PLL output index")
    return data, values


def problems(ddram, drives_ddram, pll):
    """Why a port's table does not fit its core."""
    if ddram is None:
        return []
    if not drives_ddram:
        return [f"{TABLE} asks for memory, but the core ties DDRAM_* off"]
    if pll.has_reconfig:
        return [f"{TABLE}: the core retunes the PLL that makes DDRAM_CLK, and the memory controller's clock must not stop"]
    if ddram[1]["clock"] not in {output.index for output in pll.outputs}:
        return [f"{TABLE}: the core's PLL has no output {ddram[1]['clock']}"]
    return []


def clock_hz(ddram, pll):
    return round(next(output.frequency_mhz for output in pll.outputs
                      if output.index == ddram[1]["clock"]) * 1e6)


def replace_once(text, before, after):
    if text.count(before) != 1:
        raise ValueError("FPGA DDR patch anchor changed: " + before[:100])
    return text.replace(before, after)


def between(text, first, last):
    """The one span of text from `first` through `last`."""
    if text.count(first) != 1:
        raise ValueError("FPGA DDR patch anchor changed: " + first[:100])
    start = text.index(first)
    return text[start:text.index(last, start) + len(last)]


# ------------------------------------------------------------ the component
def conduit(reference):
    """The conduit's signals, with the memory's reference when the core's `pll` runs from it."""
    return CONDUIT + ((REFERENCE_CONDUIT,) if reference else ())


def pll_on_reference(files, module):
    """The port's files with the one instance of its generated PLL on REFERENCE_PORT, an input of emu."""
    instance = re.compile(rb"(\b" + module.encode() + rb"\s+\w+\s*\([^;]*?\.\s*refclk\s*\(\s*)CLK_50M(\s*\))")
    changed = {name: (kind, instance.sub(rb"\1" + REFERENCE_PORT.encode() + rb"\2", data))
               for name, (kind, data) in files.items() if re.search(rb"\bmodule\s+emu\b", data) and instance.search(data)}
    if len(changed) != 1:
        raise ValueError("the core's pll runs from the FPGA memory's reference, so its instance must be in emu, "
                         "with .refclk(CLK_50M)")
    return {**files, **changed}


def shell_rtl(source, reference=False):
    """fes_de25_mister_shell.v with the core's DDRAM on the fpga_ddr conduit."""
    text = source.decode()
    ports = "".join(f",\n    {'input' if direction == 'Input' else 'output'} wire "
                    f"{f'[{width - 1}:0] ' if width > 1 else ''}fpga_ddr_{name}"
                    for name, direction, width in conduit(reference))
    text = replace_once(text, "    inout wire [15:0] dram_dq\n);", "    inout wire [15:0] dram_dq" + ports + "\n);")
    old = between(text, "    wire ddram_flush, ddram_flushing,", "    fes_mister_window window (\n")
    core = between(old, "        .ddram_clk(ddram_clk)", ".ddram_we(ddram_we),\n")
    axi = [name for name, _, _ in CONDUIT[4:]]
    text = text.replace(old, (
        "    wire ddram_flush, ddram_drained, window_master_idle;\n"
        "    assign fpga_ddr_clk = ddram_clk;\n"
        "    // The calibration status reader runs in machine_clk, on the machine's reset.\n"
        "    assign fpga_ddr_cal_reset_n = machine_reset_n;\n"
        "    fes_mister_lpddr ddram (\n" + core +
        "        .calibrated(fpga_ddr_calibrated), .controller_ready(fpga_ddr_controller_ready),\n"
        "        .machine_clk(machine_clk), .flush(ddram_flush), .drained(ddram_drained),\n" +
        ",\n".join(f"        .axi_{name}(fpga_ddr_{name})" for name in axi) + "\n    );\n"
        "    // The shell is drained once the window's master and the core's memory both are.\n"
        "    assign window_idle = window_master_idle && ddram_drained;\n"
        "    fes_mister_window window (\n"))
    old = between(text, "        .ddram_flush(ddram_flush), .ddram_flushing(ddram_flushing),", ".rdata(ddram_rdata),\n")
    text = text.replace(old, (
        "        .ddram_flush(ddram_flush), .ddram_flushing(1'b0),\n"
        "        .cmd_valid(1'b0), .cmd_write(1'b0), .cmd_addr(29'd0), .cmd_burst(8'd0), .cmd_pop(),\n"
        "        .wdata_valid(1'b0), .wdata(128'd0), .wdata_be(16'd0), .wdata_pop(),\n"
        "        .rdata_push(), .rdata_mask(), .rdata(),\n"))
    text = replace_once(text, "        .idle(window_idle)\n", "        .idle(window_master_idle)\n")
    if reference:
        text = replace_once(text, "        .CLK_50M(machine_clk),",
                            f"        .CLK_50M(machine_clk), .{REFERENCE_PORT}(fpga_ddr_refclk),")
    return text.encode()


def component(template, reference=False):
    """The component's _hw.tcl with fes_mister_lpddr.v and the fpga_ddr conduit."""
    template = replace_once(template, " fes_mister_ddram.v fes_mister_window.v\n",
                            f" {RTL} fes_mister_window.v\n")
    return template + ("# The core's DDRAM on the board's FPGA-only LPDDR4 (fpga_ddr.py): an AXI4\n"
                       "# manager in the core's DDRAM_CLK, wired to the controller in the board top.\n"
                       "add_interface fpga_ddr conduit end\n" +
                       "".join(f"add_interface_port fpga_ddr fpga_ddr_{name} {name} {direction} {width}\n"
                               for name, direction, width in conduit(reference)))


def component_files(files, sources, reference=False):
    """The component's files of an opted-in port, from every other port's."""
    del files["fes_mister_ddram.v"]
    files[RTL] = sources[SHELL + RTL]
    files["fes_de25_mister_shell.v"] = shell_rtl(files["fes_de25_mister_shell.v"], reference)
    files["fes_de25_mister_shell_hw.tcl"] = component(files["fes_de25_mister_shell_hw.tcl"].decode(), reference).encode()
    if reference:
        clock = "input         CLK_50M,\r\n"
        files[EMU_PORTS] = replace_once(files[EMU_PORTS].decode(), clock,
                                        clock + f"input         {REFERENCE_PORT},\r\n").encode()
    return files


# ------------------------------------------------------------ the board
def board_script(script):
    """The integration script with the conduit exported to the board top."""
    for name, inner in (("fes_scanout_fpga_ddr", "fes_scanout.fpga_ddr"),
                        ("fes_scanout_fpga_ddr", "subsys_periph.fes_scanout_fpga_ddr")):
        beside = f"set_interface_property fes_scanout_audio EXPORT_OF {inner.replace('fpga_ddr', 'audio')}\n"
        script = replace_once(script, beside, beside + f"add_interface {name} conduit end\n"
                                                       f"set_interface_property {name} EXPORT_OF {inner}\n")
    return script


def board_top(top, reference=False):
    """The board top with the memory, its pins and its calibration status reader."""
    top = replace_once(top, "//`define ENABLE_LPDDR4B", "`define ENABLE_LPDDR4B")
    wires = "".join(f"wire {f'[{width - 1}:0] ' if width > 1 else ''}fpga_ddr_{name};\n" for name, _, width in CONDUIT)
    top = replace_once(top, "qsys_top soc_inst (\n", wires + "qsys_top soc_inst (\n" + "".join(
        f".fes_scanout_fpga_ddr_{name}(fpga_ddr_{name}),\n" for name, _, _ in CONDUIT) +
        (f".fes_scanout_fpga_ddr_{REFERENCE_CONDUIT[0]}({REFERENCE_PIN}),\n" if reference else ""))
    if top.count("endmodule") != 1:
        raise ValueError("FPGA DDR patch anchor changed: endmodule")
    ports = [".clock50(CLOCK1_50)", ".ninit_done(ninit_done)", ".ddram_clk(fpga_ddr_clk)"]
    ports += [f".{name}(fpga_ddr_{name})" for name, _, _ in CONDUIT[1:]]
    ports += [f".LPDDR4B_{pin}(LPDDR4B_{pin})" for pin in PINS]
    return top.replace("endmodule", "fes_mister_lpddr_board fpga_ddr (\n  " + ",\n  ".join(ports) + "\n);\nendmodule")


def integrate(spec, sources, output, *, lpddr4b, sha, staged_sources, machine_record):
    """Add the memory to a prepared board project, and record what was added."""
    directory = Path(output) / "combined/hps"
    project = directory / "project"
    hz = spec.FPGA_DDR_HZ
    memory = project / DIRECTORY
    memory.mkdir()
    (memory / lpddr4b.SCRIPT).write_bytes(sources[BOARD + "ip/lpddr4b.tcl"])
    for name in (BOARD_RTL, CALIBRATION_RTL):
        (memory / name).write_bytes(sources[SHELL + name])
    script_path, top_path, qsf_path = (project / name for name in
                                       ("integrate-mailbox.tcl", "golden_top.v", "golden_top.qsf"))
    script_path.write_text(board_script(script_path.read_text()))
    top_path.write_text(board_top(top_path.read_text(), spec.FPGA_DDR_REFERENCE))
    qsf = qsf_path.read_text()
    if not all(re.search(rf"(?m)^\s*set_location_assignment\s+\S+\s+-to\s+LPDDR4B_{pin}(?:\[0\])?\s*$", qsf)
               for pin in PINS):
        raise ValueError("GHRD LPDDR4 bank B pin assignments are missing")
    qsf += "\n# The board's FPGA-only LPDDR4 (mister_shell/fpga_ddr.py).\n"
    for kind, name in (("QSYS_FILE", SYSTEM + ".qsys"), *(("IP_FILE", name) for name in lpddr4b.ip_files(SYSTEM)),
                       ("VERILOG_FILE", CALIBRATION_RTL), ("VERILOG_FILE", BOARD_RTL)):
        qsf += f"set_global_assignment -name {kind} {DIRECTORY}/{name}\n"
    qsf_path.write_text(qsf)

    record = {"clock_hz": hz, "source_sha256": {path.relative_to(project).as_posix(): sha(path.read_bytes())
                                                for path in sorted(memory.iterdir())}}
    path = directory / "inputs.json"
    inputs = json.loads(path.read_text())
    inputs[machine_record][RECORD] = record
    inputs[machine_record]["staged_source_sha256"] = staged_sources(project)
    inputs["scanout"]["compiled_top_sha256"] = sha(top_path.read_bytes())
    inputs["scanout"]["rendered_integration_sha256"] = sha(script_path.read_bytes())
    path.write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    path = Path(output) / "snapshot.json"
    snapshot = json.loads(path.read_text())
    snapshot[machine_record] = inputs[machine_record]
    path.write_text(json.dumps(snapshot, indent=2, sort_keys=True) + "\n")


def generate_system(project, hps, tool, lpddr4b, hz):
    """Make the memory's Platform Designer system. The board calls this inside its Quartus lease."""
    memory = project / DIRECTORY
    hps.run_logged(lpddr4b.command(tool.parents[2] / "qsys/bin/qsys-script", memory, SYSTEM, hz), memory,
                   project.parent / "fpga-ddr-integration.log")
    lpddr4b.check(memory, SYSTEM)


def verify(output, lpddr4b, sha, machine_record):
    """The memory as generated: the reviewed controller, and our sources."""
    project = Path(output) / "combined/hps/project"
    record = json.loads((project.parent / "inputs.json").read_text())[machine_record][RECORD]
    lpddr4b.check(project / DIRECTORY, SYSTEM)
    for name, digest in record["source_sha256"].items():
        if sha((project / name).read_bytes()) != digest:
            raise ValueError("LPDDR4 source changed during generation: " + name)
    return {"clock_hz": record["clock_hz"], "controller_sha256": lpddr4b.CONTROLLER_SHA256}


def reset_sdcs(project):
    """The controller's own generated reset constraints: one file, inside the controller's IP."""
    project = Path(project)
    memory = project / DIRECTORY
    files = [path.relative_to(project).as_posix() for path in sorted(memory.rglob("altera_reset_controller.sdc"))]
    controller = f"{DIRECTORY}/ip/EMIF_Qsys/"
    if len(files) != 1 or not files[0].startswith(controller):
        raise ValueError("the LPDDR4 controller's generated reset constraints differ from the one reviewed file")
    return tuple(files)


class ResetTiming:
    """The board's scanout producer, told of the controller's reset constraints.

    The producer counts every generated altera_reset_controller.sdc. The
    controller brings one more, named here as the Dreamcast's is, so the
    producer's own check and edit cover it: the file is the reviewed Quartus
    source, and the controller's instance is none of the timed ones, so it
    keeps the reset timing Quartus gave it.
    """

    def __init__(self, scanout):
        self.scanout = scanout

    def __getattr__(self, name):
        return getattr(self.scanout, name)

    def repair_generated_reset_timing(self, directory):
        return self.scanout.repair_generated_reset_timing(
            directory, extra_reset_sdcs=reset_sdcs(Path(directory) / "project"))

    def verify_generated_reset_timing(self, directory):
        return self.scanout.verify_generated_reset_timing(
            directory, extra_reset_sdcs=reset_sdcs(Path(directory) / "project"))


class Board:
    """The machine board, whose project of an opted-in port also has the memory."""

    def __init__(self, board, lpddr4b):
        self.board, self.lpddr4b, self.spec, self.hps = board, lpddr4b, None, None

    def __getattr__(self, name):
        return getattr(self.board, name)

    def prepare(self, spec, archive, output, revision=None, model=None, **options):
        sources = self.board.capture(spec, revision, model=model or next(iter(spec.MODELS)))
        result = self.board.prepare(spec, archive, output, revision, model, **options)
        integrate(spec, sources, result[0], lpddr4b=self.lpddr4b, sha=self.board.sha,
                  staged_sources=self.board.staged_sources, machine_record=self.board.RECORD)
        self.spec, self.hps = spec, result[3]
        return result

    def generate_system(self, project, tool):
        generate_system(project, self.hps, tool, self.lpddr4b, self.spec.FPGA_DDR_HZ)

    def verify_memory(self, output):
        path = Path(output) / "combined/hps/generation.json"
        generation = json.loads(path.read_text())
        return path, generation, verify(output, self.lpddr4b, self.board.sha, self.board.RECORD)

    def generate(self, spec, output, scanout, combined, hps, display, tool, version):
        self.board.generate(spec, output, ResetTiming(scanout), combined, hps, display, tool, version)
        path, generation, found = self.verify_memory(output)
        generation[RECORD] = found
        path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")

    def compile_board(self, spec, output, scanout, hps, display, tool):
        artifact = self.board.compile_board(spec, output, ResetTiming(scanout), hps, display, tool)
        _, generation, found = self.verify_memory(output)
        if generation[RECORD] != found:
            raise ValueError("the LPDDR4 controller changed after generation")
        return artifact
