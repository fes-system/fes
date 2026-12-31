#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compile and run the fes.appcore.v1 Tier A + Tier B Verilator co-simulation."""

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
RTL_FILES = (
    HERE / "appcore_cosim_top.v",
    SHARED_RTL / "fes_appcore_mmio_page.v",
    SHARED_RTL / "fes_de25_coherent_arena_control.v",
    SHARED_RTL / "fes_de25_coherent_arena.v",
)
DEMO_C = HERE / "hybrid_demo.c"
TB_CPP = HERE / "appcore_cosim_tb.cpp"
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
                "appcore-cosim",
                "--",
                sys.executable,
                str(Path(__file__).resolve()),
            ],
        )
    verilator = shutil.which("verilator")
    if not verilator:
        print("verilator not found on PATH", file=sys.stderr)
        return 1
    with tempfile.TemporaryDirectory(prefix="fes-appcore-cosim-") as td:
        obj_dir = Path(td) / "obj_dir"
        demo_obj = Path(td) / "hybrid_demo.o"
        cc = shutil.which("gcc") or shutil.which("cc")
        if not cc:
            print("gcc/cc not found on PATH", file=sys.stderr)
            return 1
        subprocess.run(
            [
                cc, "-O2", "-std=c11", "-Wall", "-Wextra", "-Werror",
                f"-I{APPCORE_INC}",
                "-DFES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait",
                "-c", str(DEMO_C), "-o", str(demo_obj),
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
            str(demo_obj),
        ]
        subprocess.run(cmd, check=True)
        exe = obj_dir / "Vappcore_cosim_top"
        out = subprocess.run([str(exe)], capture_output=True, text=True)
        sys.stdout.write(out.stdout)
        sys.stderr.write(out.stderr)
        if out.returncode != 0:
            return out.returncode
        if "APPCORE_COSIM PASS" not in out.stdout:
            print("missing APPCORE_COSIM PASS marker", file=sys.stderr)
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
