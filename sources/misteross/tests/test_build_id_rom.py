"""The build ID outside the fit: scripts/build_id_rom.py and fes_build_id_rom.v."""
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest

from scripts import build_id_rom as rom

ROOT = Path(__file__).resolve().parents[1]
SIM = ROOT / "cores/fes-common/sim/build_id_rom"
BUILD_ID = "00112233445566778899aabbccddeeff"
# The Fitter RAM Summary rows Quartus Lite 17.0 and Pro 26.3 write, cut to the columns read.
LITE = "; top:u|fes_build_id_rom:build_id_rom|altsyncram:cyclone.rom|ALTSYNCRAM ; M10K block ; ROM ; 4 ; fes-build-id.mif ; M10K_X76_Y21_N0 ;"
PRO = "; soc_inst|fes_scanout|{}build_id_rom|agilex.rom|ALTERA_SYNCRAM ; M20K ; Simple Dual Port ; 4 ; fes-build-id.mif ; M20K_X116_Y37_N0 ;"
OTHER = "; system|ram|ALTSYNCRAM ; M10K block ; ROM ; 8 ; other.mif ; M10K_X1_Y1_N0 ;"


def report(*rows):
    return "\n".join(("; fes-build-id.mif ; Auto-Found Memory Initialization File ;", "; Fitter RAM Summary   ;", "+---+",
                      "; Name ; Type ; Mode ; Depth ; MIF ; Location ;", "+---+", *rows, "+---+",
                      "Note: Fitter may spread logical memories", "; x ; M10K ; fes-build-id.mif ;"))


class BuildIdRomTests(unittest.TestCase):
    def test_memory_file_holds_the_id_lowest_word_first(self):
        words = re.findall(r"^(\d) : ([0-9a-f]{8});$", rom.mif(BUILD_ID), re.M)
        self.assertEqual([int(n) for n, _ in words], list(range(4)))
        self.assertEqual("".join(word for _, word in reversed(words)), BUILD_ID)
        for bad in ("XYZ", BUILD_ID.upper(), BUILD_ID + "0", None):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                rom.mif(bad)

    def test_placeholder_leaves_no_constant_column(self):
        words = [int(rom.PLACEHOLDER[n:n + 8], 16) for n in range(0, 32, 8)]
        for bit in range(32):
            self.assertEqual({word >> bit & 1 for word in words}, {0, 1}, bit)

    def test_update_uses_the_tools_beside_quartus_sh(self):
        self.assertEqual(rom.update_commands(Path("/q/bin/quartus_sh"), "top"),
                         [["/q/bin/quartus_cdb", "top", "-c", "top", "--update_mif"],
                          ["/q/bin/quartus_asm", "top", "-c", "top"]])

    def test_fit_must_place_every_memory_in_block_ram(self):
        rom.check_fit(report(OTHER, LITE), 1)
        rom.check_fit(report(PRO.format(""), PRO.format("display|memory|"), OTHER), 2)
        for text, count in ((report(OTHER), 1), (report(LITE), 2), (report(PRO.format(""), PRO.format("x|")), 1),
                            (report(LITE.replace("M10K block", "MLAB")), 1), ("no table", 1)):
            with self.subTest(count=count), self.assertRaises(ValueError):
                rom.check_fit(text, count)

    @unittest.skipUnless(shutil.which("verilator"), "verilator is not installed")
    def test_the_mailbox_answers_with_the_id_for_both_families(self):
        for family, rtl in (("Cyclone V", "cores/fes-common/rtl"), ("Agilex 5", "boards/de25nano/shared-rtl")):
            with self.subTest(family=family), tempfile.TemporaryDirectory() as work:
                bench = (SIM / "mailbox.sv").read_text().replace(
                    "fes_build_id_rom rom", f'fes_build_id_rom #(.DEVICE_FAMILY("{family}")) rom')
                (Path(work) / "mailbox.sv").write_text(bench)
                subprocess.run(["verilator", "--cc", "--exe", "--build", "--top-module", "build_id_mailbox",
                                "-Wno-fatal", "-Wno-lint", f"-I{ROOT / 'cores/fes-common/generated'}",
                                "--Mdir", work, str(Path(work) / "mailbox.sv"), str(ROOT / rom.RTL),
                                str(ROOT / rtl / "fes_computer_mailbox.v"),
                                str(SIM / "altera_rom.sv"), str(SIM / "tb.cpp")],
                               check=True, capture_output=True, text=True)
                for build_id in (BUILD_ID, rom.PLACEHOLDER):
                    words = re.findall(r" : ([0-9a-f]{8});", rom.mif(build_id))
                    (Path(work) / rom.MIF).write_text("\n".join(words) + "\n")
                    result = subprocess.run([str(Path(work) / "Vbuild_id_mailbox"), build_id], cwd=work,
                                            capture_output=True, text=True)
                    self.assertEqual((result.returncode, result.stdout), (0, "PASS\n"), result.stderr)


if __name__ == "__main__":
    unittest.main()
