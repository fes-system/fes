#!/usr/bin/env python3
"""Seal the 100 MHz RAM tester through the authenticated HIP lane.

The core speaks fes.application 1.0 with fixed 720p, the gamepad and
fes.memory.hps-ddr. It tests the SDRAM addon and all three HPS DDR ports at
the memory clock. Memory traffic is local to the FPGA; the mailbox has no
memory opcode. This recipe never programs a kit.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys
import tempfile

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.compiler_read_audit import guard_functional_source
from scripts.functional_execution import FunctionalInvocation, source_roots_for_producer
from scripts import fes_build_common as board
from scripts import fes_de10nano_evidence as board_evidence
from scripts.core_package import encode_manifest
from scripts.export_core_package import build_identity, encode_build_record, export_package, functional_record_fields
from scripts.search_placer_qor import SearchError, route_after_synth
from scripts import pnr_recipe
from scripts import ramtest_sdram_window as sdram_window

QSF = "cores/fes-ramtest/constraints.qsf"
# The tester's own pad registers, after the pin file PC/XT shares; nextpnr
# reads the two as one QSF written to the build directory.
PAD_QSF = "cores/fes-ramtest/sdram-pads.qsf"
BUILD_QSF = "constraints.qsf"
BUILD_OUTPUTS = (
    "synth.json", "routed.json", "core.rbf", "timing.json",
    "yosys.log", "nextpnr.log", "build-summary.json", "manifest.toml", "qor-ranking.json",
    BUILD_QSF,
)
ORDINARY_RESOURCES = frozenset({
    "MISTRAL_BUF", "MISTRAL_CLKENA", "MISTRAL_COMB", "MISTRAL_FF", "MISTRAL_IO",
    "altiobuf_bidir",
})
REQUIRED_RESOURCES = {
    "altera_pll": 1,
    "cyclonev_hps_interface_mpu_general_purpose": 1,
    "cyclonev_hps_interface_peripheral_i2c": 1,
    "cyclonev_hps_interface_fpga2sdram": 1,
}
FORBIDDEN_RESOURCES = frozenset({
    "MISTRAL_M10K", "MISTRAL_MLAB", "MISTRAL_MUL9X9", "MISTRAL_MUL18X18",
    "MISTRAL_MUL18X19", "MISTRAL_MUL18X19_COMBINED", "MISTRAL_MUL27X27",
})
REQUIRED_ZERO_RESOURCES = frozenset({"cyclonev_oscillator"})
ROOT = Path(__file__).resolve().parents[1]
RECIPE = "scripts/build_fes_ramtest.py"
ABI_DEFINITION = "cores/fes-common/generated/fes_application.vh"
RTL_SOURCES = (
    "cores/fes-pong/rtl/pixel_pll.v",
    "cores/fes-common/rtl/fes_application_gp.v",
    "cores/fes-common/rtl/fes_video_720p.v",
    "cores/fes-common/rtl/fes_hps_ddr.v",
    "cores/fes-common/rtl/fes_hps_ddr_guard.v",
    "cores/fes-ramtest/rtl/mem_channel.v",
    "cores/fes-ramtest/rtl/sdram_byte_lane.v",
    "cores/fes-ramtest/rtl/pattern_latch.v",
    "cores/fes-ramtest/rtl/ram_font.v",
    "cores/fes-ramtest/rtl/ram_display.v",
    "cores/fes-common/rtl/sdram/fes_sdram.v",
    "cores/fes-common/rtl/sdram/fes_sdram_de10.v",
    "cores/fes-ramtest/rtl/ddr_rates.v",
    "cores/fes-ramtest/rtl/ddr_channel.v",
    "cores/fes-ramtest/rtl/lat_stats.v",
    "cores/fes-ramtest/rtl/lat_monitor.v",
    "cores/fes-ramtest/rtl/top.v",
)
RAM_PLL = "cores/fes-ramtest/rtl/ram_pll.v"
# The rate uses the per-core lock and common HIP compiler slot. Yosys
# declares every fpga2sdram port and nextpnr times the HPS port paths.
TOOLCHAIN_LOCK = "cores/fes-ramtest/toolchain.lock"
TOOLCHAIN_ROOT = "build/toolchain/fes-ramtest"
PINNED_INPUTS = (
    RECIPE, "scripts/compiler_read_audit.py", "scripts/source_repository.py",
    "scripts/functional_execution.py", "scripts/fes_build_common.py",
    "scripts/fes_de10nano_evidence.py", "scripts/pnr_recipe.py", ABI_DEFINITION, TOOLCHAIN_LOCK,
    QSF, PAD_QSF, board_evidence.SDC, *RTL_SOURCES,
)
MEMORY_MHZ = 100
OUTPUT_100 = Path("build/fes-ramtest-100")
MEMORY_PLL_100 = {
    "duty_cycle0": "00000000000000000000000000110010",
    "duty_cycle1": "00000000000000000000000000110010",
    "fractional_vco_multiplier": "false",
    "number_of_clocks": "00000000000000000000000000000010",
    "operation_mode": "direct",
    "output_clock_frequency0": "100.0 MHz",
    "output_clock_frequency1": "100.0 MHz",
    "phase_shift0": "0 ps",
    "phase_shift1": "9167 ps",
    "reference_clock_frequency": "50.0 MHz",
}


# The build ID hashes the source revision, so each commit synthesises a
# slightly different netlist and no single seed stays good. The seal routes
# the seeds in turn and keeps the first that meets every clock at signoff.
PNR = pnr_recipe.recipe_for("fes.ramtest")
PLACER_SEEDS = tuple(PNR["seeds"])
# Timing weight 300 and criticality exponent 5 from the 30 Nov 2026 playbook
# matrix (docs/validation/2026-11-30-fes-ramtest-timing-playbook).
PLACER_TIMING_WEIGHT = PNR["timing_weights"][0]
PLACER_CRITICALITY_EXPONENT = PNR["critexp"]
ROUTE_TIMEOUT_SECONDS = PNR["timeout_s"]


def inputs_for(memory_mhz: int = MEMORY_MHZ) -> tuple[str, ...]:
    # compiler_read_audit's generic producer guard passes the rate through for
    # this producer. That hook sits in every core's source closure, so it is
    # left alone here and the argument is accepted and ignored.
    return PINNED_INPUTS + (RAM_PLL,)


def gpu_choice(gpu_router: str) -> tuple[str, str, str]:
    """Map a router selection to its sealed backend, architectures and lane.

    CUDA records ``unused`` architectures because the gfx list is a HIP
    compiler input; recording it under CUDA would attest a lane that did not
    build the router. This mirrors the router-selectable producers.
    """
    backend = board.gpu_backend_for_router(gpu_router)
    if gpu_router == "HIP":
        return backend, board.FES_GPU_ARCHITECTURES, board.FES_TOOLCHAIN_CONFIGURATION
    return backend, "unused", board.cuda_toolchain_configuration()


def authenticate_for(root: Path, cache_root: Path | None,
                     gpu_router: str = board.FES_GPU_ROUTER):
    _backend, architectures, configuration = gpu_choice(gpu_router)
    return board._authenticate_tools(
        root, lock_path=root / TOOLCHAIN_LOCK, toolchain_root=root / TOOLCHAIN_ROOT,
        expected_configuration={"nextpnr": configuration},
        gpu_router=gpu_router, hip_architectures=architectures,
        cache_root=cache_root,
    )


def _require_clean_source(root, *, identity_version=2):
    return board._require_clean_source(root, pinned_inputs=inputs_for(), identity_version=identity_version)


def _authenticate_tools(root, *, cache_root=None, gpu_router=board.FES_GPU_ROUTER):
    return authenticate_for(root, cache_root, gpu_router)


def record_fields(root: Path, repository: str, revision: str, identities: dict[str, str], *,
                  gpu_router: str = board.FES_GPU_ROUTER) -> dict:
    gpu_backend, gpu_architectures, _configuration = gpu_choice(gpu_router)
    return {
        "format": 1, "repository": repository, "revision": revision,
        "recipe": RECIPE, "recipe_sha256": board._sha256(board._regular_input(root, RECIPE)),
        "abi_definition": ABI_DEFINITION,
        "abi_definition_sha256": board._sha256(board._regular_input(root, ABI_DEFINITION)),
        "dependencies": {}, "tools": identities,
        "parameters": {
            "device": board.TARGET, "gpu_architectures": gpu_architectures,
            "gpu_backend": gpu_backend, "router": "gpu", "placer_seeds": ",".join(str(seed) for seed in PLACER_SEEDS),
            "placer_heap_timingweight": PLACER_TIMING_WEIGHT,
            "placer_heap_critexp": PLACER_CRITICALITY_EXPONENT, "top": "top",
            "pixel_clock_hz": 74_250_000, "reference_clock_hz": 50_000_000,
            "memory_clock_hz": MEMORY_MHZ * 1_000_000, "pll_fractional_vco_multiplier": True,
        },
    }


@guard_functional_source
def create_build_record(root, repository, revision, identities, *, identity_version=2, execution=None,
                        gpu_router=board.FES_GPU_ROUTER):
    if identity_version != 2:
        raise board.BuildError("unsupported build identity version")
    return encode_build_record(functional_record_fields(
        root, record_fields(root, repository, revision, identities, gpu_router=gpu_router),
        source_roots_for_producer(__name__, inputs_for(), root),
        execution, pinned_inputs=inputs_for()))


def project_qsf(root: Path) -> str:
    """The shared pin file, then the tester's pad registers, which override
    it where both assign a pin (DQML/DQMH)."""
    return (root / QSF).read_text(encoding="utf-8") + "\n" + (root / PAD_QSF).read_text(encoding="utf-8")


def build_commands(root: Path, build_id: str, tools: dict[str, Path], *,
                   memory_mhz: int = MEMORY_MHZ, output: Path = OUTPUT_100):
    """Yosys and nextpnr commands. The seal builds MEMORY_MHZ only; a rate
    sweep passes its own rate and output directory and never seals."""
    if board.HEX32_RE.fullmatch(build_id) is None:
        raise board.BuildError("build ID must be 32 lowercase hexadecimal characters")
    if set(tools) != {"yosys", "nextpnr-mistral"}:
        raise board.BuildError("build commands require authenticated tool paths")
    output = Path(output).as_posix()
    program = (
        "read_verilog -sv "
        + f"-D RAM_MHZ={int(memory_mhz)} -D RAM_MHZ_{int(memory_mhz)} "
        + "-I cores/fes-common/generated "
        + " ".join(RTL_SOURCES + (RAM_PLL,))
        + f"; chparam -set BUILD_ID 128'h{build_id} top; "
        "synth_intel_alm -nobram -nolutram -nodsp -top top; "
        f"stat; write_json {output}/synth.json"
    )
    return (
        (str(tools["yosys"]), "-p", program),
        (str(tools["nextpnr-mistral"]), "--json", f"{output}/synth.json",
         "--device", board.TARGET, "--qsf", f"{output}/{BUILD_QSF}", "--sdc", board_evidence.SDC,
         "--freq", "74.25", "--seed", str(PLACER_SEEDS[0]), "--router", "gpu",
         "--rbf", f"{output}/core.rbf", "--compress-rbf",
         "--write", f"{output}/routed.json", "--report", f"{output}/timing.json",
         "--detailed-timing-report"),
    )


def manifest(record: bytes, evidence: dict, repository: str, revision: str, identities: dict[str, str]) -> bytes:
    return encode_manifest({
        "format": 2,
        "core": {
            "id": "fes.ramtest",
            "name": "FES RAM Tester",
            "description": f"Fixed-720p utility that pattern-tests the SDRAM addon and the HPS DDR window at {MEMORY_MHZ} MHz",
            "version": "1.1.0",
        },
        "target": {"platform": "de10_nano", "device": board.TARGET, "programming_profile": "fes-gp-v1"},
        "payload": {"file": "core.rbf", **evidence["rbf"]},
        "abi": {"id": "fes.application", "major": 1, "minor": 0},
        "interfaces": [
            {"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": True},
            {"id": "fes.gamepad", "major": 1, "minor": 0, "required": True},
            {"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": True},
        ],
        "build": {"id": build_identity(record), "repository": repository, "revision": revision,
                  "recipe_sha256": json.loads(record)["recipe_sha256"],
                  "toolchain": "; ".join(f"{key} {identities[key]}" for key in sorted(identities))},
        "source": {
            "license": "GPL-2.0-or-later",
            "repository": "https://github.com/fes-system/fes",
            "revision": revision,
            "notice": "\n\n".join((
                "FES RAM Tester RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).",
                f"Corresponding source for this build: https://github.com/fes-system/fes/tree/{revision}",
                f"Download the exact source archive: https://github.com/fes-system/fes/archive/{revision}.tar.gz",
                f"Package build recipe: https://github.com/fes-system/fes/blob/{revision}/sources/misteross/{RECIPE}",
                f"Full GNU GPL version 2 text: https://github.com/fes-system/fes/blob/{revision}/image/licenses/fes.ramtest/COPYING",
                f"Full GNU GPL version 3 text: https://github.com/fes-system/fes/blob/{revision}/LICENSE",
            )),
        },
    })


def sdram_pad_register_evidence(design: dict) -> dict:
    """Require every SDRAM data, command, address and mask register in its pad.

    Each command, address and mask pin is driven directly by a MISTRAL_SDROUT.
    Each DQ pin is one MISTRAL_SDRIO with its input, output and output-enable
    registers packed; every DQ input register shares one clock, which is not
    the memory clock that the command registers and every DQ output and
    output-enable register share.
    """
    modules = design.get("modules") if isinstance(design, dict) else None
    top = modules.get("top") if isinstance(modules, dict) else None
    if not isinstance(top, dict) or not isinstance(top.get("ports"), dict) or not isinstance(top.get("cells"), dict):
        raise board.BuildError("routed design lacks top ports or cells for SDRAM pad registers")
    ports, cells = top["ports"], top["cells"]
    widths = {"SDRAM_A": (13, "output"), "SDRAM_BA": (2, "output"), "SDRAM_CKE": (1, "output"),
              "SDRAM_nCS": (1, "output"), "SDRAM_nRAS": (1, "output"), "SDRAM_nCAS": (1, "output"),
              "SDRAM_nWE": (1, "output"), "SDRAM_DQML": (1, "output"), "SDRAM_DQMH": (1, "output"),
              "SDRAM_DQ": (16, "inout")}
    expected = {}
    for name, (width, direction) in widths.items():
        port = ports.get(name)
        if not isinstance(port, dict) or port.get("direction") != direction:
            raise board.BuildError(f"routed SDRAM port missing or invalid: {name}")
        bits = port.get("bits")
        if not isinstance(bits, list) or len(bits) != width or any(type(bit) is not int for bit in bits):
            raise board.BuildError(f"routed SDRAM port has invalid bits: {name}")
        for index, bit in enumerate(bits):
            label = f"{name}[{index}]" if width != 1 else name
            if bit in expected:
                raise board.BuildError(f"routed SDRAM pads share net: {expected[bit][0]} and {label}")
            expected[bit] = (label, direction)

    drivers = {bit: [] for bit in expected}
    for cell_name, cell in cells.items():
        if not isinstance(cell, dict):
            raise board.BuildError(f"invalid routed cell: {cell_name}")
        directions, connections = cell.get("port_directions"), cell.get("connections")
        if not isinstance(directions, dict) or not isinstance(connections, dict):
            raise board.BuildError(f"routed cell lacks port data: {cell_name}")
        for port_name, direction in directions.items():
            bits = connections.get(port_name)
            if direction in ("output", "inout") and isinstance(bits, list):
                for bit in bits:
                    if type(bit) is int and bit in drivers:
                        drivers[bit].append((cell_name, cell, port_name, bits))

    def one_net(label, kind, cell, signal):
        nets = cell["connections"].get(signal)
        if cell["port_directions"].get(signal) != "input" or not isinstance(nets, list) or len(nets) != 1 or type(nets[0]) is not int:
            raise board.BuildError(f"{label} has an invalid {kind} {signal}")
        return nets[0]

    pads, output_clocks, capture_clocks = {}, set(), set()
    for bit, (label, direction) in expected.items():
        found = drivers[bit]
        if len(found) != 1:
            raise board.BuildError(f"{label} requires one routed pad driver, got {len(found)}")
        cell_name, cell, port_name, bits = found[0]
        kind = "MISTRAL_SDROUT" if direction == "output" else "MISTRAL_SDRIO"
        if cell.get("type") != kind or port_name != "PAD" or bits != [bit]:
            raise board.BuildError(f"{label} is not driven directly by a {kind} PAD")
        if cell["port_directions"].get("PAD") != direction:
            raise board.BuildError(f"{label} has an invalid {kind} PAD direction")
        one_net(label, kind, cell, "I")
        output_clocks.add(one_net(label, kind, cell, "CLK"))
        if kind == "MISTRAL_SDRIO":
            parameters = cell.get("parameters")
            if not isinstance(parameters, dict):
                raise board.BuildError(f"{label} lacks MISTRAL_SDRIO parameters")
            for register in ("IOREG_IN", "IOREG_OUT", "IOREG_OE"):
                value = parameters.get(register)
                if not isinstance(value, str) or not value or set(value) - {"0", "1"} or int(value, 2) != 1:
                    raise board.BuildError(f"{label} does not pack its {register} register")
            one_net(label, kind, cell, "OE")
            capture_clocks.add(one_net(label, kind, cell, "CLKIN"))
        pads[label] = cell_name
    if len(output_clocks) != 1:
        raise board.BuildError("SDRAM output and output-enable pad registers do not share one clock")
    if len(capture_clocks) != 1 or capture_clocks == output_clocks:
        raise board.BuildError("SDRAM DQ input pad registers do not share one capture clock apart from the memory clock")
    return {"count": len(pads), "outputs": sum(1 for _, d in expected.values() if d == "output"),
            "dq": sum(1 for _, d in expected.values() if d == "inout"), "pads": pads}


def sdram_read_hold_evidence(nextpnr: Path, output: Path, root: Path, *, output_relative: Path, env) -> dict:
    """#2451 slice 4: nextpnr's read-hold gate on the routed seal. It
    replays the checkpoint without packing, placing or routing, so the seal's
    bytes are untouched; it fails the build unless every DQ read meets the
    chip's hold at the declared flights and the replay's bitstream is the
    routed one. Read setup, writes and commands stay with the Quartus check
    build (DeanoC/nextpnr#341)."""
    with tempfile.TemporaryDirectory(prefix="fes-ramtest-read-hold-") as directory:
        def run(argv: list[str], log: Path) -> None:
            board._run_tool((str(nextpnr), *argv), root, log, output_relative=output_relative,
                            env=env, audit_source_root=root)
        try:
            result = sdram_window.run_gate(board._read_json(output / "routed.json", "routed design"),
                                           output / "core.rbf", Path(directory), run, board.TARGET)
        except sdram_window.WindowError as exc:
            raise board.BuildError(f"SDRAM read hold gate: {exc}") from exc
    if result["result"] != "pass":
        raise board.BuildError("SDRAM read hold gate failed: " + "; ".join(result["reasons"]))
    return result


def require_clean_source(root, pinned_inputs):
    try:
        return board._require_clean_source(root, pinned_inputs=pinned_inputs)
    except ValueError as exc:
        raise board.BuildError(str(exc)) from exc


@guard_functional_source
def build(root: Path = ROOT, package_store=None, *, cache_root: Path | None = None, identity_version=2, gpu_device=0, gpu_router=board.FES_GPU_ROUTER) -> Path:
    root = Path(root).resolve()
    if identity_version != 2:
        raise board.BuildError("unsupported build identity version")
    pinned_inputs = inputs_for()
    output_relative = OUTPUT_100
    package_store = root / "build/packages" if package_store is None else Path(package_store).resolve()
    if package_store != root / "build/packages":
        raise board.BuildError("package store must be build/packages")
    repository, revision = require_clean_source(root, pinned_inputs)
    authenticated = authenticate_for(root, cache_root, gpu_router)
    identities = {name: tool.identity for name, tool in authenticated.items()}
    invocation = FunctionalInvocation(authenticated, gpu_device)
    record = create_build_record(root, repository, revision, identities,
                                 execution=invocation.inputs, gpu_router=gpu_router)
    output = board._prepare_output(root, relative=output_relative, build_outputs=BUILD_OUTPUTS)
    board._write_atomic(output / "build-inputs.json", record)
    board._write_atomic(output / BUILD_QSF, project_qsf(root).encode())
    try:
        commands = build_commands(root, build_identity(record),
            {name: authenticated[name].path for name in ("yosys", "nextpnr-mistral")})
        board._run_tool(commands[0], root, output / "yosys.log", output_relative=output_relative, env=invocation.env, audit_source_root=root)
        try:
            winner = route_after_synth(
                nextpnr=authenticated["nextpnr-mistral"].path, fixture=output / "synth.json", dest=output,
                device=board.TARGET, qsf=output / BUILD_QSF, sdc=root / board_evidence.SDC, freq="74.25",
                seeds=PLACER_SEEDS, weights=(PLACER_TIMING_WEIGHT,), critexp=PLACER_CRITICALITY_EXPONENT,
                budget=len(PLACER_SEEDS), mode="first-pass", extra=(),
                timeout=ROUTE_TIMEOUT_SECONDS, gpu_devices=(gpu_device,),
                env=invocation.env, audit_source_root=root, core_id="fes.ramtest")
        except SearchError as exc:
            raise board.BuildError(str(exc)) from exc
        evidence = board_evidence.validate_build_evidence(
            output, root, memory_clock_mhz=float(MEMORY_MHZ),
            capture_clock_mhz=float(MEMORY_MHZ),
            memory_pll_parameters=MEMORY_PLL_100,
            ordinary_resources=ORDINARY_RESOURCES, required_resources=REQUIRED_RESOURCES,
            forbidden_resources=FORBIDDEN_RESOURCES, required_zero_resources=REQUIRED_ZERO_RESOURCES,
            gpu_backend=gpu_choice(gpu_router)[0])
        evidence["sdram_pad_registers"] = sdram_pad_register_evidence(
            board._read_json(output / "routed.json", "routed design"))
        evidence["sdram_read_hold"] = sdram_read_hold_evidence(
            authenticated["nextpnr-mistral"].path, output, root,
            output_relative=Path(output_relative), env=invocation.env)
        evidence["hps_ddr"] = board_evidence.hps_ddr_layout_evidence(
            board._read_json(output / "synth.json", "synthesis evidence"), "synthesized", root, idle=False)
        evidence.update({"build_id": build_identity(record), "device": board.TARGET,
                         "inputs": {p: board._sha256(root / p) for p in sorted(pinned_inputs)},
                         "tools": identities, "top": "top", "execution": invocation.inputs})
        evidence["route"]["placer_seed"] = winner.seed
        evidence["route"]["placer_heap_timingweight"] = winner.weight
        board._write_atomic(output / "build-summary.json",
                            (json.dumps(evidence, indent=2, sort_keys=True) + "\n").encode())
        encoded = manifest(record, evidence, repository, revision, identities)
        board._write_atomic(output / "manifest.toml", encoded)
        final_tools = authenticate_for(root, cache_root, gpu_router)
        if {name: tool.identity for name, tool in final_tools.items()} != identities:
            raise board.BuildError("authenticated tool identity changed during build")
        if require_clean_source(root, pinned_inputs) != (repository, revision):
            raise board.BuildError("source identity changed during build")
        invocation.verify()
        if create_build_record(root, repository, revision, identities,
                               execution=invocation.inputs, gpu_router=gpu_router) != record:
            raise board.BuildError("functional source inputs changed during build")
        return export_package(encoded, output / "core.rbf", package_store)
    except Exception:
        board._invalidate_failed_artifact(output)
        raise
    finally:
        invocation.close()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--cache-root", type=Path)
    parser.add_argument("--gpu-device", type=int, default=0)
    parser.add_argument("--package-output", type=Path)
    parser.add_argument("--identity-version", type=int, choices=(2,), default=2)
    parser.add_argument("--gpu-router", choices=("HIP", "CUDA"), default=board.FES_GPU_ROUTER)
    args = parser.parse_args()
    print(build(args.root, package_store=args.package_output, cache_root=args.cache_root,
                identity_version=args.identity_version, gpu_device=args.gpu_device,
                gpu_router=args.gpu_router))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
