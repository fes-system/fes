#!/usr/bin/env python3
"""Build a MiSTer core port on the DE25 behind fes.mister-shell 1.2 (ADR 0011).

A port is an upstream-shaped MiSTer core (port.py reads it). The shell
replaces its sys/ and its sys_top: the core's `emu` runs as the managed
board's machine component (fes_de25_mister_shell.v), with the shared machine
board's HDMI, display plane, audio and HPS bridge (../machine/board.py). The
core's own PLL is regenerated for Agilex 5 from its altera_pll settings as an
IOPLL whose reference is CLOCK1_50, the 50 MHz machine clock, through the
core clock network. A core that retunes its PLL through sys/pll_cfg gets one
IOPLL for each setting fes/pll.toml lists, and a switch between them (1.2).

`project`, `generate` and `build` select, generate and compile one port as a
diagnostic candidate, as the standard machines' build.py do. The port
producer (../producers/build_mister_port_package.py) calls authenticate,
create_build_record, build_port and main.
"""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path, PurePosixPath
import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import types
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
SHELL = BOARD + "mister_shell/"
NAME = "MiSTer shell"
DIRECTORY = "mister_shell"
COMPONENT = "fes_de25_mister_shell"
INTERFACE = ("fes.mister-shell", 1, 2)
PROGRAMMING_PROFILE = "de25-mister-shell-v1"
SDC = SHELL + "mister-shell-clocks.sdc"
MODELS = {"port": None}
ASSIGNMENTS = ()
# The core's SDRAM_* drive the board's SDRAM pins (1.1); the core drives DQ
# and its output enable itself, through one inout. DDRAM is not offered.
BOARD_SDRAM = True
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
# (Quartus Pro 26.3). It is the standard machine parent with the shell's
# 6-bit computer slave and its SDRAM conduit, DQ one inout: the same ten
# bridge/FIFO inputs, clocks and reset controllers. The shared FIFO reset
# derivation checks it.
PARENT_SHA256 = "28d42219cb73e00a36009587f1ebdeea9c19dd03c93769869926adc241fdfaef"
LOCAL_FILES = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_gp_crossing.v",
               "fes_mister_hps_link.v", "fes_mister_scaler.v", "fes_de25_mister_shell_hw.tcl",
               "mister-shell-clocks.sdc", "machine_pll.ip", "generated/fes_mister_shell.vh",
               "sys/hps_io.sv", "sys/emu_ports.vh", "sys/altddio_out.v", "sys/pll_cfg.v",
               "fes_mister_pll_retune.v", "fes_mister_setting_timing.tcl", "port.py", "build.py")
# The shell's reviewed signoff findings (../scanout/machine_findings.py) are in
# its closure, so the record pins the table the package gate reads.
SOURCES = {SHELL + name for name in (*LOCAL_FILES, "signoff_bases.py")}
# Files the shell writes into the project for the core's PLL; the board's QSF
# names them. A retuned PLL's IOPLL sits inside the generated module pll
# (core_pll_retune) as CORE_PLL_IOPLL instead.
IP_FILES = ("fes_mister_core_pll.ip",)
# A retuned PLL's settings as its per-setting timing analyses read them
# (mister-shell-clocks.sdc), in the project directory.
PLL_SETTINGS_TCL = "fes_mister_core_pll_settings.tcl"
# The device the IOPLL is generated for (the board's machine PLL is the same part).
DEVICE_PART = "A5EB013BB23BE4SCS"
# The component's own RTL; the board adds the session display and its plane.
SHELL_RTL = ("fes_de25_mister_shell.v", "fes_mister_transport.v", "fes_mister_gp_crossing.v",
             "fes_mister_hps_link.v", "fes_mister_scaler.v")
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
# A port's reviewed constraints: config/port-sdc/<core_id>.sdc in the fes
# repository, beside its signoff table and reviewed in the PR that adds or
# changes it. The shell appends it to its own, so it reads the shell's $base
# and names the core's nodes as "${base}|emu|...". A port's own SDC stays
# refused: upstream's names sys_top paths and cuts clock groups wholesale.
PORT_SDC = "config/port-sdc"
REPOSITORY = HERE.parents[4]
BUILD_DATE = "000000"
# The board's own GHRD already has a module `pll` (its system PLL). The core's
# PLL is generated as this module, and the one line of the core that
# instantiates `pll` names it instead: the only change the shell makes to a
# port's own source.
CORE_PLL_MODULE = "fes_mister_core_pll"
CORE_PLL_IOPLL = CORE_PLL_MODULE + "_iopll"
PLL_INSTANCE = re.compile(rb"(?m)^([ \t]*)pll(\s+\w+\s*\()")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_mister_shell_machine_board")
port = load(HERE / "port.py", "de25_mister_shell_port")
sha = board.sha


class PortSpecError(ValueError):
    """The port cannot be built behind fes.mister-shell 1.2."""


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
        if name == "rtl/pll.v" or name.startswith("rtl/pll/"):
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


def rename_pll_instance(files):
    """The port's files with its one `pll` instance naming the generated core PLL."""
    renamed, result = [], {}
    for name, (kind, data) in files.items():
        if kind in ("VERILOG", "SYSTEM_VERILOG", "VERILOG_INCLUDE"):
            data, count = PLL_INSTANCE.subn(rb"\1" + CORE_PLL_MODULE.encode() + rb"\2", data)
            renamed += [name] * count
        elif kind == "VHDL" and re.search(rb"(?im)^\s*\w+\s*:\s*(entity\s+\w+\.)?pll\b", data):
            raise PortSpecError(name + ": fes.mister-shell 1.2 renames a Verilog pll instance only")
        result[name] = (kind, data)
    if len(renamed) != 1:
        raise PortSpecError("fes.mister-shell 1.2 needs exactly one instance of module pll; found " +
                            str(len(renamed)) + (" in " + ", ".join(renamed) if renamed else ""))
    return result, renamed[0]


# The emu outputs of the memories the shell holds idle (fes_de25_mister_shell.v).
# A core may only tie them to constants outside any `ifdef, as Template_MiSTer
# does: a core that uses DDRAM would build and then not run. The refusal goes
# with the shell version that connects that memory (1.1 connected SDRAM).
IDLE_MEMORIES = {
    "DDRAM": ("DDRAM_CLK", "DDRAM_BURSTCNT", "DDRAM_ADDR", "DDRAM_DIN", "DDRAM_BE", "DDRAM_RD", "DDRAM_WE"),
}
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
        raise PortSpecError("fes.mister-shell 1.2 needs exactly one module emu in the listed files; found " + str(len(tops)))
    text = _unconditional(COMMENTS.sub("", tops[0].read_text(errors="replace")))
    return tops[0], {name for match in TIE_OFF.finditer(text) for name in re.findall(r"\w+", match.group(1))}


def _memory_problems(tree):
    """A problem for each memory the shell holds idle whose emu outputs the core does not tie to constants."""
    try:
        top, tied = _emu_tie_offs(tree)
    except PortSpecError as error:
        return [str(error)]
    return [f"{top.relative_to(tree)}: the core uses {memory} ({', '.join(n for n in names if n not in tied)} "
            f"not tied off); fes.mister-shell 1.2 holds {memory} idle"
            for memory, names in IDLE_MEMORIES.items() if not set(names) <= tied]


def _group(text, at):
    """The text inside the parenthesised group that opens at text[at], and the index after it."""
    depth = 0
    for index in range(at, len(text)):
        depth += {"(": 1, ")": -1}.get(text[index], 0)
        if depth == 0:
            return text[at + 1:index], index + 1
    raise PortSpecError("unbalanced parentheses after altddio_out")


def ddio_instances(text):
    """(name, parameters, ports) of each altddio_out instance in comment-free Verilog text."""
    instances, cell = [], DDIO_CELL.search(text)
    while cell:
        at, parameters = cell.end(), ""
        rest = text[at:].lstrip()
        at = len(text) - len(rest)
        if rest.startswith("#"):
            at = text.index("(", at)
            parameters, at = _group(text, at)
        name = re.match(r"\s*(\w+)\s*", text[at:])
        if not name or text[at + name.end():at + name.end() + 1] != "(":
            raise PortSpecError("altddio_out is not instantiated in a form the shell reads")
        ports, at = _group(text, at + name.end())
        instances.append((name.group(1), dict(DDIO_CONNECTION.findall(parameters)),
                          dict(DDIO_CONNECTION.findall(ports))))
        # The cell's own lpm_type names it again: read on past the instance.
        cell = DDIO_CELL.search(text, at)
    return instances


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
                problems.append(f"{where}: fes.mister-shell 1.2 forwards SDRAM_CLK only as the inverted clock "
                                f"(datain_h 0, datain_l 1, width 1); {', '.join(bad)} differ")
    if len(found) > 1:
        problems.append("fes.mister-shell 1.2 forwards one SDRAM clock; found " + "; ".join(found))
    try:
        _, tied = _emu_tie_offs(tree)
    except PortSpecError:
        return problems  # _memory_problems reports it
    if not found and not set(SDRAM_OUTPUTS) <= tied:
        # Without the cell the shell's constraints cannot find the SDRAM
        # clock, and the pins would go untimed.
        problems.append("the core drives SDRAM_* but forwards SDRAM_CLK without upstream's altddio_out; "
                        "fes.mister-shell 1.2 times the pins against that cell")
    return problems


def _constraint_problems(tree):
    return [f"{path.relative_to(tree)}:{number}: a port's own timing constraints "
            "need review before fes.mister-shell 1.2 applies them"
            for path in port.core_constraints(tree)
            for number, line in enumerate(path.read_text(errors="replace").splitlines(), 1)
            if not SDC_ALLOWED.match(line)]


def _inspect(tree):
    """The port's staged files, its PLL and every problem fes.mister-shell 1.2 finds in it."""
    problems, files, pll = [], None, None
    try:
        files = _port_files(tree)
    except (port.PortError, PortSpecError) as error:
        problems.append(str(error))
    try:
        problems += _memory_problems(tree)
    except port.PortError as error:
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
        pll = port.core_pll(tree)
        settings = port.pll_settings(tree, pll)
        pll_request(pll, port.pll_counters(settings) if pll.reconfigurable else None)
    except (port.PortError, PortSpecError) as error:
        problems.append(str(error))
    if files is not None:
        if "build_id.v" in files or any(name.startswith("sys/") for name in files):
            problems.append("the shell writes build_id.v and sys/; a port carries neither")
        try:
            files, _ = rename_pll_instance(files)
        except PortSpecError as error:
            problems.append(str(error))
    return files, pll, problems


def check_port(tree):
    """Every reason fes.mister-shell 1.2 would refuse the port at tree; empty when it accepts it.

    The port farm's --check-only and a fork's CI call this, so the rules live here alone."""
    return _inspect(Path(tree).resolve())[2]


def pll_request(pll, counters=None):
    """The IOPLL parameters that stand in for the core's altera_pll: its
    frequencies, or for a retuned PLL the start setting's counters
    (port.pll_counters), with the HVIO reconfiguration port."""
    if abs(pll.reference_mhz - 50.0) > 1e-9:
        raise PortSpecError("the core's PLL reference is not CLK_50M (50 MHz)")
    # A retuned PLL's controller waits for the IOPLL to relock.
    locked = "locked" in pll.ports or counters is not None
    parameters = {"gui_reference_clock_frequency": "50.0", "gui_use_coreclk": "true",
                  "gui_pll_mode": "Integer-N PLL", "gui_operation_mode": "direct",
                  "gui_number_of_clocks": str(len(pll.outputs)),
                  "gui_use_locked": "true" if locked else "false"}
    if counters is not None:
        parameters.update({"gui_en_hvio_reconf": "true", "gui_en_adv_params": "true",
                           "gui_divide_factor_n": str(counters.n), "gui_multiply_factor": str(counters.m[0])})
        for output, c in zip(pll.outputs, counters.c[0]):
            parameters[f"gui_divide_factor_c{output.index}"] = str(c)
        return parameters
    for output in pll.outputs:
        parameters[f"gui_output_clock_frequency{output.index}"] = repr(output.frequency_mhz)
        parameters[f"gui_ps_units{output.index}"] = "ps"
        parameters[f"gui_phase_shift{output.index}"] = repr(output.phase_ps)
        parameters[f"gui_duty_cycle{output.index}"] = repr(float(output.duty_cycle))
    return parameters


def record_parameters(spec, provenance=None):
    """The build record's parameters, which are flat strings: the core PLL
    request as canonical JSON, a digest of the port's source map (its files
    are build inputs already), and each provenance field as port_<field>."""
    parameters = {"core_pll_request": json.dumps(spec.pll_request, sort_keys=True, separators=(",", ":")),
                  "port_sources_sha256": sha(json.dumps(spec.EXTERNAL_SHA256, sort_keys=True,
                                                        separators=(",", ":")).encode())}
    for field, value in (provenance or {}).items():
        parameters["port_" + field] = value
    # The port's own reviewed findings (config/port-signoff/<core_id>.toml);
    # without a table, its findings stay unreviewed and the package gate refuses.
    from boards.de25nano.scanout import machine_findings
    parameters["signoff_findings_review_policy"] = machine_findings.PORT_POLICY
    table = machine_findings.port_table_sha256(spec.CORE_ID)
    if table is not None:
        parameters["port_signoff_sha256"] = table
    if spec.PORT_SDC is not None:
        parameters["port_sdc_sha256"] = sha(spec.PORT_SDC)
    return parameters


def port_sdc(core_id):
    """A port's reviewed constraints (config/port-sdc/<core_id>.sdc), or None when it has none."""
    path = REPOSITORY / PORT_SDC / (core_id + ".sdc")
    if path.is_symlink():
        raise PortSpecError(f"{PORT_SDC}/{core_id}.sdc is a link")
    return path.read_bytes() if path.is_file() else None


def shell_sdc(shell, core_id, reviewed):
    """The constraints the build applies: the shell's, then the port's reviewed ones."""
    if reviewed is None:
        return shell
    return (shell + f"\n# {core_id}'s reviewed constraints ({PORT_SDC}/{core_id}.sdc).\n".encode()
            + reviewed)


def port_spec(tree, core_id):
    """The machine board spec of one port: this module's constants with the port's files."""
    tree = Path(tree).resolve()
    if not re.fullmatch(r"mister\.[a-z0-9][a-z0-9-]*", core_id or ""):
        raise PortSpecError("a port's core id is mister.<name>")
    files, pll, problems = _inspect(tree)
    if problems:
        raise PortSpecError("; ".join(problems))
    pll_files = {path.relative_to(tree).as_posix(): path.read_bytes()
                 for path in [tree / "rtl/pll.v", *sorted((tree / "rtl/pll").glob("*_0002.v"))]}
    settings = port.pll_settings(tree, pll)
    counters = port.pll_counters(settings) if pll.reconfigurable else None
    request = pll_request(pll, counters)
    spec = types.ModuleType("de25_mister_port_" + core_id.replace(".", "_").replace("-", "_"))
    spec.__doc__ = __doc__
    for name in ("NAME", "DIRECTORY", "COMPONENT", "SDC", "MODELS", "ASSIGNMENTS", "BOARD_SDRAM", "SDRAM_PADS",
                 "MACHINE_HZ", "PLL_IP", "PLL_PARAMETERS", "SDRAM_CLOCKS", "PLL_COMMENT", "PARENT_SHA256",
                 "SOURCES", "IP_FILES", "MACHINE_CLOCK_PIN"):
        setattr(spec, name, globals()[name])
    spec.CORE_ID = core_id
    # Where the core keeps its memory, as the build record names it: its own
    # block RAM, or the board SDRAM when it drives SDRAM_*.
    spec.GUEST_MEMORY = "core-block-ram" if set(SDRAM_OUTPUTS) <= _emu_tie_offs(tree)[1] else "board-sdram"
    spec.board = board
    spec.port_tree = tree
    spec.port_files = files
    spec.pll = pll
    spec.pll_request = request
    spec.pll_settings = settings
    spec.pll_counters = counters
    project_files = {}
    if pll.reconfigurable:
        # The IOPLL sits inside the generated module pll, the core's own name for it.
        spec.IP_FILES = (CORE_PLL_IOPLL + ".ip",)
        pll_files["fes/pll.toml"] = (tree / port.PLL_SETTINGS_FILE).read_bytes()
        project_files[PLL_SETTINGS_TCL] = core_pll_settings_tcl(pll, counters)
        spec.time_settings = lambda project, tool: time_settings(spec, project, tool)
        spec.setting_admission = lambda hps: setting_admission(spec, hps)
    # What identifies the port in a build, beside the board's captured sources.
    spec.EXTERNAL_SHA256 = {"port/" + name: sha(data) for name, (_, data) in sorted(files.items())}
    spec.EXTERNAL_SHA256.update({"port-pll/" + name: sha(data) for name, data in sorted(pll_files.items())})
    spec.EXTERNAL_SHA256["port-pll/request.json"] = sha(json.dumps(spec.pll_request, sort_keys=True).encode())
    spec.component_files = lambda sources: component_files(spec, sources)
    spec.project_files = lambda sources: dict(project_files)
    spec.PORT_SDC = port_sdc(core_id)
    spec.sdc = lambda sources: shell_sdc(sources[SDC], core_id, spec.PORT_SDC)
    spec.generate_ip = lambda project, tool: generate_core_pll(spec, project, tool)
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
    files["generated/fes_mister_shell.vh"] = sources[SHELL + "generated/fes_mister_shell.vh"]
    if spec.pll.reconfigurable:
        files["fes_mister_setting_timing.tcl"] = sources[SHELL + "fes_mister_setting_timing.tcl"]
    port_files = dict(spec.port_files)
    port_files["sys/hps_io.sv"] = ("SYSTEM_VERILOG", sources[SHELL + "sys/hps_io.sv"])
    port_files["sys/emu_ports.vh"] = ("VERILOG_INCLUDE", sources[SHELL + "sys/emu_ports.vh"])
    port_files["sys/altddio_out.v"] = ("VERILOG", sources[SHELL + "sys/altddio_out.v"])
    if spec.pll.reconfigurable:
        port_files["sys/pll_cfg.v"] = ("VERILOG", sources[SHELL + "sys/pll_cfg.v"])
        port_files["sys/fes_mister_pll_retune.v"] = ("VERILOG", sources[SHELL + "fes_mister_pll_retune.v"])
        port_files["sys/fes_mister_core_pll.v"] = ("VERILOG", core_pll_retune(
            spec.pll, spec.pll_settings, spec.pll_counters).encode())
    port_files["build_id.v"] = ("VERILOG_INCLUDE", ('`define BUILD_DATE "' + BUILD_DATE + '"\n').encode())
    for name, (_, data) in port_files.items():
        files["port/" + name] = data
    template = sources[SHELL + "fes_de25_mister_shell_hw.tcl"].decode()
    if template.count(PORT_FILES_MARKER) != 1:
        raise ValueError("MiSTer shell component template lost its port-file marker")
    files["fes_de25_mister_shell_hw.tcl"] = template.replace(PORT_FILES_MARKER, fileset(port_files)).encode()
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


def _deploy(quartus, project, component, name, request):
    """One ip-deploy into the project; the .ip it wrote, its parameters checked against the request."""
    target = project / (name + ".ip")
    if target.exists():
        raise ValueError(name + " is generated once per project")
    arguments = [str(ip_deploy(quartus)), "--component-name=" + component, "--output-name=" + name,
                 "--family=Agilex 5", "--part=" + DEVICE_PART, "--output-directory=" + str(project)]
    arguments += ["--component-parameter=" + key + "=" + value for key, value in sorted(request.items())]
    # The board calls this inside its Quartus lease.
    subprocess.run(arguments, cwd=project, check=True)
    if not target.is_file():
        raise ValueError("ip-deploy wrote no " + target.name)
    parameters = ip_parameters(target.read_bytes())
    for key, value in request.items():
        if parameters.get(key) != value:
            raise ValueError(f"generated {name} differs from its request: {key}={parameters.get(key)!r}")
    return target


def _achieved(target, outputs):
    rates = ip_clock_rates(target.read_bytes())
    achieved = []
    for output in outputs:
        if output.index not in rates:
            raise ValueError(f"generated {target.stem} has no output {output.index}")
        requested = round(output.frequency_mhz * 1e6)
        achieved.append({"index": output.index, "requested_hz": requested, "achieved_hz": rates[output.index],
                         "error_ppm": round((rates[output.index] - requested) * 1e6 / requested, 1)})
    return achieved


def _loop_settings(quartus, directory, name, request):
    """One setting's IOPLL as Quartus builds it: deployed and generated beside
    the project (never compiled), and the counters and loop settings it chose."""
    directory.mkdir(parents=True, exist_ok=True)
    target = _deploy(quartus, directory, "altera_iopll", name, request)
    generator = ip_deploy(quartus).with_name("qsys-generate")
    subprocess.run([str(generator), str(target), "--synthesis=VERILOG", "--output-directory=" + str(directory / name),
                    "--family=Agilex 5", "--part=" + DEVICE_PART], cwd=directory, check=True,
                   stdout=subprocess.DEVNULL)
    found = sorted((directory / name).rglob("*_all_ip_params.tcl"))
    if len(found) != 1:
        raise ValueError(f"generated {name} has no single parameter record")
    values = dict(re.findall(r'^dict set ::pll_all_ip_params (\w+) "([^"]*)"$', found[0].read_text(), re.M))
    keys = ("multiply_factor", "n_cnt_hi_div", "n_cnt_lo_div", "pll_cp_current", "pll_bwctrl")
    if any(key not in values for key in keys):
        raise ValueError(f"generated {name} does not record its loop settings")
    return {key: values[key] for key in keys}, values


def generate_core_pll(spec, project, quartus):
    """Write the core's IOPLL into the project and return what it achieved. A
    retuned PLL's IOPLL is built at the start setting; every other setting is
    generated beside the project to check that Quartus gives it the same N
    and loop settings, so that retuning only M and the C counters is the
    PLL Quartus would build for it."""
    if not spec.pll.reconfigurable:
        target = _deploy(quartus, project, "altera_iopll", CORE_PLL_MODULE, spec.pll_request)
        return {"sha256": sha(target.read_bytes()), "request": dict(spec.pll_request),
                "outputs": _achieved(target, spec.pll.outputs)}
    counters = spec.pll_counters
    target = _deploy(quartus, project, "altera_iopll", CORE_PLL_IOPLL, spec.pll_request)
    settings, start = [], None
    for index, setting in enumerate(spec.pll_settings):
        request = dict(spec.pll_request, gui_multiply_factor=str(counters.m[index]),
                       **{f"gui_divide_factor_c{output.index}": str(c)
                          for output, c in zip(spec.pll.outputs, counters.c[index])})
        loop, values = _loop_settings(quartus, project.parent / "core-pll-settings", f"setting{index}", request)
        if values["multiply_factor"] != str(counters.m[index]) or any(
                values.get(f"c_cnt_hi_div{output.index}") != str(-(-c // 2)) or
                values.get(f"c_cnt_lo_div{output.index}") != str(c // 2)
                for output, c in zip(spec.pll.outputs, counters.c[index])):
            raise ValueError(f"Quartus builds PLL setting {setting.name} with other counters than the retune writes")
        start = start or loop
        if {key: loop[key] for key in loop if key != "multiply_factor"} != {
                key: start[key] for key in start if key != "multiply_factor"}:
            raise ValueError(f"PLL setting {setting.name} needs other N or loop settings than the start; "
                             "fes.mister-shell 1.2 retunes only M and the C counters")
        settings.append({"name": setting.name, "k": setting.k, "m": counters.m[index], "c": list(counters.c[index]),
                         "loop": loop, "error_ppm": list(counters.error_ppm[index])})
    return {"sha256": sha(target.read_bytes()), "request": dict(spec.pll_request), "n": counters.n,
            "outputs": _achieved(target, spec.pll.outputs), "settings": settings}


def core_pll_settings_tcl(pll, counters):
    """The settings as mister-shell-clocks.sdc reads them for one setting's analysis."""
    lines = ["# Generated by fes.mister-shell 1.2 build.py: the core PLL's settings,",
             "# each {M {output C ...}}, the start first; every setting shares N " + str(counters.n) + ".",
             "set fes_core_pll_outputs {" + " ".join(str(output.index) for output in pll.outputs) + "}",
             "set fes_core_pll_settings {" + " ".join(
                 "{" + str(m) + " {" + " ".join(str(c) for c in cs) + "}}" for m, cs in zip(counters.m, counters.c))
             + "}"]
    return ("\n".join(lines) + "\n").encode()


def time_settings(spec, project, tool):
    """Time each setting but the start, which the compile timed: one timing
    analysis each with the core's clocks at that setting (FES_CORE_PLL_SETTING,
    fes_mister_setting_timing.tcl). A failing check blocks the package, as the
    start's do (setting_admission)."""
    script = project / "fes_mailbox" / "fes_mister_setting_timing.tcl"
    analyser = Path(tool).with_name("quartus_sta")
    results = {}
    # The start too, as a record beside the others: the compile's gate admits it.
    for index, setting in enumerate(spec.pll_settings):
        summary = project / "output_files" / f"golden_top.setting{index}.timing.txt"
        environment = dict(os.environ, FES_CORE_PLL_SETTING=str(index), FES_SETTING_TIMING=str(summary))
        log = project.parent / f"setting{index}-timing.log"
        with log.open("w") as handle:
            subprocess.run([str(analyser), "-t", str(script)], cwd=project, env=environment, check=True,
                           stdout=handle, stderr=subprocess.STDOUT)
        text = summary.read_text()
        corners = re.findall(r"^FES-TIMING-CORNERS (\d+)$", text, re.M)
        if len(corners) != 1 or int(corners[0]) < 1:
            raise ValueError("incomplete setting timing analysis")
        pulses = [summary.with_name(summary.name + f".pulse{corner}").read_text()
                  for corner in range(1, int(corners[0]) + 1)]
        checks = setting_timing(text, pulses)
        failing = [check for check in checks if check["slack"] < 0]
        if failing:
            # A failing setting but the start blocks the package, as the start's own gate does
            # (setting_admission); the project is not kept, so its reports go to the log.
            print(f"de25-mister-shell: PLL setting {setting.name} has failing timing checks: " + "; ".join(
                f"{check['kind']} {check['clock']} {check['slack']}" for check in failing[:6]), file=sys.stderr)
            print("\n".join(line for line in log.read_text().splitlines()
                            if "DE25 MiSTer shell" in line or "Error" in line or "Critical" in line)[:20000],
                  file=sys.stderr)
            for report in [summary.with_name(summary.name + ".clocks")] + [
                    summary.with_name(summary.name + f".paths{corner}") for corner in range(1, len(pulses) + 1)]:
                print(f"--- {report.name}", file=sys.stderr)
                print(report.read_text()[:60000], file=sys.stderr)
        results[setting.name] = {"checks": checks, "summary_sha256": sha(summary.read_bytes())}
    return results


SETTING_KINDS = ("setup", "hold", "recovery", "removal", "pulse")


def setting_admission(spec, hps):
    """Whether every retuned setting's analysis passed: the compile's own
    timing gate covers only the start setting. True for a PLL without settings."""
    if not hasattr(spec, "time_settings"):
        return True
    results = json.loads((Path(hps) / "setting-timing.json").read_text())
    if set(results) != {setting.name for setting in spec.pll_settings}:
        raise ValueError("setting timing does not cover every PLL setting")
    return all(check["slack"] >= 0 for setting in spec.pll_settings[1:]
               for check in results[setting.name]["checks"])


def setting_timing(text, pulses=()):
    """The checks fes_mister_setting_timing.tcl wrote: one line per clock and
    kind, then each corner's minimum pulse width report (its worst row)."""
    checks = []
    for report in pulses:
        slacks = re.findall(r"^; (-?\d+\.\d+)\s*;", report, re.M)
        if not slacks:
            raise ValueError("incomplete setting minimum pulse width report")
        checks.append({"kind": "pulse", "clock": "worst", "slack": min(float(slack) for slack in slacks)})
    for kind, clock, slack in re.findall(r"^FES-TIMING (\w+) (\S+) (-?\d+(?:\.\d+)?)$", text, re.M):
        if kind not in SETTING_KINDS:
            raise ValueError("unknown setting timing check " + kind)
        checks.append({"kind": kind, "clock": clock, "slack": float(slack)})
    if not re.search(r"^FES-TIMING-DONE$", text, re.M) or {"setup", "hold"} - {check["kind"] for check in checks}:
        raise ValueError("incomplete setting timing analysis")
    return checks


def core_pll_retune(pll, settings, counters):
    """Module pll for a retuned PLL (named fes_mister_core_pll, as the core's
    instance is renamed): the IOPLL at the start setting and the controller
    that retunes it (fes_mister_pll_retune.v). Its ports are the core's pll's."""
    ports = []
    for name in pll.ports:
        if name == "reconfig_to_pll":
            ports.append("    input  wire [63:0] reconfig_to_pll")
        elif name == "reconfig_from_pll":
            ports.append("    output wire [63:0] reconfig_from_pll")
        elif name in ("refclk", "rst"):
            ports.append("    input  wire " + name)
        else:
            ports.append("    output wire " + name)
    if len(pll.outputs) > 7:
        raise PortSpecError("module pll is reconfigured; an Agilex 5 IOPLL retunes at most seven outputs")
    reset = "rst" if "rst" in pll.ports else "1'b0"
    pad = lambda width, used, items: ", ".join(([f"{width - used}'d0"] if used < width else []) + items)
    k_table = pad(128, 32 * len(settings), [f"32'd{setting.k}" for setting in reversed(settings)])
    m_table = pad(36, 9 * len(settings), [f"9'd{m}" for m in reversed(counters.m)])
    c_items = []
    for cs in reversed(counters.c):
        c_items += [f"9'd0"] * (7 - len(cs)) + [f"9'd{c}" for c in reversed(cs)]
    c_table = pad(252, 63 * len(settings), c_items)
    outputs = ", ".join(f".outclk_{output.index}(outclk_{output.index})" for output in pll.outputs)
    lines = ["// Generated by fes.mister-shell 1.2 build.py: the core's retuned PLL, N " + str(counters.n) + ".",
             "// Settings: " + "; ".join(
                 f"{index} {setting.name} K={setting.k} M={m} C={'/'.join(map(str, cs))}"
                 for index, (setting, m, cs) in enumerate(zip(settings, counters.m, counters.c))),
             f"module {CORE_PLL_MODULE} (", ",\n".join(ports), ");",
             "    wire pll_locked, retuned_locked, avl_read, avl_write;",
             "    wire [8:0] avl_address;", "    wire [7:0] avl_writedata, avl_readdata;",
             f"    {CORE_PLL_IOPLL} iopll (.refclk(refclk), .rst({reset}), {outputs}, .locked(pll_locked),",
             "        .core_avl_clk(refclk), .core_avl_address(avl_address), .core_avl_read(avl_read),",
             "        .core_avl_readdata(avl_readdata), .core_avl_write(avl_write), .core_avl_writedata(avl_writedata));",
             f"    fes_mister_pll_retune #(.SETTINGS({len(settings)}), .OUTPUTS({len(pll.outputs)}),",
             f"        .K_TABLE({{{k_table}}}),", f"        .M_TABLE({{{m_table}}}),", f"        .C_TABLE({{{c_table}}})) retune (",
             "        .clk(refclk), .reconfig_to_pll(reconfig_to_pll), .reconfig_from_pll(reconfig_from_pll),",
             "        .pll_locked(pll_locked), .locked(retuned_locked), .avl_address(avl_address), .avl_read(avl_read),",
             "        .avl_write(avl_write), .avl_writedata(avl_writedata), .avl_readdata(avl_readdata));"]
    if "locked" in pll.ports:
        lines.append("    assign locked = retuned_locked;")
    lines.append("endmodule")
    return "\n".join(lines) + "\n"


def prepare(spec, archive, output, revision=None, *, package_build_id=None, seed=1):
    return board.prepare(spec, archive, output, revision, "port", package_build_id=package_build_id, seed=seed)


def build(spec, archive, output, revision, quartus_root, *, action="build", package_build_id=None, seed=1):
    """Select, generate and compile one port; return the SOF, or the project for `project`."""
    output, scanout, combined, hps, display = prepare(spec, archive, output, revision,
                                                      package_build_id=package_build_id, seed=seed)
    if action == "project":
        return output
    tool, version = hps.BOARD_BUILD.locate_quartus(quartus_root)
    board.generate(spec, output, scanout, combined, hps, display, tool, version)
    if action == "generate":
        return output
    return board.compile_board(spec, output, scanout, hps, display, tool)


# ------------------------------------------------------------ producer
# The port producer (../producers/build_mister_port_package.py) owns the
# fork, its pin and its licence gate; this module owns the build, its record
# and its package, through the standard machines' producer.
PORT_RECIPE = "boards/de25nano/producers/build_mister_port_package.py"
SHELL_RECIPE = "boards/de25nano/mister_shell/build.py"
# The board interfaces a port package requires besides fes.mister-shell.
SHELL_INTERFACES = ("fes.video.fixed-720p60", "fes.audio.pcm-s16-stereo-48k", "fes.video.session-display",
                    "fes.fabric.video.display-plane")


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
            return machine.encode_manifest({"format": 2, **source,
                "core": {"id": parameters["core_id"], "name": self.name, "version": self.version,
                         "description": self.descriptions[parameters["model"]]},
                "target": {"platform": "de25_nano", "device": machine.DEVICE,
                           "programming_profile": parameters["programming_profile"]},
                "payload": {"file": "core.rbf", "size": payload.stat().st_size, "sha256": machine.sha(payload)},
                "abi": {"id": INTERFACE[0], "major": INTERFACE[1], "minor": INTERFACE[2]},
                "interfaces": [{"id": name, "major": major, "minor": minor, "required": True}
                               for name, major, minor in (*((name, 1, 0) for name in SHELL_INTERFACES),
                                                          ("fes.fabric.de25-scanout", 1, 3))],
                "build": {"id": machine.build_identity(record), "repository": fields["repository"],
                          "revision": fields["revision"], "recipe_sha256": fields["recipe_sha256"],
                          "toolchain": "; ".join(f"{name} {value}" for name, value in sorted(fields["tools"].items()))}})

    return PortMachine(recipe=recipe, directory=DIRECTORY, core_id=core_id, rom_id=None,
                       name=fields.get("name") or core_id, version=fields.get("version") or "unversioned",
                       descriptions={"port": fields.get("description") or "MiSTer core port " + core_id},
                       interfaces=(INTERFACE,), model_profiles={"port": PROGRAMMING_PROFILE},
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
    parser = argparse.ArgumentParser(description="Build one MiSTer port for the DE25 (fes.mister-shell 1.2)")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    parser.add_argument("--license-file", type=Path)
    parser.add_argument("--vendor-archive", type=Path, default=os.environ.get("FES_DE25_VENDOR_ARCHIVE") or None)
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
    parser.add_argument("action", choices=("check", "project", "generate", "build"),
                        help="check: list every reason 1.2 refuses the port, and build nothing")
    parser.add_argument("--port", type=Path, required=True,
                        help="the port's tree (upstream-shaped, its sys/ removed or ignored)")
    parser.add_argument("--core-id", default=None, help="mister.<name>")
    parser.add_argument("--vendor-archive", type=Path, default=os.environ.get("FES_DE25_VENDOR_ARCHIVE") or None)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    parser.add_argument("--seed", type=int, default=1)
    args = parser.parse_args(argv)
    if args.action == "check":
        problems = check_port(args.port)
        for problem in problems:
            print("de25-mister-shell: " + problem, file=sys.stderr)
        if problems:
            parser.exit(1)
        print("fes.mister-shell " + ".".join(map(str, INTERFACE[1:])) + " accepts " + str(args.port), flush=True)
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
        spec = port_spec(args.port, core_id)
        result = build(spec, args.vendor_archive, args.output, revision, args.quartus_root,
                       action=args.action, seed=args.seed)
        print("fes.mister-shell " + args.action + ": " + str(result), flush=True)
        if board.identity() != selected:
            raise ValueError("source changed during the board build")
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-mister-shell: " + str(error) + "\n")


if __name__ == "__main__":
    main()
