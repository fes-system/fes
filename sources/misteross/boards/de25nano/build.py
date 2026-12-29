#!/usr/bin/env python3
"""Prepare or compile the standalone DE25-Nano LED diagnostic; never program it."""
from __future__ import annotations

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

BOARD = Path(__file__).resolve().parent
ROOT = BOARD.parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
DEFAULT_OUTPUT = BOARD.parents[1] / "build/diagnostic/de25nano"
DEVICE = "A5EB013BB23BE4SCS"
PROJECT = "de25nano_blinky"
QUARTUS_LOCK = "boards/de25nano/quartus.lock"
SOURCES = ("blinky.v", "pins.qsf", "clocks.sdc", "ip/ip_files.tcl", "build.py", "quartus.lock")


class BuildError(ValueError):
    """The diagnostic could not be prepared or compiled."""


def prepare_project(output: Path | None = None) -> Path:
    try:
        with de25_quartus_tools() as quartus_tools:
            lock = quartus_tools.load_quartus_lock(ROOT, QUARTUS_LOCK)
            series, qsf_version, release, edition = lock.series, lock.qsf_version, lock.release, lock.edition_name
    except quartus_tools.RebuildError as error:
        raise BuildError(str(error)) from error
    if output is None:
        DEFAULT_OUTPUT.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix="run-", dir=DEFAULT_OUTPUT))
    else:
        output = output.resolve()
        output.mkdir(parents=True, exist_ok=False)
    for name in SOURCES:
        shutil.copyfile(BOARD / name, output / Path(name).name)
    (output / f"{PROJECT}.qpf").write_text(
        f'QUARTUS_VERSION = "{series}"\nPROJECT_REVISION = "{PROJECT}"\n',
        encoding="utf-8",
    )
    (output / f"{PROJECT}.qsf").write_text(
        'set_global_assignment -name FAMILY "Agilex 5"\n'
        f'set_global_assignment -name DEVICE {DEVICE}\n'
        f'set_global_assignment -name TOP_LEVEL_ENTITY {PROJECT}\n'
        'set_global_assignment -name PROJECT_OUTPUT_DIRECTORY output_files\n'
        f'set_global_assignment -name LAST_QUARTUS_VERSION "{qsf_version}"\n'
        'set_global_assignment -name SEED 1\n'
        'set_global_assignment -name NUM_PARALLEL_PROCESSORS 4\n'
        'set_global_assignment -name STRATIXV_CONFIGURATION_SCHEME "ACTIVE SERIAL X4"\n'
        'set_global_assignment -name ACTIVE_SERIAL_CLOCK AS_FREQ_125MHZ\n'
        'set_global_assignment -name DEVICE_INITIALIZATION_CLOCK OSC_CLK_1_125MHZ\n'
        'set_global_assignment -name RESERVE_ALL_UNUSED_PINS "AS INPUT TRI-STATED"\n'
        'set_global_assignment -name IP_FILE reset_release.ip\n'
        'set_global_assignment -name VERILOG_FILE blinky.v\n'
        'set_global_assignment -name SDC_FILE clocks.sdc\n'
        'source pins.qsf\n',
        encoding="utf-8",
    )
    inputs = {
        "board": "de25_nano", "device": DEVICE, "diagnostic_only": True,
        "quartus_version": release, "quartus_edition": f"{edition} Edition",
        "source_sha256": {name: hashlib.sha256((output / Path(name).name).read_bytes()).hexdigest()
                          for name in SOURCES},
    }
    (output / "inputs.json").write_text(json.dumps(inputs, indent=2) + "\n", encoding="utf-8")
    return output


def locate_quartus(root: str) -> tuple[Path, str]:
    try:
        with de25_quartus_tools() as quartus_tools:
            lock = quartus_tools.load_quartus_lock(ROOT, QUARTUS_LOCK)
            _, tool, version = quartus_tools.locate_quartus(root, ROOT, lock)
    except quartus_tools.RebuildError as error:
        raise BuildError(str(error)) from error
    return tool, version


@contextmanager
def de25_quartus_tools():
    # Quartus Pro 26.3 reports the `SC` edition marker. Keep the shared
    # DE10 lock parser unchanged while letting its exact version/hash checks
    # recognize both the existing `SJ` and current `SC` product markers.
    from scripts import quartus_tools
    previous = quartus_tools.VERSION_LINE_RE
    quartus_tools.VERSION_LINE_RE = re.compile(
        r"Version (?P<release>(?P<series>[0-9]+[.][0-9]+)[.][0-9]+) Build [0-9]+ \S+ S[JC] "
        r"(?P<edition>Lite|Standard|Pro) Edition"
    )
    try:
        yield quartus_tools
    finally:
        quartus_tools.VERSION_LINE_RE = previous


def quartus_metadata():
    try:
        with de25_quartus_tools() as quartus_tools:
            lock = quartus_tools.load_quartus_lock(ROOT, QUARTUS_LOCK)
            return {"release": lock.release, "series": lock.series, "qsf_version": lock.qsf_version,
                    "edition": lock.edition_name}
    except quartus_tools.RebuildError as error:
        raise BuildError(str(error)) from error


def compile_project(output: Path, tool: Path, version: str) -> Path:
    ip_generator = tool.with_name("quartus_ipgenerate")
    if not ip_generator.is_file() or not os.access(ip_generator, os.X_OK):
        raise BuildError(f"Quartus installation has no executable {ip_generator}")
    (output / "quartus-version.txt").write_text(version + "\n", encoding="utf-8")
    from scripts.qsys_java import launch
    reset_command, reset_env = launch([
        str(tool.parents[2] / "qsys/bin/qsys-script"), "--quartus-project=none",
        "--cmd=set folder {%s}; set files reset_release" % output, "--script=ip_files.tcl"])
    with (output / "reset-release.log").open("w", encoding="utf-8") as log:
        result = subprocess.run(reset_command, cwd=output, stdout=log, stderr=subprocess.STDOUT,
                                check=False, env=reset_env)
    if result.returncode or not (output / "reset_release.ip").is_file():
        raise BuildError(f"Quartus made no reset_release.ip; retained {output / 'reset-release.log'}")
    ip_command = [str(ip_generator), "--generate_project_ip_files", "--synthesis=verilog", PROJECT]
    ip_command, ip_env = launch(ip_command)
    with (output / "ip-generation.log").open("w", encoding="utf-8") as log:
        result = subprocess.run(ip_command, cwd=output, stdout=log, stderr=subprocess.STDOUT,
                                check=False, env=ip_env)
    if result.returncode:
        raise BuildError(f"Quartus IP generation failed ({result.returncode}); retained {output / 'ip-generation.log'}")
    command = [str(tool), "--flow", "compile", PROJECT]
    with (output / "compile.log").open("w", encoding="utf-8") as log:
        result = subprocess.run(command, cwd=output, stdout=log, stderr=subprocess.STDOUT,
                                check=False)
    if result.returncode:
        raise BuildError(f"Quartus compilation failed ({result.returncode}); retained {output / 'compile.log'}")
    artifact = output / "output_files" / f"{PROJECT}.sof"
    if not artifact.is_file() or not artifact.stat().st_size:
        raise BuildError(f"Quartus produced no nonempty SOF; retained {output}")
    record = {
        "board": "de25_nano", "device": DEVICE, "diagnostic_only": True,
        "quartus_version": version, "ip_generation_command": ip_command, "command": command,
        "artifact": artifact.relative_to(output).as_posix(),
        "sha256": hashlib.sha256(artifact.read_bytes()).hexdigest(),
        "timing_acceptance": "not-qualified", "hardware_acceptance": "not-run",
    }
    (output / "build.json").write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
    return artifact


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "build"))
    parser.add_argument("--output", type=Path, help="new directory; existing outputs are never overwritten")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    try:
        tool, version = locate_quartus(args.quartus_root) if args.action == "build" else (None, None)
        output = prepare_project(args.output)
        print(f"Diagnostic project: {output}", flush=True)
        if tool is not None:
            print(f"Diagnostic SOF: {compile_project(output, tool, version)}")
        return 0
    except (OSError, BuildError) as error:
        parser.exit(1, f"de25nano: {error}\n")


if __name__ == "__main__":
    raise SystemExit(main())
