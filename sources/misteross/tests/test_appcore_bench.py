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

    def test_row719_footer_rgb24_roundtrip(self) -> None:
        # Matches bench_presenter_run() BGRX8888 (0xFFRRGGBB) -> RGB24 -> decode.
        expected = [0x41424348, 2, 1024, 1024, 1, 77, 270, 510, 610, 990, 42]
        rgb = bytearray(1280 * 720 * 3)
        row = 719 * 1280 * 3
        for k, w in enumerate(expected):
            px0 = 0xFF000000 | (((w >> 24) & 0xFF) << 16) | (((w >> 16) & 0xFF) << 8)
            px1 = 0xFF000000 | (((w >> 8) & 0xFF) << 16) | (w & 0xFF)
            for idx, px in ((k * 2, px0), (k * 2 + 1, px1)):
                base = row + idx * 3
                rgb[base] = (px >> 16) & 0xFF      # R
                rgb[base + 1] = (px >> 8) & 0xFF   # G
                rgb[base + 2] = px & 0xFF          # B
        decoded = []
        for k in range(11):
            p0 = row + (k * 2) * 3
            p1 = row + (k * 2 + 1) * 3
            decoded.append((rgb[p0] << 24) | (rgb[p0 + 1] << 16) | (rgb[p1] << 8) | rgb[p1 + 2])
        self.assertEqual(decoded, expected)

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
