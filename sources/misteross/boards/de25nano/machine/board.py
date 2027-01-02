"""Integrate a standard machine with its own clock into the managed DE25 GHRD.

The board, reset, HDMI, allocated-display and Linux memory recipe is the
managed MENU/ZX81 one, reused through its builders. A machine's build.py
supplies its component, sources and constraints; this selects them, with the
shared machine and audio PLL, the board SDRAM pins and live PCM. It never
programs a kit. A compile here is a diagnostic candidate: package export,
timing review and runtime admission are separate gates.
"""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import types
import zipfile

HERE = Path(__file__).resolve().parent
BOARD_DIR = HERE.parent
ROOT = HERE.parents[4]
BOARD = "sources/misteross/boards/de25nano/"
COMMON = "sources/misteross/cores/fes-common/"
OFFSET = 0x10300
# The shared machine PLL on CLOCK1_50 (the Spectrum and the Atari ST): the
# machine clock and the audio master clock. A machine with clocks of its own
# names each of these in its spec: MACHINE_HZ, PLL_IP, the PLL_PARAMETERS its IP
# must keep, and the SDRAM_CLOCKS (conduit role, PLL output) it takes beside
# the SDRAM pins; and PLL_COMMENT, which says how its PLL makes them. A machine
# whose models have different clocks names none of these and gives
# model_clock(model) instead: the same five for one model (hz, pll_ip,
# pll_parameters, sdram_clocks, pll_comment), and the reviewed Qsys parent
# digest that model's clock generates (parent_sha256, in place of
# PARENT_SHA256). Every function below that reads a clock takes the model.
# A spec may also bring generated IP and sources from outside the repo (the
# MiSTer shell's ports): IP_FILES names IP the project adds beside its machine
# PLL, generate_ip(project, quartus) writes them during generation and returns
# what it records in generated-ip.json, and EXTERNAL_SHA256 maps each outside
# file to its digest, which joins the build identity.
MACHINE_HZ = 52222222
PLL_IP = BOARD + "machine/machine_pll.ip"
PLL_PARAMETERS = {"gui_number_of_clocks": "2", "gui_output_clock_frequency0": "52.222222",
                  "gui_output_clock_frequency1": "12.287582"}
CLOCK_SPEC = ("MACHINE_HZ", "PLL_IP", "PLL_PARAMETERS", "SDRAM_CLOCKS", "PLL_COMMENT")
# Where the machine's memory lives: the board SDRAM unless its spec says
# BOARD_SDRAM = False, and a window in HPS DDR when it says WINDOW = True.
ENDPOINT = "soc_inst|subsys_periph|fes_scanout|fes_scanout"
# The shared scanout, HPS and reset verifiers recognise one standard-core
# integration record, under the key the ZX81 gave it. Renaming it there moves
# the MENU and ZX81 identities, so this record keeps the key and names its core.
RECORD = "standard_zx81"
# Files every machine component stages from the board's shared sources.
SHELL_FILES = ("fes_de25_computer_transport.v", "fes_gp_crossing.v", "fes_firmware_upload.v",
               "fes_computer_mailbox.v", "fes_menu_control.v")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sha(data):
    return hashlib.sha256(data).hexdigest()


def identity():
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True)
    return {"base_revision" if dirty else "fes_revision": revision,
            "source_classification": "working-copy-diagnostic" if dirty else "committed"}


def replace_once(source, before, after):
    if source.count(before) != 1:
        raise ValueError("DE25 GHRD patch target changed: " + before[:100])
    return source.replace(before, after)


def staged_sources(project):
    """The digest of every source file staged for the machine's Qsys component."""
    local = project / "fes_mailbox"
    paths = list(local.glob("*")) + list((local / "generated").rglob("*"))
    return {path.relative_to(project).as_posix(): sha(path.read_bytes()) for path in sorted(paths)
            if path.is_file() and path.suffix in (".v", ".sv", ".vh", ".py", ".sdc", ".tcl", ".mif")}


def per_model_clocks(spec):
    """Whether the machine's models have their own clocks (model_clock)."""
    if hasattr(spec, "model_clock") and any(hasattr(spec, name) for name in CLOCK_SPEC + ("PARENT_SHA256",)):
        raise ValueError(spec.NAME + " names both a per-model and a machine-wide clock spec")
    return hasattr(spec, "model_clock")


def clocks(spec, model=None):
    """One model's clock spec (the first model's when none is named): per model, the machine's
    own for every model, complete, or the shared PLL's."""
    if per_model_clocks(spec):
        clock = spec.model_clock(model)
        return clock["hz"], clock["pll_ip"], clock["pll_parameters"], tuple(clock["sdram_clocks"])
    named = [hasattr(spec, name) for name in CLOCK_SPEC]
    if not any(named):
        return MACHINE_HZ, PLL_IP, PLL_PARAMETERS, ()
    if not all(named):
        raise ValueError(spec.NAME + " names part of a machine clock spec")
    return spec.MACHINE_HZ, spec.PLL_IP, spec.PLL_PARAMETERS, tuple(spec.SDRAM_CLOCKS)


def board_sdram(spec):
    return getattr(spec, "BOARD_SDRAM", True)


def sdram_pads(spec):
    """How the component drives DQ: split (dq_i, dq_o, dq_oe; the top owns the
    tri-state) or bidir (one inout the component drives itself: a MiSTer
    core's SDRAM_DQ, whose output enable is the core's own)."""
    pads = getattr(spec, "SDRAM_PADS", "split")
    if pads not in ("split", "bidir") or (pads == "bidir" and not board_sdram(spec)):
        raise ValueError(spec.NAME + " names an unknown SDRAM pad scheme")
    return pads


def has_window(spec, model=None):
    if hasattr(spec, "has_window"):
        return bool(spec.has_window(model))
    return bool(getattr(spec, "WINDOW", False))


def window_on_appcore_mmio(spec):
    return bool(getattr(spec, "WINDOW_ON_APPCORE_MMIO", False))


def build_id_rom(spec):
    """scripts/build_id_rom.py for a machine that keeps its build ID out of the fit
    (BUILD_ID_ROM), or None for one whose logic holds it."""
    if not getattr(spec, "BUILD_ID_ROM", False):
        return None
    root = str(ROOT / "sources/misteross")
    if root not in sys.path:
        sys.path.insert(0, root)
    from scripts import build_id_rom as rom
    return rom


# A BUILD_ID_ROM machine reads its ID from two memories: the machine's in
# machine_clk and the scanout's in clk_sys.
BUILD_ID_ROMS = 2


def build_id_rom_scanout(source):
    """The shared scanout reading its build ID from a memory in place of its parameter.

    The memory registers its address, so its word is on the bus in the clock
    the scanout's own read data register would have held it."""
    text = source.decode()
    arms = re.findall(r"`FES_DE25_SCANOUT_BUILD_ID(\d)_OFFSET: +readdata <= BUILD_ID\[(\d+):(\d+)\];", text)
    if text.count("BUILD_ID[") != 4 or arms != [(str(n), str(32 * n + 31), str(32 * n)) for n in range(4)]:
        raise ValueError("DE25 scanout build identity readback changed")
    text = re.sub(r"(?<!avm_)\breaddata <= ", "register_readdata <= ", text)
    text = re.sub(r"BUILD_ID\[\d+:\d+\]", "32'd0", text)
    text = replace_once(text, "output reg  [31:0]  readdata = 32'd0,", "output wire [31:0]  readdata,")
    return replace_once(text, "\n);\n", """
);
    reg [31:0] register_readdata = 32'd0;
    reg build_id_read = 1'b0;
    wire [31:0] build_id_word;
    wire [31:0] build_id_offset = {25'd0, address} - `FES_DE25_SCANOUT_BUILD_ID0_OFFSET;
    fes_build_id_rom #(.DEVICE_FAMILY("Agilex 5")) build_id_rom (
        .clk(clk_sys), .word(build_id_offset[3:2]), .data(build_id_word));
    always @(posedge clk_sys) build_id_read <= build_id_offset < 32'd16 && address[1:0] == 2'd0;
    assign readdata = build_id_read ? build_id_word : register_readdata;
""").encode()


def has_coherent_arena(spec):
    return bool(getattr(spec, "COHERENT_ARENA", False))


def appcore_mmio_component(spec):
    return getattr(spec, "APPCORE_MMIO_COMPONENT", "fes_appcore_mmio_page")


def coherent_arena_files(spec):
    if appcore_mmio_component(spec) != "fes_appcore_mmio_page":
        return tuple(
            name for name in COHERENT_ARENA_FILES
            if name not in (
                "fes_appcore_mmio_page.v",
                "fes_appcore_mmio_avalon.v",
                "fes_appcore_mmio_page_hw.tcl",
            )
        )
    return COHERENT_ARENA_FILES


COHERENT_ARENA_FILES = (
    "fes_de25_coherent_arena_control.v",
    "fes_de25_coherent_arena.v",
    "fes_de25_coherent_arena_hw.tcl",
    "fes_appcore_mmio_page.v",
    "fes_appcore_mmio_avalon.v",
    "fes_appcore_mmio_page_hw.tcl",
    "generated/fes_de25_coherent_arena.vh",
)
COHERENT_ARENA_CONTROL_OFFSET = 0x10800
COHERENT_ARENA_MMIO_OFFSET = 0x20000


def stereo_audio(spec):
    return bool(getattr(spec, "STEREO_AUDIO", False))


def sdc_path(spec, model=None):
    if hasattr(spec, "sdc"):
        return spec.sdc(model)
    return spec.SDC


def selected_scanout(source):
    scanout = types.ModuleType("machine_selected_scanout")
    scanout.__file__ = str(BOARD_DIR / "scanout/build.py")
    exec(compile(source, scanout.__file__, "exec"), scanout.__dict__)
    return scanout


def module(sources, path, name):
    """A captured Python source as a module, so a committed build runs its own bytes."""
    result = types.ModuleType(name)
    result.__file__ = str(ROOT / path)
    exec(compile(sources[path], result.__file__, "exec"), result.__dict__)
    return result


def capture(spec, revision=None, *, model=None):
    """The managed scanout closure plus the complete machine, media and audio closure."""
    def read(path):
        return (ROOT / path).read_bytes() if revision is None else subprocess.check_output(
            ["git", "show", revision + ":" + path], cwd=ROOT)
    is_window = has_window(spec, model)
    sources = selected_scanout(read(BOARD + "scanout/build.py")).capture(revision, minimal_scanout=True)
    paths = set(spec.sources(model) if hasattr(spec, "sources") else spec.SOURCES)
    paths |= {BOARD + "shared-rtl/" + name for name in SHELL_FILES}
    paths.add(BOARD + "shared-rtl/fes_de25_machine_audio.v")
    paths |= {BOARD + "machine/board.py", clocks(spec, model)[1], sdc_path(spec, model),
              BOARD + "shared-rtl/generated/fes_firmware_upload.vh",
              BOARD + "shared-rtl/generated/fes_de25_computer.vh",
              COMMON + "rtl/fes_display_cdc.v"}
    if is_window:
        paths |= {BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
                  BOARD + "shared-rtl/fes_de25_hps_window_control.v",
                  COMMON + "rtl/fes_hps_ddr_guard.v"}
    if has_coherent_arena(spec):
        paths |= {BOARD + "shared-rtl/" + name for name in coherent_arena_files(spec)}
    if rom := build_id_rom(spec):
        paths |= {"sources/misteross/" + rom.RTL, "sources/misteross/scripts/build_id_rom.py"}
    paths |= {COMMON + "rtl/" + name for name in ("fes_audio_output.v", "fes_audio_i2s.v")}
    paths |= {COMMON + "generated/" + name for name in
              ("fes_computer.vh", "fes_application.vh", "fes_display_plane.vh")}
    paths |= {BOARD + "scanout/" + name for name in (
        "fes_de25_min_session_display.v", "fes_de25_min_scanout.v", "generated/fes_de25_scanout.vh")}
    for path in sorted(paths):
        sources.setdefault(path, read(path))
    return sources


def component_files(spec, sources, *, model=None):
    """Every file of the Qsys component, and the record of each derivation."""
    display = module(sources, BOARD + "display/build.py", "machine_selected_display")
    if per_model_clocks(spec):
        files, derived = spec.component_files(sources, model)
    else:
        files, derived = spec.component_files(sources)
    for name in SHELL_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    files["fes_display_cdc.v"] = sources[COMMON + "rtl/fes_display_cdc.v"]
    for name in ("fes_computer.vh", "fes_application.vh", "fes_display_plane.vh"):
        files["generated/" + name] = sources[COMMON + "generated/" + name]
    files["generated/fes_firmware_upload.vh"] = sources[BOARD + "shared-rtl/generated/fes_firmware_upload.vh"]
    files["generated/fes_de25_computer.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_computer.vh"]
    for name in ("fes_de25_min_session_display.v", "fes_de25_min_scanout.v", "generated/fes_de25_scanout.vh"):
        files[name] = sources[BOARD + "scanout/" + name]
    if rom := build_id_rom(spec):
        name = "fes_de25_min_scanout.v"
        files[Path(rom.RTL).name] = sources["sources/misteross/" + rom.RTL]
        files[name] = build_id_rom_scanout(files[name])
        derived[name] = {"upstream_sha256": sha(sources[BOARD + "scanout/" + name]), "sha256": sha(files[name])}
    if has_coherent_arena(spec):
        for name in coherent_arena_files(spec):
            files[name] = sources[BOARD + "shared-rtl/" + name]
    return files, derived, display


def machine_pll(spec, display, data, model=None):
    """The machine's PLL: output 0 the machine clock, output 1 the audio master."""
    parameters = display.pll_parameters(data)
    expected = {"gui_reference_clock_frequency": "50.0", "gui_use_locked": "true",
                "system_info_device_component": "A5EB013BB23BE4SCS", **clocks(spec, model)[2]}
    if any(parameters.get(key) != value for key, value in expected.items()):
        raise ValueError("machine PLL contract changed")
    return parameters


TOP_BEFORE = "qsys_top soc_inst ("
TOP_WIRES = """wire [15:0] standard_audio_sample;
wire standard_exec_reset;
wire machine_clk, machine_audio_clk, machine_pll_locked;
"""
TOP_SDRAM_WIRES = """wire [15:0] fes_dram_dq_o;
wire [1:0] fes_dram_dqm;
wire fes_dram_dq_oe;
"""
SHARED_PLL_COMMENT = """// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no
// second one: x 188/15, then /12 for the machine's 52.224 MHz and /51 for the
// 12.288 MHz audio master clock, both -34 ppm and in the DE10 cores' ratio.
"""
TOP_PLL = SHARED_PLL_COMMENT + """machine_pll fes_machine_pll (
  .refclk(CLOCK1_50), .rst(!top_reset_n), .outclk_0(machine_clk), .outclk_1(machine_audio_clk),
  .locked(machine_pll_locked)
);
fes_de25_machine_audio fes_audio_inst (
  .source_clk(machine_clk), .audio_clk(machine_audio_clk), .locked(machine_pll_locked),
  .hold(standard_exec_reset), .fault(scanout_clock_fault),
  .left_sample(standard_audio_sample), .right_sample(standard_audio_sample),
  .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
  .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
);
"""
TOP_SDRAM_PADS = """assign DRAM_DQ = fes_dram_dq_oe ? fes_dram_dq_o : 16'bz;
assign {DRAM_UDQM, DRAM_LDQM} = fes_dram_dqm;
"""
TOP_SOC = """qsys_top soc_inst (
.fes_scanout_audio_sample(standard_audio_sample), .fes_scanout_audio_reset(standard_exec_reset),
.fes_scanout_machine_clk_clk(machine_clk),"""
TOP_SDRAM_PORTS = """
.fes_scanout_sdram_clk(DRAM_CLK), .fes_scanout_sdram_cke(DRAM_CKE),
.fes_scanout_sdram_addr(DRAM_ADDR), .fes_scanout_sdram_ba(DRAM_BA),
.fes_scanout_sdram_cs_n(DRAM_CS_n), .fes_scanout_sdram_dqm(fes_dram_dqm),
.fes_scanout_sdram_ras_n(DRAM_RAS_n), .fes_scanout_sdram_cas_n(DRAM_CAS_n),
.fes_scanout_sdram_we_n(DRAM_WE_n), .fes_scanout_sdram_dq_i(DRAM_DQ),
.fes_scanout_sdram_dq_o(fes_dram_dq_o), .fes_scanout_sdram_dq_oe(fes_dram_dq_oe),"""
TOP_SDRAM_SPLIT_DQ = """.fes_scanout_sdram_we_n(DRAM_WE_n), .fes_scanout_sdram_dq_i(DRAM_DQ),
.fes_scanout_sdram_dq_o(fes_dram_dq_o), .fes_scanout_sdram_dq_oe(fes_dram_dq_oe),"""
TOP_SDRAM_BIDIR_DQ = """.fes_scanout_sdram_we_n(DRAM_WE_n), .fes_scanout_sdram_dq(DRAM_DQ),"""
TOP_AFTER = TOP_WIRES + TOP_SDRAM_WIRES + TOP_PLL + TOP_SDRAM_PADS + TOP_SOC + TOP_SDRAM_PORTS


def top_after(spec, model=None):
    """The board top's machine PLL, audio and, for a machine with board SDRAM, its pads.

    The shared PLL's top is TOP_AFTER exactly. A machine's own PLL replaces
    its comment, and its SDRAM clocks leave further PLL outputs for the
    component's SDRAM conduit. A machine without board SDRAM has neither
    the pads nor the conduit.
    """
    sdram, own = board_sdram(spec), hasattr(spec, "MACHINE_HZ") or per_model_clocks(spec)
    sdram_clocks = clocks(spec, model)[3]
    if sdram and not own and not stereo_audio(spec):
        return TOP_AFTER
    top = (TOP_WIRES + (TOP_SDRAM_WIRES if sdram else "") + TOP_PLL + (TOP_SDRAM_PADS if sdram else "") +
           TOP_SOC + (TOP_SDRAM_PORTS if sdram else ""))
    if stereo_audio(spec):
        top = replace_once(top, "wire [15:0] standard_audio_sample;\n",
                           "wire [15:0] standard_audio_left, standard_audio_right;\n")
        top = replace_once(top, ".left_sample(standard_audio_sample), .right_sample(standard_audio_sample),",
                           ".left_sample(standard_audio_left), .right_sample(standard_audio_right),")
        top = replace_once(top, ".fes_scanout_audio_sample(standard_audio_sample), .fes_scanout_audio_reset(standard_exec_reset),",
                           ".fes_scanout_audio_left(standard_audio_left), .fes_scanout_audio_right(standard_audio_right),\n"
                           ".fes_scanout_audio_reset(standard_exec_reset),")
    if sdram and sdram_pads(spec) == "bidir":
        # The component drives DRAM_DQ through its own inout; only the masks
        # keep a top-level wire.
        top = replace_once(top, TOP_SDRAM_WIRES, "wire [1:0] fes_dram_dqm;\n")
        top = replace_once(top, TOP_SDRAM_PADS, "assign {DRAM_UDQM, DRAM_LDQM} = fes_dram_dqm;\n")
        top = replace_once(top, TOP_SDRAM_SPLIT_DQ, TOP_SDRAM_BIDIR_DQ)
    if own:
        top = replace_once(top, SHARED_PLL_COMMENT,
                           spec.model_clock(model)["pll_comment"] if per_model_clocks(spec) else spec.PLL_COMMENT)
    if getattr(spec, "MACHINE_CLOCK_PIN", None):
        # The machine clock is the board oscillator itself, as a core clock;
        # the PLL keeps only the audio master. A MiSTer core's own IOPLL
        # takes its reference from that core clock: an IOPLL in this pin's
        # HVIO bank cannot feed another through the core clock network.
        if spec.MACHINE_CLOCK_PIN != "CLOCK1_50":
            raise ValueError(spec.NAME + " names a machine clock pin other than CLOCK1_50")
        top = replace_once(top, ".outclk_0(machine_clk),", ".outclk_0(),")
        top = replace_once(top, "wire machine_clk, machine_audio_clk, machine_pll_locked;\n",
                           "wire machine_clk, machine_audio_clk, machine_pll_locked;\n"
                           "assign machine_clk = CLOCK1_50;\n")
    if sdram_clocks:
        if not sdram:
            raise ValueError(spec.NAME + " names SDRAM clocks without board SDRAM")
        names = ", ".join("machine_sdram_" + role for role, _ in sdram_clocks)
        top = replace_once(top, "wire machine_clk, machine_audio_clk, machine_pll_locked;\n",
                           "wire machine_clk, machine_audio_clk, machine_pll_locked;\nwire " + names + ";\n")
        outputs = " ".join(f".outclk_{output}(machine_sdram_{role})," for role, output in sdram_clocks)
        top = replace_once(top, ".outclk_1(machine_audio_clk),\n",
                           ".outclk_1(machine_audio_clk),\n  " + outputs + "\n")
        top += "\n" + " ".join(f".fes_scanout_sdram_{role}(machine_sdram_{role}),"
                               for role, _ in sdram_clocks)
    if per_model_clocks(spec) and spec.model_clock(model).get("pll_reconf"):
        # A RAM Tester sweep model moves its capture clock, the machine PLL's
        # output 2, live through the PLL's HVIO reconfiguration bus
        # (fes_de25_capture_step), which runs on that capture clock. The
        # model's pll_outputs wire the bus and its clock beside the audio
        # (scanout/audio_reference.py reviews them); the bus and the PLL's lock
        # go to the component's SDRAM conduit.
        if [role for role, _ in sdram_clocks] != ["cap_clk"]:
            raise ValueError(spec.NAME + " reconfigures a PLL without one SDRAM capture clock")
        (role, output), = sdram_clocks
        top = replace_once(top, "wire machine_clk, machine_audio_clk, machine_pll_locked;\n",
                           "wire machine_clk, machine_audio_clk, machine_pll_locked;\n" +
                           "".join(f"wire {width}capture_pll_avl_{name};\n" for name, width, _ in PLL_RECONF))
        top = replace_once(top, f".outclk_{output}(machine_sdram_{role}),", spec.model_clock(model)["pll_outputs"])
        top += "\n" + " ".join(f".fes_scanout_sdram_pll_{role}(capture_pll_avl_{name})," for name, _, role in PLL_RECONF)
        top += " .fes_scanout_sdram_pll_locked(machine_pll_locked),"
    return top


# A reconfigurable machine PLL's HVIO bus: its port suffix, the wire's width and
# the component's conduit role (pll_<role>).
PLL_RECONF = (("address", "[8:0] ", "address"), ("read", "", "read"), ("readdata", "[7:0] ", "readdata"),
              ("write", "", "write"), ("writedata", "[7:0] ", "writedata"))


# The pinned GHRD already exports the active-high HPS Reset Manager output
# through both subsystems. Use it as another asynchronous source of the common
# reset on HPS-window machines. Keep the vendor PLL and HPS configuration
# inputs on ninit_done alone. Reset the master and its FIFOs, the F2SDRAM
# adapter and the grant together so a retained bitstream starts ungranted.
WINDOW_RESET_SOURCE = (
    "wire hps_reset;\n"
    "// HPS reset also discards the window and queued fabric requests.\n"
    "wire fabric_reset_requested = ninit_done | hps_reset;\n"
)


def connect_window_reset(top):
    top = replace_once(top, "wire top_reset_n;\n",
                       "wire top_reset_n;\n" + WINDOW_RESET_SOURCE)
    top = replace_once(top, ".ninit_done (ninit_done)", ".ninit_done (fabric_reset_requested)")
    return replace_once(top, "    .reset_reset_n (top_reset_n),\n",
                        "    .reset_reset_n (top_reset_n),\n    .h2f_reset_reset (hps_reset),\n")


def window_offset(sources):
    """The window control block's peripheral offset (fes.fabric.de25-hps-window)."""
    text = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"].decode()
    values = re.findall(r"^`define FES_DE25_HPS_WINDOW_PERIPHERAL_OFFSET 32'h([0-9a-f]{8})$", text, re.M)
    if len(values) != 1:
        raise ValueError("missing generated window constant: PERIPHERAL_OFFSET")
    return int(values[0], 16)


# A window in HPS DDR: the machine's one read/write master, crossed into the
# 100 MHz F2SDRAM side by its own bridge, and the window control block on
# the lightweight bridge. The bridge returns write responses (a write is
# complete only when answered) and holds every read beat the arbiter can owe.
WINDOW_BRIDGE = {"DATA_WIDTH": 128, "SYMBOL_WIDTH": 8, "ADDRESS_WIDTH": 32, "USE_AUTO_ADDRESS_WIDTH": 0,
                 "MAX_BURST_SIZE": 128, "COMMAND_FIFO_DEPTH": 4, "RESPONSE_FIFO_DEPTH": 512,
                 "MASTER_SYNC_DEPTH": 2, "SLAVE_SYNC_DEPTH": 2, "ENABLE_RESPONSE": 1, "SYNC_RESET": 0,
                 "PIPELINE_ENABLE": 0}


def window_script(offset, *, on_appcore=False):
    values = " ".join(f"{name} {value}" for name, value in WINDOW_BRIDGE.items())
    owner = "fes_appcore_mmio" if on_appcore else "fes_scanout"
    s0_clk = "periph_clk.out_clk" if on_appcore else "fes_machine_clk.out_clk"
    machine_rst = ("" if on_appcore else
                   "add_connection fes_scanout_system_reset.out_reset fes_scanout.machine_reset\n")
    return (machine_rst +
            f"add_connection pb_cpu_0.m0 {owner}.window\n"
            f"set_connection_parameter_value pb_cpu_0.m0/{owner}.window baseAddress {offset:#x}\n"
            "add_instance fes_win_cdc mm_ccb 19.4.1\n"
            f"foreach {{name value}} [list {values} ADDRESS_UNITS SYMBOLS] {{\n"
            "    set_instance_parameter_value fes_win_cdc $name $value\n}\n"
            f"add_connection {s0_clk} fes_win_cdc.s0_clk\n"
            "add_connection periph_clk.out_clk fes_win_cdc.m0_clk\n"
            "add_connection fes_scanout_system_reset.out_reset fes_win_cdc.s0_reset\n"
            "add_connection fes_scanout_system_reset.out_reset fes_win_cdc.m0_reset\n"
            f"add_connection {owner}.win fes_win_cdc.s0\n"
            f"set_connection_parameter_value {owner}.win/fes_win_cdc.s0 baseAddress 0\n"
            "add_interface fes_win_mem avalon start\n"
            "set_interface_property fes_win_mem EXPORT_OF fes_win_cdc.m0\n")


# A window machine's qsys_top interconnects add no optional pipeline stages
# (the GHRD's system default and most of its connections are 4; its debug
# translator's, which the managed fabric removes, are 1). verify_window_latency
# checks the result: every connection left is 0. With the window, the F2SDRAM
# interconnect has two masters, and its pipeline stages were about 950 ALMs
# of registers; without them, commands and responses cross in fewer clocks.
# Only a window machine takes this: every other DE25 core keeps the GHRD's.
WINDOW_MAX_ADDITIONAL_LATENCY = 0
WINDOW_TOP = ("add_connection subsys_periph.fes_win_mem subsys_hps.f2sdram_adapter_axi4_sub\n"
              "set_connection_parameter_value subsys_periph.fes_win_mem/subsys_hps.f2sdram_adapter_axi4_sub baseAddress 0x0\n"
              f"set_domain_assignment {{$system}} qsys_mm.maxAdditionalLatency {WINDOW_MAX_ADDITIONAL_LATENCY}\n")


def seeded_qsf(qsf, seed):
    """The fitter seed in a project's QSF. Seed 1 is the scanout's own assignment and leaves the QSF
    byte-identical; another seed replaces that one assignment."""
    if type(seed) is not int or not 1 <= seed <= 2 ** 31 - 1:
        raise ValueError("the fitter seed is a positive integer")
    if seed == 1:
        return qsf
    return replace_once(qsf, "set_global_assignment -name SEED 1\n", f"set_global_assignment -name SEED {seed}\n")


VERILOG_MACRO_SPEC = re.compile(r"[A-Za-z_][A-Za-z0-9_]*(?:=[^\"\s{}\[\]$\\;#]+)?")


def verilog_macro_assignments(spec, model):
    """Build VERILOG_MACRO QSF assignments for QUARTUS, the model macro, and any port macros."""
    lines = ["set_global_assignment -name VERILOG_MACRO QUARTUS=1"]
    seen = {"QUARTUS"}
    if spec.MODELS[model]:
        lines.append(f"set_global_assignment -name VERILOG_MACRO {spec.MODELS[model]}=1")
        seen.add(spec.MODELS[model])
    for macro in getattr(spec, "VERILOG_MACROS", ()):
        if not VERILOG_MACRO_SPEC.fullmatch(macro):
            raise ValueError(f"unsupported VERILOG_MACRO: {macro!r}")
        name = macro.split("=", 1)[0]
        if name in seen:
            raise ValueError(f"duplicate VERILOG_MACRO: {name}")
        seen.add(name)
        lines.append(f'set_global_assignment -name VERILOG_MACRO "{macro}"')
    return "\n".join(lines) + "\n"


def prepare(spec, archive, output, revision=None, model=None, *, package_build_id=None, seed=1):
    """Select the standard machine in the managed GHRD; never deploy it.

    A producer passes the build identity of its record, which the machine then
    reports; without one the identity is a source profile, not a package seal.
    """
    model = model or next(iter(spec.MODELS))
    if model not in spec.MODELS:
        raise ValueError("unknown " + spec.NAME + " model")
    if type(seed) is not int or not 1 <= seed <= 2 ** 31 - 1:
        raise ValueError("the fitter seed is a positive integer")
    sources = capture(spec, revision, model=model)
    machine_hz, pll_ip, _, sdram_clocks = clocks(spec, model)
    scanout = selected_scanout(sources[BOARD + "scanout/build.py"])
    files, derived, _ = component_files(spec, sources, model=model)
    if package_build_id is not None and (not revision or not isinstance(package_build_id, str) or
            not re.fullmatch(r"[0-9a-f]{32}", package_build_id) or package_build_id == "0" * 32):
        raise ValueError("machine package identity requires committed source and a nonzero 128-bit ID")
    # A spec built from sources outside this checkout (a MiSTer port) names
    # their digests; every other machine's identity is unchanged.
    external = getattr(spec, "EXTERNAL_SHA256", None)
    build_id = package_build_id or sha(json.dumps(
        {"sources": {name: sha(data) for name, data in sorted(sources.items())},
         "model": model, **({"external": external} if external else {})}, sort_keys=True).encode())[:32]
    scanout.capture = lambda revision=None, *, minimal_scanout=True: sources.copy()
    observed = identity() if revision is None else {}
    selected_revision = revision or observed.get("base_revision", observed.get("fes_revision"))
    is_window = has_window(spec, model)
    is_coherent = has_coherent_arena(spec)
    output, combined, hps, display = scanout.prepare(archive, output, selected_revision,
        hps_first=True, linux_dma=True, package_build_id=build_id,
        window=is_window, minimal_scanout=True, coherent_arena=is_coherent)
    directory = output / "combined/hps"
    project = directory / "project"
    local = project / "fes_mailbox"
    for name, data in files.items():
        path = local / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    # A spec may extend its constraints (a MiSTer port's reviewed ones).
    (local / "machine-clocks.sdc").write_bytes(
        spec.sdc_bytes(sources) if hasattr(spec, "sdc_bytes") else sources[sdc_path(spec, model)])
    # Memory initialisation a machine's sources read by bare name.
    for name, data in spec.project_files(sources).items():
        (project / name).parent.mkdir(parents=True, exist_ok=True)
        (project / name).write_bytes(data)
    # The standalone reader component definition is unused; its implementation
    # remains selected by the machine component's fileset.
    (local / "fes_de25_min_scanout_hw.tcl").unlink()
    script_path = project / "integrate-mailbox.tcl"
    script = script_path.read_text()
    instance_before = "add_instance fes_scanout fes_de25_min_scanout 1.0"
    conn_before = "add_connection periph_clk.out_clk fes_scanout.clk_sys"
    for before, after in (
        (instance_before, "add_instance fes_scanout " + spec.COMPONENT + " 1.0"),
        (conn_before, conn_before + "\n" +
            "add_connection periph_rst_in.out_reset fes_scanout.system_reset\n"
            "add_connection pb_cpu_0.m0 fes_scanout.computer\n"
            f"set_connection_parameter_value pb_cpu_0.m0/fes_scanout.computer baseAddress {OFFSET:#x}\n"
            "add_instance fes_machine_clk altera_clock_bridge 19.2.0\n"
            f"set_instance_parameter_value fes_machine_clk EXPLICIT_CLOCK_RATE {machine_hz}\n"
            "add_interface fes_scanout_machine_clk clock sink\n"
            "set_interface_property fes_scanout_machine_clk EXPORT_OF fes_machine_clk.in_clk\n"
            "add_connection fes_machine_clk.out_clk fes_scanout.machine_clk"),
    ):
        script = replace_once(script, before, after)
    rom = build_id_rom(spec)
    if rom:
        # The component has no ID parameter; the fit sees only the placeholder.
        script = replace_once(script, f"set_instance_parameter_value fes_scanout BUILD_ID 0x{build_id}\n", "")
        rom.write(project, rom.PLACEHOLDER)
    conduits = ("audio", "sdram") if board_sdram(spec) else ("audio",)
    anchor = "add_interface fes_scanout_mem avalon start\n"
    exports = "".join(f"add_interface fes_scanout_{name} conduit end\n"
                      f"set_interface_property fes_scanout_{name} EXPORT_OF fes_scanout.{name}\n"
                      for name in conduits)
    if is_window and not window_on_appcore_mmio(spec):
        exports += window_script(window_offset(sources))
    if is_coherent:
        exports += (
            "add_instance fes_coherent_arena fes_de25_coherent_arena 1.0\n"
            "add_connection periph_clk.out_clk fes_coherent_arena.clk_sys\n"
            "add_connection periph_rst_in.out_reset fes_coherent_arena.reset_n\n"
            "add_connection periph_clk.out_clk fes_coherent_arena.core_clk\n"
            "add_connection periph_rst_in.out_reset fes_coherent_arena.core_reset_n\n"
            "add_connection pb_cpu_0.m0 fes_coherent_arena.avs\n"
            f"set_connection_parameter_value pb_cpu_0.m0/fes_coherent_arena.avs baseAddress {COHERENT_ARENA_CONTROL_OFFSET:#x}\n"
            f"add_instance fes_appcore_mmio {appcore_mmio_component(spec)} 1.0\n"
            "add_connection periph_clk.out_clk fes_appcore_mmio.clk\n"
            "add_connection periph_rst_in.out_reset fes_appcore_mmio.reset_n\n"
            "add_interface fes_appcore_mmio_avs avalon end\n"
            "set_interface_property fes_appcore_mmio_avs EXPORT_OF fes_appcore_mmio.avs\n"
            "add_connection fes_appcore_mmio.coh fes_coherent_arena.core_coh\n"
            "add_interface fes_coherent_ace5lite ace5lite start\n"
            "set_interface_property fes_coherent_ace5lite EXPORT_OF fes_coherent_arena.m_ace5lite\n"
            "add_interface fes_coherent_hold conduit end\n"
            "set_interface_property fes_coherent_hold EXPORT_OF fes_appcore_mmio.hold_in\n"
        )
        if is_window and window_on_appcore_mmio(spec):
            exports += window_script(window_offset(sources), on_appcore=True)
        if bool(getattr(spec, "APPCORE_AUDIO", False)):
            exports += "add_connection fes_appcore_mmio.appcore_audio fes_scanout.appcore_audio\n"
    script = replace_once(script, anchor, exports + anchor)
    anchor = ("add_interface fes_scanout_video conduit end\n"
              "set_interface_property fes_scanout_video EXPORT_OF subsys_periph.fes_scanout_video\n")
    exports = "".join(f"add_interface fes_scanout_{name} conduit end\n"
                      f"set_interface_property fes_scanout_{name} EXPORT_OF subsys_periph.fes_scanout_{name}\n"
                      for name in conduits)
    if is_window:
        exports += WINDOW_TOP
    if is_coherent:
        exports += (
            "add_connection subsys_periph.fes_coherent_ace5lite subsys_hps.fpga2hps\n"
            "set_connection_parameter_value subsys_periph.fes_coherent_ace5lite/subsys_hps.fpga2hps baseAddress 0x0\n"
            "add_connection subsys_hps.lwhps2fpga subsys_periph.fes_appcore_mmio_avs\n"
            f"set_connection_parameter_value subsys_hps.lwhps2fpga/subsys_periph.fes_appcore_mmio_avs baseAddress {COHERENT_ARENA_MMIO_OFFSET:#x}\n"
            "add_interface fes_coherent_hold conduit end\n"
            "set_interface_property fes_coherent_hold EXPORT_OF subsys_periph.fes_coherent_hold\n"
        )
    exports += ("add_instance fes_scanout_machine_clock altera_clock_bridge 19.2.0\n"
                f"set_instance_parameter_value fes_scanout_machine_clock EXPLICIT_CLOCK_RATE {machine_hz}\n"
                "add_connection fes_scanout_machine_clock.out_clk subsys_periph.fes_scanout_machine_clk\n"
                "add_interface fes_scanout_machine_clk clock sink\n"
                "set_interface_property fes_scanout_machine_clk EXPORT_OF fes_scanout_machine_clock.in_clk\n")
    script_path.write_text(replace_once(script, anchor, anchor + exports))
    top_path = project / "golden_top.v"
    top = top_path.read_text()
    for pin in ("HDMI_MCLK", "HDMI_SCLK", "HDMI_LRCLK", "HDMI_I2S"):
        top = replace_once(top, f".{pin}({pin})", f".{pin}()")
    if is_window:
        top = connect_window_reset(top)
    top_rendered = top_after(spec, model)
    if is_coherent:
        top_rendered += "\n.fes_coherent_hold_hold(standard_exec_reset),"
    top_path.write_text(replace_once(top, TOP_BEFORE, top_rendered))
    machine_ip = sources[pll_ip]
    machine_parameters = machine_pll(spec, display, machine_ip, model)
    (local / "machine_pll.ip").write_bytes(machine_ip)
    audio = [BOARD + "shared-rtl/fes_de25_machine_audio.v"] + [
        COMMON + "rtl/" + name for name in ("fes_audio_output.v", "fes_audio_i2s.v")]
    for name in audio:
        (local / Path(name).name).write_bytes(sources[name])
    qsf_path = project / "golden_top.qsf"
    # The PLL goes ahead of the constraints: they name the clocks its IP declares.
    qsf = replace_once(qsf_path.read_text(),
        "set_global_assignment -name SDC_FILE fes_mailbox/clocks.sdc\n",
        "set_global_assignment -name IP_FILE fes_mailbox/machine_pll.ip\n" +
        "".join("set_global_assignment -name IP_FILE " + name + "\n" for name in getattr(spec, "IP_FILES", ())) +
        "set_global_assignment -name SDC_FILE fes_mailbox/machine-clocks.sdc\n")
    qsf = seeded_qsf(qsf, seed)
    qsf += "\n"
    if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+VERILOG_MACRO\s+", qsf):
        raise ValueError("upstream already selects Verilog macros; review before adding the model")
    qsf += verilog_macro_assignments(spec, model)
    for name in audio:
        qsf += "set_global_assignment -name VERILOG_FILE fes_mailbox/" + Path(name).name + "\n"
    # A machine's own synthesis assignments, each on a node under its component.
    board_assignments = spec.assignments(model) if hasattr(spec, "assignments") else spec.ASSIGNMENTS
    for option, value, node in board_assignments:
        qsf += f'set_instance_assignment -name {option} {value} -to "{ENDPOINT}|{node}"\n'
    # The language standard a machine's HDL is written to, its own report
    # settings, which change what a report shows, not the fit, and how hard
    # the compiler works on one model.
    effort = spec.effort_assignments(model) if hasattr(spec, "effort_assignments") else ()
    for option, value in (*getattr(spec, "LANGUAGE_ASSIGNMENTS", ()), *getattr(spec, "REPORT_ASSIGNMENTS", ()), *effort):
        if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+" + option + r"\b", qsf):
            raise ValueError("upstream already sets " + option + "; review before overriding")
        qsf += f"set_global_assignment -name {option} {value}\n"
    for pattern in ((r"set_location_assignment\s+PIN_V16\s+-to\s+CLOCK1_50\s*$",) +
                    ((r"set_location_assignment\s+PIN_\w+\s+-to\s+DRAM_CLK\s*$",
                      r"set_location_assignment\s+PIN_\w+\s+-to\s+DRAM_DQ\[15\]\s*$") if board_sdram(spec) else ())):
        if not re.search(pattern, qsf, re.M):
            raise ValueError("GHRD clock or SDRAM pin assignment is missing: " + pattern)
    qsf_path.write_text(qsf)
    inputs_path = directory / "inputs.json"
    inputs = json.loads(inputs_path.read_text())
    if not is_window:
        out_reset = load(BOARD_DIR / "scanout/output_reset.py", "de25_machine_output_reset")
        board_v = local / "fes_de25_scanout_board.v"
        board_v.write_text(out_reset.separate_scanout_reset(board_v.read_text()))
        inputs["scanout"]["source_sha256"][board_v.name] = hps.digest(board_v)
        inputs["scanout"]["split_first_lock"] = True
    if revision is None:
        inputs.pop("fes_revision", None)
        inputs.update(base_revision=selected_revision, source_classification="working-copy-diagnostic")
    inputs[RECORD] = {
        "core": spec.CORE_ID, "build_id": build_id, "model": model, "expansion_socket": False,
        "computer_offset": OFFSET, "machine_clock_hz": machine_hz,
        "scope": "standard-core-board-integration", "runtime_admission": "not-qualified",
        "standard_sdc_sha256": sha((local / "machine-clocks.sdc").read_bytes()),
        "derivations": derived,
        "machine_pll": {"sha256": sha(machine_ip), "parameters": machine_parameters},
        "staged_source_sha256": staged_sources(project)}
    if external:
        inputs[RECORD]["external_sha256"] = dict(external)
    if is_window:
        inputs[RECORD]["window"] = {"contract": "fes.fabric.de25-hps-window 1.0",
                                    "control_offset": window_offset(sources), "bridge": dict(WINDOW_BRIDGE),
                                    "max_additional_latency": WINDOW_MAX_ADDITIONAL_LATENCY}
    if is_coherent:
        inputs[RECORD]["coherent_arena"] = {"contract": "fes.fabric.de25-coherent-arena 1.0",
                                            "control_offset": COHERENT_ARENA_CONTROL_OFFSET,
                                            "mmio_offset": COHERENT_ARENA_MMIO_OFFSET}
    if sdram_clocks:
        inputs[RECORD]["sdram_clocks"] = {role: output for role, output in sdram_clocks}
    inputs["scanout"]["build_identity_scheme"] = (
        "canonical-standard-computer-v2" if package_build_id else "standard-board-integration-source-profile")
    inputs["scanout"]["compiled_top_sha256"] = sha(top_path.read_bytes())
    inputs["scanout"]["rendered_integration_sha256"] = sha(script_path.read_bytes())
    inputs_path.write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    snapshot_path = output / "snapshot.json"
    snapshot = json.loads(snapshot_path.read_text())
    if revision is None:
        snapshot.pop("fes_revision", None)
        snapshot.update(base_revision=selected_revision, source_classification="working-copy-diagnostic")
    snapshot[RECORD] = inputs[RECORD]
    snapshot_path.write_text(json.dumps(snapshot, indent=2, sort_keys=True) + "\n")
    return output, scanout, combined, hps, display


def window_routes(offset, machine_hz, *, on_appcore=False):
    owner = "subsys_periph_fes_appcore_mmio" if on_appcore else "subsys_periph_fes_scanout"
    s0_clk = "subsys_periph_periph_clk.out_clk" if on_appcore else "subsys_periph_fes_machine_clk.out_clk"
    s0_hz = 100000000 if on_appcore else machine_hz
    return (("avalon", "subsys_periph_pb_cpu_0.m0", f"{owner}.window", offset),
            ("avalon", f"{owner}.win", "subsys_periph_fes_win_cdc.s0", 0),
            ("clock", s0_clk, "subsys_periph_fes_win_cdc.s0_clk", s0_hz),
            ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_win_cdc.m0_clk", 100000000))


def verify_window_reset(project, modules, connections, *, on_appcore=False):
    for module in ("subsys_hps", "subsys_hps.agilex_hps"):
        interfaces = modules[module].findall("interface[@name='h2f_reset'][@kind='reset_source']")
        if len(interfaces) != 1 or [
            (port.findtext("role"), port.findtext("direction"), port.findtext("width"))
            for port in interfaces[0].findall("port")
        ] != [("reset", "Output", "1")]:
            raise ValueError("generated HPS reset output differs: " + module)
    generated = (project / "qsys_top/synth/qsys_top.v").read_text()
    if len(re.findall(r"\.h2f_reset_reset\s*\(h2f_reset_reset\)", generated)) != 1:
        raise ValueError("generated parent does not pass the HPS reset through")
    top = (project / "golden_top.v").read_text()
    if any(top.count(fragment) != 1 for fragment in (
        WINDOW_RESET_SOURCE, ".h2f_reset_reset (hps_reset),",
        ".ninit_done (fabric_reset_requested)", ".reset_reset_n (top_reset_n),",
        ".fes_scanout_reset_reset_n (scanout_reset_n)",
        ".system_clk(system_clk_100_internal), .top_reset_n(top_reset_n)",
        ".pixel_clk(scanout_pixel_clk), .scanout_reset_n(scanout_reset_n)",
    )):
        raise ValueError("window reset is disconnected from the generated board top")
    scanout = (project / "fes_mailbox/fes_de25_scanout_board.v").read_text()
    if ("always @(posedge system_clk or negedge top_reset_n)" not in scanout or
            "assign scanout_reset_n = first_lock_seen;" not in scanout):
        raise ValueError("window FIFO reset no longer follows the common fabric reset")
    reset_paths = (
        ("rst_in.out_reset", "subsys_periph_periph_rst_in.in_reset"),
        ("rst_in.out_reset", "subsys_hps_f2sdram_adapter.reset"),
        ("rst_in.out_reset", "subsys_hps_agilex_hps.f2sdram_axi_reset"),
        ("fes_scanout_top_reset.out_reset", "subsys_periph_fes_scanout_system_reset.in_reset"),
    ) + (() if on_appcore else (
        ("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_scanout.machine_reset"),
    ))
    for start, end in reset_paths:
        if ("reset", start, end) not in connections:
            raise ValueError("generated window reset path differs: " + end)
    return "HPS Reset Manager output into common fabric reset"


def verify_window(project, modules, endpoint, connections, hps, scanout, *, on_appcore=False):
    """The window's master, control slave and bridge, as window_script made them."""
    master = {"address": ("Output", 32), "burstcount": ("Output", 8), "read": ("Output", 1), "write": ("Output", 1),
              "writedata": ("Output", 128), "byteenable": ("Output", 16), "waitrequest": ("Input", 1),
              "readdata": ("Input", 128), "readdatavalid": ("Input", 1), "writeresponsevalid": ("Input", 1),
              "response": ("Input", 2)}
    if hps.component_ports(endpoint, "win") != master:
        raise ValueError("generated window master differs")
    control = hps.component_ports(endpoint, "window")
    if (control.get("address") != ("Input", 6) or control.get("readdata") != ("Output", 32) or
            control.get("writeresponsevalid") != ("Output", 1) or control.get("response") != ("Output", 2)):
        raise ValueError("generated window control slave differs")
    bridge = modules.get("subsys_periph.fes_win_cdc")
    if bridge is None or bridge.get("kind") != "mm_ccb" or bridge.get("version") != "19.4.1":
        raise ValueError("generated window bridge differs")
    actual, source = scanout.referenced_parameters(project, bridge, hps)
    checked = scanout.require_parameters(actual, {**WINDOW_BRIDGE, "ADDRESS_UNITS": "SYMBOLS"}, "fes_win_cdc")
    for start, end in (("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_win_cdc.s0_reset"),
                       ("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_win_cdc.m0_reset")):
        if ("reset", start, end) not in connections:
            raise ValueError("generated window bridge reset differs: " + end)
    latency = verify_window_latency(project)
    # As generation.json keeps it, so the check before compiling compares like with like.
    return {"master_ports": {role: list(port) for role, port in master.items()},
            "bridge": {"parameters": checked, "logical_view": source},
            "interconnect_latency": latency,
            "reset": verify_window_reset(project, modules, connections, on_appcore=on_appcore)}


def latency_values(project):
    return re.findall(r'altera:parameter_name="qsys_mm\.maxAdditionalLatency" altera:parameter_value="([^"]*)"',
                      (project / "qsys_top.qsys").read_text())


def verify_window_latency(project):
    """Every qsys_top connection carries WINDOW_MAX_ADDITIONAL_LATENCY, and the generated
    interconnect that carries the window's F2SDRAM commands has no pipeline stage."""
    values = latency_values(project)
    if not values or set(values) != {str(WINDOW_MAX_ADDITIONAL_LATENCY)}:
        raise ValueError("qsys_top interconnect latency differs: " + repr(sorted(set(values))))
    generated = sorted((project / "qsys_top").glob("altera_mm_interconnect_*/synth/*.v"))
    f2sdram = [path for path in generated if "subsys_periph_fes_win_mem" in path.read_text(errors="replace")]
    if len(f2sdram) != 1:
        raise ValueError("generated F2SDRAM interconnect not found exactly once")
    stages = len(re.findall(r"altera_avalon_st_pipeline_stage_\w+", f2sdram[0].read_text(errors="replace")))
    if stages:
        raise ValueError(f"generated F2SDRAM interconnect has {stages} pipeline stage references")
    return {"max_additional_latency": WINDOW_MAX_ADDITIONAL_LATENCY, "connections": len(values),
            "f2sdram_interconnect": f2sdram[0].name, "pipeline_stages": 0}


def verify(spec, output, scanout, hps, display):
    """Check the generated system against the selected machine integration."""
    import xml.etree.ElementTree as ET
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    project = directory / "project"
    selected = inputs[RECORD]
    model = selected["model"]
    if (inputs["scanout"]["build_id"] != selected["build_id"] or
            sha((project / "golden_top.v").read_bytes()) != inputs["scanout"]["compiled_top_sha256"] or
            sha((project / "integrate-mailbox.tcl").read_bytes()) != inputs["scanout"]["rendered_integration_sha256"] or
            staged_sources(project) != selected["staged_source_sha256"]):
        raise ValueError("machine compiled top, integration, identity or staged source changed")
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    endpoint = modules.get("subsys_periph.fes_scanout")
    if endpoint is None or endpoint.get("kind") != spec.COMPONENT or endpoint.get("version") != "1.0":
        raise ValueError("generated machine component differs")
    rom = build_id_rom(spec)
    if rom:
        # The ID, or the placeholder until compile_board writes the ID.
        if (project / rom.MIF).read_text() not in (rom.mif(rom.PLACEHOLDER), rom.mif(selected["build_id"])):
            raise ValueError("machine build ID memory differs")
        build_identity = {"build_id": selected["build_id"], "memory": rom.MIF, "fitted": rom.PLACEHOLDER}
    else:
        build_identity = scanout.endpoint_build_identity(project, endpoint, hps, selected["build_id"])
    if board_sdram(spec):
        sdram = hps.component_ports(endpoint, "sdram")
        expected = {name: ("Output", width) for name, width in
                    (("clk", 1), ("cke", 1), ("addr", 13), ("ba", 2), ("cs_n", 2), ("dqm", 2), ("ras_n", 1),
                     ("cas_n", 1), ("we_n", 1), ("dq_o", 16), ("dq_oe", 1))}
        expected["dq_i"] = ("Input", 16)
        if sdram_pads(spec) == "bidir":
            del expected["dq_o"], expected["dq_oe"], expected["dq_i"]
            expected["dq"] = ("Bidir", 16)
        expected.update({role: ("Input", 1) for role, _ in clocks(spec, model)[3]})
        if per_model_clocks(spec) and spec.model_clock(model).get("pll_reconf"):
            expected.update({"pll_" + role: ("Input" if role == "readdata" else "Output",
                                             int(width.strip(" []").split(":")[0]) + 1 if width else 1)
                             for _, width, role in PLL_RECONF})
            expected["pll_locked"] = ("Input", 1)
        if sdram != expected:
            raise ValueError("generated machine SDRAM pin geometry differs")
    else:
        definition = ET.fromstring(endpoint.findtext("parameter[@name='componentDefinition']/value") or "<x/>")
        if any(item.findtext("name") == "sdram" for item in definition.findall("boundary/interfaces/interface")):
            raise ValueError("generated machine has SDRAM pins it does not declare")
    expected_audio = ({"left": ("Output", 16), "right": ("Output", 16), "reset": ("Output", 1)}
                      if stereo_audio(spec) else {"sample": ("Output", 16), "reset": ("Output", 1)})
    if hps.component_ports(endpoint, "audio") != expected_audio:
        raise ValueError("generated machine audio conduit differs")
    connections = {(c.get("kind"), c.get("start"), c.get("end")): c for c in tree.findall("connection")}
    is_window = has_window(spec, model)
    is_coherent = has_coherent_arena(spec)
    on_appcore = is_window and window_on_appcore_mmio(spec)
    routes = (
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_scanout.clk_sys", 100000000),
        ("clock", "subsys_periph_fes_pixel_clk.out_clk", "subsys_periph_fes_scanout.pixel_clk", 74250000),
        ("clock", "subsys_periph_fes_machine_clk.out_clk", "subsys_periph_fes_scanout.machine_clk", clocks(spec, model)[0]),
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout.computer", OFFSET),
    ) + (window_routes(selected["window"]["control_offset"], clocks(spec, model)[0], on_appcore=on_appcore) if is_window else ())
    if is_coherent:
        if ".fes_coherent_hold_hold(standard_exec_reset)," not in (project / "golden_top.v").read_text():
            raise ValueError("coherent arena lifecycle hold is disconnected from standard_exec_reset")
        routes += (
            ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_coherent_arena.avs", COHERENT_ARENA_CONTROL_OFFSET),
            ("avalon", "subsys_hps_agilex_hps.lwhps2fpga", "subsys_periph_fes_appcore_mmio.avs", COHERENT_ARENA_MMIO_OFFSET),
            ("avalon", "subsys_periph_fes_coherent_arena.m_ace5lite", "subsys_hps_agilex_hps.fpga2hps", 0),
        )
    for kind, start, end, value in routes:
        connection = connections.get((kind, start, end))
        parameter = "clockRateSysInfo" if kind == "clock" else "baseAddress"
        if connection is None or int(connection.findtext("parameter[@name='" + parameter + "']/value"), 0) != value:
            raise ValueError("generated machine route differs: " + end)
    reset_checks = (
        ("subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_scanout.system_reset"),
        ("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_scanout.reset"),
        ("subsys_periph_fes_scanout_pixel_reset.out_reset", "subsys_periph_fes_scanout.pixel_reset"),
    )
    for start, end in reset_checks:
        if ("reset", start, end) not in connections:
            raise ValueError("generated machine reset differs: " + end)
    if (display.pll_parameters((project / "fes_mailbox/machine_pll.ip").read_bytes()) !=
            selected["machine_pll"]["parameters"]):
        raise ValueError("generation changed the machine PLL")
    win_endpoint = modules.get("subsys_periph.fes_appcore_mmio") if on_appcore else endpoint
    window = verify_window(project, modules, win_endpoint, connections, hps, scanout, on_appcore=on_appcore) if is_window else None
    return {"build_identity": build_identity, "standard_sdc_sha256": selected["standard_sdc_sha256"],
            **({"window": window} if window is not None else {}),
            **({"coherent_arena": selected["coherent_arena"]} if is_coherent else {}),
            "computer_offset": OFFSET, "managed_fabric": scanout.verify_managed_fabric(directory, hps),
            "reset_timing": scanout.verify_generated_reset_timing(directory),
            "minimal_scanout": True,
            "hdmi_inputs": scanout.verify_hdmi_inputs(project, inputs, hps),
            "scope": "whole-GHRD-IP-generation", "fit_and_timing": "not-run", "hardware_acceptance": "not-run"}


def quartus_lease():
    """This host's Quartus Pro lease (scripts/quartus_tools.quartus_lease).

    A board's generation, fit and programming-file steps share the compile
    host's memory with every other Quartus job, so they take the same lease
    the i386 fits and the x87 envelope take. It waits; it never interrupts
    another owner's job.
    """
    root = str(ROOT / "sources/misteross")
    if root not in sys.path:
        sys.path.insert(0, root)
    from scripts.quartus_tools import quartus_lease as lease
    return lease("pro", label="DE25 machine board")


def generate(spec, output, scanout, combined, hps, display, tool, version):
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    if inputs.get("source_classification") != "committed" or not inputs.get("fes_revision"):
        raise ValueError("machine board generation requires committed source")
    with quartus_lease():
        # A spec whose project needs IP of its own (a MiSTer port's PLL)
        # writes it here, with the tool generation is about to use, and
        # says what it generated.
        if hasattr(spec, "generate_ip"):
            (directory / "generated-ip.json").write_text(json.dumps(
                spec.generate_ip(directory / "project", tool), indent=2, sort_keys=True) + "\n")
        combined.generate(output / "combined", hps, display, tool, version)
    scanout.repair_generated_reset_timing(directory)
    path = directory / "generation.json"
    generation = json.loads(path.read_text())
    generation[RECORD] = verify(spec, output, scanout, hps, display)
    path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")


def compile_project(spec, directory, hps, tool):
    """Fit one generated machine project and give the result its build ID."""
    artifact = hps.compile_project(directory, tool)
    if build_id_rom(spec):
        stamp_build_id(spec, directory, hps, tool, artifact)
    return artifact


def stamp_build_id(spec, directory, hps, tool, artifact):
    """Put the machine's build ID in its fitted design's memories, without another fit."""
    rom = build_id_rom(spec)
    project, reports = directory / "project", directory / "project/output_files"
    build_id = json.loads((directory / "inputs.json").read_text())[RECORD]["build_id"]
    rom.check_fit((reports / (hps.PROJECT + ".fit.rpt")).read_text(errors="replace"), BUILD_ID_ROMS)
    fitted = hps.digest(artifact)
    rom.write(project, build_id)
    commands = rom.update_commands(tool, hps.PROJECT)
    for command, log in zip(commands, ("build-id-update.log", "build-id-assemble.log"), strict=True):
        hps.run_logged(command, project, directory / log)
    if hps.digest(artifact) == fitted:
        raise ValueError("the programming file still has the placeholder build ID")
    path = directory / "build.json"
    record = json.loads(path.read_text())
    record.update(sha256=hps.digest(artifact),
                  report_sha256={str(report.relative_to(project)): hps.digest(report) for report in reports.glob("*")
                                 if report.is_file() and report.suffix in (".rpt", ".summary")},
                  build_id_memory={"build_id": build_id, "fitted": rom.PLACEHOLDER, "fitted_sof_sha256": fitted,
                                   "commands": commands})
    path.write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")


def compile_board(spec, output, scanout, hps, display, tool):
    """Compile one checked design and retain its Linux phase artifacts."""
    directory = output / "combined/hps"
    expected = json.loads((directory / "generation.json").read_text())[RECORD]
    def check():
        if verify(spec, output, scanout, hps, display) != expected:
            raise ValueError("machine source/topology changed after generation")
    check()
    with quartus_lease():
        artifact = compile_project(spec, directory, hps, tool)
        check()
        artifacts = hps.linux_configuration_artifacts(directory, tool, artifact, hps_initialization="HPS FIRST")
    record = {"format": 1, "classification": "unadmitted-HPS-first-standard-computer",
              "inputs_sha256": hps.digest(directory / "inputs.json"),
              "generation_sha256": hps.digest(directory / "generation.json"),
              "build_id": json.loads((directory / "inputs.json").read_text())[RECORD]["build_id"],
              **artifacts, "production_admission": False, "hardware_acceptance": False}
    (directory / "linux-programming.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    check()
    return artifact


def main(spec, argv=None):
    parser = argparse.ArgumentParser(description=spec.__doc__)
    parser.add_argument("action", choices=("project", "generate", "build"))
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--model", choices=tuple(spec.MODELS), default=next(iter(spec.MODELS)))
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    try:
        selected = identity()
        revision = selected.get("fes_revision") if args.action != "project" else None
        if args.action != "project" and not revision:
            raise ValueError("a board build requires clean committed source")
        output, scanout, combined, hps, display = prepare(spec, args.vendor_archive, args.output, revision, args.model)
        print("Standard " + spec.NAME + " board integration: " + str(output), flush=True)
        if args.action != "project":
            tool, version = hps.BOARD_BUILD.locate_quartus(args.quartus_root)
            generate(spec, output, scanout, combined, hps, display, tool, version)
            if args.action == "build":
                print(spec.NAME + " SOF: " + str(compile_board(spec, output, scanout, hps, display, tool)), flush=True)
            if identity() != selected:
                raise ValueError("source changed during the board build")
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-" + spec.DIRECTORY + ": " + str(error) + "\n")
