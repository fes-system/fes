#!/usr/bin/env python3
"""Drive the DE25 Atari ST's RTL with the kit runtime's own driver.

The standard bench issues fes.computer requests from the bench. This proof
replaces that hand-written host with libmister-runtime: the real FesGp DE25 transport and FesGpCoreDriver, linked into the Verilated
model, read and write the machine's computer slave. It shows that the package
descriptor the runtime admits identifies this RTL, that neither side releases
a machine without firmware, and that the driver's upload makes the RTL ready
before the one release. No hardware is involved.
"""
from pathlib import Path
import argparse
import importlib.util
import json
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402
RUNTIME = ROOT.parent / "libmister-runtime"
RUNTIME_SOURCES = ("src/native/fes_gp.cpp", "src/native/artifacts.cpp", "src/native/diagnostic.cpp")
TOP = "fes_de25_atari_st_standard"
DESCRIPTOR = "mister_test::De25AtariStCaptureDescriptor()"


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def run(keep):
    sim = load(HERE / "sim.py", "de25_driver_proof_atari_st")
    diagnostic = ROOT / "build/diagnostics/fes-atari-st"
    subprocess.run([sys.executable, str(ROOT / "cores/fes-atari-st/diagnostic/firmware.py"),
                    "--out", str(diagnostic)], cwd=ROOT, check=True)
    firmware = diagnostic / "firmware.rom"
    parent = ROOT / "build/sim/de25-driver-proof"
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="atari-st-", dir=parent))
    print(f"DE25 Atari ST driver proof directory: {output}", flush=True)
    # The machine's own bench supplies Board. Its main is renamed so that the
    # proof's main is the program; the bench source itself is not edited.
    main = output / "driver_proof_main.cpp"
    main.write_text(
        "#define main fes_de25_standard_bench_main\n"
        f'#include "{HERE / "standard_tb.cpp"}"\n'
        "#undef main\n"
        f"#define FES_PROOF_DESCRIPTOR(bytes) {DESCRIPTOR}\n"
        '#define FES_PROOF_MACHINE "atari-st"\n'
        f'#include "{HERE / "driver_proof_tb.cpp"}"\n')
    include = " ".join("-I" + str(path) for path in
                       (RUNTIME / "src", RUNTIME / "include", RUNTIME / "tests/support"))
    subprocess.run(["verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "--public-flat-rw", "-O3",
                    *["-Wno-" + waiver for waiver in sim.WAIVERS],
                    "--top-module", TOP, "--Mdir", str(output),
                    "-GBUILD_ID=128'h00112233445566778899aabbccddeeff",
                    *["-I" + str(path) for path in sim.includes()],
                    "-CFLAGS", f"-O2 -std=c++17 -pthread {include}", "-LDFLAGS", "-pthread",
                    *map(str, sim.sources(output)), str(main),
                    *(str(RUNTIME / source) for source in RUNTIME_SOURCES)], cwd=ROOT, check=True)
    result = subprocess.run([str(output / ("V" + TOP)), str(firmware)], cwd=output, check=True,
                            capture_output=True, text=True)
    report = json.loads(result.stdout.strip().splitlines()[-1])
    if report["result"] != "passed" or report["data_words"] * 2 != firmware.stat().st_size:
        raise SystemExit(f"atari-st: incomplete driver proof {report}")
    if not keep:
        shutil.rmtree(output)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--keep", action="store_true", help="keep the Verilator build directory")
    args = parser.parse_args()
    report = run(args.keep)
    print(json.dumps({"status": "passed", "driver": "libmister-runtime FesGpCoreDriver",
                      "transport": "de25_computer", "hardware": "not-run", "machine": report}, indent=2))


if __name__ == "__main__":
    main()
