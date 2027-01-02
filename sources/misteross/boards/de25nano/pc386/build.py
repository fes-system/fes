#!/usr/bin/env python3
"""Integrate the standard pc386 into the managed DE25 GHRD (see ../machine/board.py).

The machine is the DE10's pc386_system with its display plane derived out
(derive.py), compiled as the DE10 seal compiles it: the pc386 lock's Yosys
SEAL netlist, here at the DE25 machine clock's guest rates. Its memory is a
window in HPS DDR (fes.fabric.de25-hps-window): fes_de25_hps_window's guards,
rebase and bounds, then fes_de25_window_arbiter's one master. Two models
(Deano, 25 Nov 2026: "Both, per-model clocks"), each its own elaboration and
machine clock (model_clocks.py):
- 486sx: fes_i386_cpu as a 486SX (#1962: CPUID, no VME) with no 387: the
  elaboration sets pc386_system's I486 parameter to 1, which the DE10's 386
  seal leaves at 0, and pc386_system ties x87_present to 0, as on the DE10.
- 486dx: the DE25's i486DX (#2135; i486dx/derive.py): fes_i486dx_cpu, the
  integer core's DE25-only derivation with an 8 KiB two-way L1I, 16 KiB four-way
  L1D, load forwarding, and 32-bit scaled-index late forwarding, with the 486
  identity and the 387 on (X87_PRESENT = 1).
The parameters are Yosys top parameters and the DX's files are outside the
DE10's CPU closure, so no shared source changes and the DE10 netlist does not
move.
"""

QUARTUS_NEEDS_VENDOR = "de25"
from fractions import Fraction
from pathlib import Path
import importlib.util
import math
import os
import subprocess
import sys
import tomllib
import fcntl
import json
import shutil
import re

HERE = Path(__file__).resolve().parent
BOARD = "sources/misteross/boards/de25nano/"
MISTEROSS = "sources/misteross/"
NAME = "pc386"
DIRECTORY = "pc386"
CORE_ID = "fes.pc386"
COMPONENT = "fes_de25_pc386_standard"
# The 486s fill the device, so this pc386-only policy keeps the F2SDRAM write
# response FIFO in block RAM, of which half is free, instead of registers.
RESPONSE_FIFO_STORAGE = "response-fifo-memory-blocks-v1"
RESPONSE_FIFO_RECEIPT = "pc386_response_fifo_storage"
# The host simulation and generated-project guard share this FIFO parameter set.
RESPONSE_FIFO_SIM_SHAPES = {
    "f2sdram_write": {
        "SYMBOLS_PER_BEAT": "1", "BITS_PER_SYMBOL": "301", "FIFO_DEPTH": "16",
        "CHANNEL_WIDTH": "0", "ERROR_WIDTH": "0", "USE_PACKETS": "0",
        "USE_FILL_LEVEL": "0", "EMPTY_LATENCY": "1", "USE_STORE_FORWARD": "0", "SYNC_RESET": "1",
    },
}
F2SDRAM_SIM_FIFO_INSTANCE = "write_rsp_fifo"
RESPONSE_FIFO_OPTIONAL_MODEL_KEYS = ("CHANNEL_WIDTH", "ERROR_WIDTH", "USE_FILL_LEVEL")
SDC = BOARD + "pc386/pc386-clocks.sdc"
DERIVE = BOARD + "pc386/derive.py"
WINDOW_GUARD = BOARD + "machine/window_guard.py"
MODELS = {"486dx": None, "486sx": None}
# pc386_system's CPU identity parameter (fes_i386_cpu I486): the 486, both models.
I486 = 1
# pc386_system's VBE (docs/pc386-machine-design.md, VBE; #2217): Bochs DISPI and the
# linear frame buffer, both models. The DE10 leaves it 0, so its netlist does not move.
VBE = 1
# VBE's 800 x 600 dot clock, a guest rate the DE10 does not have.
VBE_RATES = {"DOT2": Fraction(40_000_000)}
# pc386_system's STATUS_RING: the HPS status ring (pc386_status) on port 2. A
# debugging aid, off by default; set 1 here for a build that
# scripts/pc386_cpu_status.py can read.
STATUS_RING = 0
# The 486DX model: pc386_system's CPU is i486dx/'s, with the 387 on.
DX_MODEL = "486dx"
# The board: its own machine PLL on CLOCK1_50. Each model has its own machine
# clock (pc386/model_clocks.py: C0 on the one VCO, the model's PLL IP and the
# reviewed Qsys parent digest its clock generates); model_clock() gives it to
# the board (machine/board.py reads a spec's model_clock for the model it
# builds). No board SDRAM; a window.
BOARD_SDRAM = False
WINDOW = True
MINIMAL_SCANOUT = True
# The build ID is written after the fit, so it cannot move the placement (machine/board.py).
BUILD_ID_ROM = True
STEREO_AUDIO = True
# q16 samples the queue mode on a BIU reset, which also clears other
# state. Implement q16's hold in its data path, not a physical enable
# on the same reset net. This changes mapping, not the RTL or checks.
ASSIGNMENTS = (("AUTO_CLOCK_ENABLE_RECOGNITION", "OFF", "system|cpu_q16"),)
# In fes_i386_x87.sv (`ub_mul <= 64'd1 << sh_pow`), Quartus synthesis maps
# data bit cpu_x87_sh_pow[5] onto opposite-polarity physical SCLR pins of
# cpu_x87_mul_p[*] (LNT-30023). Implement that clear in the LUT data path
# instead of SCLR; this changes mapping, not the RTL or checks.
DX_ASSIGNMENTS = (("ALLOW_SYNCH_CTRL_USAGE", "OFF", "system|cpu_x87_mul_p[*]"),)


def assignments(model=None):
    """Keep the q16 clock-enable assignment; 486dx also disables SCLR inference on x87 mul_p."""
    if selected(model) == DX_MODEL:
        return ASSIGNMENTS + DX_ASSIGNMENTS
    return ASSIGNMENTS
# Qsys writes this peripheral subsystem for the component. Reviewed against the
# Spectrum's (a08edf0b...): no SDRAM conduit; the window's master, control
# slave and bridge (fes_win_cdc) added; one more reset controller, which
# synchronizes the system reset into the machine clock for the component's
# machine_reset and the bridge's machine side (rst_controller_001), so the
# others are renumbered by one; the window's machine-clock interconnect has its
# own (rst_controller_005). The shared FIFO reset derivation checks its bridge
# clock and reset wiring before rewriting it.
# The parent's reviewed digest is per model (model_clocks.py): at every clock
# the parent is this file with only that interconnect's module name changed.
LOCAL_FILES = ("build.py", "derive.py", "signoff_bases.py", "model_clocks.py", "pc386-clocks.sdc", "fes_de25_pc386_standard.v",
               "fes_de25_pc386_standard_hw.tcl",
               "pc386_de25_ata_paged.sv", "pc386_uart_bridge.sv", "pc386_net_bridge.sv")
# The DE25 HPS window, its arbiter, control block and contract header, shared with the other DE25 machines.
WINDOW_FILES = ("fes_de25_hps_window.v", "fes_de25_window_arbiter.v", "fes_de25_window_unpack.v",
                "fes_de25_hps_window_control.v", "generated/fes_de25_hps_window.vh")
# The runtime's side of these contracts is generated from the same files.
CONTRACT_FILES = ("generated/fes_de25_ata_paged.vh", "generated/fes_pc386_serial.vh", "generated/fes_pc386_net.vh")
REVIEW_FILES = ("retimed_tension.py", "retimed_tension.tcl", "retimed_structure.tcl")
SHARED_FILES = ("fes_computer_mailbox.v",)


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


RESPONSE_FIFO_SITES = (
    # (generated tree, FIFO instance, parameters that define its tested shape)
    ("qsys_top", "subsys_hps_f2sdram_adapter_axi4_sub_agent",
     {"WRITE_ACCEPTANCE_CAPABILITY": "16", "READ_ACCEPTANCE_CAPABILITY": "16", "SYNC_RESET": "1"}),
)


def response_fifo_instance_parameters(text, instance):
    ends = [match.start() for match in re.finditer(r"\)\s+" + re.escape(instance) + r"\s+\(", text)]
    if len(ends) != 1:
        raise ValueError("generated response FIFO instance not found exactly once: " + instance)
    start = text.rfind("#(", 0, ends[0])
    parameters = text[start:ends[0]]
    if start < 0 or ";" in parameters:
        raise ValueError("generated response FIFO parameter list differs: " + instance)
    return parameters, dict(re.findall(r"\.(\w+)\s*\(([^()]*)\)", parameters))


def response_fifo_parameter_value(value):
    value = re.sub(r"\s+", "", value)
    literal = re.fullmatch(r"\d+'([sS]?)([bBoOdDhH])([0-9a-fA-F_]+)", value)
    if literal:
        base = {"b": 2, "o": 8, "d": 10, "h": 16}[literal.group(2).lower()]
        return str(int(literal.group(3).replace("_", ""), base))
    if re.fullmatch(r"[0-9][0-9_]*", value):
        return str(int(value.replace("_", ""), 10))
    return value


def verify_response_fifo_sim_shape(project):
    """Refuse generated F2SDRAM FIFO shapes that the pc386 host bench does not model."""
    project = Path(project)
    outer_matches = []
    fifo_matches = []
    fifo_sources = []
    # The generated AXI slave agent is emitted as a hashed module under
    # qsys_top/altera_merlin_axi_slave_ni_*/synth. Other HPS subsystems also
    # contain write_rsp_fifo instances, so searching the whole project counts
    # unrelated EMIF simulation models as duplicates.
    agent_files = sorted(project.glob(
        "qsys_top/altera_merlin_axi_slave_ni_*/synth/qsys_top_altera_merlin_axi_slave_ni_*.sv"))
    for path in sorted((*project.rglob("*.v"), *project.rglob("*.sv"))):
        text = path.read_text(errors="replace")
        if re.search(r"\)\s+subsys_hps_f2sdram_adapter_axi4_sub_agent\s+\(", text):
            outer_matches.append(response_fifo_instance_parameters(text, "subsys_hps_f2sdram_adapter_axi4_sub_agent")[1])
    for path in agent_files:
        text = path.read_text(errors="replace")
        if re.search(r"\)\s+" + re.escape(F2SDRAM_SIM_FIFO_INSTANCE) + r"\s+\(", text):
            fifo_matches.append(response_fifo_instance_parameters(text, F2SDRAM_SIM_FIFO_INSTANCE)[1])
            fifo_sources.append(text)
    if len(outer_matches) != 1:
        raise ValueError("generated F2SDRAM response FIFO agent not found exactly once")
    if len(fifo_matches) != 1:
        raise ValueError("generated F2SDRAM simulated write response FIFO not found exactly once")
    outer = {key: response_fifo_parameter_value(value) for key, value in outer_matches[0].items()}
    expected_outer = {"ST_DATA_W": "300", "WRITE_ACCEPTANCE_CAPABILITY": "16",
                      "READ_ACCEPTANCE_CAPABILITY": "16", "SYNC_RESET": "1"}
    if any(outer.get(key) != value for key, value in expected_outer.items()):
        raise ValueError("generated F2SDRAM response FIFO agent shape differs")
    expected = RESPONSE_FIFO_SIM_SHAPES["f2sdram_write"]
    actual = {}
    for key, value in fifo_matches[0].items():
        value = value.strip()
        if key == "BITS_PER_SYMBOL" and re.fullmatch(r"ST_DATA_W\s*\+\s*1", value):
            value = str(int(outer["ST_DATA_W"]) + 1)
        elif value in outer:
            value = outer[value]
        elif key == "EMPTY_LATENCY" and value == "EMPTY_LATENCY" and re.search(
                r"\bparameter\s+EMPTY_LATENCY\s*=\s*1\s*[,)]", fifo_sources[0]):
            # Qsys leaves this parameter at the generated agent's checked default.
            value = "1"
        actual[key] = response_fifo_parameter_value(value)
    if any((key in actual and actual[key] != value) or
           (key not in actual and key not in RESPONSE_FIFO_OPTIONAL_MODEL_KEYS)
           for key, value in expected.items()):
        raise ValueError("generated F2SDRAM write response FIFO shape differs from simulation model")
    return expected


def response_fifo_memory(text, instance, expected):
    """Set memory-block storage only on a generated FIFO with the simulated shape."""
    parameters, found = response_fifo_instance_parameters(text, instance)
    ends = [match.start() for match in re.finditer(r"\)\s+" + re.escape(instance) + r"\s+\(", text)]
    start = text.rfind("#(", 0, ends[0])
    actual = {key: response_fifo_parameter_value(value) for key, value in found.items()}
    if actual.get("USE_MEMORY_BLOCKS") != "0" or any(actual.get(key) != value for key, value in expected.items()):
        raise ValueError("generated response FIFO shape differs: " + instance)
    changed, count = re.subn(r"(\.USE_MEMORY_BLOCKS\s*\()0(\))", r"\g<1>1\g<2>", parameters)
    if count != 1:
        raise ValueError("generated response FIFO storage switch differs: " + instance)
    return text[:start] + changed + text[ends[0]:]


def response_fifo_originals(project):
    """Find each generated interconnect containing one of the selected FIFOs."""
    verify_response_fifo_sim_shape(project)
    found = {}
    for tree, instance, _ in RESPONSE_FIFO_SITES:
        holders = [path for path in sorted((project / tree).glob("**/altera_mm_interconnect_*/synth/*.v"))
                   if re.search(r"\)\s+" + re.escape(instance) + r"\s+\(", path.read_text(errors="replace"))]
        if len(holders) != 1 or holders[0].is_symlink():
            raise ValueError("generated response FIFO interconnect not found exactly once: " + instance)
        found[holders[0].relative_to(project).as_posix()] = holders[0].read_bytes()
    if len(found) != len(RESPONSE_FIFO_SITES):
        raise ValueError("generated response FIFOs share an interconnect file")
    return found


def response_fifo_derived(originals):
    derived = {}
    for (tree, instance, expected), name in zip(RESPONSE_FIFO_SITES, originals):
        if not name.startswith(tree + "/"):
            raise ValueError("retained response FIFO interconnect differs: " + name)
        derived[name] = response_fifo_memory(originals[name].decode(), instance, expected).encode()
    return derived


def response_fifo_receipt(originals, derived):
    return {"policy": RESPONSE_FIFO_STORAGE, "storage": "memory blocks; same depth, ports and latency",
            "files": {name: {"before_sha256": board.sha(originals[name]),
                             "after_sha256": board.sha(derived[name])} for name in originals}}


def apply_response_fifo_storage(directory):
    """Rewrite the generated response FIFOs and retain their original bytes."""
    retained = directory / "response-fifo-originals"
    retained.mkdir(exist_ok=False)
    originals = response_fifo_originals(directory / "project")
    derived = response_fifo_derived(originals)
    for name, data in originals.items():
        (retained / name).parent.mkdir(parents=True, exist_ok=True)
        (retained / name).write_bytes(data)
        (directory / "project" / name).write_bytes(derived[name])
    receipt = response_fifo_receipt(originals, derived)
    (directory / "response-fifo-storage.json").write_text(json.dumps(receipt, indent=2, sort_keys=True) + "\n")
    return verify_response_fifo_storage(directory)


def verify_response_fifo_storage(directory):
    """Verify the generated files still equal the recorded, narrowly rewritten originals."""
    verify_response_fifo_sim_shape(directory / "project")
    retained = directory / "response-fifo-originals"
    receipt = json.loads((directory / "response-fifo-storage.json").read_text())
    names = sorted(path.relative_to(retained).as_posix() for path in retained.rglob("*") if path.is_file())
    if names != sorted(receipt.get("files", {})) or len(names) != len(RESPONSE_FIFO_SITES):
        raise ValueError("retained response FIFO inventory differs")
    originals = {name: (retained / name).read_bytes()
                 for tree, _, _ in RESPONSE_FIFO_SITES for name in names if name.startswith(tree + "/")}
    derived = response_fifo_derived(originals)
    for name, data in derived.items():
        if (directory / "project" / name).read_bytes() != data:
            raise ValueError("derived response FIFO interconnect changed: " + name)
    if receipt != response_fifo_receipt(originals, derived):
        raise ValueError("response FIFO storage receipt differs")
    return receipt


class RegisteredBoard:
    """Apply pc386-only generated FIFO storage and model-specific fit checks."""

    def __init__(self, delegate):
        self.delegate = delegate

    def __getattr__(self, name):
        return getattr(self.delegate, name)

    def generate(self, spec, output, scanout, combined, hps, display, tool, version):
        self.delegate.generate(spec, output, scanout, combined, hps, display, tool, version)
        directory = output / "combined/hps"
        receipt = apply_response_fifo_storage(directory)
        path = directory / "generation.json"
        generation = json.loads(path.read_text())
        generation[RESPONSE_FIFO_RECEIPT] = receipt
        path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")

    def verify_response_fifo_storage(self, output):
        directory = output / "combined/hps"
        receipt = verify_response_fifo_storage(directory)
        generation = json.loads((directory / "generation.json").read_text())
        if generation.get(RESPONSE_FIFO_RECEIPT) != receipt:
            raise ValueError("pc386 response FIFO generation receipt differs")
        return receipt

    def compile_board(self, spec, output, scanout, hps, display, tool):
        from boards.de25nano.scanout import machine_findings

        self.verify_response_fifo_storage(output)
        directory = output / "combined/hps"
        record = output.parent / "build-inputs.json"
        try:
            model = json.loads(record.read_bytes())["parameters"]["model"]
            prepared_model = json.loads((directory / "inputs.json").read_bytes())[self.delegate.RECORD]["model"]
        except (OSError, ValueError, KeyError, TypeError) as error:
            raise machine_findings.BuildError("DE25 pc386 registered fit lacks a recorded or prepared model") from error
        if not isinstance(model, str) or model not in MODELS:
            raise machine_findings.BuildError(f"DE25 pc386 registered fit has unknown model {model!r}")
        if model != prepared_model:
            raise machine_findings.BuildError(
                f"DE25 pc386 recorded model {model!r} differs from prepared model {prepared_model!r}")

        with quartus_lease("pro", label="DE25 pc386 registered fit"):
            artifact = self.delegate.compile_board(spec, output, scanout, hps, display, tool)
            self.verify_response_fifo_storage(output)
            basis = load(HERE / "signoff_bases.py", "de25_pc386_signoff_bases")
            drc = (directory / "project/output_files/golden_top.tq.drc.signoff.rpt").read_text()
            proof = load(HERE / "retimed_tension.py", "de25_pc386_retimed_tension")
            subjects = proof.fit_targets(drc, basis.CPU_CONTROL_TENSION, basis.RETIMED_CONTROL_TENSION,
                                         basis.BIU_RESET_FIT_PROOF)
            if subjects:
                proof.collect(output, tool.with_name("quartus_sta"), subjects)
            aliases = proof.reviewed_biu_reset_targets(drc, basis.BIU_RESET_FIT_PROOF)
            if aliases:
                proved = proof.retained_targets(output)
                proof.require_biu_reset_fit_proof(drc, proved, basis.BIU_RESET_FIT_PROOF)
            return artifact


sys.path.insert(0, str(HERE.parents[2]))
from scripts import pc386_quartus as sealer  # noqa: E402
from scripts import yosys_netlist  # noqa: E402
from scripts import pc386_device_fit as fit  # noqa: E402
from scripts.quartus_tools import quartus_lease  # noqa: E402

board = RegisteredBoard(load(HERE.parent / "machine/board.py", "de25_pc386_machine_board"))
dx = load(HERE / "i486dx/derive.py", "de25_pc386_i486dx_derive")
CLOCKS = load(HERE / "model_clocks.py", "de25_pc386_model_clocks")
VCO = Fraction(CLOCKS.VCO_NUMERATOR, CLOCKS.VCO_DENOMINATOR)


def model_clock(model=None):
    """One model's machine clock, as machine/board.py's clocks() and the parent check take it: its
    rate (hz, and the exact clock), PLL IP and parameters, SDRAM clocks (none), the board top's PLL
    comment and the reviewed parent digest; and the guest-rate AUDIO ratio its clock gives."""
    model = model or next(iter(MODELS))
    if model not in MODELS or model not in CLOCKS.MODEL_CLOCKS:
        raise ValueError("pc386 has no model " + str(model))
    entry = CLOCKS.MODEL_CLOCKS[model]
    c0 = entry["c0"]
    clock = VCO / c0
    mhz = f"{float(clock / 1_000_000):.6f}"
    return {"model": model, "c0": c0, "clock": clock, "hz": round(clock), "mhz": mhz,
            "pll_ip": BOARD + "pc386/" + entry["pll_ip"],
            "pll_parameters": {"gui_number_of_clocks": "2", "gui_output_clock_frequency0": mhz,
                               "gui_output_clock_frequency1": f"{float(VCO / CLOCKS.AUDIO_C / 1_000_000):.6f}"},
            "sdram_clocks": (),
            "pll_comment": ("// One PLL on CLOCK1_50 in place of the stock audio PLL, whose pin can feed no\n"
                            f"// second one: x 188/3, then /{c0} for the {model}'s {mhz} MHz machine clock and\n"
                            f"// /{CLOCKS.AUDIO_C} for the 12.287582 MHz audio master clock (-34 ppm).\n"),
            "parent_sha256": entry["parent_sha256"],
            # The mixer's frame request against the I2S's rate: the audio master / 256 over the
            # machine clock, (VCO / 255 / 256) / (VCO / C0).
            "audio": Fraction(c0, CLOCKS.AUDIO_C * 256)}

DX_READ_CACHE = "fes_i486dx_read_cache.sv"
DX_FILES = ("derive.py", "fes_i486dx_l1i.sv", "fes_i486dx_x87.sv", "fes_i486dx_x87_slow.sv",
            "fes_i486dx_x87_trans.sv", "fes_i486dx_dfwd.sv", "fes_i486dx_agu.sv", DX_READ_CACHE)
SOURCES = ({BOARD + "pc386/" + name for name in (*LOCAL_FILES, *REVIEW_FILES)} |
           {BOARD + "pc386/i486dx/" + name for name in DX_FILES} |
           {BOARD + "shared-rtl/" + name for name in (*WINDOW_FILES, *CONTRACT_FILES)} |
           {WINDOW_GUARD, "sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v"} |
           {MISTEROSS + path for path in sealer.MACHINE_SOURCES + sealer.INCLUDES} |
           {MISTEROSS + path for path in (sealer.FIRMWARE_LOCK, sealer.LOCK, "scripts/yosys_netlist.py",
                                          "scripts/pc386_quartus.py", "scripts/pc386_device_fit.py")})


FES_BIOS_SOURCE = "cores/fes-pc386/firmware/fes_at/"
FES_BIOS_OUTPUT = "build/firmware/fes-at/"
FES_BIOS_IMAGES = {"bios": "fes-at.bin", "vgabios": "fes-vga.bin", "rom_hex": "fes-at.hex"}
FES_BIOS_LOCK = FES_BIOS_SOURCE + "roms.lock"
FES_BIOS = False


def fes_bios_sources():
    directory = board.ROOT / MISTEROSS / FES_BIOS_SOURCE
    return {MISTEROSS + FES_BIOS_SOURCE + path.name for path in directory.iterdir()
            if path.suffix == ".inc" or path.name in ("bios.asm", "vga.asm", "font.py", "build.py", "roms.lock")}


def select_fes_bios():
    global FES_BIOS, SOURCES
    FES_BIOS = True
    SOURCES = SOURCES | fes_bios_sources()


def firmware_parameters(root, *, fes_bios=False):
    if not fes_bios:
        digests = {**sealer.firmware_digests(root), "rom_hex": sealer.pinned_rom_digest(root)}
        return {"firmware": json.dumps(digests, sort_keys=True)}
    lock = tomllib.loads((root / FES_BIOS_LOCK).read_text())
    digests = {name: lock[name] for name in FES_BIOS_IMAGES}
    if set(lock) != set(digests) or any(not isinstance(sha, str) or not re.fullmatch(r"[a-f0-9]{64}", sha)
                                       for sha in digests.values()):
        raise ValueError(f"{FES_BIOS_LOCK} must pin the two ROMs and their combined hex")
    return {"firmware_profile": "fes-at", "firmware": json.dumps(digests, sort_keys=True)}


def checked_fes_bios(root):
    digests = json.loads(firmware_parameters(root, fes_bios=True)["firmware"])
    images = {}
    for name, basename in FES_BIOS_IMAGES.items():
        path = root / FES_BIOS_OUTPUT / basename
        if not path.is_file():
            raise ValueError(f"{path} missing; run {FES_BIOS_SOURCE}build.py --rom before the seal")
        images[name] = path.read_bytes()
        if board.sha(images[name]) != digests[name]:
            raise ValueError(f"{basename} differs from {FES_BIOS_LOCK}")
    return images["rom_hex"]


def guest_rates(model=None):
    """pc386_system's N/D pairs at the DE25 machine clock, exact rationals of it.

    AUDIO is the one fixed ratio: the I2S runs at the audio clock / 256, so
    the mixer's frame request is that rate over the machine clock (C0 / 65280,
    1/1280 at C0 = 51) rather than 48 kHz of the true clock, which would drift
    against the I2S.
    """
    clock = model_clock(model)
    parameters = {}
    for name, rate in {**sealer.GUEST_RATES, **VBE_RATES}.items():
        ratio = clock["audio"] if name == "AUDIO" else rate / clock["clock"]
        if ratio.numerator >= 2 ** 31 or ratio.denominator >= 2 ** 31:
            raise ValueError(f"{name} does not fit pc386_system's integer parameters")
        parameters[f"{name}_N"], parameters[f"{name}_D"] = ratio.numerator, ratio.denominator
    parameters["ATA_RESET_CLOCKS"] = math.ceil(sealer.ATA_RESET_SECONDS * clock["clock"])
    return parameters


def selected(model=None):
    """The model a call builds: the first (486dx) when none is named. An unknown model is refused, so a
    model is never built as another."""
    model = model or next(iter(MODELS))
    if model not in MODELS:
        raise ValueError("pc386 has no model " + str(model))
    return model


def capture_parameters(model=None):
    model = selected(model)
    # Use the exact PLL rational, not the rounded MHz in the Quartus IP.
    pcm = Fraction(48_000) / model_clock(model)["clock"]
    return {"NATIVE_CAPTURE": 1, "CAPTURE_AUDIO_N": pcm.numerator, "CAPTURE_AUDIO_D": pcm.denominator}


def machine_parameters(model=None):
    """Top parameters: guest rates, the 486 identity, VBE, native capture, the status ring and the DX's 387."""
    model = selected(model)
    return {**guest_rates(model), "I486": I486, "VBE": VBE, **capture_parameters(model), "STATUS_RING": STATUS_RING,
            **({"X87_PRESENT": 1} if model == DX_MODEL else {})}


# The pc386 lock's Yosys, once authenticated. A producer authenticates it
# before its controlled environment (which carries no toolchain cache) and the
# elaboration uses exactly that tool; board.main authenticates it from the
# caller's environment.
FRONT_END = None


def authenticate_front_end(*, cache_root=None, gpu_router=None):
    """Authenticate the pc386 lock's Yosys from the slot gpu_router selects; nothing routes on a GPU."""
    global FRONT_END
    cache = cache_root or os.environ.get("FES_TOOLCHAIN_CACHE_ROOT")
    if not cache:
        raise ValueError("the pc386 lock's toolchain cache is required (--cache-root or FES_TOOLCHAIN_CACHE_ROOT)")
    router = gpu_router or os.environ.get("FES_GPU_ROUTER", "OFF")
    tool = yosys_netlist.authenticate(board.ROOT / MISTEROSS, cache_root=Path(cache), gpu_router=router,
                                      lock=sealer.LOCK)
    if FRONT_END is not None and FRONT_END.identity != tool.identity:
        raise ValueError("the pc386 lock's Yosys changed during the build")
    FRONT_END = tool
    return tool


def record_parameters(root, model=None):
    """A producer record's machine parameters, from the source module at root: guest rates, the
    linked firmware, the CPU and x87 identity and native capture with presenter removed."""
    root, model = Path(root), selected(model)
    parameters = {"front_end": "yosys-seal-netlist", "guest_rates": json.dumps(guest_rates(model), sort_keys=True),
                  "i486": I486, "vbe": VBE,
                  **firmware_parameters(root, fes_bios=FES_BIOS),
                  "x87_present": False, "presenter_removed": True,
                  "native_capture": json.dumps(capture_parameters(model), sort_keys=True),
                  "signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1"}
    if model == DX_MODEL:
        selected_dx = load(root / dx.BOARD / "derive.py", "de25_pc386_record_i486dx")
        parameters.update(cpu=selected_dx.TOP, x87_present=True, x87_queue_depth=selected_dx.QUEUE_DEPTH)
    return parameters


# Where machine_netlist stages its derived sources, relative to the checkout's
# sources/misteross.
ELABORATION = "build/de25-pc386/elaboration"


def elaborate(root, yosys, staged, sources, *, top, includes, parameters):
    """Write staged ({name: bytes}) into root/ELABORATION and elaborate top from sources with the seal's
    Yosys program, run in root; the netlist's bytes.

    Yosys's names follow the paths it is given: a function's result wire carries
    its file's path (DeanoC/yosys#80) and the module keeps a src attribute. Every
    path it is given is relative to root, so the checkout's location never
    reaches the netlist: the same sources elaborate to the same bytes in any
    checkout, which an RBF reproduction, the envelope fits and a fit seed need.
    The staging directory is shared within a checkout, so it is held under a lock.
    """
    root = Path(root)
    paths = [*sources, *includes]
    if any(Path(path).is_absolute() for path in paths):
        raise ValueError("the elaboration's sources and includes must be relative to the checkout")
    work = root / ELABORATION
    work.parent.mkdir(parents=True, exist_ok=True)
    netlist = f"{ELABORATION}/{top}.v"
    program = yosys_netlist.program(yosys_netlist.SEAL, top=top, sources=sources, includes=includes,
                                    parameters=parameters, netlist=netlist)
    with open(work.parent / "elaboration.lock", "w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        shutil.rmtree(work, ignore_errors=True)
        work.mkdir()
        for name, data in staged.items():
            (work / name).write_bytes(data)
        yosys_netlist.run(yosys, program, cwd=root, program_file=work / "machine.ys", log=work / "yosys.log")
        log = (work / "yosys.log").read_text(errors="replace")
        if "implicitly declared" in log:
            raise ValueError("the seal's Yosys reported implicit declarations (DeanoC/yosys#79)")
        return (root / netlist).read_bytes()


def machine_netlist(sources, derived_files, model=None, cpu=None, *, fes_bios=False):
    """The derived pc386_system as the pc386 lock's Yosys elaborates it (SEAL).

    It checks the captured source and stages the selected firmware under the
    elaboration lock. The default firmware still uses the shared pc386 pin.
    """
    root = board.ROOT / MISTEROSS
    for path, data in sources.items():
        if path.startswith(MISTEROSS) and (board.ROOT / path).read_bytes() != data:
            raise ValueError("the checkout is not the captured source: " + path)
    if (cpu is not None) != (selected(model) == DX_MODEL):
        raise ValueError("the 486DX, and only it, elaborates the i486DX's CPU")
    if not fes_bios:
        sealer.check_rom(root)
    yosys = FRONT_END or authenticate_front_end()
    swap = {}
    by_name = {Path(path).name: path for path in sealer.MACHINE_SOURCES}
    added = []
    staged = dict(derived_files)
    if fes_bios:
        hex_path = f'{ELABORATION}/{FES_BIOS_IMAGES["rom_hex"]}'
        default = f'parameter ROM_HEX = "{sealer.ROM_HEX}"'.encode()
        # The non-deferred frontend reads the ROM's default module before
        # hierarchy passes down the top's parameter. Stage both defaults.
        for reader in sealer.ROM_HEX_READERS:
            name = Path(reader).name
            reader_source = staged.get(name, sources[MISTEROSS + reader])
            if reader_source.count(default) != 1:
                raise ValueError(f"{reader} is missing the expected ROM_HEX default")
            staged[name] = reader_source.replace(default, f'parameter ROM_HEX = "{hex_path}"'.encode())

    for name in staged:
        if name in by_name:
            swap[by_name[name]] = f"{ELABORATION}/{name}"
        else:
            added.append(f"{ELABORATION}/{name}")
    if cpu is not None:
        # The 486DX: its derived CPU (written under fes_i386_cpu.sv's name) and the forks in place of
        # the integer core's files.
        staged[Path(dx.CPU_UPSTREAM).name] = cpu
        replaced = dx.cpu_sources(yosys_netlist.CPU_SOURCES, f"{ELABORATION}/{Path(dx.CPU_UPSTREAM).name}")
        swap.update({old: new for old, new in zip(yosys_netlist.CPU_SOURCES, replaced) if old != new})
    drop = {"cores/fes-pc386/rtl/pc386_presenter.sv", "cores/fes-pc386/rtl/pc386_snapshot.sv"}
    if "pc386_de25_ata_paged.sv" in derived_files:
        drop.add("cores/fes-pc386/rtl/pc386_disk.sv")
    machine = tuple(swap.get(path, path) for path in sealer.MACHINE_SOURCES if path not in drop) + tuple(added)
    if fes_bios:
        staged[FES_BIOS_IMAGES["rom_hex"]] = checked_fes_bios(root)
    data = elaborate(root, yosys.path, staged, machine, top=sealer.MACHINE_TOP,
                     includes=(*sealer.INCLUDE_DIRS, "boards/de25nano/shared-rtl/generated"),
                     parameters=machine_parameters(model))
    # As every Agilex 5 fit of this netlist prepares it (pc386_device_fit): M20K
    # where the RTL names Cyclone V's M10K, and no bare attribute repeated beside
    # its valued form, which Quartus Pro 26.3 refuses (Error 22074).
    text, renamed = fit.retarget_ram_attribute(data.decode())
    text, duplicates = fit.drop_duplicate_attributes(text)
    # Function result wires carry a counter that differs between Yosys builds of
    # the same lock; their rank among the same call site's results does not.
    text, results = yosys_netlist.canonical_function_results(text)
    return text.encode(), {"m10k_to_m20k": renamed, "duplicate_attributes_dropped": duplicates,
                           "function_results_ranked": results}


def elaboration(sources, model=None):
    """A model's derived machine files (keyed by name, as machine_netlist takes them), the 486DX's derived
    CPU (None for the 486SX) and their records, without running Yosys."""
    model = selected(model)
    derive = board.module(sources, DERIVE, "pc386_selected_derive")
    derived = {}
    machine, derived["pc386_machine.sv"] = derive.retarget_machine(
        sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_machine.sv"])
    system, derived["pc386_system.sv"] = derive.retarget_system(
        sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_system.sv"])
    at_core, derived["pc386_at_core.sv"] = derive.retarget_at_core(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_at_core.sv"])
    uart, derived["pc386_uart.sv"] = derive.retarget_uart(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_uart.sv"])
    io_dec, derived["pc386_io.sv"] = derive.retarget_io(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_io.sv"])
    port2, derived["pc386_port2.sv"] = derive.retarget_port2(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_port2.sv"])
    ata, derived["pc386_ata.sv"] = derive.retarget_ata(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_ata.sv"])
    rtc, derived["pc386_rtc.sv"] = derive.retarget_rtc(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_rtc.sv"])
    vga, derived["pc386_vga.sv"] = derive.retarget_vga(sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_vga.sv"])
    vga_scanout, derived["pc386_vga_scanout.sv"] = derive.retarget_vga_scanout(
        sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_vga_scanout.sv"])
    storage, derived["fes_computer_storage.v"] = derive.retarget_storage(
        sources[MISTEROSS + "cores/fes-common/rtl/fes_computer_storage.v"])
    files = {"pc386_machine.sv": machine, "pc386_system.sv": system, "pc386_at_core.sv": at_core,
             "pc386_uart.sv": uart, "pc386_io.sv": io_dec, "pc386_port2.sv": port2,
             "pc386_uart_bridge.sv": sources[BOARD + "pc386/pc386_uart_bridge.sv"],
             "pc386_net_bridge.sv": sources[BOARD + "pc386/pc386_net_bridge.sv"],
             "pc386_ata.sv": ata, "pc386_rtc.sv": rtc, "pc386_vga.sv": vga,
             "pc386_vga_scanout.sv": vga_scanout, "fes_computer_storage.v": storage,
             "pc386_de25_ata_paged.sv": sources[BOARD + "pc386/pc386_de25_ata_paged.sv"]}
    cpu = None
    if model == DX_MODEL:
        i486dx = board.module(sources, BOARD + "pc386/i486dx/derive.py", "pc386_selected_i486dx")
        for upstream, (fork, pinned) in i486dx.FORKS.items():
            if board.sha(sources[MISTEROSS + upstream]) != pinned:
                raise ValueError("an i486DX fork is behind its upstream: " + upstream)
            if MISTEROSS + fork not in sources:
                raise ValueError("an i486DX fork is not a captured source: " + fork)
        files["pc386_system.sv"], derived["pc386_system_486dx_cpu"] = derive.retarget_system_cpu(system)
        files[DX_READ_CACHE] = sources[BOARD + "pc386/i486dx/" + DX_READ_CACHE]
        cpu, derived[i486dx.CPU_FILE] = i486dx.derive_cpu(sources[MISTEROSS + i486dx.CPU_UPSTREAM])
    return files, cpu, derived


def component_files(sources, model=None, *, mlab_to_m20k=None):
    """The machine's own component files for a model; the board adds the shared shell."""
    model = selected(model)
    if mlab_to_m20k is None:
        mlab_to_m20k = (model == DX_MODEL)
    files = {}
    for name in LOCAL_FILES:
        if name.endswith((".v", ".tcl", ".vh")):
            files[name] = sources[BOARD + "pc386/" + name]
    for name in (*WINDOW_FILES, *CONTRACT_FILES):
        files[name] = sources[BOARD + "shared-rtl/" + name]
    machine_files, cpu, derived = elaboration(sources, model)
    derive = board.module(sources, BOARD + "pc386/derive.py", "pc386_selected_derive")
    if mlab_to_m20k:
        machine_files["pc386_ram.sv"], derived["pc386_ram.sv"] = derive.retarget_ram(
            sources[MISTEROSS + "cores/fes-pc386/rtl/pc386_ram.sv"])
    guard = "fes_hps_ddr_guard.v"
    window = board.module(sources, WINDOW_GUARD, "pc386_selected_window_guard")
    files[guard], derived[guard] = window.retarget_window_guard(
        sources[MISTEROSS + "cores/fes-common/rtl/" + guard], writedata_m20k=mlab_to_m20k)
    files["pc386_system.v"], prepared = machine_netlist(
        sources, machine_files, model, cpu, **({"fes_bios": True} if FES_BIOS else {}))
    derived["pc386_system.v"] = {"front_end": "yosys-seal-netlist", "guest_rates": guest_rates(model),
                                 "netlist_sha256": board.sha(files["pc386_system.v"]), "I486": I486, "VBE": VBE,
                                 **prepared,
                                 "x87": {"x87_present": "tied 0 in pc386_system"}}
    if model == DX_MODEL:
        derived["pc386_system.v"].update(model=model, X87_PRESENT=1, cpu=dx.TOP, x87={"x87_present": "X87_PRESENT = 1"},
                                         forks={upstream: fork for upstream, (fork, _) in dx.FORKS.items()})
    return files, derived


def project_files(sources):
    return {}


if __name__ == "__main__":
    board.delegate.main(sys.modules[__name__])
