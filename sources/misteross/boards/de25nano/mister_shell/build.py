#!/usr/bin/env python3
"""Build a MiSTer core port on the DE25 behind fes.mister-shell 1.1 (ADR 0011).

A port is an upstream-shaped MiSTer core (port.py reads it). The shell
replaces its sys/ and its sys_top: the core's `emu` runs as the managed
board's machine component (fes_de25_mister_shell.v), with the shared machine
board's HDMI, display plane, audio and HPS bridge (../machine/board.py). The
core's own PLL is regenerated for Agilex 5 from its altera_pll settings as an
IOPLL whose reference is CLOCK1_50, the 50 MHz machine clock, through the
core clock network.

`project`, `generate` and `build` select, generate and compile one port as a
diagnostic candidate, as the standard machines' build.py do. The port
producer (../producers/build_mister_port_package.py) calls authenticate,
create_build_record, build_port and main.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from dataclasses import dataclass
from decimal import Decimal, InvalidOperation
from pathlib import Path, PurePosixPath
import argparse
import hashlib
import importlib.util
import json
import math
import os
import re
import subprocess
import sys
import tomllib
import types
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
SHELL = BOARD + "mister_shell/"
COMMON = "sources/misteross/cores/fes-common/"
CLOCK = COMMON + "rtl/clock/"
CLOCK_RTL = ("fes_clock_cascade_ctrl.v", "fes_hvio_cdiv_mod.v", "fes_dps_hvio_avl.v", "fes_pll_reconfig_hvio.v",
             "fes_pll_diag.v")
# SCRATCH, how a core's two chained PLLs start. "none": as in PR 1077. "hold": both sequencers wait in reset
# until the board's reset is over. "again": as "none", but both PLLs and both sequencers start again until the
# core has its clock. "auto": as "hold", and nobody asks for a recalibration: the second PLL stays in reset
# until the first has settled, and then calibrates itself, as Altera's guide says that it does.
# "patient": as "none", but an attempt may take 2 s instead of 50 ms before the next one breaks it off.
# "single": no second PLL. One IOPLL on the 50 MHz makes the Game Boy's clocks, 54 ppm off.
PLL_START = "patient"
NAME = "MiSTer shell"
DIRECTORY = "mister_shell"
COMPONENT = "fes_de25_mister_shell"
INTERFACE = ("fes.mister-shell", 1, 12)
PROGRAMMING_PROFILE = "de25-mister-shell-v1"
SDC = SHELL + "mister-shell-clocks.sdc"
MINIMAL_SCANOUT = True
WINDOW = True
MODELS = {"port": None}
ASSIGNMENTS = ()
# The core's SDRAM_* drive the board's SDRAM pins (1.1); the core drives DQ
# and its output enable itself, through one inout. DDRAM is not offered.
BOARD_SDRAM = True
# AUDIO_L and AUDIO_R reach the board's PCM path as separate channels.
STEREO_AUDIO = True
SDRAM_PADS = "bidir"
# The machine clock is the core's CLK_50M and its PLL's reference.
MACHINE_HZ = 50000000
PLL_IP = SHELL + "machine_pll.ip"
PLL_PARAMETERS = {"gui_number_of_clocks": "2", "gui_output_clock_frequency0": "50.0",
                  "gui_output_clock_frequency1": "12.288136"}
SDRAM_CLOCKS = ()
# CLK_50M is CLOCK1_50 itself (MACHINE_CLOCK_PIN), and the core's IOPLL takes
# it through the core clock network. The machine PLL in that pin's HVIO bank
# cannot feed another IOPLL that way, so it makes only the audio master; its
# 50 MHz output 0 is left unconnected.
MACHINE_CLOCK_PIN = "CLOCK1_50"
PLL_COMMENT = """// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no
// second one: the audio master clock. The machine clock, the MiSTer core's
// CLK_50M, is CLOCK1_50 itself.
"""
# The reviewed peripheral subsystem Qsys writes for the shell's component
# (Quartus Pro 26.3, minimal clk_sys scanout with no pixel-clock bridges).
PARENT_SHA256 = "27363be16b27676e5ec605ca0c06bb1eb3bf49a0497d9c7ec6afb90c57b604a6"
# Upstream's core-side sys/ modules the shell offers (Template_MiSTer d6324f2),
# compiled as SystemVerilog as upstream's .v ones are, and changed only where
# Quartus Pro needs it (each change marked FES:). FES
# scales, places and turns the picture itself, so video_mixer, video_freak and
# the effects under them are not offered, and arcade_video.v only stands in for
# upstream's: arcade_video passes the native picture on, and screen_rotate says
# which way to turn it.
SYS_HELPERS = ("iir_filter.v", "arcade_video.v")
WINDOW_SHARED_FILES = ("fes_de25_hps_window_capture.v", "fes_de25_raw_capture_dyn.v")
LOCAL_FILES = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_uart_rx.v", "fes_mister_audio_lowpass.v", "fes_mister_dc_blocker.v", "fes_mister_gp_crossing.v",
               "fes_mister_hps_link.v", "fes_mister_file_burst.v", "fes_mister_capture.v", "fes_mister_aspect.v", "fes_mister_ddram.v", "fes_mister_window.v",
               "fes_de25_mister_shell_hw.tcl",
               "mister-shell-clocks.sdc", "machine_pll.ip", "generated/fes_mister_shell.vh",
               "sys/hps_io.sv", "sys/emu_ports.vh", "sys/altddio_out.v", "sys/altddio_out_cell.v",
               "sys/fes_sdram_capture.v", *(
                   "sys/" + name for name in SYS_HELPERS), "port.py", "build.py")
# The shell's reviewed signoff findings (../scanout/machine_findings.py) are in
# its closure, so the record pins the table the package gate reads.
SOURCES = ({SHELL + name for name in (*LOCAL_FILES, "signoff_bases.py")} |
           {BOARD + "shared-rtl/" + name for name in WINDOW_SHARED_FILES} |
           {CLOCK + name for name in (*CLOCK_RTL, "pll_calc.py")} |
           {BOARD + "shared-rtl/fes_de25_hps_window_control.v",
            BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
            COMMON + "rtl/fes_hps_ddr_guard.v",
            COMMON + "rtl/fes_audio_capture_fifo.v"})
# Default IP file written for a single-IOPLL port; cascade/hvio-cdiv set per-spec IP_FILES.
IP_FILES = ("fes_mister_core_pll.ip",)
# The device the IOPLL is generated for (the board's machine PLL is the same part).
DEVICE_PART = "A5EB013BB23BE4SCS"
# The component's own RTL; the board adds the session display and its plane.
SHELL_RTL = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_uart_rx.v", "fes_mister_audio_lowpass.v", "fes_mister_dc_blocker.v", "fes_mister_gp_crossing.v",
             "fes_mister_hps_link.v", "fes_mister_file_burst.v", "fes_mister_capture.v", "fes_mister_aspect.v", "fes_mister_ddram.v", "fes_mister_window.v")
# Files a port carries that the component stages for the core: HDL the
# qip lists is compiled, other HDL is an include, the rest is data.
HDL_SUFFIXES = {".v", ".sv", ".vh", ".svh", ".vhd", ".vhdl", ".inc"}
DATA_SUFFIXES = {".mif", ".hex", ".mem"}
FILESET_KIND = {"verilog": "VERILOG", "systemverilog": "SYSTEM_VERILOG", "vhdl": "VHDL"}
PORT_FILES_MARKER = "# fes.mister-shell port files\n"
# What a port's own SDC may say in 1.0: upstream's defaults, which the board
# already provides. Anything else names the core's hierarchy under sys_top
# and needs its own review before the shell can apply it.
SDC_ALLOWED = re.compile(r"^\s*(#.*)?$|^\s*derive_pll_clocks\s*$|^\s*derive_clock_uncertainty\s*$")
# A port's reviewed constraints: fes/port.sdc in its fork, beside its signoff
# table (fes/signoff.toml) and reviewed in the fork PR that adds or changes it
# and again in the pin PR that moves to it (ADR 0015: per-core facts come from
# the core). The shell appends it to its own, so it reads the shell's $base
# and names the core's nodes as "${base}|emu|...". A port's own upstream SDC
# stays refused: upstream's names sys_top paths and cuts clock groups wholesale.
PORT_SDC = "fes/port.sdc"
# A port that drives SDRAM_* says how its controller reads, in a reviewed
# table beside those: fes/sdram.toml in its fork. The shell writes the
# read's constraints from it, so a port's own SDC never names the SDRAM pins.
#   version = 1
#   cas_latency = 2 or 3        the CAS latency the controller programs
#   read_clock = R              controller clocks from the edge that puts READ on
#                               the pins to the edge whose register takes the word;
#                               a half (2.5) is a falling-edge register
#   controller_clock = N        the core PLL output that clocks the controller
#   chips = 1 or 2              optional, 1 if absent (1.7): with 2 the core's
#                               SDRAM_nCS picks one of the board's two chips, as
#                               on MiSTer's 128 MB module, and the runtime tells
#                               the core it has 128 MB
#   capture_clock = N           optional: the core reads through the shell's
#                               capture (sys/fes_sdram_capture.v), whose pin
#                               registers run on this core PLL output, a phase
#                               of the controller's clock (on a PLL the core
#                               retunes, the nearest whole VCO period to it);
#                               read_clock is then the edge of the capture's
#                               hand-off register
#   forwarded_clock = N         optional: the core PLL output the altddio_out
#                               forwards, when it is not the controller's clock
#                               but a phase of its own at the same rate (N64).
#                               A table has this or capture_clock, not both
PORT_SDRAM = "fes/sdram.toml"
SDRAM_TABLE_KEYS = {"version", "cas_latency", "read_clock", "controller_clock"}
SDRAM_TABLE_OPTIONAL = {"chips", "capture_clock", "forwarded_clock"}
SDRAM_CHIPS = (1, 2)
# The component parameter build.py sets from a port's table (1.7).
SDRAM_CHIPS_PARAMETER = "add_parameter SDRAM_CHIPS INTEGER 1\n"
# The board's two ISSI IS42VM16320G-6BLI chips (data sheet Rev. 0A, Table 11;
# the de25-board entry in the shared SDRAM part table, parts.toml, which
# test_build.py keeps equal; docs/de25-sdram.md): by CAS latency, the shortest
# clock period tCK and the longest access time from the clock tAC. Data-out
# hold tOH >= 2.5 ns at either latency.
SDRAM_CAS = {2: {"tck_ns": 10.0, "tac_ns": 8.0}, 3: {"tck_ns": 6.0, "tac_ns": 5.5}}
SDRAM_TOH_NS = 2.5
# The same table's setup time of the fitted -6 grade's inputs (commands,
# address, masks and write data): 1.5 ns. The shell's own SDC keeps the worst
# of the three grades, 2.0 ns, for every other port; a capture port, which is
# past what that figure leaves at the pins, is timed against the chips on the
# board (docs/de25-sdram.md). Hold is 1.0 ns in every grade.
SDRAM_CAPTURE_SETUP_NS = 1.5
# What a reviewed port SDC may not name: the shell times the SDRAM pins.
PORT_SDC_SDRAM = re.compile(r"\bDRAM_(?:CLK|DQ)\b")
# The shell's read capture (sys/fes_sdram_capture.v), which a port whose
# table names a capture_clock instantiates once. Its clock edges may not sit
# within this part of a clock of the edges they are timed against: there the
# analysis's choice of edge would turn on the PLL's last phase step.
CAPTURE_CELL = re.compile(r"\bfes_sdram_capture\b")
CAPTURE_PORTS = ("capture_clock", "clock", "SDRAM_DQ", "data")
CAPTURE_EDGE_MARGIN = 0.02
BUILD_DATE = "000000"
# The board's own GHRD already has a module `pll` (its system PLL). The core's
# PLL is generated as this module, and the one line of the core that
# instantiates `pll` names it instead: the only change the shell makes to a
# port's own source.
CORE_PLL_MODULES = {"pll": "fes_mister_core_pll", "pll2": "fes_mister_core_pll2"}
CORE_PLL_CFG_MODULE = "fes_mister_core_pll_cfg"
RECONFIG_PROFILES_FILE = "fes/pll_reconfig_profiles.json"
# An IOPLL cannot drive an HVIO IOPLL's reference (a cascade needs CAN_CASCADE
# sites at both ends, and no HVIO site has one), so the first stage runs at
# twice the HVIO IOPLL's reference and a register halves it in the fabric.
MID_DIVIDER = 2
# A retunable core's every setting must come within this of its clocks
# (Deano, shell 1.2 plan, 2026-12-14).
RETUNE_LIMIT_PPM = 200.0


def _pll_instance(name):
    """An instance line of the core's PLL module `name` (`pll pll(` does not match `pll2 pll2(`)."""
    return re.compile(rb"(?m)^([ \t]*)" + name.encode() + rb"(\s+\w+\s*\()")


PLL_CFG_INSTANCE = re.compile(rb"(?m)^([ \t]*)pll_cfg(\s+(?:#\s*\((?:[^()]|\([^()]*\))*\)\s*)?\w+\s*\()")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_mister_shell_machine_board")
port = load(HERE / "port.py", "de25_mister_shell_port")
fpga_ddr = load(HERE / "fpga_ddr.py", "de25_mister_shell_fpga_ddr")
pll_calc = load(HERE.parents[2] / "cores/fes-common/rtl/clock/pll_calc.py", "de25_mister_shell_pll_calc")
sha = board.sha


class PortSpecError(ValueError):
    """The port cannot be built behind fes.mister-shell 1.1."""


def _port_files(tree):
    """{relative path: (fileset kind, bytes)} for every file the core needs, sys/ and its PLL excepted."""
    listed = {path.relative_to(tree).as_posix(): port.HDL_KINDS[kind]
              for kind, path in port.listed_files(tree) if kind in port.HDL_KINDS}
    files = {}
    for path in sorted(tree.rglob("*")):
        relative = path.relative_to(tree)
        parts = PurePosixPath(relative.as_posix()).parts
        if not path.is_file() or path.is_symlink() or parts[0] in ("sys", "releases") or parts[0].startswith("."):
            continue
        name = relative.as_posix()
        if port.is_pll_file(path, tree):
            continue
        suffix = path.suffix.lower()
        if name in listed:
            files[name] = (FILESET_KIND[listed[name]], path.read_bytes())
        elif suffix in HDL_SUFFIXES:
            files[name] = ("VERILOG_INCLUDE", path.read_bytes())
        elif suffix in DATA_SUFFIXES:
            files[name] = ("OTHER", path.read_bytes())
    missing = set(listed) - set(files)
    if missing:
        raise PortSpecError("files.qip names files the shell cannot stage: " + ", ".join(sorted(missing)))
    return files


def block_initialisers(text):
    """The line of every variable an always block declares with an initial value.

    Quartus Pro 26.3 applies that value on every clock, with or without
    `static`, so the register cannot hold anything. A `for` header's and an
    `automatic` variable's initial value mean what they say, and are left out."""
    lines, line, depth, parens, cases = [], 1, 0, 0, 0
    always = ended = begins = declares = False
    for match in VERILOG_TOKEN.finditer(text):
        token = match.group()
        line += token.count("\n")
        if token == "\n" or token.startswith(("//", "/*")):
            continue
        if re.match(r"end\s*:", token):
            token = "end"               # its closing label says nothing here
        if not depth:
            # The always block's one statement may be an if with else branches or a
            # case, so it goes on after a branch's `;` or `end`.
            if ended and not token.startswith("`"):
                always, ended = always and token == "else", False
            if token in ("always", "always_ff", "always_comb", "always_latch"):
                always, cases = True, 0
            elif always and not parens and token == "begin":
                depth, begins = 1, True
            elif always and token in ("case", "casex", "casez"):
                cases += 1
            elif always and token == "endcase":
                cases -= 1
                ended = not cases
            elif token == ";" and not parens:
                ended = not cases
            parens += (token == "(") - (token == ")")
            continue
        if parens:
            parens += (token == "(") - (token == ")")
        elif token == "(":
            parens = 1
        elif token == "begin":
            depth, begins = depth + 1, True
        elif token == "end":
            depth, begins, declares = depth - 1, True, False
            ended = not depth and not cases
        elif token == ";":
            begins, declares = True, False
        elif declares:
            if token == "=":
                lines.append(line)
                declares = False
        elif begins and token in VARIABLE_TYPES:
            declares, begins = True, False
        elif token == ":" or token == "static":
            pass                        # a block's name, or static before the type
        elif not begins or not _names_block(text, match.start()):
            begins = False
    return lines


def _names_block(text, at):
    """Whether the word at this offset is the name in `begin : name`."""
    return re.search(r"\bbegin\s*:\s*$", text[max(0, at - 80):at]) is not None


# SCRATCH: the report of a core with a single PLL, whose lock stands in the places of both.
SINGLE_DIAG = b"""(* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
reg [1:0] fes_lock_sync = 2'b00;
always @(posedge CLK_50M) fes_lock_sync <= {fes_lock_sync[0], pll_locked};
fes_pll_diag u_diag (
	.clk(CLK_50M), .hold(FES_PLL_HOLD), .casc(5'b10000), .fsm(26'd0), .s1_ready(1'b1), .s2_rst(1'b0),
	.lock1(fes_lock_sync[1]), .lock2(fes_lock_sync[1]), .init_done(1'b1), .lock_timeout(1'b0), .port_idle(1'b1),
	.all_ones(1'b0), .tries(8'd0), .ones(8'd0), .found(6'd0),
	.s1_clk(clk_ram), .out_clk({clk_sys, clk_ram}), .txd(UART_TXD)
);
"""


def rename_pll_instances(files, modules=("pll",)):
    """The port's files with each PLL module's one instance naming its generated core PLL."""
    result, where = dict(files), {}
    for module in modules:
        pattern, renamed = _pll_instance(module), []
        for name, (kind, data) in result.items():
            if kind in ("VERILOG", "SYSTEM_VERILOG", "VERILOG_INCLUDE"):
                data, count = pattern.subn(rb"\1" + CORE_PLL_MODULES[module].encode() + rb"\2", data)
                renamed += [name] * count
            elif kind == "VHDL" and re.search(rb"(?im)^\s*\w+\s*:\s*(entity\s+\w+\.)?" + module.encode() + rb"\b",
                                              data):
                raise PortSpecError(name + f": fes.mister-shell renames a Verilog {module} instance only")
            result[name] = (kind, data)
        if len(renamed) != 1:
            raise PortSpecError(f"fes.mister-shell needs exactly one instance of module {module}; found " +
                                str(len(renamed)) + (" in " + ", ".join(renamed) if renamed else ""))
        where[module] = renamed[0]
    # SCRATCH: the Game Boy's emu gives its PLL the board's reset, and UART_TXD to the report.
    kind, data = result[where["pll"]]
    wiring = ((b"\t.refclk(CLK_50M),", b"\t.refclk(CLK_50M),\n\t.fes_hold(FES_PLL_HOLD),\n\t.diag_txd(UART_TXD),")
              if PLL_START != "single" else (b"\t.locked(pll_locked)\n);\n", b"\t.locked(pll_locked)\n);\n" + SINGLE_DIAG))
    for before, after in ((b"assign {UART_RTS, UART_TXD, UART_DTR} = 0;", b"assign {UART_RTS, UART_DTR} = 0;"), wiring):
        if data.count(before) != 1:
            raise PortSpecError("SCRATCH: this shell reports the Game Boy core's PLLs only")
        data = data.replace(before, after)
    result[where["pll"]] = (kind, data)
    return result, where


def rename_pll_cfg_instance(files, *, expected=None):
    """Rewrite `pll_cfg` instances to the generated HVIO reconfiguration bridge when present."""
    renamed, result = [], {}
    for name, (kind, data) in files.items():
        if kind in ("VERILOG", "SYSTEM_VERILOG", "VERILOG_INCLUDE"):
            data, count = PLL_CFG_INSTANCE.subn(rb"\1" + CORE_PLL_CFG_MODULE.encode() + rb"\2", data)
            renamed += [name] * count
        elif kind == "VHDL" and re.search(rb"(?im)^\s*\w+\s*:\s*(entity\s+\w+\.)?pll_cfg\b", data):
            raise PortSpecError(name + ": fes.mister-shell 1.1 renames a Verilog pll_cfg instance only")
        result[name] = (kind, data)
    if expected is True and len(renamed) != 1:
        raise PortSpecError("fes.mister-shell needs one pll_cfg instance when a PLL exposes reconfig ports; found " +
                            str(len(renamed)) + (" in " + ", ".join(renamed) if renamed else ""))
    if expected is False and renamed:
        raise PortSpecError("pll_cfg instance found in " + ", ".join(renamed) +
                            " without reconfig_to_pll/reconfig_from_pll on a PLL module")
    return result, (renamed[0] if renamed else None)


# Upstream forwards SDRAM_CLK through a Cyclone V altddio_out. The shell's
# sys/altddio_out.v stands in for it in exactly one form, the inverted clock
# every upstream SDRAM controller uses; mister-shell-clocks.sdc declares the
# pin so. These are the connections that form needs: a width-one cell, high
# input 0, low input 1, output enabled, never cleared or set.
DDIO_CELL = re.compile(r"\baltddio_out\b")
DDIO_CONNECTION = re.compile(r"\.(\w+)\s*\(([^()]*)\)")
DDIO_PARAMETERS = {"width": {"1"}, "invert_output": {'"OFF"'}}
DDIO_PORTS = {"datain_h": {"1'b0", "0"}, "datain_l": {"1'b1", "1"}, "oe": {"1'b1", "1"},
              "outclocken": {"1'b1", "1"}, "aclr": {"1'b0", "0"}, "aset": {"1'b0", "0"},
              "sclr": {"1'b0", "0"}, "sset": {"1'b0", "0"}}
DDIO_REQUIRED = ("datain_h", "datain_l", "outclock", "dataout")
EMU_MODULE = re.compile(r"\bmodule\s+emu\b")
COMMENTS = re.compile(r"//[^\n]*|/\*.*?\*/", re.S)
CONDITIONAL = re.compile(r"^\s*`(ifdef|ifndef|elsif|else|endif)\b")
# emu's port list written out by hand, instead of upstream's sys/emu_ports.vh.
OWN_PORTS = re.compile(r"\binout\s+(?:wire\s+)?\[[^\]]*\]\s*HPS_BUS\b")
# What block_initialisers reads of Verilog: a comment or string to skip, the
# words that open and close blocks, and the marks a declaration can follow.
VERILOG_TOKEN = re.compile(r'//[^\n]*|/\*.*?\*/|"(?:\\.|[^"\\\n])*"|`(?:ifdef|ifndef|elsif)[ \t]+\w+'
                           r'|\bend\s*:\s*\w+|`?\b[A-Za-z_]\w*|[;:()=\n]', re.S)
VARIABLE_TYPES = {"reg", "logic", "bit", "integer", "int", "byte", "shortint", "longint", "time"}
TIE_OFF = re.compile(r"\bassign\s+(\{[^}]*\}|\w+)\s*=\s*(?:'[01zZ]|\d*'[bBhHdD][0-9a-fA-FzZxX_]+|\d+)\s*;")


def _unconditional(text):
    """The text outside every `ifdef/`ifndef block: a tie-off the preprocessor may drop does not count."""
    depth, kept = 0, []
    for line in text.splitlines():
        directive = CONDITIONAL.match(line)
        if directive:
            depth += {"ifdef": 1, "ifndef": 1, "endif": -1}.get(directive.group(1), 0)
        elif depth == 0:
            kept.append(line)
    return "\n".join(kept)


SDRAM_OUTPUTS = ("SDRAM_CLK", "SDRAM_CKE", "SDRAM_A", "SDRAM_BA", "SDRAM_DQ", "SDRAM_DQML", "SDRAM_DQMH",
                 "SDRAM_nCS", "SDRAM_nCAS", "SDRAM_nRAS", "SDRAM_nWE")


def _emu_tie_offs(tree):
    """The emu top's file and the names it ties to constants outside every `ifdef."""
    tops = [path for path in port.core_sources(tree)
            if path.suffix.lower() in (".v", ".sv") and EMU_MODULE.search(COMMENTS.sub("", path.read_text(errors="replace")))]
    if len(tops) != 1:
        raise PortSpecError("fes.mister-shell 1.1 needs exactly one module emu in the listed files; found " + str(len(tops)))
    text = _unconditional(COMMENTS.sub("", tops[0].read_text(errors="replace")))
    return tops[0], {name for match in TIE_OFF.finditer(text) for name in re.findall(r"\w+", match.group(1))}


def _group(text, at, module):
    """The text inside the parenthesised group that opens at text[at], and the index after it."""
    depth = 0
    for index in range(at, len(text)):
        depth += {"(": 1, ")": -1}.get(text[index], 0)
        if depth == 0:
            return text[at + 1:index], index + 1
    raise PortSpecError("unbalanced parentheses after " + module)


def ddio_instances(text):
    """(name, parameters, ports) of each altddio_out instance in comment-free Verilog text."""
    return _instances(text, DDIO_CELL, "altddio_out")


def _instances(text, pattern, module):
    """(name, parameters, ports) of each instance of a module in comment-free Verilog text."""
    instances, cell = [], pattern.search(text)
    while cell:
        at, parameters = cell.end(), ""
        rest = text[at:].lstrip()
        at = len(text) - len(rest)
        if rest.startswith("#"):
            at = text.index("(", at)
            parameters, at = _group(text, at, module)
        name = re.match(r"\s*(\w+)\s*", text[at:])
        if not name or text[at + name.end():at + name.end() + 1] != "(":
            raise PortSpecError(module + " is not instantiated in a form the shell reads")
        ports, at = _group(text, at + name.end(), module)
        instances.append((name.group(1), dict(DDIO_CONNECTION.findall(parameters)),
                          dict(DDIO_CONNECTION.findall(ports))))
        # The cell's own lpm_type names it again: read on past the instance.
        cell = pattern.search(text, at)
    return instances


def capture_instances(tree):
    """(where, falling) of each fes_sdram_capture instance in the core's listed HDL.

    falling is the instance's FALLING parameter, 0 when it sets none."""
    found = []
    for path in port.core_sources(tree):
        if path.suffix.lower() not in (".v", ".sv"):
            continue
        text = COMMENTS.sub("", path.read_text(errors="replace"))
        for name, parameters, ports in _instances(text, CAPTURE_CELL, "fes_sdram_capture"):
            where = f"{path.relative_to(tree)}: fes_sdram_capture {name}"
            falling = parameters.get("FALLING", "0").strip()
            missing = [name for name in CAPTURE_PORTS if not ports.get(name, "").strip()]
            if falling not in ("0", "1") or set(parameters) - {"FALLING"} or missing or set(ports) - set(CAPTURE_PORTS):
                raise PortSpecError(f"{where}: the shell reads it with FALLING written as 0 or 1 and its four "
                                    f"ports ({', '.join(CAPTURE_PORTS)}) connected by name")
            found.append((where, int(falling)))
    return found


def _ddio_problems(tree):
    """A problem for each altddio_out the shell's stand-in cannot be, and for more than one."""
    problems, found = [], []
    for path in port.core_sources(tree):
        if path.suffix.lower() not in (".v", ".sv"):
            continue
        text = COMMENTS.sub("", path.read_text(errors="replace"))
        try:
            instances = ddio_instances(text)
        except PortSpecError as error:
            problems.append(f"{path.relative_to(tree)}: {error}")
            continue
        for name, parameters, ports in instances:
            where = f"{path.relative_to(tree)}: altddio_out {name}"
            found.append(where)
            parameters.setdefault("width", "1")
            bad = sorted(name for name, allowed in DDIO_PARAMETERS.items()
                         if parameters.get(name, '"OFF"').strip() not in allowed)
            bad += sorted(name for name in DDIO_REQUIRED if not ports.get(name, "").strip())
            bad += sorted(name for name, allowed in DDIO_PORTS.items()
                          if ports.get(name, "").strip() and ports[name].strip() not in allowed)
            if bad:
                problems.append(f"{where}: fes.mister-shell 1.1 forwards SDRAM_CLK only as the inverted clock "
                                f"(datain_h 0, datain_l 1, width 1); {', '.join(bad)} differ")
    if len(found) > 1:
        problems.append("fes.mister-shell 1.1 forwards one SDRAM clock; found " + "; ".join(found))
    try:
        _, tied = _emu_tie_offs(tree)
    except PortSpecError as error:
        return problems + [str(error)]
    if not found and not set(SDRAM_OUTPUTS) <= tied:
        # Without the cell the shell's constraints cannot find the SDRAM
        # clock, and the pins would go untimed.
        problems.append("the core drives SDRAM_* but forwards SDRAM_CLK without upstream's altddio_out; "
                        "fes.mister-shell 1.1 times the pins against that cell")
    return problems


def _constraint_problems(tree):
    return [f"{path.relative_to(tree)}:{number}: a port's own timing constraints "
            "need review before fes.mister-shell 1.1 applies them"
            for path in port.core_constraints(tree)
            for number, line in enumerate(path.read_text(errors="replace").splitlines(), 1)
            if not SDC_ALLOWED.match(line)]


class ReconfigProfiles(list):
    """A retuned PLL module's K profiles, and whether a fixed first IOPLL may
    make its reference (`"first_stage": false` in the file's object form keeps
    one HVIO IOPLL on CLK_50M: PSX has no IOPLL left for it beside its cascade).
    common_counters: every setting uses the same C counters, as a retuned `pll`
    that clocks the shell's SDRAM capture needs (retune_stretch)."""

    def __init__(self, entries=(), first_stage=True, common_counters=False):
        super().__init__(entries)
        self.first_stage = first_stage
        self.common_counters = common_counters


def load_reconfig_profiles(tree, path=None):
    """Load Cyclone V K -> target Hz profiles from fes/pll_reconfig_profiles.json or explicit path."""
    source = Path(path) if path is not None else (Path(tree) / RECONFIG_PROFILES_FILE)
    if path is not None:
        if not source.is_file():
            raise PortSpecError("missing reconfig profiles file: " + str(source))
    elif not source.is_file():
        return None
    try:
        raw = json.loads(source.read_text())
    except (OSError, ValueError) as error:
        raise PortSpecError(f"invalid reconfig profiles JSON in {source}: {error}") from error
    entries = raw.get("profiles") if isinstance(raw, dict) else raw
    if not isinstance(entries, list):
        raise PortSpecError(f"reconfig profiles in {source} must be a list or {{\"profiles\": [...]}}")
    first_stage = raw.get("first_stage", True) if isinstance(raw, dict) else True
    if not isinstance(first_stage, bool):
        raise PortSpecError(f"first_stage in {source} must be true or false")
    if isinstance(raw, dict) and set(raw) - {"profiles", "first_stage"}:
        raise PortSpecError(f"reconfig profiles in {source} name unknown keys: {sorted(set(raw) - {'profiles', 'first_stage'})}")
    for idx, entry in enumerate(entries):
        if not isinstance(entry, dict) or "k" not in entry or "targets_hz" not in entry:
            raise PortSpecError(f"reconfig profile #{idx} in {source} must define 'k' and 'targets_hz'")
        if not isinstance(entry["k"], int) or isinstance(entry["k"], bool):
            raise PortSpecError(f"reconfig profile #{idx} in {source} has non-integer k")
        if not isinstance(entry["targets_hz"], list) or not entry["targets_hz"]:
            raise PortSpecError(f"reconfig profile #{idx} in {source} must list 1..7 targets_hz")
    try:
        # The capture reads against the core's `pll`; a retuned pll2 beside it chooses its own counters.
        captures = sdram_captures(port_sdram(Path(tree))) and port.core_pll(Path(tree)).has_reconfig
    except (PortSpecError, port.PortError):
        captures = False  # check_port and check_reviewed report the tree.
    return ReconfigProfiles(entries, first_stage, captures)


def _inspect(tree, *, reconfig_profiles=None):
    """The port's staged files, its PLLs by module name and every problem fes.mister-shell finds in it."""
    problems, files, plls, profiles = [], None, None, reconfig_profiles
    try:
        files = _port_files(tree)
    except (port.PortError, PortSpecError) as error:
        problems.append(str(error))
    try:
        problems += _ddio_problems(tree)
    except port.PortError as error:
        problems.append(str(error))
    try:
        problems += _constraint_problems(tree)
    except port.PortError as error:
        problems.append(str(error))
    try:
        top = _emu_tie_offs(tree)[0]
        if OWN_PORTS.search(COMMENTS.sub("", top.read_text(errors="replace"))):
            problems.append(f'{top.name} lists emu\'s ports itself; replace the list with `include "sys/emu_ports.vh", '
                            "which matches the shell's instance (older lists lack LFB_* and widen HPS_BUS)")
        problems += _keyboard_problems(tree, top)
        port.vhdl_input_version(top)
        port.verilog_macros(top)
    except port.PortError as error:
        problems.append(str(error))
    except PortSpecError:
        pass  # _port_files reports the missing or doubled emu top.
    for name, (kind, data) in (files or {}).items():
        if kind in ("VERILOG", "SYSTEM_VERILOG", "VERILOG_INCLUDE"):
            problems += [f"{name}:{line} gives a variable an initial value inside an always block; Quartus Pro applies "
                         "it on every clock, so declare the register at module level"
                         for line in block_initialisers(data.decode("utf-8", "replace"))]
    if profiles is None:
        try:
            profiles = load_reconfig_profiles(tree)
        except PortSpecError as error:
            problems.append(str(error))
    try:
        plls = port.core_plls(tree)
        for pll in plls.values():
            check_pll_reference(pll)
            if pll.has_reconfig and profiles is not None or (pll.has_reconfig and not any(
                    "reconfig profiles" in p for p in problems)):
                pll_plan(pll, mode="hvio-reconfig", reconfig_profiles=profiles)
    except (port.PortError, PortSpecError) as error:
        problems.append(str(error))
    if files is not None:
        if "build_id.v" in files or any(name.startswith("sys/") for name in files):
            problems.append("the shell writes build_id.v and sys/; a port carries neither")
        try:
            files, _ = rename_pll_instances(files, tuple(plls) if plls else ("pll",))
            files, _ = rename_pll_cfg_instance(
                files, expected=any(pll.has_reconfig for pll in plls.values()) if plls is not None else None)
        except PortSpecError as error:
            problems.append(str(error))
    return files, plls, problems


def check_port(tree, *, reconfig_profiles=None):
    """Every reason fes.mister-shell 1.1 would refuse the port at tree; empty when it accepts it.

    The port farm's --check-only and a fork's CI call this, so the rules live here alone."""
    return _inspect(Path(tree).resolve(), reconfig_profiles=reconfig_profiles)[2]


def check_pll_reference(pll):
    if abs(pll.reference_mhz - 50.0) > 1e-9:
        raise PortSpecError("the core's PLL reference is not CLK_50M (50 MHz)")


def pll_request(pll, solution):
    """The single-IOPLL parameters that stand in for the core's altera_pll.

    They name the plan's dividers, not only its rates: Quartus picks its own
    for a rate, and rounds one that its VCO does not reach, with a warning.
    """
    parameters = {"gui_reference_clock_frequency": "50.0", "gui_use_coreclk": "true",
                  "gui_pll_mode": "Integer-N PLL", "gui_operation_mode": "direct",
                  "gui_number_of_clocks": str(len(pll.outputs)),
                  "gui_use_locked": "true" if "locked" in pll.ports else "false",
                  "gui_en_adv_params": "true",
                  "gui_divide_factor_n": str(solution["n"]),
                  "gui_multiply_factor": str(solution["m"])}
    for output in pll.outputs:
        parameters[f"gui_divide_factor_c{output.index}"] = str(solution["c_divs"][output.index])
        parameters[f"gui_ps_units{output.index}"] = "ps"
        parameters[f"gui_phase_shift{output.index}"] = repr(output.phase_ps)
        parameters[f"gui_duty_cycle{output.index}"] = repr(float(output.duty_cycle))
    return parameters


def _cv_cnt_bits(val):
    """Encode an integer counter >=1 into Cyclone V altera_pll_reconfig 18-bit {odd, bypass, high, low}."""
    val = int(val)
    if val <= 1:
        return (1 << 16) | (1 << 8) | 1
    high = (val + 1) // 2
    low = val // 2
    odd = val & 1
    return (odd << 17) | (high << 8) | low


def _encode_hvio_profile(entry, sol, write_c=True):
    """Encode one Cyclone V K-reconfig profile's Agilex 5 SG4 N/M/C solution.

    Without write_c the bridge leaves the C words, and the phases in them, as the IP set them."""
    k_val = int(entry["k"])
    n, m = sol["n"], sol["m"]
    c_divs = list(sol["c_divs"])
    return {
        "k": k_val,
        "err_ppm": sol["max_err_ppm"],
        "n": n,
        "m": m,
        "vco_hz": sol["vco_hz"],
        "c_divs": c_divs,
        "n_bits": _cv_cnt_bits(n),
        "m_bits": _cv_cnt_bits(m),
        "c_mask": (1 << len(c_divs)) - 1 if write_c else 0,
        "c_bits": [_cv_cnt_bits(c) for c in c_divs] + [0] * (7 - len(c_divs)),
        "cdiv_en": 1 if entry.get("cdiv_en") else 0,
        "cdiv_num": int(entry.get("cdiv_num", 0)),
        "cdiv_den": int(entry.get("cdiv_den", 1)),
    }


def retuned_capture(pll, base, index):
    """How a PLL the core retunes makes its capture clock, output index: {index, high}, or None without one.

    An HVIO IOPLL recalibrates when a retune changes N or M, and behind a first
    stage at start-up too. On the DE25 all its outputs then rise together,
    whatever phases they were set (docs/de25-sdram.md). The capture clock
    therefore starts with the controller's and stays high for its phase, a
    whole number of VCO periods, and the wrapper inverts it: the core still
    gets a clock that rises there."""
    if index is None or index >= len(pll.outputs):
        return None
    period = 1e6 / pll.outputs[index].frequency_mhz
    high = round(pll.outputs[index].phase_ps % period * base["vco_hz"] / 1e12)
    return {"index": index, "high": min(max(high, 1), base["c_divs"][index] - 1)}


def retuned_capture_ps(plan):
    """How long after the controller's clock a retuned PLL's capture clock rises."""
    return plan["hvio_reconfig"]["capture"]["high"] * 1e12 / plan["hvio_reconfig"]["base"]["vco_hz"]


def pll_plan(pll, *, mode="auto", single_tol_ppm=50.0, reconfig_profiles=None, capture=None):
    """Select single integer-N, two-stage cascade, HVIO C-div modulation, or HVIO reconfig bridge.

    capture is the output a port's SDRAM table names as its capture_clock."""
    check_pll_reference(pll)
    targets = tuple(output.frequency_mhz * 1e6 for output in pll.outputs)
    if getattr(pll, "has_reconfig", False):
        if mode not in ("auto", "hvio-reconfig"):
            raise PortSpecError(f"pll exposes reconfig_to_pll/reconfig_from_pll; pll_mode={mode!r} is incompatible")
        if len(targets) > 7:
            raise PortSpecError("hvio-reconfig supports at most 7 PLL outputs")
        entries = list(reconfig_profiles or ())
        if len(entries) > 16:
            raise PortSpecError("hvio-reconfig supports at most 16 K profiles")
        seen_k = set()
        target_sets = [targets]
        for entry in entries:
            k_val = int(entry["k"])
            if k_val in seen_k:
                raise PortSpecError(f"duplicate reconfig profile K={k_val}")
            seen_k.add(k_val)
            profile_targets = tuple(float(hz) for hz in entry["targets_hz"])
            if len(profile_targets) != len(targets):
                raise PortSpecError(
                    f"reconfig profile K={k_val} defines {len(profile_targets)} outputs, expected {len(targets)}"
                )
            target_sets.append(profile_targets)
        uses_fractional_k = getattr(pll, "fractional_vco", False) or getattr(pll, "fractional_k", None) is not None
        if uses_fractional_k and not entries:
            raise PortSpecError(
                "the retuned PLL module uses fractional_vco_multiplier with dynamic reconfiguration; "
                f"provide K profiles in {RECONFIG_PROFILES_FILE} or --reconfig-profiles"
            )
        # One HVIO IOPLL from CLK_50M when its integer counters reach every
        # setting within single_tol_ppm; otherwise a fixed first IOPLL feeds it a
        # reference from which every setting comes close (NES: 361 ppm -> 4.7).
        sols = [pll_calc.best_single_multi(t, ref_hz=50_000_000.0, vco_max_hz=pll_calc.VCO_MAX_SG4_HZ)
                for t in target_sets]
        stage1 = None
        first_stage = getattr(reconfig_profiles, "first_stage", True)
        common = getattr(reconfig_profiles, "common_counters", False)
        if first_stage and (max(sol["max_err_ppm"] for sol in sols) > single_tol_ppm
                            or common and any(sol["c_divs"] != sols[0]["c_divs"] for sol in sols)):
            cascade = pll_calc.best_retune_cascade(target_sets, ref_hz=50_000_000.0,
                                                   vco_max_hz=pll_calc.VCO_MAX_SG4_HZ,
                                                   mid_divider=MID_DIVIDER, common_c=common)
            stage1, sols = cascade["stage1"], cascade["stages"]
        worst = max(sol["max_err_ppm"] for sol in sols)
        if worst > RETUNE_LIMIT_PPM:
            raise PortSpecError(
                f"hvio-reconfig settings reach their clocks only within {worst:.1f} ppm; "
                f"the shell refuses more than {RETUNE_LIMIT_PPM:.0f} ppm"
            )
        sol, *profile_sols = sols
        # The C words stay as the IP set them only while every setting uses the same counters.
        keep_c = common and all(other["c_divs"] == sol["c_divs"] for other in profile_sols)
        return {
            "mode": "hvio-reconfig",
            "hvio_reconfig": {
                "stage1": stage1,
                "base": {
                    "err_ppm": sol["max_err_ppm"],
                    "n": sol["n"],
                    "m": sol["m"],
                    "vco_hz": sol["vco_hz"],
                    "c_divs": list(sol["c_divs"]),
                },
                "profiles": [_encode_hvio_profile(entry, profile_sol, write_c=not keep_c)
                             for entry, profile_sol in zip(entries, profile_sols)],
                "capture": retuned_capture(pll, sol, capture),
            },
        }
    if mode == "hvio-reconfig":
        raise PortSpecError("pll_mode='hvio-reconfig' requires reconfig_to_pll and reconfig_from_pll on module pll")
    plan = pll_calc.choose_mister_pll_plan(targets, ref_hz=50_000_000.0, single_tol_ppm=single_tol_ppm, mode=mode)
    if plan["mode"] == "cascade":
        plan["cascade"] = fabric_cascade(targets)
    return plan


def fabric_cascade(targets):
    """Two integer IOPLLs whose first stage is halved in fabric (mid_div) to make
    the second's reference over the core clock network. The DE25 has one IOPLL
    location that drives another through the dedicated cascade path, and the
    GHRD's own PLL holds it, so the shell cascades as an HVIO first stage does."""
    cascade = pll_calc.best_retune_cascade([targets], ref_hz=50_000_000.0,
                                           vco_max_hz=pll_calc.VCO_MAX_SG4_HZ, mid_divider=MID_DIVIDER)
    stage1, (stage2,) = cascade["stage1"], cascade["stages"]
    return {**stage1, "n2": stage2["n"], "m2": stage2["m"], "c_divs": list(stage2["c_divs"]),
            "vco2_hz": stage2["vco_hz"], "max_err_ppm": stage2["max_err_ppm"]}


def _plan_lines(label, targets, sol):
    """One line per output: target, achieved clock and ppm, from a solution's VCO and C counters."""
    lines = []
    for index, (target, c_div) in enumerate(zip(targets, sol["c_divs"])):
        out = sol["vco_hz"] / c_div
        lines.append(f"  {label} outclk_{index}: {target / 1e6:.6f} MHz -> {out / 1e6:.6f} MHz "
                     f"({(out - target) / target * 1e6:+.1f} ppm)")
    return lines


def pll_report(tree, *, pll_mode="auto", single_tol_ppm=50.0, reconfig_profiles=None):
    """The clock plan the shell would build for the port at tree, as text, without Quartus.

    A porter reads it before a fit: which IOPLL arrangement the shell picks and
    how close each output (and each retune setting) comes to the core's clock."""
    tree = Path(tree).resolve()
    profiles = reconfig_profiles if reconfig_profiles is not None else load_reconfig_profiles(tree)
    lines = []
    for clock in core_clocks(port.core_plls(tree), pll_mode=pll_mode, single_tol_ppm=single_tol_ppm,
                             reconfig_profiles=profiles, ddram=port_ddram(tree), sdram=port_sdram(tree)):
        lines += _clock_report(clock, profiles if clock.pll.has_reconfig else None)
    return lines


def _clock_report(clock, profiles):
    pll, plan, mode = clock.pll, clock.plan, clock.mode
    targets = [output.frequency_mhz * 1e6 for output in pll.outputs]
    lines = [f"{clock.name} mode: {mode}"]
    if mode == "single":
        sol = plan["single"]
        lines.append(f"  one IOPLL from CLK_50M: N={sol['n']} M={sol['m']} VCO {sol['vco_hz'] / 1e6:.3f} MHz")
        lines += _plan_lines("setting 0", targets, sol)
        worst = sol["max_err_ppm"]
    elif mode == "cascade":
        sol = plan["cascade"]
        lines.append(f"  first IOPLL N={sol['n1']} M={sol['m1']} C={sol['c_mid'] // MID_DIVIDER}, halved in fabric -> "
                     f"{sol['mid_hz'] / 1e6:.6f} MHz; second N={sol['n2']} M={sol['m2']} VCO {sol['vco2_hz'] / 1e6:.3f} MHz")
        lines += _plan_lines("setting 0", targets, {"vco_hz": sol["vco2_hz"], "c_divs": sol["c_divs"]})
        worst = sol["max_err_ppm"]
    elif mode == "hvio-cdiv":
        sol = plan["hvio_cdiv"]
        lines.append(f"  HVIO IOPLL N={sol['n']} M={sol['m']} with C {sol['c_base']}<->{sol['c_base'] + 1} modulation")
        lines.append(f"  setting 0 outclk_0: {targets[0] / 1e6:.6f} MHz on average ({sol['err_ppm']:+.3f} ppm)")
        worst = abs(sol["err_ppm"])
    else:
        reconfig = plan["hvio_reconfig"]
        stage1 = reconfig["stage1"]
        if stage1 is None:
            lines.append("  one retunable HVIO IOPLL from CLK_50M")
        else:
            lines.append(f"  fixed first IOPLL N={stage1['n1']} M={stage1['m1']} C={stage1['c_mid'] // MID_DIVIDER}, "
                         f"halved in fabric -> {stage1['mid_hz'] / 1e6:.6f} MHz reference for the retunable HVIO IOPLL")
        settings = [("setting 0", targets, reconfig["base"])]
        settings += [(f"K={entry['k']}", [float(hz) for hz in entry["targets_hz"]], sol)
                     for entry, sol in zip(profiles or (), reconfig["profiles"])]
        for label, setting_targets, sol in settings:
            lines.append(f"  {label}: N={sol['n']} M={sol['m']} VCO {sol['vco_hz'] / 1e6:.3f} MHz")
            lines += _plan_lines(label, setting_targets, sol)
        worst = max(abs(sol["err_ppm"]) for _, _, sol in settings)
        if capture := reconfig["capture"]:
            index, base = capture["index"], reconfig["base"]
            lines.append(f"  outclk_{index} is the SDRAM capture clock: {pll.outputs[index].phase_ps:g} ps asked for, "
                         f"{retuned_capture_ps(plan):.0f} ps built ({capture['high']} of its "
                         f"{base['c_divs'][index]} VCO periods)")
    lines.append(f"{clock.name} worst error: {worst:.1f} ppm")
    return lines


def pll_ip_requests(pll, plan, module="fes_mister_core_pll"):
    """Ordered {ip_base_name: altera_iopll parameter dict} needed to realize plan as module."""
    mode = plan["mode"]
    if mode == "single":
        return {module: pll_request(pll, plan["single"])}
    if mode == "cascade":
        c = plan["cascade"]
        s1 = {
            "gui_reference_clock_frequency": "50.0",
            "gui_use_coreclk": "true",
            "gui_pll_mode": "Integer-N PLL",
            # As an HVIO first stage: this one compensates its clock network and
            # the second, fed over the core clock network, runs direct.
            "gui_operation_mode": "normal",
            "gui_number_of_clocks": "1",
            "gui_use_locked": "true",
            "gui_en_adv_params": "true",
            "gui_divide_factor_n": str(c["n1"]),
            "gui_multiply_factor": str(c["m1"]),
            "gui_divide_factor_c0": str(c["c_mid"] // MID_DIVIDER),
        }
        s2 = {
            "gui_reference_clock_frequency": f"{c['mid_hz'] / 1e6:.6f}",
            "gui_use_coreclk": "true",
            "gui_pll_mode": "Integer-N PLL",
            "gui_operation_mode": "direct",
            "gui_number_of_clocks": str(len(pll.outputs)),
            "gui_use_locked": "true",
            # Its reference crosses the core clock network from the first
            # stage, so it is an HVIO IOPLL that u_reconfig recalibrates once
            # that reference runs; permit_cal leaves it unplaceable (PSX).
            "gui_en_hvio_reconf": "true",
            "gui_en_adv_params": "true",
            "gui_divide_factor_n": str(c["n2"]),
            "gui_multiply_factor": str(c["m2"]),
        }
        for output in pll.outputs:
            idx = output.index
            s2[f"gui_divide_factor_c{idx}"] = str(c["c_divs"][idx])
            s2[f"gui_ps_units{idx}"] = "ps"
            s2[f"gui_phase_shift{idx}"] = repr(output.phase_ps)
            s2[f"gui_duty_cycle{idx}"] = repr(float(output.duty_cycle))
        return {module + "_s1": s1, module + "_s2": s2}
    if mode == "hvio-cdiv":
        h = plan["hvio_cdiv"]
        out0 = pll.outputs[0]
        p = {
            "gui_reference_clock_frequency": "50.0",
            "gui_use_coreclk": "true",
            "gui_pll_mode": "Integer-N PLL",
            "gui_operation_mode": "direct",
            "gui_number_of_clocks": "2",
            "gui_use_locked": "true",
            "gui_en_hvio_reconf": "true",
            "gui_en_adv_params": "true",
            "gui_divide_factor_n": str(h["n"]),
            "gui_multiply_factor": str(h["m"]),
            "gui_divide_factor_c0": str(h["c_ctrl"]),
            "gui_divide_factor_c1": str(h["c_base"]),
            "gui_ps_units0": "ps",
            "gui_phase_shift0": "0.0",
            "gui_duty_cycle0": "50.0",
            "gui_ps_units1": "ps",
            "gui_phase_shift1": repr(out0.phase_ps),
            "gui_duty_cycle1": repr(float(out0.duty_cycle)),
        }
        return {module + "_hvio": p}
    if mode == "hvio-reconfig":
        b = plan["hvio_reconfig"]["base"]
        s1 = plan["hvio_reconfig"].get("stage1")
        requests = {}
        if s1:
            requests[module + "_s1"] = {
                "gui_reference_clock_frequency": "50.0",
                "gui_use_coreclk": "true",
                "gui_pll_mode": "Integer-N PLL",
                # This stage compensates its clock network (8.1 ns on NES) and the
                # HVIO IOPLL (6.5 ns) does not, which leaves the core's clocks about
                # 4 ns behind the shell's, as one HVIO IOPLL on CLK_50M does. Both
                # direct, they land 11 ns late and the bounded crossings miss setup;
                # both normal, 6 ns early, and the audio samples' zero-hold bound
                # pushes their route past its 10 ns net bound.
                "gui_operation_mode": "normal",
                "gui_number_of_clocks": "1",
                "gui_use_locked": "true",
                "gui_en_adv_params": "true",
                "gui_divide_factor_n": str(s1["n1"]),
                "gui_multiply_factor": str(s1["m1"]),
                "gui_divide_factor_c0": str(s1["c_mid"] // MID_DIVIDER),
            }
        p = {
            "gui_reference_clock_frequency": f"{s1['mid_hz'] / 1e6:.6f}" if s1 else "50.0",
            "gui_use_coreclk": "true",
            "gui_pll_mode": "Integer-N PLL",
            "gui_operation_mode": "direct",
            "gui_number_of_clocks": str(len(pll.outputs)),
            "gui_use_locked": "true",
            "gui_en_hvio_reconf": "true",
            "gui_en_adv_params": "true",
            "gui_divide_factor_n": str(b["n"]),
            "gui_multiply_factor": str(b["m"]),
        }
        for output in pll.outputs:
            idx = output.index
            p[f"gui_divide_factor_c{idx}"] = str(b["c_divs"][idx])
            p[f"gui_ps_units{idx}"] = "ps"
            p[f"gui_phase_shift{idx}"] = repr(output.phase_ps)
            p[f"gui_duty_cycle{idx}"] = repr(float(output.duty_cycle))
        if capture := plan["hvio_reconfig"]["capture"]:
            idx = capture["index"]
            p[f"gui_phase_shift{idx}"] = "0.0"
            p[f"gui_duty_cycle{idx}"] = f"{100 * capture['high'] / b['c_divs'][idx]:.6f}"
        requests[module + "_hvio"] = p
        return requests
    raise ValueError(f"unsupported pll plan mode: {mode!r}")


def render_core_pll_wrapper(pll, plan, module="fes_mister_core_pll"):
    """Verilog wrapper named module when plan uses multiple or modulated IOPLLs."""
    mode = plan["mode"]
    if mode == "single":
        return None
    out_ports = [f"    output wire outclk_{o.index}" for o in pll.outputs]
    header_ports = ["    input  wire refclk", "    input  wire rst", *out_ports, "    output wire locked"]
    header = f"module {module} (\n" + ",\n".join(header_ports) + "\n);\n"
    first_out = f"outclk_{pll.outputs[0].index}"

    def locked_sync_block(raw_locked, ready):
        # Synchronise PLL lock release onto the core's primary clock while
        # dropping asynchronously whenever the IOPLL itself unlocks.
        return (
            '    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)\n'
            + "    reg [1:0] locked_sync = 2'b00;\n"
            + f"    always @(posedge {first_out} or negedge {raw_locked}) begin\n"
            + f"        if (!{raw_locked}) locked_sync <= 2'b00;\n"
            + f"        else               locked_sync <= {{locked_sync[0], {ready}}};\n"
            + "    end\n"
            + "    assign locked = locked_sync[1];\n"
        )

    if mode == "cascade":
        s2_outs = ", ".join(f".outclk_{o.index}(outclk_{o.index})" for o in pll.outputs)
        header = header.replace("    output wire locked\n);",
                                "    output wire locked,\n    input  wire fes_hold,\n    output wire diag_txd\n);")
        assert "diag_txd" in header
        start = {
            "none": "    wire start_rst = rst;\n",
            "patient": "    wire start_rst = rst;\n",
            "hold": "    wire start_rst = rst | fes_hold;\n",
            "auto": "    wire start_rst = rst | fes_hold;\n",
            "again": ("    // No clock for the core after 168 ms: everything here starts again, after 82 us in reset.\n"
                      "    reg [22:0] since = 23'd0;\n"
                      "    reg        again = 1'b0;\n"
                      "    always @(posedge refclk) begin\n"
                      "        since <= (s1_ready && init_done && d_lock2) ? 23'd0 : since + 23'd1;\n"
                      "        again <= &since[22:12];\n"
                      "    end\n"
                      "    wire start_rst = rst | again;\n"),
        }[PLL_START]
        return (
            "// Generated by fes.mister-shell: cascaded integer Agilex 5 IOPLLs, the\n"
            + "// first halved by mid_div to make the second's reference over the core\n"
            + "// clock network. The second, an HVIO IOPLL, leaves configuration before\n"
            + "// mid_div runs: u_reconfig (RECAL_ON_INIT=1) resets and recalibrates it\n"
            + "// once the first has settled, and holds locked until init_done.\n"
            + header
            + "    wire s1_clk, s1_locked, s1_rst, s2_rst, s1_ready, s2_locked, init_done;\n"
            + "    wire [4:0] d_casc;\n"
            + "    wire [25:0] d_fsm;\n"
            + "    wire d_lock1, d_lock2, d_idle, d_timeout, d_all_ones;\n"
            + "    wire [7:0] d_tries, d_ones;\n"
            + "    wire [5:0] d_found;\n"
            + start
            + "    wire [8:0] avl_addr;\n"
            + "    wire       avl_rd, avl_wr;\n"
            + "    wire [7:0] avl_wdata, avl_rdata;\n"
            + "    reg  mid_div = 1'b0;\n"
            + '    (* preserve, dont_merge *) reg ready_q = 1\'b0;\n'
            + f"    {module}_s1 u_s1 (\n"
            + "        .refclk(refclk), .rst(s1_rst), .outclk_0(s1_clk), .locked(s1_locked)\n"
            + "    );\n"
            + "    always @(posedge s1_clk) mid_div <= ~mid_div;\n"
            + "    always @(posedge refclk) ready_q <= s1_ready & init_done;\n"
            + "    fes_clock_cascade_ctrl #(.LOCK_SETTLE_CYCLES(128), .CAL_SETTLE_CYCLES(64)) u_casc (\n"
            + "        .ref_clk(refclk), .rst_n(!start_rst), .pll1_locked(s1_locked), .pll2_locked(1'b1),\n"
            + "        .pll1_rst(s1_rst), .pll2_permit_cal(), .pll2_rst(s2_rst),\n"
            + "        .cascade_locked(s1_ready), .lock_loss_count(), .diag_state(d_casc), .diag_lock1(d_lock1)\n"
            + "    );\n"
            + f"    {module}_s2 u_s2 (\n"
            + "        .refclk(mid_div), .rst(s2_rst), .locked(s2_locked),\n"
            + "        .core_avl_clk(refclk), .core_avl_read(avl_rd), .core_avl_write(avl_wr),\n"
            + "        .core_avl_address(avl_addr), .core_avl_writedata(avl_wdata), .core_avl_readdata(avl_rdata),\n"
            + f"        {s2_outs}\n"
            + "    );\n"
            + (f"    fes_pll_reconfig_hvio #(.PRODUCTION_WORD_ADDR(1'b1), .RECAL_ON_INIT(1'b1), .NUM_OUTPUTS({len(pll.outputs)}), .NUM_PROFILES(0){', .LOCK_TIMEOUT_CYCLES(100000000)' if PLL_START == 'patient' else ''}) u_reconfig (\n"
               "        .mgmt_clk(refclk), .mgmt_reset(start_rst), .mgmt_waitrequest(), .mgmt_read(1'b0), .mgmt_write(1'b0),\n"
               "        .mgmt_readdata(), .mgmt_address(6'd0), .mgmt_writedata(32'd0),\n"
               "        .pll_locked(s2_locked), .ref_ready(s1_ready),\n"
               "        .core_avl_address(avl_addr), .core_avl_read(avl_rd), .core_avl_write(avl_wr),\n"
               "        .core_avl_writedata(avl_wdata), .core_avl_readdata(avl_rdata),\n"
               "        .init_done(init_done), .reconfig_busy(), .active_profile(), .cdiv_enable(),\n"
               "        .cdiv_pulse_num(), .cdiv_pulse_den(), .reconfig_count(), .unmapped_k(), .lock_timeout(d_timeout),\n"
               "        .diag_fsm(d_fsm), .diag_lock(d_lock2), .diag_idle(d_idle), .diag_last_ones(d_all_ones), .diag_tries(d_tries),\n"
               "        .diag_ones(d_ones), .diag_found(d_found)\n"
               "    );\n" if PLL_START != "auto" else
               '    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)\n'
               "    reg [1:0] lock2_sync = 2'b00;\n"
               "    always @(posedge refclk) lock2_sync <= {lock2_sync[0], s2_locked};\n"
               "    assign {avl_addr, avl_rd, avl_wr, avl_wdata} = 19'd0;\n"
               "    assign init_done = 1'b1;\n"
               "    assign d_lock2 = lock2_sync[1];\n"
               "    assign {d_fsm, d_idle, d_all_ones, d_timeout, d_tries, d_ones, d_found} = 51'd0;\n")
            + "    fes_pll_diag u_diag (\n"
            + "        .clk(refclk), .hold(fes_hold), .casc(d_casc), .fsm(d_fsm), .s1_ready(s1_ready), .s2_rst(s2_rst),\n"
            + "        .lock1(d_lock1), .lock2(d_lock2), .init_done(init_done), .lock_timeout(d_timeout), .port_idle(d_idle),\n"
            + "        .all_ones(d_all_ones), .tries(d_tries), .ones(d_ones), .found(d_found),\n"
            + "        .s1_clk(s1_clk), .out_clk({outclk_1, outclk_0}), .txd(diag_txd)\n"
            + "    );\n"
            + locked_sync_block("s2_locked", "ready_q")
            + "endmodule\n"
        ).encode("utf-8")
    if mode == "hvio-cdiv":
        h = plan["hvio_cdiv"]
        return (
            "// Generated by fes.mister-shell: HVIO C <-> C+1 divider-modulated IOPLL\n"
            + header
            + "    wire ctrl_clk, hvio_locked, step_req, step_ack, init_done;\n"
            + "    wire [8:0] avl_addr;\n"
            + "    wire       avl_rd, avl_wr;\n"
            + "    wire [7:0] avl_wdata, avl_rdata, c_delta;\n"
            + f"    {module}_hvio u_hvio (\n"
            + "        .refclk(refclk), .rst(rst), .locked(hvio_locked),\n"
            + "        .core_avl_address(avl_addr), .core_avl_clk(ctrl_clk), .core_avl_read(avl_rd),\n"
            + "        .core_avl_readdata(avl_rdata), .core_avl_write(avl_wr), .core_avl_writedata(avl_wdata),\n"
            + "        .outclk_0(ctrl_clk), .outclk_1(outclk_0)\n"
            + "    );\n"
            + '    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)\n'
            + "    reg [1:0] dps_rst_sync = 2'b00;\n"
            + "    always @(posedge ctrl_clk or posedge rst) begin\n"
            + "        if (rst) dps_rst_sync <= 2'b00;\n"
            + "        else     dps_rst_sync <= {dps_rst_sync[0], 1'b1};\n"
            + "    end\n"
            + f"    fes_hvio_cdiv_mod #(.SLOT_CYCLES({h['slot_cycles']})) u_mod (\n"
            + "        .clk(ctrl_clk), .rst_n(dps_rst_sync[1]), .enable(init_done),\n"
            + f"        .mod_num(32'd{h['mod_num']}), .mod_den(32'd{h['mod_den']}),\n"
            + "        .step_req(step_req), .c_delta(c_delta), .step_ack(step_ack),\n"
            + "        .step_count(), .overrun()\n"
            + "    );\n"
            + "    fes_dps_hvio_avl #(.COUNTER_INDEX(1), .PRODUCTION_WORD_ADDR(1'b1), .C_DIV_MOD(1'b1)) u_avl (\n"
            + "        .clk(ctrl_clk), .rst_n(dps_rst_sync[1]), .pll_locked(hvio_locked),\n"
            + "        .step_req(step_req), .phase_mux(3'd0), .counter_preset(c_delta),\n"
            + "        .step_ack(step_ack), .init_done(init_done), .busy(),\n"
            + "        .shadow_word(), .init_shadow_word(), .init_rd_raw(),\n"
            + "        .core_avl_address(avl_addr), .core_avl_read(avl_rd),\n"
            + "        .core_avl_write(avl_wr), .core_avl_writedata(avl_wdata), .core_avl_readdata(avl_rdata)\n"
            + "    );\n"
            + locked_sync_block("hvio_locked", "init_done")
            + "endmodule\n"
        ).encode("utf-8")
    if mode == "hvio-reconfig":
        out_ports = [f"    output wire        outclk_{o.index}" for o in pll.outputs]
        reconf_ports = [
            "    input  wire        refclk",
            "    input  wire        rst",
            *out_ports,
            "    output wire        locked",
            "    input  wire [63:0] reconfig_to_pll",
            "    output wire [63:0] reconfig_from_pll",
        ]
        nets = {o.index: f"outclk_{o.index}" for o in pll.outputs}
        capture, inverted = plan["hvio_reconfig"]["capture"], ""
        if capture:
            index = capture["index"]
            nets[index] = "capture_n"
            inverted = (
                f"    // The capture clock. The IOPLL's outputs all rise together after a recalibration,\n"
                + f"    // so this one stays high for its phase, {capture['high']} of its "
                + f"{plan['hvio_reconfig']['base']['c_divs'][index]} VCO periods, and leaves inverted.\n"
                + "    wire capture_n;\n"
                + f"    assign outclk_{index} = ~capture_n;\n"
            )
        hvio_outs = ", ".join(f".outclk_{index}({net})" for index, net in nets.items())
        if plan["hvio_reconfig"].get("stage1"):
            # A fixed first IOPLL, halved by mid_div, makes the HVIO IOPLL's
            # reference over the core clock network (gui_use_coreclk = "true").
            # The sequencer holds the HVIO IOPLL in reset until the first has
            # settled; because permit_cal is tied high on HVIO banks during
            # configuration while mid_div is still idle, u_reconfig
            # (RECAL_ON_INIT=1) runs a full reset + recalibration once s1_ready
            # rises and holds locked gated until init_done. ready_q registers
            # that gate in refclk so locked_sync takes one registered CDC bit.
            front = (
                "    wire s1_clk, s1_locked, s1_rst, hvio_rst, s1_ready, hvio_locked;\n"
                + "    wire cfg_init_done = reconfig_to_pll[20];\n"
                + "    reg  mid_div = 1'b0;\n"
                + '    (* preserve, dont_merge *) reg ready_q = 1\'b0;\n'
                + f"    {module}_s1 u_s1 (\n"
                + "        .refclk(refclk), .rst(s1_rst), .outclk_0(s1_clk), .locked(s1_locked)\n"
                + "    );\n"
                + "    always @(posedge s1_clk) mid_div <= ~mid_div;\n"
                + "    always @(posedge refclk) ready_q <= s1_ready & cfg_init_done;\n"
                + "    fes_clock_cascade_ctrl #(.LOCK_SETTLE_CYCLES(128), .CAL_SETTLE_CYCLES(64)) u_casc (\n"
                + "        .ref_clk(refclk), .rst_n(!rst), .pll1_locked(s1_locked), .pll2_locked(1'b1),\n"
                + "        .pll1_rst(s1_rst), .pll2_permit_cal(), .pll2_rst(hvio_rst),\n"
                + "        .cascade_locked(s1_ready), .lock_loss_count()\n"
                + "    );\n"
            )
            hvio_head = "        .refclk(mid_div), .rst(hvio_rst), .locked(hvio_locked),\n"
            tail = (
                locked_sync_block("hvio_locked", "ready_q")
                + "    assign reconfig_from_pll = {54'd0, s1_ready, hvio_locked, avl_rdata};\n"
            )
        else:
            front = "    wire hvio_locked;\n"
            hvio_head = "        .refclk(refclk), .rst(rst), .locked(hvio_locked),\n"
            tail = (
                locked_sync_block("hvio_locked", "1'b1")
                + "    assign reconfig_from_pll = {55'd0, hvio_locked, avl_rdata};\n"
            )
        return (
            "// Generated by fes.mister-shell: HVIO reconfigurable IOPLL + Cyclone V conduit adapter\n"
            + f"module {module} (\n"
            + ",\n".join(reconf_ports)
            + "\n);\n"
            + "    wire [7:0] avl_rdata;\n"
            + front
            + inverted
            + f"    {module}_hvio u_hvio (\n"
            + hvio_head
            + "        .core_avl_clk(reconfig_to_pll[0]),\n"
            + "        .core_avl_read(reconfig_to_pll[1]),\n"
            + "        .core_avl_write(reconfig_to_pll[2]),\n"
            + "        .core_avl_address(reconfig_to_pll[11:3]),\n"
            + "        .core_avl_writedata(reconfig_to_pll[19:12]),\n"
            + "        .core_avl_readdata(avl_rdata),\n"
            + f"        {hvio_outs}\n"
            + "    );\n"
            + tail
            + "endmodule\n"
        ).encode("utf-8")
    raise ValueError(f"unsupported pll plan mode: {mode!r}")


def render_pll_cfg_wrapper(pll, plan):
    """Verilog wrapper named fes_mister_core_pll_cfg bridging altera_pll_reconfig to HVIO."""
    if plan["mode"] != "hvio-reconfig":
        return None
    has_stage1 = bool(plan["hvio_reconfig"].get("stage1"))
    recal_on_init = "1'b1" if has_stage1 else "1'b0"
    ref_ready = "reconfig_from_pll[9]" if has_stage1 else "1'b1"
    profiles = plan["hvio_reconfig"]["profiles"]
    n_prof = len(profiles)
    param_lines = [
        "        .PRODUCTION_WORD_ADDR(1'b1),",
        f"        .RECAL_ON_INIT({recal_on_init}),",
        f"        .NUM_OUTPUTS({len(pll.outputs)}),",
        f"        .NUM_PROFILES({n_prof})",
    ]
    if n_prof > 0:
        ks = ", ".join(f"32'd{p['k']}" for p in reversed(profiles))
        ns = ", ".join(f"18'h{p['n_bits']:05x}" for p in reversed(profiles))
        ms = ", ".join(f"18'h{p['m_bits']:05x}" for p in reversed(profiles))
        cm = ", ".join(f"7'h{p['c_mask']:02x}" for p in reversed(profiles))
        cs = ", ".join(f"18'h{cb:05x}" for p in reversed(profiles) for cb in reversed(p["c_bits"]))
        ce = "".join("1" if p["cdiv_en"] else "0" for p in reversed(profiles))
        cn = ", ".join(f"16'd{p['cdiv_num']}" for p in reversed(profiles))
        cd = ", ".join(f"16'd{p['cdiv_den']}" for p in reversed(profiles))
        param_lines[-1] += ","
        param_lines.extend([
            f"        .PROFILE_K({{{ks}}}),",
            f"        .PROFILE_N({{{ns}}}),",
            f"        .PROFILE_M({{{ms}}}),",
            f"        .PROFILE_C_MASK({{{cm}}}),",
            f"        .PROFILE_C({{{cs}}}),",
            f"        .PROFILE_CDIV_EN({n_prof}'b{ce}),",
            f"        .PROFILE_CDIV_NUM({{{cn}}}),",
            f"        .PROFILE_CDIV_DEN({{{cd}}})",
        ])
    params_block = "\n".join(param_lines)
    return (
        "// Generated by fes.mister-shell: Cyclone V altera_pll_reconfig -> Agilex 5 HVIO bridge\n"
        + "module fes_mister_core_pll_cfg #(\n"
        + "    parameter integer ENABLE_WAITREQUEST = 1\n"
        + ") (\n"
        + "    input  wire        mgmt_clk,\n"
        + "    input  wire        mgmt_reset,\n"
        + "    output wire        mgmt_waitrequest,\n"
        + "    input  wire        mgmt_read,\n"
        + "    input  wire        mgmt_write,\n"
        + "    output wire [31:0] mgmt_readdata,\n"
        + "    input  wire [5:0]  mgmt_address,\n"
        + "    input  wire [31:0] mgmt_writedata,\n"
        + "    input  wire [63:0] reconfig_from_pll,\n"
        + "    output wire [63:0] reconfig_to_pll\n"
        + ");\n"
        + "    wire [8:0] avl_addr;\n"
        + "    wire       avl_rd, avl_wr, cfg_init_done;\n"
        + "    wire [7:0] avl_wdata;\n"
        + "    fes_pll_reconfig_hvio #(\n"
        + f"{params_block}\n"
        + "    ) u_reconfig (\n"
        + "        .mgmt_clk(mgmt_clk),\n"
        + "        .mgmt_reset(mgmt_reset),\n"
        + "        .mgmt_waitrequest(mgmt_waitrequest),\n"
        + "        .mgmt_read(mgmt_read),\n"
        + "        .mgmt_write(mgmt_write),\n"
        + "        .mgmt_readdata(mgmt_readdata),\n"
        + "        .mgmt_address(mgmt_address),\n"
        + "        .mgmt_writedata(mgmt_writedata),\n"
        + "        .pll_locked(reconfig_from_pll[8]),\n"
        + f"        .ref_ready({ref_ready}),\n"
        + "        .core_avl_address(avl_addr),\n"
        + "        .core_avl_read(avl_rd),\n"
        + "        .core_avl_write(avl_wr),\n"
        + "        .core_avl_writedata(avl_wdata),\n"
        + "        .core_avl_readdata(reconfig_from_pll[7:0]),\n"
        + "        .init_done(cfg_init_done),\n"
        + "        .reconfig_busy(),\n"
        + "        .active_profile(),\n"
        + "        .cdiv_enable(),\n"
        + "        .cdiv_pulse_num(),\n"
        + "        .cdiv_pulse_den(),\n"
        + "        .reconfig_count(),\n"
        + "        .unmapped_k(),\n"
        + "        .lock_timeout()\n"
        + "    );\n"
        + "    assign reconfig_to_pll = {43'd0, cfg_init_done, avl_wdata, avl_addr, avl_wr, avl_rd, mgmt_clk};\n"
        + "endmodule\n"
    ).encode("utf-8")


def record_parameters(spec, provenance=None):
    """The build record's parameters, which are flat strings: the core PLL
    requests as canonical JSON (one per PLL module), a digest of the port's source map (its files
    are build inputs already), and each provenance field as port_<field>."""
    parameters = {"port_sources_sha256": sha(json.dumps(spec.EXTERNAL_SHA256, sort_keys=True,
                                                        separators=(",", ":")).encode())}
    for clock in spec.clocks:
        parameters[f"core_{clock.name}_mode"] = clock.mode
        parameters[f"core_{clock.name}_request"] = json.dumps(clock.request, sort_keys=True, separators=(",", ":"))
    for field, value in (provenance or {}).items():
        parameters["port_" + field] = value
    # The port's own reviewed findings (its fork's fes/signoff.toml); without
    # a table, its findings stay unreviewed and the package gate refuses.
    from boards.de25nano.scanout import machine_findings
    parameters["signoff_findings_review_policy"] = machine_findings.PORT_POLICY
    if spec.PORT_SIGNOFF is not None:
        parameters["port_signoff_sha256"] = sha(spec.PORT_SIGNOFF)
    if spec.PORT_SDC is not None:
        parameters["port_sdc_sha256"] = sha(spec.PORT_SDC)
    if getattr(spec, "PORT_SDRAM", None) is not None:
        parameters["port_sdram_sha256"] = sha(spec.PORT_SDRAM[0])
    if getattr(spec, "PORT_DDRAM", None) is not None:
        parameters["port_ddram_sha256"] = sha(spec.PORT_DDRAM[0])
    return parameters


def port_sdc(tree):
    """A port's reviewed constraints (its fork's fes/port.sdc), or None when it has none."""
    path = Path(tree) / PORT_SDC
    if path.is_symlink():
        raise PortSpecError(f"{PORT_SDC} is a link")
    if not path.is_file():
        return None
    data = path.read_bytes()
    text = re.sub(r"#[^\n]*", "", data.decode(errors="replace"))
    if PORT_SDC_SDRAM.search(text):
        raise PortSpecError(f"{PORT_SDC} names the SDRAM pins; the shell times the read "
                            f"from {PORT_SDRAM}")
    return data


def port_sdram(tree):
    """(bytes, table) of a port's reviewed SDRAM table (its fork's fes/sdram.toml), or None."""
    where = PORT_SDRAM
    path = Path(tree) / PORT_SDRAM
    if path.is_symlink():
        raise PortSpecError(f"{where} is a link")
    if not path.is_file():
        return None
    data = path.read_bytes()
    try:
        table = tomllib.loads(data.decode())
    except (UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise PortSpecError(f"{where}: {error}") from error
    if not SDRAM_TABLE_KEYS <= set(table) <= SDRAM_TABLE_KEYS | SDRAM_TABLE_OPTIONAL:
        raise PortSpecError(f"{where} has the keys {', '.join(sorted(SDRAM_TABLE_KEYS))} and may have "
                            f"{', '.join(sorted(SDRAM_TABLE_OPTIONAL))}")
    def whole(name):
        value = table[name]
        if isinstance(value, bool) or not isinstance(value, int):
            raise PortSpecError(f"{where}: {name} is a whole number")
        return value
    if whole("version") != 1:
        raise PortSpecError(f"{where}: version 1 is the only one")
    if whole("cas_latency") not in SDRAM_CAS:
        raise PortSpecError(f"{where}: cas_latency is one of {', '.join(map(str, SDRAM_CAS))}")
    if "chips" in table and whole("chips") not in SDRAM_CHIPS:
        raise PortSpecError(f"{where}: chips is 1 or 2, the board's SDRAM chips the core addresses")
    if whole("controller_clock") < 0:
        raise PortSpecError(f"{where}: controller_clock is a core PLL output index")
    if "capture_clock" in table and (whole("capture_clock") < 0
                                     or table["capture_clock"] == table["controller_clock"]):
        raise PortSpecError(f"{where}: capture_clock is a core PLL output index other than controller_clock's")
    if "forwarded_clock" in table and (whole("forwarded_clock") < 0
                                       or table["forwarded_clock"] == table["controller_clock"]):
        raise PortSpecError(f"{where}: forwarded_clock is a core PLL output index other than controller_clock's")
    if "capture_clock" in table and "forwarded_clock" in table:
        raise PortSpecError(f"{where}: a table has capture_clock or forwarded_clock, not both: the capture's "
                            "sample point is worked out for a pin clock that is the controller's, inverted")
    read = table["read_clock"]
    if isinstance(read, bool) or not isinstance(read, (int, float)) or read <= 0 or (read * 2) != int(read * 2):
        raise PortSpecError(f"{where}: read_clock is a positive whole or half number of clocks")
    if "capture_clock" not in table:
        # A capture's edges depend on its clock's phase: sdram_capture_timing, with the PLL.
        sdram_read_multicycle(table, where)
    return data, table


def port_ddram(tree):
    """(bytes, table) of a port's reviewed DDRAM table (its fork's fes/ddram.toml), or None."""
    try:
        return fpga_ddr.table(tree)
    except ValueError as error:
        raise PortSpecError(str(error)) from error


def drives_ddram(tree):
    return "DDRAM_CLK" not in _emu_tie_offs(tree)[1]


def sdram_captures(sdram):
    """Whether a port reads through the shell's capture: its table names a capture_clock."""
    return sdram is not None and "capture_clock" in sdram[1]


def sdram_forwarded_clock(table):
    """The core PLL output SDRAM_CLK forwards inverted: the controller's own clock unless the table names one."""
    return table.get("forwarded_clock", table["controller_clock"])


def sdram_chips(sdram):
    """The board SDRAM chips a port's core addresses: its table's chips, 1 without one."""
    return 1 if sdram is None else sdram[1].get("chips", 1)


def sdram_read_multicycle(table, where):
    """(setup, hold, falling) of the read's multicycle, from DRAM_CLK to the controller clock.

    DRAM_CLK is the controller clock inverted, so the chips take READ half a
    clock after the edge that puts it on the pins, and drive the word tAC
    after the DRAM_CLK edge CAS latency - 1 clocks after that: read_clock -
    cas_latency + 1/2 clocks before the capture edge. The analysis's default
    is the next capture edge after a DRAM_CLK edge, half a clock later for a
    rising-edge register and a whole clock for a falling-edge one.

    The hold multicycle is always 0. The chips replace the word tOH after the
    next DRAM_CLK edge, one clock after its launch, and the setup multicycle
    already moves the hold check to the capture edge against that next word.
    A hold multicycle of 1 would move it a clock earlier, to an edge whose
    sample nothing reads, and time nothing.

    A forwarded clock of its own (forwarded_clock) has the controller clock's
    rate and rises on the pin within the clock after the edge that puts READ
    there (sdram_controller_problems checks both), so a rising-edge register's
    count of capture edges is the same whatever its phase."""
    gap = table["read_clock"] - table["cas_latency"] + 0.5
    falling = int(table["read_clock"] * 2) % 2 == 1
    setup = int(gap - (1.0 if falling else 0.5)) + 1
    if setup < 1:
        raise PortSpecError(f"{where}: read_clock {table['read_clock']} takes the word before CAS latency "
                            f"{table['cas_latency']} returns it")
    return setup, 0, falling


def sdram_pin_phase_ps(pll, table):
    """How long after the controller clock's edge the pin's clock (the forwarded clock inverted) rises."""
    controller = pll.outputs[table["controller_clock"]]
    forwarded = pll.outputs[sdram_forwarded_clock(table)]
    period = 1e6 / controller.frequency_mhz
    return (forwarded.phase_ps - controller.phase_ps + period / 2) % period


@dataclass(frozen=True)
class CaptureTiming:
    """A read through the shell's capture, from the port's table and its PLL. Times are in ps."""
    period_ps: float
    phase_ps: float          # the capture clock's rising edge at the core, after the controller clock's
    sample_ps: float         # the capture edge that takes the word, after the DRAM_CLK edge that launches it
    setup: int               # that edge as a setup multicycle from DRAM_CLK to the capture clock
    handoff_ps: float        # from that capture edge to the hand-off register's edge
    handoff_setup: int       # the hand-off as a setup multicycle, 1 (the default) or 2
    falling: bool            # the hand-off register's edge of the controller clock


def sdram_capture_timing(pll, table, where, plan=None):
    """The edges of a read through the shell's capture (the table's capture_clock).

    plan is the PLL's when the core retunes it: its capture clock is
    retuned_capture's, not an output with a phase of its own.

    Counting from the controller clock's edge that puts READ on the pins:
    DRAM_CLK is that clock inverted, so the chips take READ half a clock
    later and launch the word cas_latency - 1 clocks after that. The hand-off
    register takes the captured word at read_clock clocks, on a rising edge or
    (a half) a falling one. The capture clock's rising edge comes a fixed
    phase after the controller's, and the hand-off takes the word of the
    capture edge at least half a clock and less than a clock and a half before
    its own: the default analysis from the capture clock to the controller's
    when their edges are at least half a clock apart, otherwise the edge a
    clock earlier (a setup multicycle of 2, whose default hold check keeps the
    next capture's word behind the hand-off edge). That fixes the capture edge
    that samples the pins, and so the setup multicycle from DRAM_CLK to the
    capture clock; its hold multicycle is 0, as sdram_read_multicycle says.

    Whether the pins hold the word at that sample, and whether the hand-off
    arrives, is the timing analysis's to say: nothing here is an exception."""
    controller, capture = pll.outputs[table["controller_clock"]], pll.outputs[table["capture_clock"]]
    period = 1e6 / controller.frequency_mhz
    margin = CAPTURE_EDGE_MARGIN * period
    phase = (capture.phase_ps - controller.phase_ps) % period if plan is None else retuned_capture_ps(plan)
    pin = period / 2

    def after(edge, clock, what):
        """How long after an edge the clock's next rising edge comes: in (0, period]."""
        gap = (clock - edge) % period
        if gap < margin or period - gap < margin:
            raise PortSpecError(f"{where}: outclk_{table['capture_clock']}'s edge is within "
                                f"{100 * CAPTURE_EDGE_MARGIN:g}% of a clock of {what}; give it another phase")
        return gap

    falling = int(table["read_clock"] * 2) % 2 == 1
    edge = "falling" if falling else "rising"
    handoff = after(phase, period / 2 if falling else 0.0, f"the hand-off register's {edge} edge")
    handoff_setup = 1 if handoff >= period / 2 else 2
    handoff += (handoff_setup - 1) * period
    first = after(pin, phase, "DRAM_CLK's rising edge")
    sample = table["read_clock"] * period - handoff - pin - (table["cas_latency"] - 1) * period
    setup = round((sample - first) / period) + 1
    if setup < 1:
        raise PortSpecError(f"{where}: read_clock {table['read_clock']:g} hands the word on before CAS latency "
                            f"{table['cas_latency']} returns it to the capture")
    return CaptureTiming(period, phase, sample, setup, handoff, handoff_setup, falling)


def retune_stretch(plan):
    """How much longer than setting 0's every period and phase of a retuned PLL gets, at most.

    The capture clock's phase is a count of VCO periods in its output's C counter
    word (retuned_capture), which a retune leaves alone. With one set of C
    counters for every setting, a retune scales every period and that phase by
    the same ratio. The fit times setting 0, the fastest."""
    reconfig = plan["hvio_reconfig"]
    base, settings = reconfig["base"], reconfig["profiles"]
    if any(setting["c_divs"] != base["c_divs"] for setting in settings):
        raise PortSpecError("its retune settings do not share one set of C counters, which its phase needs")
    stretch = [base["vco_hz"] / setting["vco_hz"] for setting in settings]
    if min(stretch, default=1.0) < 1.0:
        raise PortSpecError("a retune setting is faster than the PLL's own, the one the fit times")
    return max(stretch, default=1.0)


def sdram_capture_problems(pll, table, profiles, where):
    """Why the core PLL cannot clock the capture a table names."""
    index, capture = table["controller_clock"], table["capture_clock"]
    if capture >= len(pll.outputs):
        return [f"{where}: the core PLL has no output {capture}"]
    controller, clock = pll.outputs[index], pll.outputs[capture]
    if clock.frequency_mhz != controller.frequency_mhz or clock.duty_cycle != 50 or controller.duty_cycle != 50:
        return [f"{where}: outclk_{capture} is not outclk_{index}'s rate, both at half duty"]
    plan = None
    if pll.has_reconfig:
        if not profiles:
            return [f"{where}: capture_clock on a retuned PLL needs its settings in {RECONFIG_PROFILES_FILE}"]
        if controller.phase_ps:
            return [f"{where}: outclk_{index} has a phase, which the outputs of a retuned PLL do not keep"]
        try:
            plan = pll_plan(pll, mode="hvio-reconfig", reconfig_profiles=profiles, capture=capture)
            retune_stretch(plan)
        except PortSpecError as error:
            return [f"{where}: capture_clock: {error}"]
    try:
        timing = sdram_capture_timing(pll, table, where, plan)
    except PortSpecError as error:
        return [str(error)]
    if plan is not None and timing.handoff_ps > timing.period_ps:
        # Its hold check would shrink as a slower setting stretches the clocks.
        return [f"{where}: on a retuned PLL the hand-off must come within a clock of the capture edge; "
                f"take it on the edge half a clock earlier than read_clock {table['read_clock']:g}"]
    return []


def sdram_controller_problems(pll, table, profiles, where):
    """The settings in which the controller clock runs faster than the chips allow at its CAS latency."""
    index, latency = table["controller_clock"], table["cas_latency"]
    if index >= len(pll.outputs):
        return [f"{where}: the core PLL has no output {index}"]
    if "capture_clock" in table:
        problems = sdram_capture_problems(pll, table, profiles, where)
        if problems:
            return problems
    forwarded = sdram_forwarded_clock(table)
    if forwarded != index:
        if forwarded >= len(pll.outputs):
            return [f"{where}: the core PLL has no output {forwarded}"]
        if profiles:
            return [f"{where}: forwarded_clock needs a PLL that is not retuned"]
        controller, pin = pll.outputs[index], pll.outputs[forwarded]
        if pin.frequency_mhz != controller.frequency_mhz or pin.duty_cycle != 50:
            return [f"{where}: outclk_{forwarded} is not outclk_{index}'s rate at half duty"]
        if table["read_clock"] != int(table["read_clock"]):
            return [f"{where}: forwarded_clock takes a read on a rising edge"]
        if sdram_pin_phase_ps(pll, table) <= 0:
            return [f"{where}: the pin's clock rises with outclk_{index}"]
    settings = [("setting 0", pll.outputs[index].frequency_mhz * 1e6)]
    settings += [(f"K={entry['k']}", float(entry["targets_hz"][index])) for entry in profiles or ()]
    tck_ns = SDRAM_CAS[latency]["tck_ns"]
    return [f"{where}: outclk_{index} runs at {hz / 1e6:.6f} MHz in {label}; CAS latency {latency} allows "
            f"{1e3 / tck_ns:.3f} MHz at most on the board's IS42VM16320G-6"
            for label, hz in settings if hz * tck_ns > 1e9 * (1 + 1e-9)]


def _capture_problems(table, captures, where):
    """Why the core's fes_sdram_capture instances do not fit its table."""
    if table is None or "capture_clock" not in table:
        return [f"{found}: the core reads through the shell's capture, but {where} names no capture_clock"
                for found, _ in captures]
    if len(captures) != 1:
        return [f"{where} names a capture_clock, so the core reads through one fes_sdram_capture; found "
                + ("; ".join(found for found, _ in captures) or "none")]
    (found, falling), half = captures[0], int(table["read_clock"] * 2) % 2
    if falling != half:
        return [f"{found}: FALLING is {falling}, but {where}'s read_clock {table['read_clock']:g} is a "
                f"{'falling' if half else 'rising'}-edge hand-off"]
    return []


def _sdram_problems(core_id, sdram, drives_sdram, pll, profiles, captures=()):
    """Why a port's SDRAM table does not fit its core: missing, unneeded, too fast a controller,
    or a capture the core and the table do not agree on."""
    where = PORT_SDRAM
    if drives_sdram and sdram is None:
        return [f"the core drives SDRAM_* and has no reviewed {where}: the shell cannot time its read without it"]
    if not drives_sdram and sdram is not None:
        return [f"{where} declares an SDRAM read, but the core ties SDRAM_* off"]
    problems = _capture_problems(sdram[1] if sdram is not None else None, captures, where)
    return problems + (sdram_controller_problems(pll, sdram[1], profiles, where) if sdram is not None else [])


def check_reviewed(tree, core_id):
    """Every reason the port's reviewed files (its fes/port.sdc, fes/sdram.toml and fes/ddram.toml) refuse it.

    The producer's --check-only calls this beside check_port, which reads the tree alone."""
    tree = Path(tree).resolve()
    problems = []
    try:
        port_sdc(tree)
    except PortSpecError as error:
        problems.append(str(error))
    try:
        sdram = port_sdram(tree)
        drives = not set(SDRAM_OUTPUTS) <= _emu_tie_offs(tree)[1]
        pll = port.core_pll(tree) if sdram is not None and drives else None
        profiles = load_reconfig_profiles(tree) if pll is not None and pll.has_reconfig else ()
        problems += _sdram_problems(core_id, sdram, drives, pll, profiles, capture_instances(tree))
    except (PortSpecError, port.PortError) as error:
        problems.append(str(error))
    try:
        ddram = port_ddram(tree)
        if ddram is not None:
            pll = port.core_pll(tree)
            refused = fpga_ddr.problems(ddram, drives_ddram(tree), pll)
            if not refused:
                core_clocks({"pll": pll}, ddram=ddram)
            problems += refused
    except (PortSpecError, port.PortError) as error:
        problems.append(str(error))
    return problems


def sdram_capture_sdc(core_id, table, pll, plan=None):
    """The constraints of a read through the shell's capture: the chips' window at the pin
    registers' edge, and the hand-off to the controller's clock. plan is a retuned PLL's:
    the fit times setting 0, and the hold here covers the others (retune_stretch)."""
    latency, read, index = table["cas_latency"], table["read_clock"], table["capture_clock"]
    timing = sdram_capture_timing(pll, table, core_id, plan)
    stretch = 1.0 if plan is None else retune_stretch(plan)
    tac = SDRAM_CAS[latency]["tac_ns"]
    # A slower setting moves the sample later by its share of the time since the
    # launch, and the next word by its share of one clock. Every other check of
    # the read and of the outputs gains time.
    lost = max(0.0, timing.sample_ps - timing.period_ps) * (stretch - 1.0) / 1000
    toh = math.floor((SDRAM_TOH_NS - lost) * 1000 + 1e-6) / 1000
    retuned = f"""
# The PLL is retuned at run time and this fit times its fastest setting. Every
# setting has the same C counters, so the slowest stretches each period and
# phase by {100 * (stretch - 1.0):.3f}%. Only the hold at the pins loses by it, {lost:.3f} ns: it is
# taken off tOH.""" if stretch > 1.0 else ""
    edge, to, word = ("falling", "-fall_to", "fall") if timing.falling else ("rising", "-rise_to", "rise")
    phase = f"{timing.phase_ps / 1000:.3f}"
    pin_edge, made, rounded = "-rise_to", "", ""
    if plan is not None:
        high, divider = plan["hvio_reconfig"]["capture"]["high"], plan["hvio_reconfig"]["base"]["c_divs"][index]
        pin_edge = "-fall_to"
        made = f"""
# The core retunes this PLL, and then all its outputs rise together. So the
# capture clock is outclk_{index} inverted, and its edge outclk_{index}'s fall, which its C
# counter puts {high} of {divider} VCO periods after that rise."""
        rounded = f"""\
# The analysis takes a duty cycle in whole percents, which puts that fall a
# little off the counter's {phase} ns. Both steps give the difference up in
# setup and in hold. More than 1% of the clock is another count than planned.
set sdram_capture_off [expr {{abs([lindex [get_clock_info -waveform $sdram_capture_clock] 1] - {phase})}}]
if {{$sdram_capture_off > {timing.period_ps / 1e5:.3f}}} {{
    error "{core_id} SDRAM capture clock falls $sdram_capture_off ns off its C counter's edge"
}}
foreach check {{-setup -hold}} {{
    set_clock_uncertainty -add $check -from [get_clocks DRAM_CLK] -to $sdram_capture_clock $sdram_capture_off
    set_clock_uncertainty -add $check -from $sdram_capture_clock -to $sdram_controller $sdram_capture_off
}}
"""
    if timing.handoff_setup == 1:
        how = "the default analysis from the capture clock to the controller's"
        handoff = ""
    else:
        how = ("""the controller's second such edge after the capture edge, a setup multicycle
# of 2 whose hold check stays where it is by default (hold multicycle 0, stated so
# that the exception is whole) and keeps the next capture's word behind that edge""")
        handoff = (f"set_multicycle_path -setup -end 2 -from $sdram_capture {to} $sdram_controller\n"
                   f"set_multicycle_path -hold -end 0 -from $sdram_capture {to} $sdram_controller\n")
    return f"""
# {core_id}'s SDRAM read (its {PORT_SDRAM}) through the shell's capture
# (sys/fes_sdram_capture.v): CAS latency {latency} on a {timing.period_ps / 1000:.3f} ns clock. The chips
# drive the word from tAC <= {tac:.1f} ns after the DRAM_CLK edge {latency - 1} clocks after
# they take READ, and hold it tOH >= {SDRAM_TOH_NS:.1f} ns past the next one (IS42VM16320G-6,
# Rev. 0A, Table 11). The capture registers, in the DQ pins' input cells, run
# on the core PLL's outclk_{index}, {phase} ns after the controller's clock: they
# sample {timing.sample_ps / 1000:.3f} ns after that DRAM_CLK edge, a setup multicycle of {timing.setup} from the
# default, with hold checked at the same edge against the next DRAM_CLK
# edge's word (a hold multicycle of 0, stated). The hand-off register takes
# the captured word on the controller's {edge} edge {read:g} clocks after the edge
# that puts READ on the pins, {timing.handoff_ps / 1000:.3f} ns after the capture edge:
# {how}.{made}
# Only the capture registers read DRAM_DQ, and only the hand-off register
# reads them. No path here is cut or given a delay of its own.
# The outputs' setup is the fitted -6 grade's {SDRAM_CAPTURE_SETUP_NS:.1f} ns (same table) in place of
# the shell's worst-of-grades figure above, for a port read this way only;
# their hold stays as the shell set it.{retuned}
if {{[get_collection_size $sdram_reference] != 1}} {{error "{core_id} declares an SDRAM read but forwards no SDRAM clock"}}
set sdram_controller [get_clocks [get_clock_info -master_clock [get_clocks DRAM_CLK]]]
if {{[get_collection_size $sdram_controller] != 1}} {{error "{core_id} SDRAM controller clock not found"}}
set sdram_capture_clock [get_clocks -nowarn "${{base}}|emu|pll|*_outclk{index}"]
if {{[get_collection_size $sdram_capture_clock] != 1}} {{error "{core_id} SDRAM capture clock not found"}}
set sdram_capture [get_registers -nowarn "${{base}}|emu|*fes_sdram_dq_capture\\[*\\]"]
set sdram_word [get_registers -nowarn "${{base}}|emu|*fes_sdram_dq_{word}\\[*\\]"]
if {{[get_collection_size $sdram_capture] != 16 || [get_collection_size $sdram_word] != 16}} {{
    error "{core_id} SDRAM capture registers changed"
}}
foreach_in_collection load [get_fanouts $sdram_data] {{
    if {{![string match {{*fes_sdram_dq_capture\\[*\\]}} [get_node_info -name $load]]}} {{
        error "{core_id} reads DRAM_DQ outside the shell's capture: [get_node_info -name $load]"
    }}
}}
foreach_in_collection load [get_fanouts $sdram_capture] {{
    if {{![string match {{*fes_sdram_dq_{word}\\[*\\]}} [get_node_info -name $load]]}} {{
        error "{core_id} reads the SDRAM capture registers outside the shell's hand-off: [get_node_info -name $load]"
    }}
}}
set_output_delay -clock DRAM_CLK -max {SDRAM_CAPTURE_SETUP_NS:.3f} $sdram_outputs
set_input_delay -clock DRAM_CLK -max {tac:.3f} $sdram_data
set_input_delay -clock DRAM_CLK -min {toh:.3f} $sdram_data
set_multicycle_path -setup -end {timing.setup} -from $sdram_data {pin_edge} $sdram_capture_clock
set_multicycle_path -hold -end 0 -from $sdram_data {pin_edge} $sdram_capture_clock
{handoff}{rounded}""".encode()


def sdram_read_sdc(core_id, table, pll=None, plan=None):
    """The read's constraints for a port's SDRAM table: the chips' window and the capture edge.

    pll is the core's `pll`, which a table with a capture_clock is read against, and
    plan its clock plan when the core retunes it."""
    if "capture_clock" in table:
        return sdram_capture_sdc(core_id, table, pll, plan)
    latency, read = table["cas_latency"], table["read_clock"]
    setup, hold, falling = sdram_read_multicycle(table, core_id)
    edge, to = ("falling", "-fall_to") if falling else ("rising", "-rise_to")
    tac = SDRAM_CAS[latency]["tac_ns"]
    if "forwarded_clock" in table:
        # DRAM_CLK's master is a phase of its own; the controller's clock is
        # the last IOPLL's output of the table's index, whatever the plan
        # made of the PLL (single, _s2 of a cascade).
        index = table["controller_clock"]
        owner = f" (the core PLL's outclk_{index})"
        gap = f"{read - latency + 1:g} capture edges"
        controller = f"""set sdram_controller {{}}
foreach_in_collection clock [get_clocks -nowarn "${{base}}|emu|pll|*_outclk{index}"] {{
    set name [get_clock_info -name $clock]
    if {{![string match "*|u_s1|*" $name]}} {{lappend sdram_controller $name}}
}}
if {{[llength $sdram_controller] != 1}} {{error "{core_id} SDRAM controller clock changed: $sdram_controller"}}
set sdram_controller [get_clocks $sdram_controller]
if {{[get_clock_info -master_clock [get_clocks DRAM_CLK]] eq [get_clock_info -name $sdram_controller]}} {{
    error "{core_id} forwards its controller clock, not the clock its table names"
}}"""
    else:
        owner = " (DRAM_CLK's master)"
        gap = f"{read - latency + 0.5:g} clocks"
        controller = "set sdram_controller [get_clocks [get_clock_info -master_clock [get_clocks DRAM_CLK]]]"
    return f"""
# {core_id}'s SDRAM read (its {PORT_SDRAM}): CAS latency {latency}; the
# controller takes the word on the {edge} edge {read:g} clocks after the edge
# that puts READ on the pins. The chips drive it from tAC <= {tac:.1f} ns after
# the DRAM_CLK edge {latency - 1} clocks after they take READ, and hold it
# tOH >= {SDRAM_TOH_NS:.1f} ns past the next one (IS42VM16320G-6, Rev. 0A,
# Table 11). The capture edge is {gap} after that DRAM_CLK
# edge: a setup multicycle of {setup} from the default. Hold is checked at that
# edge against the next DRAM_CLK edge's word (a hold multicycle of 0, stated).
# Only registers on the controller clock{owner} take it, and
# only on that edge; any other capture of DRAM_DQ keeps the default analysis.
if {{[get_collection_size $sdram_reference] != 1}} {{error "{core_id} declares an SDRAM read but forwards no SDRAM clock"}}
{controller}
if {{[get_collection_size $sdram_controller] != 1}} {{error "{core_id} SDRAM controller clock not found"}}
set_input_delay -clock DRAM_CLK -max {tac:.3f} $sdram_data
set_input_delay -clock DRAM_CLK -min {SDRAM_TOH_NS:.3f} $sdram_data
set_multicycle_path -setup -end {setup} -from $sdram_data {to} $sdram_controller
set_multicycle_path -hold -end {hold} -from $sdram_data {to} $sdram_controller
""".encode()


def shell_sdc(shell, core_id, reviewed, sdram=None, pll=None, plan=None):
    """The constraints the build applies: the shell's, the port's SDRAM read, then its reviewed ones."""
    if sdram is not None:
        shell += sdram_read_sdc(core_id, sdram[1], pll, plan)
    if reviewed is None:
        return shell
    return (shell + f"\n# {core_id}'s reviewed constraints (its {PORT_SDC}).\n".encode()
            + reviewed)


@dataclass(frozen=True)
class CoreClock:
    """One of the core's PLL modules as the shell builds it: the port's module
    name (pll, pll2), the generated module that replaces it, its settings, the
    IOPLL arrangement chosen for them and the IP that arrangement needs."""
    name: str
    module: str
    pll: port.CorePll
    plan: dict
    requests: dict

    @property
    def mode(self):
        return self.plan["mode"]

    @property
    def request(self):
        """What the build record names: the IOPLL's parameters, or every IP's for a multi-IOPLL plan."""
        return self.requests[self.module] if self.mode == "single" else self.requests


def core_clocks(plls, *, pll_mode="auto", single_tol_ppm=50.0, reconfig_profiles=None, ddram=None, sdram=None):
    """A CoreClock per PLL module. pll_mode applies to `pll`; the retune profiles to the retuned module.

    A reviewed DDRAM table (port_ddram) may ask for `pll` as one IOPLL, and how far off it may then be.
    A reviewed SDRAM table (port_sdram) may name an output of `pll` as its capture clock."""
    limit = ddram[1].get(fpga_ddr.SINGLE_PLL) if ddram is not None and pll_mode == "auto" else None
    capture = sdram[1]["capture_clock"] if sdram_captures(sdram) else None
    clocks = []
    for name, pll in plls.items():
        single = name == "pll" and limit is not None
        if name == "pll" and PLL_START == "single":  # SCRATCH
            single, limit = True, 60
        plan = pll_plan(pll, mode="single" if single else pll_mode if name == "pll" else "auto",
                        single_tol_ppm=single_tol_ppm,
                        reconfig_profiles=reconfig_profiles if pll.has_reconfig else None,
                        capture=capture if name == "pll" else None)
        if single and plan["single"]["max_err_ppm"] > limit:
            raise PortSpecError(f"{fpga_ddr.TABLE}: {fpga_ddr.SINGLE_PLL} is {limit}, but one IOPLL is "
                                f"{plan['single']['max_err_ppm']:.1f} ppm off the core's clocks")
        module = CORE_PLL_MODULES[name]
        clocks.append(CoreClock(name, module, pll, plan, pll_ip_requests(pll, plan, module)))
    return tuple(clocks)


def port_spec(tree, core_id, *, pll_mode="auto", single_tol_ppm=50.0, reconfig_profiles=None):
    """The machine board spec of one port: this module's constants with the port's files."""
    tree = Path(tree).resolve()
    if not re.fullmatch(r"mister\.[a-z0-9][a-z0-9-]*", core_id or ""):
        raise PortSpecError("a port's core id is mister.<name>")
    profiles = reconfig_profiles if reconfig_profiles is not None else load_reconfig_profiles(tree)
    files, plls, problems = _inspect(tree, reconfig_profiles=profiles)
    if problems:
        raise PortSpecError("; ".join(problems))
    pll_sources = [path for name in plls
                   for path in (tree / f"rtl/{name}.v", *sorted((tree / f"rtl/{name}").glob("*_0002.v")))]
    if (tree / "rtl/pll_cfg.v").is_file():
        pll_sources.append(tree / "rtl/pll_cfg.v")
    if (tree / "rtl/pll_cfg").is_dir():
        pll_sources.extend(sorted(p for p in (tree / "rtl/pll_cfg").rglob("*") if p.is_file()))
    if reconfig_profiles is None and (tree / RECONFIG_PROFILES_FILE).is_file():
        pll_sources.append(tree / RECONFIG_PROFILES_FILE)
    pll_files = {path.relative_to(tree).as_posix(): path.read_bytes() for path in pll_sources}
    ddram = port_ddram(tree)
    if ddram is not None and (problems := fpga_ddr.problems(ddram, drives_ddram(tree), plls["pll"])):
        raise PortSpecError("; ".join(problems))
    sdram = port_sdram(tree)
    clocks = core_clocks(plls, pll_mode=pll_mode, single_tol_ppm=single_tol_ppm, reconfig_profiles=profiles,
                         ddram=ddram, sdram=sdram)
    spec = types.ModuleType("de25_mister_port_" + core_id.replace(".", "_").replace("-", "_"))
    spec.__doc__ = __doc__
    for name in ("NAME", "DIRECTORY", "COMPONENT", "SDC", "MINIMAL_SCANOUT", "WINDOW", "MODELS", "ASSIGNMENTS",
                 "BOARD_SDRAM", "STEREO_AUDIO", "SDRAM_PADS", "MACHINE_HZ", "PLL_IP", "PLL_PARAMETERS",
                 "SDRAM_CLOCKS", "PLL_COMMENT", "PARENT_SHA256", "SOURCES", "IP_FILES", "MACHINE_CLOCK_PIN"):
        setattr(spec, name, globals()[name])
    spec.CORE_ID = core_id
    # Where the core keeps its memory, as the build record names it: its own
    # block RAM, or the board SDRAM when it drives SDRAM_*.
    spec.GUEST_MEMORY = "core-block-ram" if set(SDRAM_OUTPUTS) <= _emu_tie_offs(tree)[1] else "board-sdram"
    spec.board = board
    spec.port_tree = tree
    spec.port_files = files
    spec.clocks = clocks
    spec.IP_FILES = tuple(name + ".ip" for clock in clocks for name in clock.requests)
    # What identifies the port in a build, beside the board's captured sources.
    spec.EXTERNAL_SHA256 = {"port/" + name: sha(data) for name, (_, data) in sorted(files.items())}
    # The VHDL standard and Verilog macros the core's own project names.
    top = _emu_tie_offs(tree)[0]
    vhdl = port.vhdl_input_version(top)
    spec.LANGUAGE_ASSIGNMENTS = (("VHDL_INPUT_VERSION", vhdl),) if vhdl else ()
    rotates = port.screen_rotate(top)
    port_macros = port.verilog_macros(top)
    spec.VERILOG_MACROS = port_macros
    # Gives emu, and the shell's instance of it, the ports screen_rotate drives.
    if rotates:
        spec.MODELS = {"port": "MISTER_FB"}
    effective_macros = (("MISTER_FB=1",) if rotates else ()) + port_macros
    if effective_macros:
        spec.EXTERNAL_SHA256["port-project/VERILOG_MACRO"] = sha("\n".join(effective_macros).encode())
    if vhdl:
        spec.EXTERNAL_SHA256["port-project/VHDL_INPUT_VERSION"] = sha(vhdl.encode())
    spec.EXTERNAL_SHA256.update({"port-pll/" + name: sha(data) for name, data in sorted(pll_files.items())})
    for clock in clocks:
        spec.EXTERNAL_SHA256[f"port-{clock.name}/request.json"] = sha(json.dumps(clock.request, sort_keys=True).encode())
        if clock.mode == "hvio-reconfig" and clock.plan["hvio_reconfig"]["profiles"]:
            spec.EXTERNAL_SHA256["port-pll/reconfig-profiles.json"] = sha(
                json.dumps(clock.plan["hvio_reconfig"]["profiles"], sort_keys=True, separators=(",", ":")).encode()
            )
    spec.component_files = lambda sources: component_files(spec, sources)
    from boards.de25nano.scanout import machine_findings
    spec.PORT_SIGNOFF = machine_findings.port_table_bytes(tree)
    # The signoff table travels with the project, so the findings review reads
    # the bytes this build pinned (machine_findings.PORT_TABLE_COPY).
    signoff = {machine_findings.PORT_TABLE_COPY_NAME: spec.PORT_SIGNOFF} if spec.PORT_SIGNOFF is not None else {}
    # Quartus reads a memory initialisation file named relative to the project,
    # as an upstream MiSTer project's own directory holds them: put the port's
    # data files there at the paths its HDL names.
    spec.project_files = lambda sources: {**{name: data for name, (kind, data) in files.items()
                                             if PurePosixPath(name).suffix.lower() in DATA_SUFFIXES}, **signoff}
    spec.PORT_SDC = port_sdc(tree)
    spec.PORT_SDRAM = sdram
    # The SDRAM table's controller clock is an output of the core's `pll`.
    pll = plls["pll"]
    problems = _sdram_problems(core_id, spec.PORT_SDRAM, spec.GUEST_MEMORY == "board-sdram", pll,
                               profiles if pll.has_reconfig else None, capture_instances(tree))
    if not problems and sdram_captures(spec.PORT_SDRAM) and clocks[0].mode not in ("single", "hvio-reconfig"):
        # The capture clock is timed against the controller's, an output of the same IOPLL.
        problems.append(f"{PORT_SDRAM}: capture_clock needs the core's pll built as one IOPLL; "
                        f"its clock plan is {clocks[0].mode}")
    retuned = clocks[0].plan if clocks[0].mode == "hvio-reconfig" else None
    spec.PORT_DDRAM = ddram
    if problems:
        raise PortSpecError("; ".join(problems))
    if spec.PORT_DDRAM is not None:
        spec.FPGA_DDR_HZ = fpga_ddr.clock_hz(spec.PORT_DDRAM, pll)
        spec.SOURCES = SOURCES | fpga_ddr.SOURCES
        spec.board = fpga_ddr.Board(board, load(HERE.parent / "ramtest/build.py", "de25_mister_shell_ramtest"))
    spec.sdc_bytes = lambda sources: shell_sdc(
        sources[SDC] + (sources[fpga_ddr.SHELL + fpga_ddr.SDC] if spec.PORT_DDRAM is not None else b""),
        core_id, spec.PORT_SDC, spec.PORT_SDRAM, pll, retuned)
    spec.generate_ip = lambda project, tool: generate_ip(spec, project, tool)
    spec.record_parameters = lambda root: record_parameters(spec)
    # What the shared producer's tool locator reads from a spec.
    spec.HERE, spec.load = HERE, load
    return spec


def fileset(files):
    """The _hw.tcl lines that add the port's files and the shell's sys/ to the component."""
    lines = []
    for name, (kind, _) in sorted(files.items()):
        top = "PATH port/" + name
        lines.append(f"add_fileset_file port/{name} {kind} {top}\n")
    return "".join(lines)


def component_files(spec, sources):
    """The component's own files; the board adds the shared shell and the session display."""
    files, derived = {}, {}
    for name in SHELL_RTL:
        files[name] = sources[SHELL + name]
    for name in WINDOW_SHARED_FILES:
        files[name] = sources[BOARD + "shared-rtl/" + name]
    files["fes_de25_hps_window_control.v"] = sources[BOARD + "shared-rtl/fes_de25_hps_window_control.v"]
    files["fes_hps_ddr_guard.v"] = sources[COMMON + "rtl/fes_hps_ddr_guard.v"]
    files["fes_audio_capture_fifo.v"] = sources[COMMON + "rtl/fes_audio_capture_fifo.v"]
    files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"]
    files["generated/fes_mister_shell.vh"] = sources[SHELL + "generated/fes_mister_shell.vh"]
    port_files = dict(spec.port_files)
    port_files["sys/hps_io.sv"] = ("SYSTEM_VERILOG", sources[SHELL + "sys/hps_io.sv"])
    port_files["sys/emu_ports.vh"] = ("VERILOG_INCLUDE", sources[SHELL + "sys/emu_ports.vh"])
    if sdram_captures(spec.PORT_SDRAM):
        # The capture, and SDRAM_CLK from the pin's own DDIO cell, which its
        # sample point was measured with.
        port_files["sys/altddio_out.v"] = ("VERILOG", sources[SHELL + "sys/altddio_out_cell.v"])
        port_files["sys/fes_sdram_capture.v"] = ("VERILOG", sources[SHELL + "sys/fes_sdram_capture.v"])
    else:
        port_files["sys/altddio_out.v"] = ("VERILOG", sources[SHELL + "sys/altddio_out.v"])
    for name in SYS_HELPERS:
        port_files["sys/" + name] = ("SYSTEM_VERILOG", sources[SHELL + "sys/" + name])
    port_files["build_id.v"] = ("VERILOG_INCLUDE", ('`define BUILD_DATE "' + BUILD_DATE + '"\n').encode())
    for clock in spec.clocks:
        helpers = ("fes_pll_diag.v",) if PLL_START == "single" and clock.name == "pll" else ()
        if clock.mode == "cascade":
            helpers = ("fes_clock_cascade_ctrl.v", "fes_pll_reconfig_hvio.v", "fes_pll_diag.v")
        elif clock.mode == "hvio-cdiv":
            helpers = ("fes_hvio_cdiv_mod.v", "fes_dps_hvio_avl.v")
        elif clock.mode == "hvio-reconfig":
            helpers = (("fes_clock_cascade_ctrl.v",) if clock.plan["hvio_reconfig"].get("stage1") else ()) + (
                "fes_pll_reconfig_hvio.v",)
            port_files[f"sys/{CORE_PLL_CFG_MODULE}.v"] = ("VERILOG", render_pll_cfg_wrapper(clock.pll, clock.plan))
        for name in helpers:
            port_files["sys/" + name] = ("VERILOG", sources[CLOCK + name])
        if clock.mode != "single":
            port_files[f"sys/{clock.module}.v"] = ("VERILOG",
                                                   render_core_pll_wrapper(clock.pll, clock.plan, clock.module))
    for name, (_, data) in port_files.items():
        files["port/" + name] = data
    template = sources[SHELL + "fes_de25_mister_shell_hw.tcl"].decode()
    if template.count(PORT_FILES_MARKER) != 1:
        raise ValueError("MiSTer shell component template lost its port-file marker")
    template = template.replace(PORT_FILES_MARKER, fileset(port_files))
    if template.count(SDRAM_CHIPS_PARAMETER) != 1:
        raise ValueError("MiSTer shell component template lost its SDRAM_CHIPS parameter")
    template = template.replace(SDRAM_CHIPS_PARAMETER,
                                f"add_parameter SDRAM_CHIPS INTEGER {sdram_chips(spec.PORT_SDRAM)}\n")
    files["fes_de25_mister_shell_hw.tcl"] = template.encode()
    if spec.PORT_DDRAM is not None:
        files = fpga_ddr.component_files(files, sources)
        derived["fes_de25_mister_shell.v"] = {
            "original": "fes_de25_mister_shell.v", "derived": "fes_de25_mister_shell.v",
            "original_sha256": sha(sources[SHELL + "fes_de25_mister_shell.v"]),
            "derived_sha256": sha(files["fes_de25_mister_shell.v"])}
    derived["fes_de25_mister_shell_hw.tcl"] = {
        "original": "fes_de25_mister_shell_hw.tcl", "derived": "fes_de25_mister_shell_hw.tcl",
        "original_sha256": sha(sources[SHELL + "fes_de25_mister_shell_hw.tcl"]),
        "derived_sha256": sha(files["fes_de25_mister_shell_hw.tcl"]), "port_files": len(port_files)}
    return files, derived


def ip_deploy(quartus):
    """Platform Designer's IP generator beside an authenticated quartus_sh."""
    tool = Path(quartus).resolve().parents[2] / "qsys/bin/ip-deploy"
    if not tool.is_file() or not os.access(tool, os.X_OK):
        raise ValueError("missing Platform Designer ip-deploy beside " + str(quartus))
    return tool


IPXACT = {"i": "http://www.accellera.org/XMLSchema/IPXACT/1685-2014",
          "a": "http://www.altera.com/XMLSchema/IPXact2014/extensions"}


def ip_parameters(data):
    tree = ET.fromstring(data)
    return {item.get("parameterId"): item.findtext("i:value", namespaces=IPXACT)
            for item in tree.findall(".//a:altera_module_parameters/i:parameters/i:parameter", IPXACT)}


def ip_clock_rates(data):
    """Each output clock interface's rate in Hz, as the IP implements it."""
    tree = ET.fromstring(data)
    rates = {}
    for interface in tree.findall(".//i:busInterfaces/i:busInterface", IPXACT):
        name = interface.findtext("i:name", namespaces=IPXACT)
        for parameter in interface.findall("i:parameters/i:parameter", IPXACT):
            if parameter.get("parameterId") == "clockRate" and name.startswith("outclk"):
                rates[int(name[6:])] = int(parameter.findtext("i:value", namespaces=IPXACT))
    return rates


def generate_ip(spec, project, quartus):
    """The IP a port's own project needs, written just before its Qsys systems are generated."""
    if spec.PORT_DDRAM is not None:
        spec.board.generate_system(project, quartus)
    return generate_core_plls(spec, project, quartus)


def same_ip_value(written, requested):
    """Whether Quartus kept a requested parameter: it writes 75.000000 back as 75.0."""
    if written == requested:
        return True
    try:
        return Decimal(written) == Decimal(requested)
    except (InvalidOperation, TypeError):
        return False


def generate_core_plls(spec, project, quartus):
    """Write every core PLL module's IOPLL IP into the project; return what each achieved, by module name."""
    return {clock.name: _generate_core_pll(clock, project, quartus) for clock in spec.clocks}


def _generate_core_pll(clock, project, quartus):
    deployed = {}
    for module_name, request_params in clock.requests.items():
        target = project / (module_name + ".ip")
        if target.exists():
            raise ValueError("the core PLL is generated once per project: " + target.name)
        arguments = [str(ip_deploy(quartus)), "--component-name=altera_iopll", "--output-name=" + module_name,
                     "--family=Agilex 5", "--part=" + DEVICE_PART, "--output-directory=" + str(project)]
        arguments += ["--component-parameter=" + key + "=" + value for key, value in sorted(request_params.items())]
        # The board calls this inside its Quartus lease.
        subprocess.run(arguments, cwd=project, check=True)
        if not target.is_file():
            raise ValueError("ip-deploy wrote no " + target.name)
        parameters = ip_parameters(target.read_bytes())
        for key, value in request_params.items():
            if not same_ip_value(parameters.get(key), value):
                raise ValueError(f"generated core PLL {target.name} differs from its request: {key}={parameters.get(key)!r}")
        deployed[module_name] = {
            "sha256": sha(target.read_bytes()),
            "request": dict(request_params),
            "rates": ip_clock_rates(target.read_bytes()),
        }
    mode, pll, module = clock.mode, clock.pll, clock.module
    if mode == "hvio-cdiv":
        h = clock.plan["hvio_cdiv"]
        requested = round(pll.outputs[0].frequency_mhz * 1e6)
        achieved = [{"index": 0, "requested_hz": requested, "achieved_hz": round(h["achieved_hz"]),
                     "error_ppm": round(h["err_ppm"], 3),
                     "slot_cycles": h["slot_cycles"], "mod_num": h["mod_num"], "mod_den": h["mod_den"]}]
    else:
        # The IOPLL whose outputs are the core's clocks.
        rates = deployed[{"single": module, "cascade": module + "_s2", "hvio-reconfig": module + "_hvio"}[mode]]["rates"]
        achieved = []
        for output in pll.outputs:
            if output.index not in rates:
                raise ValueError(f"generated {mode} PLL {module} has no output {output.index}")
            requested = round(output.frequency_mhz * 1e6)
            achieved.append({"index": output.index, "requested_hz": requested, "achieved_hz": rates[output.index],
                             "error_ppm": round((rates[output.index] - requested) * 1e6 / requested,
                                                1 if mode == "single" else 3)})
    if mode == "single":
        return {"mode": mode, "sha256": deployed[module]["sha256"], "request": deployed[module]["request"],
                "outputs": achieved}
    result = {"mode": mode,
              "ip_files": {name + ".ip": {"sha256": info["sha256"], "request": info["request"]}
                           for name, info in deployed.items()},
              "outputs": achieved}
    if mode == "hvio-reconfig":
        result["profiles"] = len(clock.plan["hvio_reconfig"]["profiles"])
    return result


def prepare(spec, archive, output, revision=None, *, package_build_id=None, seed=1):
    return spec.board.prepare(spec, archive, output, revision, "port", package_build_id=package_build_id, seed=seed)


def build(spec, archive, output, revision, quartus_root, *, action="build", package_build_id=None, seed=1):
    """Select, generate and compile one port; return the SOF, or the project for `project`."""
    output, scanout, combined, hps, display = prepare(spec, archive, output, revision,
                                                      package_build_id=package_build_id, seed=seed)
    if action == "project":
        return output
    tool, version = hps.BOARD_BUILD.locate_quartus(quartus_root)
    spec.board.generate(spec, output, scanout, combined, hps, display, tool, version)
    if action == "generate":
        return output
    return spec.board.compile_board(spec, output, scanout, hps, display, tool)


# ------------------------------------------------------------ producer
# The port producer (../producers/build_mister_port_package.py) owns the
# fork, its pin and its licence gate; this module owns the build, its record
# and its package, through the standard machines' producer.
PORT_RECIPE = "boards/de25nano/producers/build_mister_port_package.py"
SHELL_RECIPE = "boards/de25nano/mister_shell/build.py"
# The board interfaces a port package requires besides fes.mister-shell.
# fes.gamepad is the core's joystick 0: the runtime maps the pad to it through
# the core's own jn line, as Main_MiSTer does.
SHELL_INTERFACES = ("fes.video.fixed-720p60", "fes.audio.pcm-s16-stereo-48k", "fes.video.session-display",
                    "fes.fabric.video.display-plane", "fes.gamepad")
# 1.3 wires raw FV56 HPS DDR capture in place of the fabric scaler.
CAPTURE_INTERFACES = (("fes.fabric.de25-hps-window", 1, 0, True),
                      ("fes.memory.hps-ddr", 1, 0, True),
                      ("fes.capture.de25-native", 1, 0, False))
# A port that names file types (fes/port.toml media_profile.extensions) also
# requires these: the runtime sends a file to the core as Main_MiSTer does.
FILE_INTERFACES = ("fes.media.blob", "fes.media.blob-stream")
# A port that lists this in fes/port.toml interfaces takes a keyboard: the
# runtime sends hps_io the keys as Main_MiSTer does. Any other core has none,
# so a console core's keys stay pad buttons.
KEYBOARD_INTERFACE = ("fes.keyboard.hid", 1, 0)
# An arcade port that lists this has each game's picture turned as its MRA's
# rotation tag says, whatever rotation the core reports.
ROTATION_INTERFACE = ("fes.arcade.rotation", 1, 0)
# hps_io's keyboard outputs, connected to something.
KEYBOARD_PORT = re.compile(r"\.\s*ps2_(?:key|kbd_clk_out)\s*\(\s*[^)\s]")


def _declared(metadata, interface):
    """Whether the port metadata lists this opt-in interface; any version but its own is refused."""
    for item in (metadata or {}).get("interfaces") or ():
        if item["id"] == interface[0]:
            if (item["major"], item["minor"]) != interface[1:]:
                raise PortSpecError("fes.mister-shell offers {} {}.{} only".format(*interface))
            return True
    return False


def _keyboard_problems(tree, top):
    """What stops a port that declares the keyboard from having one."""
    source = Path(tree) / "fes/port.toml"
    if not source.is_file():
        return []
    try:
        if not _declared(tomllib.loads(source.read_text()), KEYBOARD_INTERFACE):
            return []
    except (PortSpecError, tomllib.TOMLDecodeError) as error:
        return [f"fes/port.toml: {error}"]
    if KEYBOARD_PORT.search(COMMENTS.sub("", top.read_text(errors="replace"))):
        return []
    return [f"fes/port.toml lists fes.keyboard.hid, but {top.name} connects neither ps2_key nor ps2_kbd_clk_out of hps_io"]


def port_interfaces(metadata=None):
    """The interfaces a port package requires or offers, each (id, major, minor[, required])."""
    files = bool(((metadata or {}).get("media_profile") or {}).get("extensions"))
    return (*((name, 1, 0) for name in SHELL_INTERFACES), ("fes.fabric.de25-scanout", 1, 3),
            *CAPTURE_INTERFACES,
            *((name, 1, 0) for name in (FILE_INTERFACES if files else ())),
            *(item for item in (KEYBOARD_INTERFACE, ROTATION_INTERFACE) if _declared(metadata, item)))


def _machine(spec=None, port_source=None, root=None):
    from boards.de25nano.producers import build_machine_package as machine
    root = Path(root or HERE.parents[2]).resolve()
    recipe = PORT_RECIPE if (root / PORT_RECIPE).is_file() else SHELL_RECIPE
    selected = spec if spec is not None else sys.modules[__name__]
    fields = port_source.manifest_fields() if port_source is not None else {}
    core_id = getattr(selected, "CORE_ID", "mister.unselected")

    class PortMachine(machine.Machine):
        def spec(self, root):
            return selected

        def manifest(self, record, payload):
            fields = json.loads(record)
            parameters = fields["parameters"]
            # A port's licence and corresponding-source notice (ADR 0011).
            source = {"source": port_source.manifest_source()} if port_source is not None else {}
            meta = port_source.metadata if port_source is not None else {}
            extra = {k: meta[k] for k in ("media", "firmware") if k in meta}
            fmt = 6 if extra else 2
            return machine.encode_manifest({"format": fmt, **source, **extra,
                "core": {"id": parameters["core_id"], "name": self.name, "version": self.version,
                         "description": self.descriptions[parameters["model"]]},
                "target": {"platform": "de25_nano", "device": machine.DEVICE,
                           "programming_profile": parameters["programming_profile"]},
                "payload": {"file": "core.rbf", "size": payload.stat().st_size, "sha256": machine.sha(payload)},
                "abi": {"id": INTERFACE[0], "major": INTERFACE[1], "minor": INTERFACE[2]},
                "interfaces": [{"id": name, "major": major, "minor": minor,
                                "required": bool(required[0]) if required else True}
                               for name, major, minor, *required in port_interfaces(
                                   port_source.metadata if port_source is not None else None)],
                "build": {"id": machine.build_identity(record), "repository": fields["repository"],
                          "revision": fields["revision"], "recipe_sha256": fields["recipe_sha256"],
                          "toolchain": "; ".join(f"{name} {value}" for name, value in sorted(fields["tools"].items()))}})

    return PortMachine(recipe=recipe, directory=DIRECTORY, core_id=core_id, rom_id=None,
                       name=fields.get("name") or core_id, version=fields.get("version") or "unversioned",
                       descriptions={"port": fields.get("description") or "MiSTer core port " + core_id},
                       interfaces=(INTERFACE,), programming_profile=PROGRAMMING_PROFILE,
                       guest_memory=getattr(selected, "GUEST_MEMORY", "core-block-ram"), shell=SHELL_INTERFACES)


def _port_spec(port_source, core_id=None):
    spec = port_spec(port_source.tree, core_id or port_source.core_id)
    if core_id is not None and core_id != port_source.core_id:
        raise PortSpecError("the port's core id differs from its source's")
    provenance = port_source.provenance()
    spec.record_parameters = lambda root: record_parameters(spec, provenance)
    return spec


def authenticate(root, *, cache_root=None, gpu_router=None):
    """The authenticated Quartus tools a port build records."""
    return _machine(root=root).authenticate(root, cache_root=cache_root, gpu_router=gpu_router)


def create_build_record(root, repository, revision, identities, execution, captured=None, *,
                        port, identity_version=2, seed=1):
    """A port's build record: the standard machine record with the port's provenance and PLL."""
    spec = _port_spec(port)
    return _machine(spec, port, root).create_build_record(
        root, repository, revision, identities, execution, captured, model="port",
        identity_version=identity_version, seed=seed)


def build_port(port_tree, *, core_id, port, root, repository=None, revision=None, cache_root=None,
               quartus_root=None, vendor_archive=None, **options):
    """Build, review and package one port at its checked source."""
    if Path(port_tree).resolve() != Path(port.tree).resolve():
        raise PortSpecError("the port tree differs from its source's")
    spec = _port_spec(port, core_id)
    return _machine(spec, port, root).build(
        root=root, quartus_root=quartus_root if quartus_root is not None else os.environ.get("QUARTUS_ROOTDIR", ""),
        vendor_archive=vendor_archive, model="port", cache_root=cache_root, **options)


def producer_main(argv, port_build):
    parser = argparse.ArgumentParser(description="Build one MiSTer port for the DE25 (fes.mister-shell 1.1)")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    parser.add_argument("--license-file", type=Path)
    parser.add_argument("--vendor-archive", type=Path, default=os.environ.get("FES_DE25_VENDOR_ARCHIVE") or None)
    parser.add_argument("--identity-version", type=int, choices=(2,), default=2)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--package-output", type=Path)
    parser.add_argument("--compile-only", action="store_true")
    parser.add_argument("--seed", type=int, default=1)
    args = parser.parse_args(argv)
    try:
        print(port_build(quartus_root=args.quartus_root, license_file=args.license_file,
                         vendor_archive=args.vendor_archive, output=args.output,
                         package_output=args.package_output, compile_only=args.compile_only, seed=args.seed))
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-mister-shell: " + str(error) + "\n")


def main(argv=None, *, port_build=None):
    """The diagnostic project/generate/build CLI, or the port producer's when it passes port_build."""
    if port_build is not None:
        return producer_main(argv, port_build)
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    parser.add_argument("action", choices=("check", "plan", "project", "generate", "build"),
                        help="check: list every reason 1.1 refuses the port, and build nothing; "
                             "plan: print the port's clock plan and each output's error, and build nothing")
    parser.add_argument("--port", type=Path, required=True,
                        help="the port's tree (upstream-shaped, its sys/ removed or ignored)")
    parser.add_argument("--core-id", default=None, help="mister.<name>")
    parser.add_argument("--vendor-archive", type=Path, default=os.environ.get("FES_DE25_VENDOR_ARCHIVE") or None)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--pll-mode", choices=("auto", "single", "cascade", "hvio-cdiv", "hvio-reconfig"), default="auto")
    parser.add_argument("--reconfig-profiles", type=Path, default=None,
                        help="JSON list of {k, targets_hz} profiles for fractional hvio-reconfig cores")
    args = parser.parse_args(argv)
    if args.action == "check":
        try:
            profiles = load_reconfig_profiles(args.port, args.reconfig_profiles) if args.reconfig_profiles is not None else None
            problems = check_port(args.port, reconfig_profiles=profiles)
        except PortSpecError as error:
            problems = [str(error)]
        for problem in problems:
            print("de25-mister-shell: " + problem, file=sys.stderr)
        if problems:
            parser.exit(1)
        print("fes.mister-shell " + ".".join(map(str, INTERFACE[1:])) + " accepts " + str(args.port), flush=True)
        return
    if args.action == "plan":
        try:
            profiles = load_reconfig_profiles(args.port, args.reconfig_profiles) if args.reconfig_profiles is not None else None
            lines = pll_report(args.port, pll_mode=args.pll_mode, reconfig_profiles=profiles)
        except (port.PortError, PortSpecError, ValueError) as error:
            parser.exit(1, "de25-mister-shell: " + str(error) + "\n")
        print("\n".join(lines), flush=True)
        return
    if args.output is None:
        parser.error("the " + args.action + " action needs --output")
    try:
        if args.vendor_archive is None:
            raise ValueError("a DE25 build needs --vendor-archive or FES_DE25_VENDOR_ARCHIVE")
        selected = board.identity()
        revision = selected.get("fes_revision") if args.action != "project" else None
        if args.action != "project" and not revision:
            raise ValueError("a board build requires clean committed source")
        core_id = args.core_id or "mister." + re.sub(r"[^a-z0-9-]+", "-", args.port.resolve().name.lower()).strip("-")
        profiles = load_reconfig_profiles(args.port, args.reconfig_profiles) if args.reconfig_profiles is not None else None
        spec = port_spec(args.port, core_id, pll_mode=args.pll_mode, reconfig_profiles=profiles)
        result = build(spec, args.vendor_archive, args.output, revision, args.quartus_root,
                       action=args.action, seed=args.seed)
        print("fes.mister-shell " + args.action + ": " + str(result), flush=True)
        if board.identity() != selected:
            raise ValueError("source changed during the board build")
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-mister-shell: " + str(error) + "\n")


if __name__ == "__main__":
    main()
