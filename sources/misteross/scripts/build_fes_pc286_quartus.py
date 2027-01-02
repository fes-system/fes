#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build the experimental DE10 PC286 package from a clean source revision."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import tomllib

ROOT = Path(__file__).resolve().parents[1]
if __package__ in (None, ""):
    sys.path.insert(0, str(ROOT))

from scripts import fes_build_common as board, pc286_diagnostic as project, source_closure, yosys_netlist
from scripts.build_fes_pcxt_quartus import execution_inputs, quartus_recipe_parameters, sha
from scripts.core_package import encode_manifest
from scripts.export_core_package import (build_identity, encode_build_record, export_package,
                                         source_input_closure)
from scripts.functional_execution import execution_digest, execution_environment
from scripts.input_identity import DESIGN_V2, manifest_toolchain, with_identities
from scripts.quartus_tools import load_quartus_lock, locate_quartus

PC, AT = project.PC, project.AT
RECIPE = "scripts/build_fes_pc286_quartus.py"
LOCK = f"{PC}/quartus.lock"
REGISTRY = "sources/misteross/cores/fes-pc/fes/core.toml"  # the family's rows, relative to the repository root
TOOLCHAIN_LOCK = f"{AT}/toolchain.lock"
FIRMWARE = f"{PC}/de10-firmware.lock"
ABI = f"{project.COMMON}/generated/fes_computer.vh"
DEVICE = "5CSEBA6U23I7"
INTERFACES = ("fes.video.fixed-720p60", "fes.keyboard.events", "fes.audio.pcm-s16-stereo-48k",
              "fes.memory.hps-ddr", "fes.video.session-display", "fes.fabric.video.display-plane",
              "fes.media.ata-disk")


def selected_recipe(root=ROOT):
    root = Path(root).resolve()
    data = tomllib.loads((root.parents[1] / REGISTRY).read_text())
    entry, = [r for r in data["recipes"] if r["core_id"] == "fes.pc286"]
    lock = load_quartus_lock(root, LOCK)
    q = entry["quartus"]
    if (entry["producer_script"] != RECIPE or entry["lock_path"] != LOCK
            or entry["toolchain"] != "quartus" or entry["front_end"] != "yosys"
            or (q["version"], q["edition"], q["device_family"]) !=
               (lock.version, lock.edition, lock.device_family)
            or len(q["seeds"]) != 1 or q["threads"] < 1):
        raise board.BuildError("PC286 needs one registered Yosys/Quartus seed matching its lock")
    return entry


def source_roots(root):
    roots = {f"{PC}/rtl", f"{PC}/sim", f"{PC}/firmware/fes_at286", f"{PC}/clocks.sdc", LOCK, TOOLCHAIN_LOCK, FIRMWARE,
             f"{AT}/constraints-oss.qsf", f"{AT}/firmware/fes_at",
             f"{AT}/sim/pc386.vlt", f"{AT}/sim/pc386_verilator_5054.vlt", *project.INCLUDES,
             "Makefile", "cores/fes-pc/core.mk", "scripts/run_logged.sh", *source_closure.TOOLCHAIN_RECIPE_FILES}
    for script in ("build_fes_pc286_quartus", "build_pc286_vgabios", "build_pc386_firmware",
                   "test_fes_i386_test386"):
        roots.update(source_closure.imports(script, root))
    roots.update(path for path in (*project.DE10_MACHINE, *project.SHELL)
                 if not source_closure.covered(path, roots))
    return sorted(roots)


def _require_clean_source(root, *, identity_version=2):
    return board._require_clean_source(Path(root), identity_version=identity_version,
                                       pinned_inputs=(RECIPE, ABI, LOCK, TOOLCHAIN_LOCK, FIRMWARE))


def authenticate_tools(root, *, cache_root=None):
    root = Path(root)
    yosys = yosys_netlist.authenticate(root, cache_root=cache_root, gpu_router="OFF", lock=TOOLCHAIN_LOCK)
    _, quartus, version = locate_quartus(os.environ.get("QUARTUS_ROOTDIR", ""), root,
                                         load_quartus_lock(root, LOCK))
    if version != selected_recipe(root)["quartus"]["version"]:
        raise board.BuildError("PC286 Quartus version differs from the recipe")
    return {"yosys": yosys, "quartus": board.AuthenticatedTool(
        quartus.resolve(), version + " sha256:" + sha(quartus))}


def create_build_record(root, repository, revision, tool_identities, *, identity_version=2,
                        execution=None):
    if (identity_version != 2 or not execution or execution.get("toolchain") != "quartus"
            or set(tool_identities) != {"yosys", "quartus"}):
        raise board.BuildError("PC286 needs controlled Quartus and Yosys inputs")
    root = Path(root).resolve()
    top = Path(subprocess.check_output(["git", "rev-parse", "--show-toplevel"], cwd=root, text=True).strip())
    q = selected_recipe(root)["quartus"]
    roots = source_roots(root)
    # Normalize checkout path, BUILD_ID and execution parallelism.
    qsf = project.qsf(build_id="f" * 32, seed=q["seeds"][0]).replace(str(root), "$ROOT")
    parameters = {
        "device": DEVICE, "core_id": "fes.pc286", "front_end": "yosys", "device_family": q["device_family"],
        "system_clock_hz": 100000000, "guest_clock_hz": 12000000, "audio_clock_hz": 12288000,
        "pixel_clock_hz": 74250000, "ram_bytes": 4 << 20, "enable_ata": True,
        "firmware": json.dumps(tomllib.loads((root / FIRMWARE).read_text()), sort_keys=True),
        "execution_sha256": execution_digest(execution),
        "front_end_program_sha256": hashlib.sha256(project.canonical_elaboration().encode()).hexdigest(),
        "quartus_qsf_sha256": hashlib.sha256(qsf.encode()).hexdigest(),
        **quartus_recipe_parameters(q),
    }
    if execution.get("selection_only"):
        parameters["selection_only"] = True
    fields = {"format": 2, "toolchain": "quartus", "repository": repository, "revision": revision,
              "source_path": root.relative_to(top).as_posix(), "source_roots": roots,
              "source_inputs": source_input_closure(root, roots),
              "recipe": RECIPE, "recipe_sha256": sha(root / RECIPE),
              "abi_definition": ABI, "abi_definition_sha256": sha(root / ABI),
              "dependencies": {}, "tools": dict(tool_identities), "parameters": parameters}
    return encode_build_record(with_identities(fields, root=root, policy=DESIGN_V2))


def manifest(record, payload):
    fields = json.loads(record)
    if fields["parameters"]["core_id"] != "fes.pc286" or fields["parameters"].get("selection_only"):
        raise board.BuildError("expected an authenticated PC286 record")
    source_url = f"https://github.com/fes-system/fes/tree/{fields['revision']}"
    return encode_manifest({
        "format": 2,
        "core": {"id": "fes.pc286", "name": "FES PC/AT 286", "version": "0.1.0",
                 "description": "Experimental 12 MHz 286 with protected mode, 4 MiB RAM, FES AT/286 BIOS, FES VGA/286 and PC speaker. "
                                "Mount a bootable ATA disk image to boot."},
        "target": {"platform": "de10_nano", "device": DEVICE, "programming_profile": "fes-gp-v1"},
        "payload": {"file": "core.rbf", "size": payload.stat().st_size, "sha256": sha(payload)},
        "abi": {"id": "fes.computer", "major": 1, "minor": 1},
        "interfaces": [{"id": name, "major": 1, "minor": 0, "required": True} for name in INTERFACES],
        "build": {"id": build_identity(record), "repository": fields["repository"],
                  "revision": fields["revision"], "recipe_sha256": fields["recipe_sha256"],
                  "toolchain": manifest_toolchain(record)},
        "source": {"license": "GPL-3.0-only", "repository": "https://github.com/fes-system/fes",
                   "revision": fields["revision"], "notice": "\n".join((
                       "FES AT/286 BIOS, FES VGA/286 option ROM and font are GPL-3.0-only.",
                       f"Exact corresponding source: {source_url}",
                       f"Source archive: https://github.com/fes-system/fes/archive/{fields['revision']}.tar.gz",
                       f"FES AT/286 licence: {source_url}/sources/misteross/{PC}/firmware/fes_at286/COPYING",
                       f"FES VGA/286 licence: {source_url}/sources/misteross/{AT}/firmware/fes_at/COPYING",
                   ))},
    })


def verify_firmware(root, firmware, record):
    expected = json.loads(json.loads(record)["parameters"]["firmware"])
    actual = {"bios": sha(firmware / "bios.bin"), "vgabios": sha(firmware / "vgabios.bin"),
              "rom_hex": sha(root / "build/firmware/pc286/pc286-rom.hex")}
    if actual != expected:
        raise board.BuildError(f"PC286 board firmware changed: {actual}")


def build(root=ROOT, *, package_output=None, cache_root=None, identity_version=2):
    root = Path(root).resolve()
    if root != ROOT:
        raise board.BuildError("run the producer from the selected source checkout")
    repository, revision = _require_clean_source(root, identity_version=identity_version)
    tools = authenticate_tools(root, cache_root=cache_root)
    paths = {name: tool.path for name, tool in tools.items()}
    identities = {name: tool.identity for name, tool in tools.items()}
    with tempfile.TemporaryDirectory(prefix="fes-pc286-home-") as home:
        env = execution_environment(Path(home), paths)
        execution = execution_inputs(paths, env)
        record = create_build_record(root, repository, revision, identities, execution=execution)
        build_id = build_identity(record)
        attempts = root / "build/fes-pc286-quartus" / build_id
        attempts.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix="attempt-", dir=attempts))
        print(f"Building PC286 {build_id} in {output}", flush=True)
        (output / "build-inputs.json").write_bytes(record)
        q = selected_recipe(root)["quartus"]
        firmware = output / "board"
        subprocess.run(["make", "pc286-board-firmware", f"PC286_NATIVE_BUILD={output}"],
                       cwd=root, check=True, timeout=600)
        summaries = {}
        for name in ("signoff", "repeat"):
            work = output / name
            subprocess.run([sys.executable, "-B", "scripts/pc286_diagnostic.py",
                            "--firmware", firmware, "--project", work, "--yosys", paths["yosys"],
                            "--build-id", build_id, "--seed", str(q["seeds"][0]),
                            "--threads", str(q["threads"])], cwd=root, env=env, check=True, timeout=1800)
            verify_firmware(root, firmware, record)
            inputs = {path: sha(work / path) for path in
                      ("pc286_step.v", "pc286_system.v", "top.qsf", "top.qpf")}
            if name == "signoff":
                subprocess.run(["make", "pc286-check-step", f"PC286_PROJECT={work}"],
                               cwd=root, check=True, timeout=1200)
            elif inputs != summaries["signoff"]["inputs"]:
                raise board.BuildError("PC286 repeat elaboration changed the checked CPU or board")
            subprocess.run([root / "scripts/run_logged.sh", work / "quartus.log", "timeout",
                            "-k", "30s", "45m", paths["quartus"], "--flow", "compile", "top"],
                           cwd=work, env=env, check=True)
            out = work / "output_files"
            timing = project.check_timing(out / "top.sta.rpt")
            if not (out / "top.fit.rpt").stat().st_size or not (out / "top.rbf").stat().st_size:
                raise board.BuildError("PC286 fit report or RBF is empty")
            if any(sha(work / path) != digest for path, digest in inputs.items()):
                raise board.BuildError("PC286 Quartus inputs changed during compilation")
            summaries[name] = {"inputs": inputs, "timing": timing, "rbf_sha256": sha(out / "top.rbf")}
        if summaries["signoff"]["rbf_sha256"] != summaries["repeat"]["rbf_sha256"]:
            raise board.BuildError("PC286 independent Quartus rebuild changed the RBF")
        verify_firmware(root, firmware, record)
        if (_require_clean_source(root) != (repository, revision)
                or create_build_record(root, repository, revision, identities, execution=execution) != record
                or execution_inputs(paths, env) != execution
                or authenticate_tools(root, cache_root=cache_root) != tools):
            raise board.BuildError("PC286 inputs changed during compilation")
        payload = output / "core.rbf"
        shutil.copyfile(output / "signoff/output_files/top.rbf", payload)
        if sha(payload) != summaries["signoff"]["rbf_sha256"]:
            raise board.BuildError("PC286 payload changed after timing checks")
        encoded = manifest(record, payload)
        (output / "manifest.toml").write_bytes(encoded)
        (output / "build-summary.json").write_text(json.dumps({
            "core_id": "fes.pc286", "build_id": build_id, "revision": revision,
            "seed": q["seeds"][0], "internal_timing_pass": True, "runs": summaries,
            "whole_board_qualified": False, "hardware_acceptance": False,
        }, indent=2) + "\n")
        return export_package(encoded, payload, Path(package_output or root / "build/packages"))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT)
    parser.add_argument("--package-output", type=Path)
    parser.add_argument("--cache-root", type=Path)
    parser.add_argument("--identity-version", type=int, default=2)
    args = parser.parse_args()
    print(build(**vars(args)))


if __name__ == "__main__":
    main()
