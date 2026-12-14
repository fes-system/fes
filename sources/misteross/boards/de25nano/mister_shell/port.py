"""Read a MiSTer core's tree the way fes.mister-shell 1.2 builds it.

A port is an upstream-shaped core: its `emu` top in <name>.sv, its own HDL
listed (recursively) in files.qip, its PLL as module `pll` in rtl/pll.v with
the Altera PLL settings in rtl/pll/pll_0002.v, and the fractional multipliers it
retunes that PLL to, if any, in fes/pll.toml. The shell compiles the core's
own HDL and nothing of its sys/: the shell's pinned sys/ replaces it, and a
generated Agilex 5 IOPLL replaces rtl/pll.v.

Nothing here runs a tool or touches the network; every function reads files.
"""
from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path, PurePosixPath
import re
import tomllib

HDL_KINDS = {"VERILOG_FILE": "verilog", "SYSTEMVERILOG_FILE": "systemverilog", "VHDL_FILE": "vhdl"}
ASSIGNMENT = re.compile(r"^\s*set_global_assignment\s+(?:-library\s+\S+\s+)?-name\s+(\w+)\s+(.+?)\s*$")
QIP_JOIN = re.compile(r"^\[\s*file\s+join\s+\$::quartus\(qip_path\)\s+(.+?)\s*\]$")
# The PLL files a core carries for altera_pll; the shell generates their replacement.
PLL_MODULE = "pll"
# The PLL settings a core retunes to through sys/pll_cfg, beside its port.toml.
PLL_SETTINGS_FILE = "fes/pll.toml"
PLL_SETTINGS_VERSION = 1
# The start and up to three more: the retune controller's table.
MAX_PLL_SETTINGS = 4
# The Agilex 5 integer IOPLL a retuned PLL becomes (../../../cores/fes-common/
# rtl/clock/pll_calc.py): 50 MHz in, N 1-5 for a 10 MHz phase detector, M
# and each C from its reconfiguration fields. All of a core's settings share N
# and the charge-pump band of M (Agilex 5 Clocking and PLL User Guide 25.1.1,
# table 23), so retuning writes only M and the C counters; build.py checks
# that Quartus gives every setting the same loop settings.
REFERENCE_HZ = 50_000_000
PFD_MIN_HZ, VCO_MIN_HZ, VCO_MAX_HZ = 10_000_000, 600_000_000, 2_400_000_000
M_RANGE, C_RANGE = (4, 320), (2, 510)
CHARGE_PUMP_BANDS = ((2, 2), (3, 5), (6, 7), (8, 10), (11, 15), (16, 20), (21, 23), (24, 43), (44, 64),
                     (65, 85), (86, 124), (125, 160), (161, 320))
# The worst error a retuned output may have: a crystal's.
MAX_ERROR_PPM = 200.0
RECONFIG_PORTS = ("reconfig_to_pll", "reconfig_from_pll")


class PortError(ValueError):
    """The tree is not a shape fes.mister-shell 1.2 builds."""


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
    return relative == "rtl/pll.v" or relative.startswith("rtl/pll/")


def listed_files(tree: Path):
    """(kind, path) for every assignment files.qip reaches, the core's own only."""
    tree = Path(tree).resolve()
    root = tree / "files.qip"
    if not root.is_file():
        raise PortError("core tree has no files.qip")
    for kind, path in _walk(root, tree, set()):
        if _in_sys(path, tree) or _is_pll(path, tree):
            continue
        if not path.is_file():
            raise PortError(f"files.qip names a missing file: {path.relative_to(tree)}")
        yield kind, path


def core_sources(tree: Path) -> list[Path]:
    """The core's HDL files in files.qip order, without sys/ and without its PLL."""
    return [path for kind, path in listed_files(tree) if kind in HDL_KINDS]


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
    # The Cyclone V fractional multiplier the core starts with: M + K / 2**32
    # with N 1 (None when the PLL is integer or N is not bypassed). Every
    # output is the VCO divided by its own C, so a new K scales them all.
    m: int | None = None
    k: int | None = None

    @property
    def reconfigurable(self) -> bool:
        return all(port in self.ports for port in RECONFIG_PORTS)


@dataclass(frozen=True)
class PllSetting:
    name: str
    k: int
    outputs: tuple[PllOutput, ...]


@dataclass(frozen=True)
class PllCounters:
    """A retuned PLL's IOPLL: one N, then each setting's M and output C counters."""
    n: int
    m: tuple[int, ...]
    c: tuple[tuple[int, ...], ...]
    error_ppm: tuple[tuple[float, ...], ...]


def _band(m):
    return next(index for index, (low, high) in enumerate(CHARGE_PUMP_BANDS) if low <= m <= high)


def pll_counters(settings: tuple[PllSetting, ...]) -> PllCounters:
    """The counters that come closest to every setting's outputs at once."""
    for setting in settings:
        for output in setting.outputs:
            if output.phase_ps != 0 or output.duty_cycle != 50:
                raise PortError("module pll is reconfigured; fes.mister-shell 1.2 retunes only outputs "
                                "with no phase shift and a 50% duty cycle")
    best = None
    for n in range(1, REFERENCE_HZ // PFD_MIN_HZ + 1):
        pfd = REFERENCE_HZ / n
        low = max(M_RANGE[0], -(-VCO_MIN_HZ // int(pfd)))
        high = min(M_RANGE[1], int(VCO_MAX_HZ // pfd))
        for band in range(len(CHARGE_PUMP_BANDS)):
            chosen = []
            for setting in settings:
                candidates = []
                for m in range(max(low, CHARGE_PUMP_BANDS[band][0]), min(high, CHARGE_PUMP_BANDS[band][1]) + 1):
                    vco = pfd * m
                    counters = tuple(round(vco / (output.frequency_mhz * 1e6)) for output in setting.outputs)
                    if not all(C_RANGE[0] <= c <= C_RANGE[1] for c in counters):
                        continue
                    errors = tuple(round((vco / c / (output.frequency_mhz * 1e6) - 1) * 1e6, 1)
                                   for c, output in zip(counters, setting.outputs))
                    candidates.append((max(abs(e) for e in errors), m, counters, errors))
                if not candidates:
                    break
                chosen.append(min(candidates))
            else:
                key = (max(choice[0] for choice in chosen), chosen[0][0], n)
                if best is None or key < best[0]:
                    best = (key, n, chosen)
    if best is None or best[0][0] > MAX_ERROR_PPM:
        raise PortError(f"module pll is reconfigured, but no Agilex 5 IOPLL with one N and one charge-pump "
                        f"band comes within {MAX_ERROR_PPM:g} ppm of every setting's outputs")
    _, n, chosen = best
    return PllCounters(n, tuple(choice[1] for choice in chosen), tuple(choice[2] for choice in chosen),
                       tuple(choice[3] for choice in chosen))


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


def core_pll(tree: Path) -> CorePll:
    """The core's altera_pll settings: reference, every used output, and the ports of module pll."""
    tree = Path(tree).resolve()
    wrapper = tree / "rtl/pll.v"
    settings = sorted((tree / "rtl/pll").glob("*_0002.v"))
    if not wrapper.is_file() or len(settings) != 1:
        raise PortError("core has no rtl/pll.v with one rtl/pll/*_0002.v")
    header = re.search(r"\bmodule\s+pll\s*\((.*?)\);", wrapper.read_text(errors="replace"), re.S)
    if not header:
        raise PortError("rtl/pll.v does not declare module pll")
    ports = tuple(re.findall(r"\b(?:input|output)\s+wire\s+(?:\[[^]]*\]\s*)?(\w+)", header.group(1)))
    allowed = re.compile(r"refclk|rst|locked|outclk_\d+|reconfig_to_pll|reconfig_from_pll")
    extra = [port for port in ports if not allowed.fullmatch(port)]
    if extra:
        raise PortError("fes.mister-shell 1.2 does not offer PLL ports " + ", ".join(extra))
    if len([port for port in ports if port in RECONFIG_PORTS]) == 1:
        raise PortError("module pll has one of reconfig_to_pll and reconfig_from_pll")
    parameters = dict(_PARAMETER.findall(settings[0].read_text(errors="replace")))
    if parameters.get("fractional_vco_multiplier", "false") not in ("false", "true"):
        raise PortError("unreadable fractional_vco_multiplier")
    reference = _mhz(parameters["reference_clock_frequency"])
    count = int(parameters["number_of_clocks"])
    outputs = []
    for index in range(count):
        outputs.append(PllOutput(index, _mhz(parameters[f"output_clock_frequency{index}"]),
                                 _ps(parameters.get(f"phase_shift{index}", "0 ps")),
                                 int(parameters.get(f"duty_cycle{index}", "50"))))
    used = {int(port.split("_")[1]) for port in ports if port.startswith("outclk_")}
    if used != set(range(count)):
        raise PortError("module pll's outclk ports do not match number_of_clocks")
    m = k = None
    if parameters.get("fractional_vco_multiplier") == "true" and parameters.get("n_cnt_bypass_en") == "true":
        m = _count(parameters, "m_cnt")
        k = int(parameters.get("pll_fractional_division", "0"))
        if not 0 <= k < 2 ** 32:
            raise PortError("unreadable pll_fractional_division")
        # The counters must give the frequencies the file states, or they are
        # not the settings a new K scales.
        vco = reference * (m + k / 2 ** 32)
        for output in outputs:
            divided = vco / _count(parameters, "c_cnt", output.index)
            if abs(divided - output.frequency_mhz) > output.frequency_mhz * 1e-6:
                raise PortError(f"rtl/pll/pll_0002.v: output {output.index} is {output.frequency_mhz} MHz, "
                                f"its counters give {divided:.6f}")
    return CorePll(reference, tuple(outputs), ports, m, k)


def _count(parameters, name, index=""):
    """A Cyclone V counter's division: high plus low, 1 when bypassed."""
    if parameters.get(f"{name}_bypass_en{index}", "false") == "true":
        return 1
    try:
        return int(parameters[f"{name}_hi_div{index}"]) + int(parameters[f"{name}_lo_div{index}"])
    except (KeyError, ValueError) as error:
        raise PortError(f"rtl/pll/pll_0002.v: unreadable {name}{index}") from error


def pll_settings(tree: Path, pll: CorePll) -> tuple[PllSetting, ...]:
    """The core PLL's settings: the one it starts with, then each fes/pll.toml lists.

    A port whose pll has reconfig ports retunes it through sys/pll_cfg; the
    shell offers only new fractional multipliers K (register 7), each listed
    here, and the shell rewrites one IOPLL's counters in place (pll_counters).
    Without reconfig ports there is one setting and no file."""
    path = Path(tree).resolve() / PLL_SETTINGS_FILE
    start = PllSetting("start", pll.k if pll.k is not None else 0, pll.outputs)
    if not pll.reconfigurable:
        if path.exists():
            raise PortError(f"{PLL_SETTINGS_FILE} lists PLL settings, but module pll has no reconfig ports")
        return (start,)
    if pll.k is None:
        raise PortError("module pll is reconfigured, but rtl/pll/pll_0002.v is not a fractional PLL with N "
                        "bypassed; fes.mister-shell 1.2 retunes only its fractional multiplier")
    if not path.is_file():
        raise PortError(f"module pll is reconfigured; {PLL_SETTINGS_FILE} must list each K the core writes")
    try:
        data = tomllib.loads(path.read_text())
    except (tomllib.TOMLDecodeError, UnicodeDecodeError) as error:
        raise PortError(f"{PLL_SETTINGS_FILE}: {error}") from error
    if set(data) != {"version", "setting"} or data["version"] != PLL_SETTINGS_VERSION:
        raise PortError(f"{PLL_SETTINGS_FILE}: version {PLL_SETTINGS_VERSION} and [[setting]] tables only")
    listed = data["setting"]
    if not isinstance(listed, list) or not 1 <= len(listed) <= MAX_PLL_SETTINGS - 1:
        raise PortError(f"{PLL_SETTINGS_FILE}: one to {MAX_PLL_SETTINGS - 1} settings beside the start")
    result = [start]
    for entry in listed:
        if (not isinstance(entry, dict) or set(entry) != {"name", "k"}
                or not isinstance(entry["name"], str) or not re.fullmatch(r"[a-z][a-z0-9-]{0,31}", entry["name"])
                or type(entry["k"]) is not int or not 0 <= entry["k"] < 2 ** 32):
            raise PortError(f"{PLL_SETTINGS_FILE}: each setting is {{name, k}}, k a 32-bit fractional multiplier")
        if entry["name"] in {setting.name for setting in result} or entry["k"] in {setting.k for setting in result}:
            raise PortError(f"{PLL_SETTINGS_FILE}: setting {entry['name']} repeats a name or a K")
        scale = (pll.m + entry["k"] / 2 ** 32) / (pll.m + pll.k / 2 ** 32)
        result.append(PllSetting(entry["name"], entry["k"], tuple(
            PllOutput(output.index, round(output.frequency_mhz * scale, 6),
                      # A phase is VCO taps, so it scales with the period.
                      float(round(output.phase_ps / scale)), output.duty_cycle)
            for output in pll.outputs)))
    return tuple(result)
