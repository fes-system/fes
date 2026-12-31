#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Unit tests for fes.appcore-bench: AArch64 appcore.elf SDK build, Go cross-check, and manifest."""

from __future__ import annotations

import hashlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

MISTEROSS = Path(__file__).resolve().parents[1]
REPO = MISTEROSS.parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.producers import build_appcore_bench_package as bench_prod
from scripts.build_appcore_elf import build_appcore_elf, find_aarch64_cc
from scripts.core_package import validate_cpu

BENCH_C = MISTEROSS / "boards/de25nano/appcore_bench/cpu/appcore_bench.c"


def _has_aarch64_cc() -> bool:
    try:
        find_aarch64_cc()
        return True
    except FileNotFoundError:
        return False


class AppCoreBenchTests(unittest.TestCase):
    def test_cpu_config_and_machine_wiring(self) -> None:
        ifaces = [
            {"id": name, "major": maj, "minor": mn, "required": True}
            for name, maj, mn in bench_prod.MACHINE.interfaces
        ]
        validate_cpu(bench_prod.CPU_CONFIG, "de25_nano", "A5EB013BB23BE4SCS", interfaces=ifaces)
        spec = bench_prod.MACHINE.spec(MISTEROSS)
        self.assertTrue(spec.board.has_coherent_arena(spec))
        self.assertFalse(spec.board.board_sdram(spec))
        self.assertFalse(spec.board.has_window(spec))
        rtl = (MISTEROSS / "boards/de25nano/appcore_bench/fes_de25_appcore_bench_standard.v").read_text(encoding="utf-8")
        iface_ids = {name for name, _, _ in bench_prod.MACHINE.interfaces}
        self.assertNotIn("fes.storage.rom-load", iface_ids)
        self.assertNotIn("fes.storage.removable", iface_ids)
        self.assertIn(".ENABLE_ROM_LOAD(1'b0)", rtl)
        self.assertIn(".ENABLE_REMOVABLE(1'b0)", rtl)
        self.assertIn(".ROM_LOAD_UNIT_MASK(8'h00)", rtl)
        self.assertIn(".REMOVABLE_UNIT_MASK(8'h00)", rtl)

    @unittest.skipUnless(_has_aarch64_cc(), "aarch64-linux-gnu-gcc not installed")
    def test_bench_elf_compiles_and_validates_in_python_and_go(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-bench-elf-") as td:
            tmp = Path(td)
            elf = tmp / "appcore.elf"
            info = build_appcore_elf([BENCH_C], elf)
            for name in ("bench_presenter", "bench_coherent", "bench_io_step"):
                self.assertIn(name, info["exports"])
            self.assertNotEqual(info["exports"]["bench_presenter"]["run"], 0)
            self.assertNotEqual(info["exports"]["bench_coherent"]["run"], 0)
            self.assertNotEqual(info["exports"]["bench_io_step"]["step"], 0)
            self.assertEqual(info["sha256"], hashlib.sha256(elf.read_bytes()).hexdigest())
            if shutil.which("go"):
                chk = tmp / "check.go"
                chk.write_text(
                    """package main
import ("fmt"; "os"; "github.com/fes-system/fes/sources/software/appcore")
func main() {
    b, err := os.ReadFile(os.Args[1])
    if err != nil { panic(err) }
    p, err := appcore.ValidateELF(b)
    if err != nil { fmt.Fprintf(os.Stderr, "%v\\n", err); os.Exit(1) }
    dst := make([]byte, p.MemSpan)
    rel, err := appcore.RelocateELF(p, 0x20000000, dst)
    if err != nil { fmt.Fprintf(os.Stderr, "%v\\n", err); os.Exit(1) }
    if len(rel.Routines) != 3 { os.Exit(2) }
    fmt.Println("BENCH_GO_OK")
}
""",
                    encoding="utf-8",
                )
                proc = subprocess.run(
                    ["go", "run", str(chk), str(elf)],
                    cwd=REPO / "sources/FogCast",
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(proc.returncode, 0, proc.stderr + proc.stdout)
                self.assertIn("BENCH_GO_OK", proc.stdout)


if __name__ == "__main__":
    unittest.main()
