#!/usr/bin/env python3
"""Build the SST-1 bench, run the offline suite, optionally replay four local Glide captures."""
import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
sys.path.insert(0, str(ROOT))
from scripts import verilator_tools  # noqa: E402

RTL = ("fes_sst1_pkg.sv", "fes_sst1_fifo.sv", "fes_sst1_plane.sv",
       "fes_sst1_texture.sv", "fes_sst1_raster.sv", "fes_sst1.sv", "fes_sst1_de25.sv")
TOP = "fes_sst1_tb"

# Captures are external inputs, never fetched by the build. Prefix lengths
# precede the first TMU0 upload. The last column pins the full RGB565 replay
# expanded to a P6 file, not a reference image from original hardware.
CAPTURES = {
    "test02": (1377, "1407c84a9d666ea84a10d849f6098c0f2b5582bb06d4865b017adbaeaa4eb06a",
               "550b7758be555ffc48481d23f24e4142cec372af73f0e0fb25c411c6278b73e1"),
    "test04": (392, "2e2da2ef09491a924bc15bde31ae52f1127a619483499e41a6afc4ebe91c36e9",
               "f5fe8e225143931786b5915e33a60251d2a3bd797843b39c69fe0b524e90fa5e"),
    "test16": (2175, "0f2b08f80311b8aaa287515185c0343592e68bb2aef53020df11f61a586126cd",
               "d13cf78ed3b321404ed66574d7686561ed317102b7989e2e539cab5068d54063"),
    "test28": (413, "1c2ac801662b15d240e89d1137811f5a273604e43d36de02a86795243bddffaa",
               "ff7ee3a0cb60e2b5b571370753782f513d43903c9c632debf5a49dd6b328d9e9"),
}


def verify(path, expected):
    with path.open('rb') as src:
        actual = hashlib.file_digest(src, 'sha256').hexdigest()
    if actual != expected:
        raise ValueError(f"{path}: expected SHA-256 {expected}, got {actual}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verilator", default=os.environ.get("VERILATOR", "verilator"))
    parser.add_argument("--build-dir", type=Path, default=ROOT / "build/sim/de25-voodoo")
    parser.add_argument("--captures", type=Path, help="directory containing test02/04/16/28.bin")
    args = parser.parse_args()
    if verilator_tools.lease_required() and not verilator_tools.held_verilator_lease():
        parser.error("run through scripts/verilator_jobs.py on this host")
    out = args.build_dir.resolve()
    if not out.exists():
        out.mkdir(parents=True)
        (out / "OWNER").write_text("owner: FES / DE25 Voodoo simulation / run.py\n"
                                   "purpose: local Verilator products and replay images\n"
                                   "when: simulation results no longer needed\n")
    cmd = [args.verilator, "-Wall", "--assert", "--cc", "--exe", "--build", "-j", "2",
           "--Mdir", str(out), "--top-module", TOP, "-CFLAGS", "-std=c++17 -O2",
           *[HERE / name for name in RTL], HERE / "sim" / (TOP + ".sv"),
           *[HERE / "sim" / name for name in ("replay.cpp", "reference.cpp", "tests.cpp")]]
    log = out / "build.log"
    with log.open("w") as f:
        result = subprocess.run(cmd, stdout=f, stderr=subprocess.STDOUT, timeout=300)
    if result.returncode:
        print("\n".join(log.read_text().splitlines()[-40:]), file=sys.stderr)
        raise ValueError(f"Verilator failed, see {log}")
    exe = out / ("V" + TOP)
    subprocess.run([exe], check=True, timeout=120)
    if args.captures:
        for name, (prefix, digest, image_digest) in CAPTURES.items():
            src = args.captures / (name + ".bin")
            verify(src, digest)
            image = out / (name + ".ppm")
            print(f"{src} -> {image}", flush=True)
            for options in (["--fifo-only"], ["--records", str(prefix)], ["--image", image]):
                subprocess.run([exe, "--trace", src, *options], check=True, timeout=120)
            verify(image, image_digest)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"SST-1: {error}")
