#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compile and run the fes.appcore-bench Verilator co-simulation (1024 Tier B rounds)."""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[3]
REPO = MISTEROSS.parents[1]
SHARED_RTL = MISTEROSS / "boards/de25nano/shared-rtl"
COSIM_TOP = MISTEROSS / "boards/de25nano/sim/appcore_cosim/appcore_cosim_top.v"
RTL_FILES = (
    COSIM_TOP,
    SHARED_RTL / "fes_appcore_mmio_page.v",
    SHARED_RTL / "fes_de25_coherent_arena_control.v",
    SHARED_RTL / "fes_de25_coherent_arena.v",
)
BENCH_C = HERE.parent / "cpu/appcore_bench.c"
TB_CPP = HERE / "appcore_bench_cosim_tb.cpp"
APPCORE_INC = REPO / "sources/FogCast/appcore/include"


def main() -> int:
    if str(MISTEROSS) not in sys.path:
        sys.path.insert(0, str(MISTEROSS))
    from scripts import verilator_tools as vt
    if vt.lease_required() and vt.held_verilator_lease() is None:
        os.execv(
            sys.executable,
            [
                sys.executable,
                str(MISTEROSS / "scripts/verilator_jobs.py"),
                "run",
                "--stay",
                "--label",
                "appcore-bench-cosim",
                "--",
                sys.executable,
                str(Path(__file__).resolve()),
            ],
        )
    verilator = shutil.which("verilator")
    if not verilator:
        print("verilator not found on PATH", file=sys.stderr)
        return 1
    with tempfile.TemporaryDirectory(prefix="fes-appcore-bench-cosim-") as td:
        obj_dir = Path(td) / "obj_dir"
        bench_obj = Path(td) / "appcore_bench.o"
        cc = shutil.which("gcc") or shutil.which("cc")
        if not cc:
            print("gcc/cc not found on PATH", file=sys.stderr)
            return 1
        subprocess.run(
            [
                cc, "-O2", "-std=c11", "-Wall", "-Wextra", "-Werror",
                f"-I{APPCORE_INC}",
                "-DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait",
                "-c", str(BENCH_C), "-o", str(bench_obj),
            ],
            check=True,
        )
        cmd = [
            verilator,
            "--cc",
            "--exe",
            "--build",
            "-j", "4",
            "--Mdir", str(obj_dir),
            "-Wall",
            "-Wno-UNUSED",
            f"-I{SHARED_RTL}",
            "-CFLAGS", f"-O2 -std=c++14 -I{APPCORE_INC}",
            "--top-module", "appcore_cosim_top",
            *(str(p) for p in RTL_FILES),
            str(TB_CPP),
            str(bench_obj),
        ]
        subprocess.run(cmd, check=True)
        exe = obj_dir / "Vappcore_cosim_top"
        out = subprocess.run([str(exe)], capture_output=True, text=True)
        sys.stdout.write(out.stdout)
        sys.stderr.write(out.stderr)
        if out.returncode != 0:
            return out.returncode
        if "APPCORE_BENCH PASS rounds=1024 coh_xor_ok=1024" not in out.stdout:
            print("missing APPCORE_BENCH PASS marker", file=sys.stderr)
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
