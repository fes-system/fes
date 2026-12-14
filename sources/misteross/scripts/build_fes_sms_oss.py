#!/usr/bin/env python3
"""Build and seal the OSS nextpnr/Mistral FES Master System package (fes.sms)."""

from __future__ import annotations

import argparse
import json
import math
import re
import sys
from pathlib import Path
from typing import Mapping, Sequence

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.source_repository import canonical_repository
from scripts.fes_build_common import (
    cuda_toolchain_configuration,
    BuildError,
    _authenticate_tools,
    _cell_counts,
    _git,
    _i2c_evidence,
    _read_json,
    _require_gpu_backend,
    _run_tool,
    gpu_route_evidence,
    _sha256,
    _write_atomic,
    reject_async_m10k_reads,
    validate_timing_resources,
)
from scripts.compiler_read_audit import guard_functional_source
from scripts.core_package import MAX_PAYLOAD_SIZE, encode_manifest
from scripts.functional_execution import FunctionalInvocation, source_roots_for_producer
from scripts.export_core_package import build_identity, encode_build_record, export_package, functional_record_fields
from scripts.search_placer_qor import SearchError, route_after_synth
from scripts import pnr_recipe
from scripts import rom_map


ROOT = Path(__file__).resolve().parents[1]
TARGET = "5CSEBA6U23I7"
TOP = "top"
PNR = pnr_recipe.recipe_for("fes.sms")
ROUTER = PNR["router"]
# Seed 3 / HeAP 1000 met the earlier two-clock linked-ROM netlist. The new
# shared audio PLL adds a third clock; retain the bounded search below.
# A sealed BUILD_ID changes placement, so retain the bounded fallbacks.
PLACER_SEEDS = tuple(PNR["seeds"])
SEED = PLACER_SEEDS[0]
PLACER_TIMING_WEIGHT = PNR["timing_weights"][0]
PLACER_TIMING_WEIGHTS = tuple(PNR["timing_weights"])
PLACER_CRITICALITY_EXPONENT = PNR["critexp"]
ROUTE_TIMEOUT_SECONDS = PNR["timeout_s"]
# first-pass walks every seed at each weight; size the budget for that product.
PLACER_QOR_BUDGET = len(PLACER_SEEDS) * len(PLACER_TIMING_WEIGHTS)
PLACER_QOR_CLOCKS = pnr_recipe.required_clocks("fes.sms")
SMS_GPU_BACKEND = "hip"
SMS_GPU_ROUTER = "HIP"
SMS_GPU_ARCHITECTURES = "gfx1100;gfx1201"
SMS_TOOLCHAIN_CONFIGURATION = (
    f"gpu-router={SMS_GPU_ROUTER}; hip-architectures={SMS_GPU_ARCHITECTURES}"
)
OUTPUT_RELATIVE = Path("build/fes-sms-oss")
SMS_TOOLCHAIN_LOCK = "cores/fes-sms/toolchain.lock"
SMS_TOOLCHAIN_ROOT = "build/toolchain/fes-sms"
ROM_DATABASE_SHA256 = {
    "data/m10k-mux.txt": "22bb99e4b9f2bbe6b8dc7122d8ebf212a8b5610d46e59ce72d5b58b4b05631fe",
    "libmistral/cvd-sx120f.cc": "e3be2df0ff77a628a7b31447897488bfb2bb70fbaa0f1ef550bc36c32094faf7",
    "libmistral/cyclonev.h": "185c24e2b75385d8e62a7144f12488eb68f7d8159af0a8a603cc4a3de1749ee9",
}
RECIPE = "scripts/build_fes_sms_oss.py"
ABI_DEFINITION = "cores/fes-sms/generated/fes_simple_computer.vh"
QSF = "cores/fes-sms/constraints-oss.qsf"
SDC = "cores/fes-sms/clocks-oss.sdc"
RTL_SOURCES = (
    "cores/fes-common/rtl/fes_z80_ce.sv",
    "cores/fes-coleco/rtl/coleco_system_pll.v",
    "cores/fes-common/rtl/pixel_pll.v",
    "cores/fes-common/rtl/fes_computer_gp.v",
    "cores/fes-common/rtl/fes_audio_i2s.v",
    "cores/fes-common/rtl/fes_audio_output.v",
    "cores/fes-common/rtl/coleco_dpram.v",
    "cores/fes-common/rtl/coleco_video_dpram.v",
    "cores/fes-common/rtl/coleco_vdp.sv",
    "cores/fes-sms/rtl/sms_vdp.sv",
    "cores/fes-sms/rtl/sms_psg.sv",
    "cores/fes-sms/rtl/sms_video_720p.v",
    "cores/fes-sms/rtl/sms_machine.sv",
    "cores/fes-sms/rtl/sms_rom_link.v",
    "cores/fes-common/rtl/t80pa.v",
    "cores/fes-common/rtl/tv80/tv80_core.v",
    "cores/fes-common/rtl/tv80/tv80_alu.v",
    "cores/fes-common/rtl/tv80/tv80_mcode.v",
    "cores/fes-common/rtl/tv80/tv80_reg.v",
    "cores/fes-sms/rtl/top.v",
)
PINNED_INPUTS = (
    RECIPE, "scripts/compiler_read_audit.py", "scripts/source_repository.py",
    "scripts/fes_build_common.py", "scripts/rom_map.py", "scripts/cyclonev_rbf.py",
    ABI_DEFINITION,
    SMS_TOOLCHAIN_LOCK,
    "scripts/pnr_recipe.py",
    QSF,
    SDC,
    *RTL_SOURCES,
)
BUILD_OUTPUTS = (
    "synth.json",
    "routed.json",
    "core.rbf",
    "timing.json",
    "yosys.log",
    "nextpnr.log",
    "build-summary.json",
    "manifest.toml",
    "rom-map.json",
)
ORDINARY_RESOURCES = frozenset(
    {
        "MISTRAL_BUF",
        "MISTRAL_CLKENA",
        "MISTRAL_COMB",
        "MISTRAL_FF",
        "MISTRAL_IO",
        "MISTRAL_M10K",
        "MISTRAL_M10K_TDP",
    }
)
REQUIRED_RESOURCES = {
    "altera_pll": 2,
    "cyclonev_hps_interface_mpu_general_purpose": 1,
    "cyclonev_hps_interface_peripheral_i2c": 1,
}
FORBIDDEN_RESOURCES = frozenset(
    {
        "MISTRAL_MLAB",
        "MISTRAL_MUL9X9",
        "MISTRAL_MUL18X18",
        "MISTRAL_MUL18X19",
        "MISTRAL_MUL18X19_COMBINED",
        "MISTRAL_MUL27X27",
    }
)
REQUIRED_ZERO_RESOURCES = frozenset({"cyclonev_oscillator"})
HEX32_RE = re.compile(r"[0-9a-f]{32}\Z")
HEX40_RE = re.compile(r"[0-9a-f]{40}\Z")
AUDIO_PINS = {"HDMI_MCLK": "PIN_U11", "HDMI_SCLK": "PIN_T12",
              "HDMI_LRCLK": "PIN_T11", "HDMI_I2S0": "PIN_T13"}


def gpu_choice(gpu_router: str) -> tuple[str, str, str]:
    if gpu_router == "HIP":
        return SMS_GPU_BACKEND, SMS_GPU_ARCHITECTURES, SMS_TOOLCHAIN_CONFIGURATION
    if gpu_router == "CUDA":
        return "cuda", "unused", cuda_toolchain_configuration()
    raise BuildError(f"unsupported SMS GPU router {gpu_router}")


def _authenticate_sms_tools(root: Path, cache_root: Path | None = None,
                            toolchain_root: Path | None = None,
                            gpu_router: str = SMS_GPU_ROUTER):
    _backend, architectures, configuration = gpu_choice(gpu_router)
    root_path = root / SMS_TOOLCHAIN_ROOT if toolchain_root is None else Path(toolchain_root)
    return _authenticate_tools(
        root,
        lock_path=root / SMS_TOOLCHAIN_LOCK,
        toolchain_root=root_path,
        expected_configuration={"nextpnr": configuration},
        gpu_router=gpu_router,
        hip_architectures=architectures,
        cache_root=cache_root,
    )


def _regular_input(root: Path, relative: str) -> Path:
    path = root / relative
    current = root
    for part in Path(relative).parts:
        current /= part
        if current.is_symlink():
            raise BuildError(f"pinned input must be a regular non-symlink file: {relative}")
    if not path.is_file() or path.is_symlink():
        raise BuildError(f"pinned input must be a regular non-symlink file: {relative}")
    return path


def _require_clean_source(root: Path, *, identity_version: int = 2) -> tuple[str, str]:
    from scripts.fes_build_common import _require_clean_source as require_source
    return require_source(root, pinned_inputs=PINNED_INPUTS, identity_version=identity_version)


@guard_functional_source
def create_build_record(
    root: Path,
    repository: str,
    revision: str,
    tool_identities: Mapping[str, str],
    *,
    identity_version: int = 2,
    execution: dict | None = None,
    gpu_backend: str = SMS_GPU_BACKEND,
    gpu_architectures: str = SMS_GPU_ARCHITECTURES,
) -> bytes:
    fields = {
        "format": 1,
        "repository": repository,
        "revision": revision,
        "recipe": RECIPE,
        "recipe_sha256": _sha256(_regular_input(root, RECIPE)),
        "abi_definition": ABI_DEFINITION,
        "abi_definition_sha256": _sha256(_regular_input(root, ABI_DEFINITION)),
        "dependencies": {},
        "tools": dict(tool_identities),
        "parameters": {
            "device": TARGET,
            "gpu_architectures": gpu_architectures,
            "gpu_backend": gpu_backend,
            "pixel_clock_hz": 74_250_000,
            "sys_clock_hz": 52_224_000,
            "reference_clock_hz": 50_000_000,
            "seed": PLACER_SEEDS[0],
            "seed_order": ",".join(str(seed) for seed in PLACER_SEEDS),
            "placer_heap_timingweight": PLACER_TIMING_WEIGHT,
            "placer_heap_timingweights": ",".join(str(weight) for weight in PLACER_TIMING_WEIGHTS),
            "placer_qor_budget": PLACER_QOR_BUDGET,
            "placer_heap_critexp": PLACER_CRITICALITY_EXPONENT,
            "router": ROUTER,
            "toolchain_lock": SMS_TOOLCHAIN_LOCK,
            "toolchain_lock_sha256": _sha256(_regular_input(root, SMS_TOOLCHAIN_LOCK)),
            "top": TOP,
            "package_format": 3,
            "rom_id": "cartridge-rom",
            "rom_role": "cartridge",
            "rom_source_size": 32768,
            "rom_encoding": "m10k-1024x10-v1",
            "rom_database_sha256": json.dumps(ROM_DATABASE_SHA256, sort_keys=True, separators=(",", ":")),
        },
    }
    if identity_version != 2:
        raise BuildError("unsupported build identity version")
    fields = functional_record_fields(root, fields, source_roots_for_producer(__name__, PINNED_INPUTS, root), execution, pinned_inputs=PINNED_INPUTS)
    return encode_build_record(fields)


def build_commands(
    root: Path,
    output: Path,
    build_id: str,
    tools: Mapping[str, Path],
) -> tuple[tuple[str, ...], tuple[str, ...]]:
    if output != root / OUTPUT_RELATIVE:
        raise BuildError(f"FES SMS OSS output must be {root / OUTPUT_RELATIVE}")
    if HEX32_RE.fullmatch(build_id) is None:
        raise BuildError("build ID must be 32 lowercase hexadecimal characters")
    if set(tools) != {"yosys", "nextpnr-mistral"}:
        raise BuildError("build commands require authenticated Yosys and nextpnr-mistral paths")
    sources = " ".join(RTL_SOURCES)
    yosys_program = (
        f"read_verilog -sv -DTV80_REFRESH=1 -DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1 "
        f"-I cores/fes-sms/generated {sources}; "
        f"chparam -set BUILD_ID 128'h{build_id} {TOP}; "
        f"synth_intel_alm -nolutram -nodsp -top {TOP}; "
        f"stat; write_json {OUTPUT_RELATIVE.as_posix()}/synth.json"
    )
    yosys = (str(tools["yosys"]), "-p", yosys_program)
    nextpnr = (
        str(tools["nextpnr-mistral"]),
        "--json", f"{OUTPUT_RELATIVE.as_posix()}/synth.json",
        "--device", TARGET,
        "--qsf", QSF,
        "--sdc", SDC,
        "--freq", "74.25",
        # The GPU router can report a provisional timing shortfall before
        # its final repair/signoff pass; allow that intermediate result,
        # then require the structured final timing evidence below to meet
        # both clock constraints. Timing-driven rip-up is intentionally
        # not enabled. A sealed BUILD_ID changes placement.
        "--seed", str(SEED),
        "--placer-heap-timingweight", str(PLACER_TIMING_WEIGHT),
        "--placer-heap-critexp", str(PLACER_CRITICALITY_EXPONENT),
        "--router", ROUTER,
        "--timing-allow-fail",
        "--rbf", f"{OUTPUT_RELATIVE.as_posix()}/core.rbf",
        "--compress-rbf",
        "--write", f"{OUTPUT_RELATIVE.as_posix()}/routed.json",
        "--report", f"{OUTPUT_RELATIVE.as_posix()}/timing.json",
        "--detailed-timing-report",
    )
    return yosys, nextpnr


def _prepare_output(root: Path) -> Path:
    root = Path(root)
    build_root = root / OUTPUT_RELATIVE.parent
    if build_root.is_symlink() or (build_root.exists() and not build_root.is_dir()):
        raise BuildError(f"build path must be a non-symlink directory: {build_root}")
    build_root.mkdir(parents=True, exist_ok=True)
    output = root / OUTPUT_RELATIVE
    if output.is_symlink() or (output.exists() and not output.is_dir()):
        raise BuildError(f"build output path must be a non-symlink directory: {output}")
    output.mkdir(parents=True, exist_ok=True)
    for name in BUILD_OUTPUTS:
        path = output / name
        if path.exists():
            if path.is_symlink() or not path.is_file():
                raise BuildError(f"build output must be a regular file: {path}")
            path.unlink()
    return output


def _frequency_row(
    fmax: object,
    expected: float,
    label: str,
    name_contains: str | None = None,
) -> tuple[str, float, float]:
    if not isinstance(fmax, dict):
        raise BuildError("timing report has no structured fmax data")
    matches: list[tuple[str, float, float]] = []
    for name, fields in fmax.items():
        if not isinstance(name, str) or not isinstance(fields, dict):
            continue
        if name_contains is not None and name_contains not in name:
            continue
        constraint = fields.get("constraint")
        achieved = fields.get("achieved")
        if not isinstance(constraint, (int, float)) or isinstance(constraint, bool):
            continue
        if not isinstance(achieved, (int, float)) or isinstance(achieved, bool):
            continue
        if not math.isfinite(float(constraint)) or not math.isfinite(float(achieved)):
            raise BuildError(f"{label} timing frequencies must be finite")
        if abs(float(constraint) - expected) <= max(1e-6, expected * 5e-5):
            matches.append((name, float(constraint), float(achieved)))
    if len(matches) != 1:
        raise BuildError(f"timing report must contain exactly one {label} {expected:g} MHz constraint")
    name, constraint, achieved = matches[0]
    if achieved < constraint:
        raise BuildError(
            f"{label} timing achieved {achieved:g} MHz, below reported constraint {constraint!r} MHz"
        )
    return name, constraint, achieved


def _audio_evidence(design: dict) -> None:
    """Require the shared system/audio PLL and four routed 3.3 V I2S pads."""
    module = design["modules"][TOP]
    cells = module.get("cells", {})
    clocks = [cell for cell in cells.values()
              if cell.get("type") == "altera_pll"
              and cell.get("parameters", {}).get("output_clock_frequency0") == "52.224 MHz"
              and cell.get("parameters", {}).get("output_clock_frequency1") == "12.288 MHz"
              and cell.get("parameters", {}).get("reference_clock_frequency") == "50.0 MHz"]
    if len(clocks) != 1:
        raise BuildError("audio requires one shared 52.224/12.288 MHz PLL")
    for port, pin in AUDIO_PINS.items():
        entry = module.get("ports", {}).get(port, {})
        pads = [cell for cell in cells.values() if cell.get("type") == "MISTRAL_OB"
                and cell.get("connections", {}).get("PAD") == entry.get("bits")]
        if entry.get("direction") != "output" or len(pads) != 1:
            raise BuildError(f"audio output {port} must have one output pad")
        cell = pads[0]
        attributes = cell.get("attributes", {})
        source = cell.get("connections", {}).get("I", [])
        if (attributes.get("LOC") != pin or attributes.get("IO_STANDARD") != "3.3-V LVTTL"
                or not attributes.get("NEXTPNR_BEL", "").startswith("MISTRAL_IO.")
                or len(source) != 1 or type(source[0]) is not int):
            raise BuildError(f"audio output {port} has incorrect routing or electrical constraints")


def _audio_timing(fmax: object) -> tuple[str, float, float]:
    return _frequency_row(fmax, 12.288, "audio clock", "system_clock.clocks[1]")


def validate_synth_evidence(output: Path) -> dict:
    synthesis = _read_json(output / "synth.json", "synthesis evidence")
    reject_async_m10k_reads(synthesis)
    _i2c_evidence(synthesis, "synthesized")
    counts = _cell_counts(synthesis)
    for name, expected in REQUIRED_RESOURCES.items():
        if counts.get(name, 0) != expected:
            raise BuildError(f"synthesis must contain exactly {expected} {name}, got {counts.get(name, 0)}")
    if counts.get("MISTRAL_IO", 0) < 1:
        raise BuildError("synthesis must contain MISTRAL_IO HDMI I2C pads")
    if counts.get("MISTRAL_M10K", 0) + counts.get("MISTRAL_M10K_TDP", 0) < 1:
        raise BuildError("synthesis must map SMS RAM onto MISTRAL_M10K")
    for name in FORBIDDEN_RESOURCES:
        if counts.get(name, 0) != 0:
            raise BuildError(f"forbidden synthesis cell {name} is in use")
    return {
        "status": "pass",
        "synth_only": True,
        "synthesis_cells": {name: counts[name] for name in sorted(counts)},
    }


def validate_build_evidence(output: Path, source_root: Path = ROOT, *,
                            gpu_backend: str = SMS_GPU_BACKEND) -> dict:
    routed = _read_json(output / "routed.json", "routed design")
    reject_async_m10k_reads(routed)
    if not isinstance(routed.get("modules"), dict) or not isinstance(routed["modules"].get(TOP), dict):
        raise BuildError("routed design does not contain the top module")
    synth_evidence = validate_synth_evidence(output)
    _audio_evidence(routed)
    counts = synth_evidence["synthesis_cells"]
    _i2c_evidence(routed, "routed")
    route_log = output / "nextpnr.log"
    if route_log.is_symlink() or not route_log.is_file():
        raise BuildError(f"missing route log: {route_log}")
    route_text = route_log.read_text(encoding="utf-8", errors="replace")
    if "Info: Program finished normally." not in route_text or "unrouted" in route_text.lower():
        raise BuildError("route log does not prove a complete routed design")
    gpu_backend = _require_gpu_backend(route_text, gpu_backend)
    system_pll = "50 MHz -> 52.224 MHz" in route_text or (
        re.search(r"Info: PLL 'system_clock\.pll': 50\.000000 MHz -> VCO [0-9.]+ MHz, fractional-N,", route_text)
        and re.search(r"Info: PLL 'system_clock\.pll': fractional-N requested 52224000\.000000 Hz \(output 0\)", route_text))
    if not system_pll:
        raise BuildError("route log does not contain the shared 50-to-52.224 MHz system/audio PLL")
    timing = _read_json(output / "timing.json", "timing report")
    system = _frequency_row(timing.get("fmax"), 52.224, "system clock", "system_clock.clocks[0]")
    pixel = _frequency_row(timing.get("fmax"), 74.25, "pixel clock")
    audio = _audio_timing(timing.get("fmax"))
    utilization = timing.get("utilization")
    known = ORDINARY_RESOURCES | set(REQUIRED_RESOURCES) | FORBIDDEN_RESOURCES | REQUIRED_ZERO_RESOURCES
    resources = validate_timing_resources(utilization, known)
    rbf = output / "core.rbf"
    if rbf.is_symlink() or not rbf.is_file() or not 1 <= rbf.stat().st_size <= MAX_PAYLOAD_SIZE:
        raise BuildError(f"RBF must be a nonempty bounded regular file: {rbf}")
    return {
        "status": "pass",
        "route": {"status": "pass", "unrouted": False, "gpu_backend": gpu_backend},
        "timing": {
            "system": {
                "clock": system[0],
                "constraint_mhz": system[1],
                "requested_mhz": 52.224,
                "achieved_mhz": system[2],
                "status": "pass",
            },
            "pixel": {
                "clock": pixel[0],
                "constraint_mhz": pixel[1],
                "requested_mhz": 74.25,
                "achieved_mhz": pixel[2],
                "status": "pass",
            },
            "audio": {"clock": audio[0], "constraint_mhz": audio[1],
                      "requested_mhz": 12.288, "achieved_mhz": audio[2],
                      "status": "pass"},
            "status": "pass",
        },
        "resources": resources,
        "synthesis_cells": {name: counts[name] for name in sorted(counts)},
        "rbf": {"sha256": _sha256(rbf), "size": rbf.stat().st_size},
    }


def _manifest(
    record: bytes,
    evidence: dict,
    repository: str,
    revision: str,
    tools: Mapping[str, str],
) -> bytes:
    rbf = evidence["rbf"]
    record_fields = json.loads(record)
    toolchain = "; ".join(f"{name} {tools[name]}" for name in sorted(tools))
    fields = {
        "format": 3,
        "core": {
            "id": "fes.sms",
            "name": "FES Master System",
            "description": "Fixed-map Master System with a linked 32 KiB cartridge ROM",
            "version": "1.4.0",
        },
        "target": {
            "platform": "de10_nano",
            "device": TARGET,
            "programming_profile": "fes-gp-v1",
        },
        "payload": {"file": "core.rbf", "size": rbf["size"], "sha256": rbf["sha256"]},
        "abi": {"id": "fes.simple-computer", "major": 1, "minor": 0},
        "interfaces": [
            {"id": "fes.keyboard", "major": 1, "minor": 0, "required": True},
            {"id": "fes.joystick.keyboard-matrix", "major": 1, "minor": 0, "required": False},
            {"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": True},
            {"id": "fes.audio.pcm-s16-stereo-48k", "major": 1, "minor": 0, "required": True},
        ],
        "build": {
            "id": evidence["build_id"],
            "repository": repository,
            "revision": revision,
            "recipe_sha256": record_fields["recipe_sha256"],
            "toolchain": toolchain,
        },
        "rom": evidence["rom"],
    }
    return encode_manifest(fields)


@guard_functional_source
def build(root: Path = ROOT, package_store: Path | None = None, *, cache_root: Path | None = None, identity_version: int = 2, gpu_device: int = 0, gpu_router: str = SMS_GPU_ROUTER, toolchain_root: Path | None = None) -> Path:
    root = Path(root).resolve()
    package_store = (root / "build/packages" if package_store is None else Path(package_store)).resolve()
    if package_store != root / "build/packages":
        raise BuildError(f"FES SMS package store must be {root / 'build/packages'}")
    repository, revision = _require_clean_source(root, identity_version=identity_version)
    backend, architectures, _configuration = gpu_choice(gpu_router)
    authenticated = _authenticate_sms_tools(
        root, cache_root=cache_root, toolchain_root=toolchain_root, gpu_router=gpu_router)
    identities = {name: tool.identity for name, tool in authenticated.items()}
    database_root = rom_map.database_root(authenticated["mistral"].path)
    database = rom_map.read_database(database_root, ROM_DATABASE_SHA256)
    extra_env = {"CUDA_DEVICE_ORDER": "PCI_BUS_ID"} if gpu_router == "CUDA" else None
    invocation = FunctionalInvocation(authenticated, gpu_device, extra_env=extra_env)
    record = create_build_record(root, repository, revision, identities,
        identity_version=identity_version, execution=invocation.inputs,
        gpu_backend=backend, gpu_architectures=architectures)
    output = _prepare_output(root)
    _write_atomic(output / "build-inputs.json", record)
    try:
        build_id = build_identity(record)
        commands = build_commands(
            root, output, build_id,
            {name: authenticated[name].path for name in ("yosys", "nextpnr-mistral")},
        )
        _run_tool(commands[0], root, output / "yosys.log", **({"env": invocation.env, "audit_source_root": root}), output_relative=OUTPUT_RELATIVE)
        if not (output / "synth.json").is_file():
            raise BuildError("Yosys did not produce synthesis evidence")
        try:
            winner = route_after_synth(
                nextpnr=authenticated["nextpnr-mistral"].path,
                fixture=output / "synth.json",
                dest=output,
                device=TARGET,
                qsf=root / QSF,
                sdc=root / SDC,
                freq="74.25",
                seeds=PLACER_SEEDS,
                weights=PLACER_TIMING_WEIGHTS,
                critexp=PLACER_CRITICALITY_EXPONENT,
                timeout=ROUTE_TIMEOUT_SECONDS,
                budget=PLACER_QOR_BUDGET,
                mode="first-pass",
                extra=(),
                required=PLACER_QOR_CLOCKS,
                core_id="fes.sms",
                **({"gpu_devices": (gpu_device,), "env": invocation.env, "audit_source_root": root}),
            )
        except SearchError as exc:
            raise BuildError(str(exc)) from exc
        evidence = validate_build_evidence(output, root, gpu_backend=backend)
        mapping, map_evidence = rom_map.build_rom_map(
            database, (output / "core.rbf").read_bytes(),
            routed=_read_json(output / "routed.json", "routed ROM design"),
            lane_rows=rom_map.SMS_LANE_ROWS, expected_async_read=0,
        )
        map_bytes = (json.dumps(mapping, sort_keys=True, separators=(",", ":")) + "\n").encode()
        _write_atomic(output / "rom-map.json", map_bytes)
        evidence["rom"] = {"id": "cartridge-rom", "role": "cartridge", "source_size": 32768,
                           "file": "rom-map.json", "size": len(map_bytes),
                           "sha256": _sha256(output / "rom-map.json")}
        evidence["rom_map"] = map_evidence
        evidence["route"]["placer_seed"] = winner.seed
        evidence["route"]["placer_heap_timingweight"] = winner.weight
        evidence["route"]["placer_qor_mode"] = "first-pass"
        # The sealed execution says gpu_device "lease". The request and the
        # physical grant live here, outside BUILD_ID.
        evidence["route"].update(gpu_route_evidence(
            (output / "nextpnr.log").read_text(encoding="utf-8", errors="replace"),
            gpu_device,
        ))
        evidence["execution"] = invocation.inputs
        evidence.update(
            {
                "build_id": build_id,
                "device": TARGET,
                "inputs": {relative: _sha256(root / relative) for relative in sorted(PINNED_INPUTS)},
                "tools": identities,
                "top": TOP,
            }
        )
        _write_atomic(
            output / "build-summary.json",
            (json.dumps(evidence, ensure_ascii=False, indent=2, sort_keys=True) + "\n").encode("utf-8"),
        )
        manifest = _manifest(record, evidence, repository, revision, identities)
        _write_atomic(output / "manifest.toml", manifest)
        final_tools = _authenticate_sms_tools(
            root, cache_root=cache_root, toolchain_root=toolchain_root, gpu_router=gpu_router)
        if {name: tool.identity for name, tool in final_tools.items()} != identities:
            raise BuildError("authenticated tool identity changed during build")
        final_repository, final_revision = _require_clean_source(root, identity_version=identity_version)
        if (final_repository, final_revision) != (repository, revision):
            raise BuildError("source identity changed during build")
        invocation.verify()
        if rom_map.read_database(database_root, ROM_DATABASE_SHA256) != database:
            raise BuildError("ROM database changed during build")
        if create_build_record(root, repository, revision, identities,
            identity_version=identity_version, execution=invocation.inputs,
            gpu_backend=backend, gpu_architectures=architectures) != record:
            raise BuildError("functional source inputs changed during build")
        return export_package(manifest, output / "core.rbf", package_store,
                              rom_map=output / "rom-map.json")
    except Exception:
        for name in ("core.rbf", "manifest.toml", "build-summary.json", "rom-map.json"):
            path = output / name
            if path.is_file() or path.is_symlink():
                path.unlink()
        raise
    finally:
        invocation.close()


def synth(root: Path = ROOT, *, cache_root: Path | None = None,
          gpu_router: str = SMS_GPU_ROUTER,
          toolchain_root: Path | None = None) -> dict:
    """Run Yosys only. Does not require a clean tree and does not seal a package."""
    root = Path(root).resolve()
    for relative in PINNED_INPUTS:
        _regular_input(root, relative)
    authenticated = _authenticate_sms_tools(
        root, cache_root=cache_root, toolchain_root=toolchain_root, gpu_router=gpu_router)
    identities = {name: tool.identity for name, tool in authenticated.items()}
    output = _prepare_output(root)
    build_id = "0" * 32
    yosys, _nextpnr = build_commands(
        root,
        output,
        build_id,
        {name: authenticated[name].path for name in ("yosys", "nextpnr-mistral")},
    )
    _run_tool(yosys, root, output / "yosys.log", output_relative=OUTPUT_RELATIVE)
    if not (output / "synth.json").is_file():
        raise BuildError("Yosys did not produce synthesis evidence")
    evidence = validate_synth_evidence(output)
    evidence.update(
        {
            "build_id": build_id,
            "device": TARGET,
            "inputs": {relative: _sha256(root / relative) for relative in sorted(PINNED_INPUTS)},
            "sealed": False,
            "tools": identities,
            "top": TOP,
        }
    )
    _write_atomic(
        output / "build-summary.json",
        (json.dumps(evidence, ensure_ascii=False, indent=2, sort_keys=True) + "\n").encode("utf-8"),
    )
    return evidence


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--package-output", type=Path)
    parser.add_argument("--cache-root", type=Path)
    parser.add_argument("--print-commands", action="store_true")
    parser.add_argument("--identity-version", type=int, choices=(2,), default=2)
    parser.add_argument("--gpu-device", type=int, default=0)
    parser.add_argument("--gpu-router", choices=("HIP", "CUDA"), default=SMS_GPU_ROUTER)
    parser.add_argument("--toolchain-root", type=Path)
    parser.add_argument(
        "--synth-only",
        action="store_true",
        help="run Yosys only; skip clean-tree seal and nextpnr",
    )
    arguments = parser.parse_args(argv)
    try:
        if arguments.print_commands and not arguments.synth_only:
            raise BuildError("functional identity requires a full controlled build")
        if arguments.print_commands:
            root = arguments.root.resolve()
            for relative in PINNED_INPUTS:
                _regular_input(root, relative)
            authenticated = _authenticate_sms_tools(
                root, cache_root=arguments.cache_root,
                toolchain_root=arguments.toolchain_root, gpu_router=arguments.gpu_router)
            build_id = "0" * 32
            yosys, nextpnr = build_commands(
                root,
                root / OUTPUT_RELATIVE,
                build_id,
                {name: authenticated[name].path for name in ("yosys", "nextpnr-mistral")},
            )
            print(" ".join(yosys))
            return 0
        if arguments.synth_only:
            evidence = synth(
                arguments.root, cache_root=arguments.cache_root,
                gpu_router=arguments.gpu_router, toolchain_root=arguments.toolchain_root)
            cells = evidence["synthesis_cells"]
            print(
                "synth-only "
                f"altera_pll={cells.get('altera_pll', 0)} "
                f"MISTRAL_IO={cells.get('MISTRAL_IO', 0)} "
                f"MISTRAL_M10K={cells.get('MISTRAL_M10K', 0)} "
                f"MISTRAL_M10K_TDP={cells.get('MISTRAL_M10K_TDP', 0)}"
            )
            return 0
        print(build(arguments.root, arguments.package_output, cache_root=arguments.cache_root,
                    identity_version=arguments.identity_version, gpu_device=arguments.gpu_device,
                    gpu_router=arguments.gpu_router, toolchain_root=arguments.toolchain_root))
    except (BuildError, OSError, ValueError) as exc:
        print(f"build-fes-sms-oss: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
