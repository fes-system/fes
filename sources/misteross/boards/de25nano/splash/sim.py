#!/usr/bin/env python3
"""Run Verilator simulation for the DE25 HPS-first splash board wrapper."""
from __future__ import annotations

from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]


def main() -> int:
    sources = [
        HERE / "fes_de25_splash_board.v",
        HERE / "sim_models.v",
        HERE.parent / "hps/fes_de25_top_reset.v",
        ROOT / "cores/fes-splash/rtl/fes_splash_core.v",
    ]
    with tempfile.TemporaryDirectory(prefix="fes-de25-splash-sim-") as temporary:
        build_dir = Path(temporary)
        subprocess.run(
            [
                "verilator",
                "--cc",
                "--exe",
                "--build",
                "--public-flat-rw",
                "-O3",
                "--top-module",
                "fes_de25_splash_board",
                "-CFLAGS",
                "-O2",
                "--Mdir",
                str(build_dir),
                *map(str, sources),
                str(HERE / "splash_tb.cpp"),
            ],
            check=True,
        )
        subprocess.run([str(build_dir / "Vfes_de25_splash_board")], check=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
