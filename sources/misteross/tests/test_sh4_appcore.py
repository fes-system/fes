# SPDX-License-Identifier: GPL-3.0-or-later
"""Unit tests for the freestanding Dreamcast SH-4 hybrid AppCore engine."""
from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
REPO = MISTEROSS.parents[1]
SH4_APPCORE = MISTEROSS / "cores/fes-common/cpu/sh4_appcore"
APPCORE_INC = REPO / "sources/FogCast/appcore/include"
SRCS = [
    SH4_APPCORE / "sh4_interp.c",
    SH4_APPCORE / "sh4_jit_arm64.c",
    SH4_APPCORE / "sh4_appcore.c",
    SH4_APPCORE / "dc_bios_periph.c",
]

if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from scripts.build_appcore_elf import build_appcore_elf  # noqa: E402


def _find_aarch64_cc() -> str | None:
    for name in ("aarch64-linux-gnu-gcc", "aarch64-linux-gnu-gcc-14", "aarch64-linux-gnu-gcc-13"):
        found = shutil.which(name)
        if found:
            return found
    for candidate in (
        Path("/home/deano/fes-hil/clean4/cards/tools/tools/bin/aarch64-linux-gnu-gcc"),
    ):
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    return None


class Sh4AppCoreTests(unittest.TestCase):
    @unittest.skipUnless(shutil.which("gcc"), "host gcc not available")
    def test_host_suite_passes(self):
        with tempfile.TemporaryDirectory(prefix="fes-sh4-appcore-") as tmp:
            exe = Path(tmp) / "test_sh4_appcore"
            cmd = [
                "gcc",
                "-std=c11",
                "-O2",
                "-Wall",
                "-Wextra",
                "-Werror",
                f"-I{APPCORE_INC}",
                f"-I{SH4_APPCORE}",
                *map(str, SRCS),
                str(SH4_APPCORE / "test_sh4_appcore.c"),
                "-lm",
                "-o",
                str(exe),
            ]
            subprocess.run(cmd, check=True)
            res = subprocess.run([str(exe)], check=True, capture_output=True, text=True)
            self.assertIn("sh4_appcore: PASS", res.stdout)

    def test_freestanding_aarch64_elf_validates(self):
        cc = _find_aarch64_cc()
        if cc is None:
            self.skipTest("aarch64-linux-gnu-gcc not available")
        with tempfile.TemporaryDirectory(prefix="fes-sh4-appcore-elf-") as tmp:
            out_elf = Path(tmp) / "sh4_appcore.elf"
            info = build_appcore_elf(
                SRCS,
                out_elf,
                include_dirs=[SH4_APPCORE],
                cc=cc,
            )
            self.assertIn("sh4_hybrid", info["exports"])
            self.assertGreater(info["size"], 0)
            self.assertEqual(len(info["sha256"]), 64)


if __name__ == "__main__":
    unittest.main()
