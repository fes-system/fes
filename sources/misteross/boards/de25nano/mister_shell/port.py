"""Read a MiSTer core's tree the way fes.mister-shell 1.1 builds it.

A port is an upstream-shaped core: its `emu` top in <name>.sv, its own HDL
listed (recursively) in files.qip, its PLL as module `pll` in rtl/pll.v with
the Altera PLL settings in rtl/pll/pll_0002.v, and at most one more as module
`pll2` in rtl/pll2.v and rtl/pll2/. The shell compiles the core's own HDL and
nothing of its sys/: the shell's pinned sys/ replaces it, and generated
Agilex 5 IOPLLs replace the core's PLLs.

Nothing here runs a tool or touches the network; every function reads files.
"""
from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path, PurePosixPath
import re

HDL_KINDS = {"VERILOG_FILE": "verilog", "SYSTEMVERILOG_FILE": "systemverilog", "VHDL_FILE": "vhdl"}
ASSIGNMENT = re.compile(r"^\s*set_global_assignment\s+(?:-library\s+\S+\s+)?-name\s+(\w+)\s+(.+?)\s*$")
QIP_JOIN = re.compile(r"^\[\s*file\s+join\s+\$::quartus\(qip_path\)\s+(.+?)\s*\]$")
# The PLL modules a core may carry for altera_pll, each in rtl/<name>.v with
# its settings in rtl/<name>/; the shell generates their replacements. `pll`
# is required, `pll2` (PSX's retunable video clock) is optional.
PLL_MODULES = ("pll", "pll2")


class PortError(ValueError):
    """The tree is not a shape fes.mister-shell 1.1 builds."""


def _relative(value: str, qip_dir: Path, tree: Path) -> Path:
    value = value.strip().strip('"').strip("{}")
    joined = QIP_JOIN.match(value)
    path = (qip_dir / joined.group(1).strip().strip('"')) if joined else (tree / value)
    if "$" in str(path) or "[" in str(path):
        raise PortError(f"unsupported Tcl expression in a qip assignment: {value}")
    resolved = path.resolve()
    if not resolved.is_relative_to(tree):
        raise PortError(f"qip names a file outside the core tree: {value}")
    return resolved


def _walk(qip: Path, tree: Path, seen: set[Path]):
    if qip in seen:
        return
    seen.add(qip)
    for line in qip.read_text(errors="replace").splitlines():
        match = ASSIGNMENT.match(line)
        if not match:
            continue
        name, value = match.groups()
        if name == "QIP_FILE":
            yield from _walk(_relative(value, qip.parent, tree), tree, seen)
        elif name in HDL_KINDS or name == "SDC_FILE":
            yield name, _relative(value, qip.parent, tree)


def _in_sys(path: Path, tree: Path) -> bool:
    return PurePosixPath(path.relative_to(tree).as_posix()).parts[0] == "sys"


def _is_pll(path: Path, tree: Path) -> bool:
    relative = path.relative_to(tree).as_posix()
    return any(relative == f"rtl/{name}.v" or relative.startswith(f"rtl/{name}/") for name in PLL_MODULES)


def _is_pll_cfg(path: Path, tree: Path) -> bool:
    relative = path.relative_to(tree).as_posix()
    return relative == "rtl/pll_cfg.v" or relative.startswith("rtl/pll_cfg/")


def is_pll_file(path: Path, tree: Path) -> bool:
    """A file of the core's PLL modules or of pll_cfg, which the shell generates in their place."""
    return _is_pll(path, tree) or _is_pll_cfg(path, tree)


def listed_files(tree: Path):
    """(kind, path) for every assignment files.qip reaches, the core's own only."""
    tree = Path(tree).resolve()
    root = tree / "files.qip"
    if not root.is_file():
        raise PortError("core tree has no files.qip")
    for kind, path in _walk(root, tree, set()):
        if _in_sys(path, tree) or _is_pll(path, tree) or _is_pll_cfg(path, tree):
            continue
        if not path.is_file():
            raise PortError(f"files.qip names a missing file: {path.relative_to(tree)}")
        yield kind, path


def core_sources(tree: Path) -> list[Path]:
    """The core's HDL files in files.qip order, without sys/ and without its PLL."""
    return [path for kind, path in listed_files(tree) if kind in HDL_KINDS]


# The VHDL standards a core's project may name; Quartus reads VHDL-93 otherwise.
VHDL_INPUT_VERSIONS = ("VHDL_1993", "VHDL_2008")
# The value may be bare, double-quoted or braced: the same Tcl word.
VHDL_INPUT_VERSION = re.compile(
    r'^\s*set_global_assignment\s+-name\s+VHDL_INPUT_VERSION\s+(?:"([^"\s]*)"|\{([^}\s]*)\}|([^"{\s]\S*))\s*$', re.M)


def vhdl_input_version(top: Path) -> str | None:
    """The VHDL standard the core's project compiles its VHDL to, from the
    project file beside its emu top (PSX.qsf beside PSX.sv); None when it names none."""
    project = top.with_suffix(".qsf")
    if not project.is_file():
        return None
    versions = {"".join(word) for word in VHDL_INPUT_VERSION.findall(project.read_text(errors="replace"))}
    if len(versions) > 1:
        raise PortError(f"{project.name} names more than one VHDL_INPUT_VERSION: {sorted(versions)}")
    version = next(iter(versions), None)
    if version is not None and version not in VHDL_INPUT_VERSIONS:
        raise PortError(f"{project.name} names VHDL_INPUT_VERSION {version}; the shell compiles "
                        + " or ".join(VHDL_INPUT_VERSIONS))
    return version


# Upstream MiSTer sys/-only VERILOG_MACRO switches replaced by the shell's sys/.
SYS_ONLY_MACROS = frozenset({
    "MISTER_DEBUG_NOHDMI",
    "MISTER_DISABLE_ADAPTIVE",
    "MISTER_DISABLE_ALSA",
    "MISTER_DISABLE_HQ2X",
    "MISTER_DISABLE_YC",
    "MISTER_DOWNSCALE_NN",
    "MISTER_ENABLE_YC",
    "MISTER_SMALL_VBUF",
})
# Macros that alter sys/emu_ports.vh in ways fes_de25_mister_shell.v does not wire.
UNSUPPORTED_SHELL_MACROS = frozenset({
    "MISTER_DUAL_SDRAM",
    "MISTER_FB_PALETTE",
})
VERILOG_MACRO_LINE = re.compile(
    r"^\s*set_global_assignment\s+-name\s+VERILOG_MACRO(?:\s+(.*?))?\s*$", re.M)
VERILOG_MACRO_SPEC = re.compile(r"^([A-Za-z_][A-Za-z0-9_]*)(?:=([^\"\s{}\[\]$\\;#]+))?$")
SCREEN_ROTATE = re.compile(r"^\s*screen_rotate\b[^;]*?\(", re.M)


def _project_macros(top: Path) -> dict[str, str | None]:
    project = top.with_suffix(".qsf")
    if not project.is_file():
        return {}
    macros: dict[str, str | None] = {}
    for match in VERILOG_MACRO_LINE.finditer(project.read_text(errors="replace")):
        raw = (match.group(1) or "").strip()
        value_word = raw
        if len(raw) >= 2 and raw[0] == '"' and raw[-1] == '"' and '"' not in raw[1:-1]:
            value_word = raw[1:-1]
        elif len(raw) >= 2 and raw[0] == "{" and raw[-1] == "}" and "{" not in raw[1:-1] and "}" not in raw[1:-1]:
            value_word = raw[1:-1]
        parsed = VERILOG_MACRO_SPEC.fullmatch(value_word)
        if not parsed:
            raise PortError(f"{project.name} has unsupported VERILOG_MACRO assignment: {raw or '<empty>'}")
        name, value = parsed.groups()
        if name in macros and macros[name] != value:
            previous = name if macros[name] is None else f"{name}={macros[name]}"
            current = name if value is None else f"{name}={value}"
            raise PortError(f"{project.name} sets VERILOG_MACRO {name} to conflicting values: {previous} and {current}")
        macros[name] = value
    return macros


def verilog_macros(top: Path) -> tuple[str, ...]:
    """Active port-specific VERILOG_MACRO assignments from the project file beside emu's top.

    MISTER_FB is handled by screen_rotate, QUARTUS=1 is defined by the shell, and
    upstream sys/-only switches are ignored. Unsupported shell-interface macros,
    conflicting definitions and malformed assignments raise PortError."""
    project = top.with_suffix(".qsf")
    macros = []
    for name, value in _project_macros(top).items():
        if name in UNSUPPORTED_SHELL_MACROS:
            raise PortError(f"{project.name} sets VERILOG_MACRO {name}; fes.mister-shell does not support {name}")
        if name == "MISTER_FB":
            if value not in (None, "1"):
                raise PortError(f"{project.name} sets VERILOG_MACRO {name}={value}; only MISTER_FB or MISTER_FB=1 is supported")
            continue
        if name == "QUARTUS":
            if value not in (None, "1"):
                raise PortError(f"{project.name} sets VERILOG_MACRO {name}={value}; the shell defines QUARTUS=1")
            continue
        if name in SYS_ONLY_MACROS:
            continue
        macros.append(f"{name}={value}" if value is not None else name)
    return tuple(sorted(macros))


def screen_rotate(top: Path) -> bool:
    """Whether the core turns its picture with upstream's screen_rotate, and so
    has the framebuffer ports its project's MISTER_FB macro gives emu."""
    macros = _project_macros(top)
    return ("MISTER_FB" in macros and macros["MISTER_FB"] in (None, "1")
            and bool(SCREEN_ROTATE.search(top.read_text(errors="replace"))))


def core_constraints(tree: Path) -> list[Path]:
    return [path for kind, path in listed_files(tree) if kind == "SDC_FILE"]


@dataclass(frozen=True)
class PllOutput:
    index: int
    frequency_mhz: float
    phase_ps: float
    duty_cycle: int


@dataclass(frozen=True)
class CorePll:
    reference_mhz: float
    outputs: tuple[PllOutput, ...]
    ports: tuple[str, ...]
    has_reconfig: bool = False
    fractional_k: int | None = None
    fractional_vco: bool = False


_PARAMETER = re.compile(r"\.(\w+)\s*\(\s*\"?([^\")]*)\"?\s*\)")


def _mhz(text: str) -> float:
    match = re.fullmatch(r"\s*([0-9.]+)\s*MHz\s*", text)
    if not match:
        raise PortError(f"unreadable PLL frequency: {text!r}")
    return float(match.group(1))


def _ps(text: str) -> float:
    match = re.fullmatch(r"\s*(-?[0-9.]+)\s*ps\s*", text)
    if not match:
        raise PortError(f"unreadable PLL phase: {text!r}")
    return float(match.group(1))


def core_plls(tree: Path) -> dict[str, CorePll]:
    """Every PLL module the core carries, by name: `pll`, and `pll2` when rtl/pll2.v is there.

    At most one of them may be retuned (one pll_cfg instance drives it)."""
    tree = Path(tree).resolve()
    plls = {name: core_pll(tree, name) for name in PLL_MODULES
            if name == PLL_MODULES[0] or (tree / f"rtl/{name}.v").is_file()}
    retuned = [name for name, pll in plls.items() if pll.has_reconfig]
    if len(retuned) > 1:
        raise PortError("fes.mister-shell 1.5 retunes one PLL; " + " and ".join(retuned) + " both have reconfig ports")
    return plls


def core_pll(tree: Path, name: str = "pll") -> CorePll:
    """One PLL module's altera_pll settings: reference, every used output, and its ports."""
    tree = Path(tree).resolve()
    wrapper = tree / f"rtl/{name}.v"
    settings = sorted((tree / f"rtl/{name}").glob("*_0002.v"))
    if not wrapper.is_file() or len(settings) != 1:
        raise PortError(f"core has no rtl/{name}.v with one rtl/{name}/*_0002.v")
    header = re.search(r"\bmodule\s+" + name + r"\s*\((.*?)\);", wrapper.read_text(errors="replace"), re.S)
    if not header:
        raise PortError(f"rtl/{name}.v does not declare module {name}")
    ports = tuple(re.findall(r"\b(?:input|output)\s+wire\s+(?:\[[^]]*\]\s*)?(\w+)", header.group(1)))
    allowed = re.compile(r"refclk|rst|locked|outclk_\d+|reconfig_to_pll|reconfig_from_pll")
    extra = [port for port in ports if not allowed.fullmatch(port)]
    if extra:
        raise PortError("fes.mister-shell 1.1 does not offer PLL ports " + ", ".join(extra))
    has_reconfig_to = "reconfig_to_pll" in ports
    has_reconfig_from = "reconfig_from_pll" in ports
    if has_reconfig_to != has_reconfig_from:
        raise PortError(f"module {name} dynamic reconfiguration requires both reconfig_to_pll and reconfig_from_pll")
    parameters = dict(_PARAMETER.findall(settings[0].read_text(errors="replace")))
    if parameters.get("fractional_vco_multiplier", "false") not in ("false", "true"):
        raise PortError("unreadable fractional_vco_multiplier")
    raw_k = parameters.get("k_fractional_division")
    fractional_vco = parameters.get("fractional_vco_multiplier") == "true"
    fractional_k = int(raw_k) if (fractional_vco and raw_k and raw_k.isdigit()) else None
    reference = _mhz(parameters["reference_clock_frequency"])
    count = int(parameters["number_of_clocks"])
    outputs = []
    for index in range(count):
        outputs.append(PllOutput(index, _mhz(parameters[f"output_clock_frequency{index}"]),
                                 _ps(parameters.get(f"phase_shift{index}", "0 ps")),
                                 int(parameters.get(f"duty_cycle{index}", "50"))))
    used = {int(port.split("_")[1]) for port in ports if port.startswith("outclk_")}
    if used != set(range(count)):
        raise PortError(f"module {name}'s outclk ports do not match number_of_clocks")
    return CorePll(reference, tuple(outputs), ports, has_reconfig_to, fractional_k, fractional_vco)
