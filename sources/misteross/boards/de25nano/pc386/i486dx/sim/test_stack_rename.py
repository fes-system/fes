#!/usr/bin/env python3
"""Check a DE25 x87 queue against the original DX and the native x87 suite."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]
sys.path.insert(0, str(ROOT))
from scripts import i386_verilator
from scripts import test_fes_i386_x87_unit as unit
from scripts import x87_trans_ucode


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build(depth, tool, output, bench, jobs):
    directory = output / bench.stem
    directory.mkdir(parents=True, exist_ok=True)
    sources = [unit.RTL / name for name in unit.RTL_SOURCES]
    top = "fes_i386_x87"
    parameters = []
    if depth:
        top = "fes_i486dx_x87"
        sources[-1] = HERE.parent / f"{top}.sv"
        sources = [HERE.parent / "fes_i486dx_x87_trans.sv" if p.name == "fes_x87_trans.sv"
                   else HERE.parent / "fes_i486dx_x87_slow.sv" if p.name == "fes_x87_slow.sv"
                   else p for p in sources]
        parameters = [f"-GQUEUE_DEPTH={depth}"]
    command = [str(tool.path), "--cc", "--exe", "--build", "-j", str(jobs), "-O3",
               "-Wall", "-Wno-UNUSEDSIGNAL", "--top-module", top, "--prefix", "Vfes_i386_x87",
               *parameters, "--Mdir", str(directory), "-CFLAGS",
               f"-std=c++17 -O2 -I{unit.SIM} -DQUEUE_DEPTH={depth}",
               *map(str, sources), str(bench)]
    digests = {str(p.relative_to(ROOT)): digest(p) for p in [*sources, bench]}
    with (directory / "build.log").open("w") as log:
        subprocess.run(command, cwd=ROOT, env=tool.environment(), check=True,
                       stdout=log, stderr=subprocess.STDOUT, timeout=600)
    if any(digest(ROOT / path) != before for path, before in digests.items()):
        raise RuntimeError("source changed during build")
    return directory / "Vfes_i386_x87", digests


def run(binary, env=None):
    log = binary.parent / "run.log"
    with log.open("w") as output:
        subprocess.run([str(binary)], env=env, check=True, stdout=output,
                       stderr=subprocess.STDOUT, timeout=3600)
    return log.read_text()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    i386_verilator.add_argument(parser)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--depth", required=True, choices=(0, 2, 4), type=int)
    parser.add_argument("--control", type=Path, help="depth-zero reference report")
    parser.add_argument("--jobs", type=int, default=3)
    parser.add_argument("--directed-only", action="store_true")
    args = parser.parse_args()
    if args.depth and not args.control:
        parser.error("--depth 2/4 requires the --control report")
    out = args.output.resolve()
    tool = i386_verilator.locate(args.cache_root)
    directed, sources = build(args.depth, tool, out, HERE / "stack_rename_tb.cpp", args.jobs)
    result = run(directed).splitlines()
    states = [line for line in result if line.startswith(("STORE ", "STATE "))]
    burst = next(line for line in result if line.startswith("BURST "))
    bypass = next(line for line in result if line.startswith("BYPASS "))
    pop_overlaps = {}
    for line in result:
        match = re.fullmatch(r"POP-BYPASS mul=(\d) i=(\d) swaps=(\d+) pushes=(\d+)", line)
        if match:
            multiply, index, swaps, pushes = map(int, match.groups())
            pop_overlaps[f"{multiply}:{index}"] = {"swaps": swaps, "pushes": pushes}
            if args.depth and (not swaps or not pushes):
                raise RuntimeError(f"unexpected pop overlap: {line}")
    if len(pop_overlaps) != 16:
        raise RuntimeError("missing FADDP or FMULP register case")
    if not states:
        raise RuntimeError("no state comparisons")
    report = {"depth": args.depth, "directed": len(states), "burst": burst, "bypass": bypass,
              "sources": sources, "pop_overlaps": pop_overlaps, "verilator": tool.record(), "states_sha256":
              hashlib.sha256("\n".join(states).encode()).hexdigest()}
    if args.control:
        control = json.loads(args.control.read_text())
        if control["depth"] != 0:
            raise RuntimeError("reference must use the original zero-depth wrapper")
        if sources[str((HERE / "stack_rename_tb.cpp").relative_to(ROOT))] != control["sources"][
                str((HERE / "stack_rename_tb.cpp").relative_to(ROOT))]:
            raise RuntimeError("control and candidate used different directed tests")
        if report["states_sha256"] != control["states_sha256"]:
            raise RuntimeError("control/candidate architectural state differs; compare stack_rename_tb/run.log")
    if not args.directed_only:
        suite, suite_sources = build(args.depth, tool, out, unit.SIM / "x87_unit_tb.cpp", args.jobs)
        if any(suite_sources[key] != value for key, value in sources.items() if key in suite_sources):
            raise RuntimeError("the directed and full host suites used different RTL")
        report["sources"].update(suite_sources)
        vectors = suite.parent / "trans-vectors.txt"
        program = x87_trans_ucode.build_program(x87_trans_ucode.build_rom())
        vectors.write_text("\n".join(x87_trans_ucode.unit_vectors(program, 250, 1958)) + "\n")
        env = {name: value for name, value in os.environ.items() if not name.startswith("FES_X87_TRANS_")}
        env.update(FES_X87_TRANS_ULP_HOST="4", FES_X87_TRANS_VECTORS=str(vectors))
        output = run(suite, env)
        passed, failed, failures = unit.parse(output)
        if failed or not passed:
            raise RuntimeError(f"host x87 suite failed: {failures}")
        report["host_x87"] = {"passed": passed, "failed": failed}
    report["runner_sha256"] = digest(Path(__file__))
    report["base"] = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True, cwd=ROOT).strip()
    (out / "report.json").write_text(json.dumps(report, indent=2) + "\n")
    print(burst, bypass, report["directed"], "architectural records", report.get("host_x87", ""))


if __name__ == "__main__":
    main()
