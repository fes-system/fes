#!/usr/bin/env python3
"""Build and seal the deterministic standalone FES Pong package."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Mapping, Sequence

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from scripts.compiler_read_audit import guard_functional_source
from scripts.core_package import MAX_PAYLOAD_SIZE, PackageError, encode_manifest, package_identity, read_package
from scripts.functional_execution import FunctionalInvocation, source_roots_for_producer
from scripts.export_core_package import build_identity, encode_build_record, export_package, functional_record_fields


from scripts.fes_build_common import (
    AuthenticatedTool,
    BuildError,
    FES_GPU_ARCHITECTURES,
    FES_GPU_BACKEND,
    FES_GPU_ROUTER,
    FES_TOOLCHAIN_CONFIGURATION,
    cuda_toolchain_configuration,
    gpu_backend_for_router,
    HEX32_RE,
    HEX40_RE,
    HEX64_RE,
    TARGET,
    TOP,
    _authenticate_shared_tools,
    _authenticate_tools as _authenticate_default,
    _cell_counts,
    _contains_symlink,
    _fes_hip_local_provision_hint,
    _git,
    _i2c_evidence,
    _invalidate_failed_artifact,
    _prepare_output,
    _probe_authenticated_tool,
    _read_evidence,
    _read_json,
    _regular_input,
    _require_clean_source as require_clean_source,
    _require_gpu_backend,
    _run_tool,
    _sha256,
    _write_atomic,
)
from scripts.fes_de10nano_evidence import SDC, PLL_PARAMETERS, REFERENCE_SDC_BYTES, REFERENCE_CONSTRAINT_LOG, PLL_ROUTE_LOG
from scripts.fes_de10nano_evidence import validate_build_evidence as validate_board_evidence
from scripts.search_placer_qor import SearchError, route_after_synth
from scripts import pnr_recipe

ROOT = Path(__file__).resolve().parents[1]
PNR = pnr_recipe.recipe_for("fes.pong")
PLACER_SEEDS = tuple(PNR["seeds"])
PLACER_TIMING_WEIGHT = PNR["timing_weights"][0]
PLACER_CRITICALITY_EXPONENT = PNR["critexp"]
ROUTE_TIMEOUT_SECONDS = PNR["timeout_s"]
PLACER_QOR_CLOCKS = pnr_recipe.required_clocks("fes.pong")
OUTPUT_RELATIVE = Path("build/fes-pong")
TOOLCHAIN_LOCK = "cores/fes-pong/toolchain.lock"
TOOLCHAIN_ROOT = "build/toolchain/fes-pong"
QSF = "cores/fes-pong/constraints.qsf"
RECIPE = "scripts/build_fes_pong.py"
ABI_DEFINITION = "cores/fes-pong/generated/fes_gp.vh"
RTL_SOURCES = (
    "cores/fes-pong/rtl/pixel_pll.v",
    "cores/fes-pong/rtl/top.v",
    "cores/fes-pong/rtl/fes_gp.v",
    "cores/fes-common/rtl/fes_video_720p.v",
    "cores/pong/rtl/pong_game.sv",
)
PINNED_INPUTS = (
    RECIPE, "scripts/compiler_read_audit.py", "scripts/source_repository.py",
    "scripts/fes_build_common.py",
    "scripts/fes_de10nano_evidence.py",
    ABI_DEFINITION,
    TOOLCHAIN_LOCK,
    "scripts/pnr_recipe.py",
    QSF,
    SDC,
    *RTL_SOURCES,
)
BUILD_OUTPUTS = (
    "qor-ranking.json",
    "synth.json",
    "routed.json",
    "core.rbf",
    "timing.json",
    "yosys.log",
    "nextpnr.log",
    "build-summary.json",
    "manifest.toml",
)


def gpu_choice(gpu_router: str) -> tuple[str, str, str]:
    """Map a router selection to its sealed backend, architectures and lane.

    CUDA records ``unused`` architectures because the gfx list is a HIP
    compiler input; recording it under CUDA would attest a lane that did not
    build the router. This mirrors the router-selectable producers.
    """
    backend = gpu_backend_for_router(gpu_router)
    if gpu_router == "HIP":
        return backend, FES_GPU_ARCHITECTURES, FES_TOOLCHAIN_CONFIGURATION
    return backend, "unused", cuda_toolchain_configuration()


def _authenticate_tools(root: Path, *, cache_root: Path | None = None,
                        gpu_router: str = FES_GPU_ROUTER):
    _backend, architectures, configuration = gpu_choice(gpu_router)
    return _authenticate_default(
        root, lock_path=root / TOOLCHAIN_LOCK, toolchain_root=root / TOOLCHAIN_ROOT,
        expected_configuration={"nextpnr": configuration},
        gpu_router=gpu_router, hip_architectures=architectures,
        cache_root=cache_root)
ORDINARY_RESOURCES = frozenset(
    {"MISTRAL_BUF", "MISTRAL_CLKENA", "MISTRAL_COMB", "MISTRAL_FF", "MISTRAL_IO"}
)
REQUIRED_RESOURCES = {
    "altera_pll": 1,
    "cyclonev_hps_interface_mpu_general_purpose": 1,
    "cyclonev_hps_interface_peripheral_i2c": 1,
}
FORBIDDEN_RESOURCES = frozenset(
    {
        "MISTRAL_M10K",
        "MISTRAL_MLAB",
        "MISTRAL_MUL9X9",
        "MISTRAL_MUL18X18",
        "MISTRAL_MUL18X19",
        "MISTRAL_MUL18X19_COMBINED",
        "MISTRAL_MUL27X27",
    }
)
REQUIRED_ZERO_RESOURCES = frozenset({"cyclonev_oscillator"})


def _require_clean_source(root: Path, *, pinned_inputs=PINNED_INPUTS, identity_version: int = 2):
    return require_clean_source(root, pinned_inputs=pinned_inputs, identity_version=identity_version)


@guard_functional_source
def create_build_record(
    root: Path,
    repository: str,
    revision: str,
    tool_identities: Mapping[str, str],
    *,
    identity_version: int = 2,
    execution: dict | None = None,
    gpu_router: str = FES_GPU_ROUTER,
) -> bytes:
    root = Path(root)
    gpu_backend, gpu_architectures, _configuration = gpu_choice(gpu_router)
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
            "pll_fractional_vco_multiplier": True,
            "reference_clock_hz": 50_000_000,
            "router": "gpu",
            "seed": 1,
            "seed_order": ",".join(str(seed) for seed in PLACER_SEEDS),
            "top": TOP,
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
    root = Path(root).resolve()
    output = Path(output).resolve()
    if output != root / OUTPUT_RELATIVE:
        raise BuildError(f"FES Pong output must be {root / OUTPUT_RELATIVE}")
    if HEX32_RE.fullmatch(build_id) is None:
        raise BuildError("build ID must be 32 lowercase hexadecimal characters")
    if set(tools) != {"yosys", "nextpnr-mistral"}:
        raise BuildError("build commands require authenticated Yosys and nextpnr-mistral paths")
    sources = " ".join(RTL_SOURCES)
    yosys_program = (
        f"read_verilog -sv -I cores/fes-pong/generated {sources}; "
        f"chparam -set BUILD_ID 128'h{build_id} {TOP}; "
        f"synth_intel_alm -nobram -nolutram -nodsp -top {TOP}; "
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
        "--seed", "1",
        "--router", "gpu",
        "--rbf", f"{OUTPUT_RELATIVE.as_posix()}/core.rbf",
        "--compress-rbf",
        "--write", f"{OUTPUT_RELATIVE.as_posix()}/routed.json",
        "--report", f"{OUTPUT_RELATIVE.as_posix()}/timing.json",
        "--detailed-timing-report",
    )
    return yosys, nextpnr


def validate_build_evidence(output: Path, source_root: Path = ROOT, *, audio: bool = False,
                           gpu_backend: str = FES_GPU_BACKEND) -> dict:
    return validate_board_evidence(output, source_root, audio=audio, gpu_backend=gpu_backend,
        ordinary_resources=ORDINARY_RESOURCES, required_resources=REQUIRED_RESOURCES,
        raw_fractional_video=not audio,
        forbidden_resources=FORBIDDEN_RESOURCES, required_zero_resources=REQUIRED_ZERO_RESOURCES)


def _manifest(record: bytes, evidence: dict, repository: str, revision: str, tools: Mapping[str, str]) -> bytes:
    record_fields = json.loads(record)
    rbf = evidence["rbf"]
    toolchain = "; ".join(f"{name} {tools[name]}" for name in sorted(tools))
    fields = {
        "format": 2,
        "core": {
            "id": "fes.pong",
            "name": "FES Pong",
            "description": "Standalone fixed-720p Pong for the FES general-purpose ABI",
            "version": "1.1.0",
        },
        "target": {
            "platform": "de10_nano",
            "device": TARGET,
            "programming_profile": "fes-gp-v1",
        },
        "payload": {"file": "core.rbf", "size": rbf["size"], "sha256": rbf["sha256"]},
        "abi": {"id": "fes.simple-game", "major": 1, "minor": 0},
        "interfaces": [
            {"id": "fes.gamepad", "major": 1, "minor": 0, "required": True},
            {"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": True},
            {"id": "fes.persistence.words", "major": 1, "minor": 0, "required": True},
            {"id": "fes.pong.progress", "major": 1, "minor": 0, "required": True},
        ],
        "build": {
            "id": build_identity(record),
            "repository": repository,
            "revision": revision,
            "recipe_sha256": record_fields["recipe_sha256"],
            "toolchain": toolchain,
        },
        "source": {
            "license": "GPL-2.0-or-later",
            "repository": "https://github.com/fes-system/fes",
            "revision": revision,
            "notice": "\n\n".join((
                "FES Pong RTL is licensed under GPL-2.0-or-later (recipients may choose GPL version 2 or a later version).",
                f"Corresponding source for this build: https://github.com/fes-system/fes/tree/{revision}",
                f"Download the exact source archive: https://github.com/fes-system/fes/archive/{revision}.tar.gz",
                f"Package build recipe: https://github.com/fes-system/fes/blob/{revision}/sources/misteross/{RECIPE}",
                f"Full GNU GPL version 2 text: https://github.com/fes-system/fes/blob/{revision}/image/licenses/fes.ramtest/COPYING",
                f"Full GNU GPL version 3 text: https://github.com/fes-system/fes/blob/{revision}/LICENSE",
            )),
        },
    }
    return encode_manifest(fields)


def _route_placement(root: Path, output: Path, nextpnr: Path, invocation):
    return route_after_synth(
        nextpnr=nextpnr, fixture=output / "synth.json", dest=output,
        device=TARGET, qsf=root / QSF, sdc=root / SDC, freq="74.25",
        seeds=PLACER_SEEDS, weights=(PLACER_TIMING_WEIGHT,),
        critexp=PLACER_CRITICALITY_EXPONENT, budget=len(PLACER_SEEDS),
        mode="first-pass", extra=(),
        required=PLACER_QOR_CLOCKS, timeout=ROUTE_TIMEOUT_SECONDS,
        gpu_devices=(invocation.gpu_device,), env=invocation.env, audit_source_root=root,
        core_id="fes.pong",
    )


def _build_after_record(
    root: Path,
    package_store: Path,
    repository: str,
    revision: str,
    authenticated: Mapping[str, AuthenticatedTool],
    identities: Mapping[str, str],
    record: bytes,
    output: Path,
    invocation,
    cache_root: Path | None = None,
    identity_version: int = 2,
    gpu_router: str = FES_GPU_ROUTER,
) -> Path:
    build_id = build_identity(record)
    commands = build_commands(
        root,
        output,
        build_id,
        {name: authenticated[name].path for name in ("yosys", "nextpnr-mistral")},
    )
    _run_tool(commands[0], root, output / "yosys.log", **({"env": invocation.env, "audit_source_root": root}), output_relative=OUTPUT_RELATIVE)
    if not (output / "synth.json").is_file():
        raise BuildError("Yosys did not produce synthesis evidence")
    try:
        winner = _route_placement(root, output, authenticated["nextpnr-mistral"].path,
                                  invocation)
    except SearchError as exc:
        raise BuildError(str(exc)) from exc
    evidence = validate_build_evidence(
        output, root, gpu_backend=gpu_choice(gpu_router)[0])
    evidence["route"]["placer_seed"] = winner.seed
    evidence["route"]["placer_heap_timingweight"] = winner.weight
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
    final_tools = _authenticate_tools(root, cache_root=cache_root, gpu_router=gpu_router)
    if {name: tool.identity for name, tool in final_tools.items()} != identities:
        raise BuildError("authenticated tool identity changed during build")
    final_repository, final_revision = _require_clean_source(root, pinned_inputs=PINNED_INPUTS, identity_version=identity_version)
    if (final_repository, final_revision) != (repository, revision):
        raise BuildError("source identity changed during build")
    invocation.verify()
    if create_build_record(root, repository, revision, identities,
        identity_version=identity_version, execution=invocation.inputs,
        gpu_router=gpu_router) != record:
        raise BuildError("functional source inputs changed during build")
    package = export_package(manifest, output / "core.rbf", package_store)
    return validate_exported_package(package, manifest, (output / "core.rbf").read_bytes())


def validate_exported_package(directory: Path, expected_manifest: bytes, expected_payload: bytes) -> Path:
    """Require the fresh Pong directory and canonical archive to match the build."""
    directory = Path(directory)
    try:
        package = read_package(directory)
        archive = read_package(directory.with_suffix(".fcore"))
    except (OSError, PackageError) as exc:
        raise BuildError(f"fresh Pong export is not a valid canonical package: {exc}") from exc
    expected_id = package_identity(expected_manifest, expected_payload, format_version=2)
    if (
        directory.name != expected_id
        or package.package_id != expected_id
        or package.fields.get("format") != 2
        or package.fields.get("core", {}).get("id") != "fes.pong"
        or package.manifest_bytes != expected_manifest
        or package.payload_bytes != expected_payload
        or archive != package
    ):
        raise BuildError("fresh Pong export directory and canonical .fcore do not match the build")
    return directory


@guard_functional_source
def build(root: Path = ROOT, package_store: Path | None = None, *, cache_root: Path | None = None, identity_version: int = 2, gpu_device: int = 0, gpu_router: str = FES_GPU_ROUTER) -> Path:
    root = Path(root).resolve()
    package_store = (root / "build/packages" if package_store is None else Path(package_store)).resolve()
    if package_store != root / "build/packages":
        raise BuildError(f"FES Pong package store must be {root / 'build/packages'}")
    repository, revision = _require_clean_source(root, pinned_inputs=PINNED_INPUTS, identity_version=identity_version)
    authenticated = _authenticate_tools(root, cache_root=cache_root, gpu_router=gpu_router)
    identities = {name: tool.identity for name, tool in authenticated.items()}
    invocation = FunctionalInvocation(authenticated, gpu_device)
    record = create_build_record(root, repository, revision, identities,
        identity_version=identity_version, execution=invocation.inputs,
        gpu_router=gpu_router)
    output = _prepare_output(root, relative=OUTPUT_RELATIVE, build_outputs=BUILD_OUTPUTS)
    _write_atomic(output / "build-inputs.json", record)
    try:
        return _build_after_record(
            root,
            package_store,
            repository,
            revision,
            authenticated,
            identities,
            record,
            output,
            cache_root=cache_root,
            **({"invocation": invocation, "identity_version": identity_version,
                "gpu_router": gpu_router}),
        )
    except Exception:
        _invalidate_failed_artifact(output)
        raise
    finally:
        invocation.close()


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--package-output", type=Path)
    parser.add_argument("--cache-root", type=Path)
    parser.add_argument("--identity-version", type=int, choices=(2,), default=2)
    parser.add_argument("--gpu-device", type=int, default=0)
    parser.add_argument("--gpu-router", choices=("HIP", "CUDA"), default=FES_GPU_ROUTER)
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    arguments = _parser().parse_args(argv)
    try:
        print(build(arguments.root, arguments.package_output, cache_root=arguments.cache_root,
                    identity_version=arguments.identity_version, gpu_device=arguments.gpu_device,
                    gpu_router=arguments.gpu_router))
    except (BuildError, OSError, ValueError) as exc:
        print(f"build-fes-pong: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
