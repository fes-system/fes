"""Check SST-1 synthesis inputs without a Quartus installation."""
import hashlib
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.voodoo import fit


class ReplayFitTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="fes-sst1-fit-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        (self.root / "OWNER").write_text("owner: FES / test_de25_voodoo\n"
                                         "purpose: test ROMs\nwhen: test finishes\n")
        self.rom = self.root / "input.hex"

    def test_short_and_full_rom(self):
        for words, capacity in ((1, 2), (23, 32), (7511, 8192), (8192, 8192)):
            with self.subTest(words=words):
                out = self.root / str(words)
                data = b"00012000000000\n" * (words - 1) + b"00012800000001\n"
                self.rom.write_bytes(data)
                top = fit.prepare(out, self.rom)
                self.assertEqual(top, fit.ROM_TOP)
                qsf = (out / f"{top}.qsf").read_text().splitlines()
                self.assertIn(f"set_parameter -name WORDS {words}", qsf)
                self.assertEqual((out / "replay.hex").read_bytes(), data)
                padded = data + b"00000000000000\n" * (capacity - words)
                self.assertEqual((out / "replay_init.hex").read_bytes(), padded)
                hashes = (out / "rtl.sha256").read_text().splitlines()
                for name in ("replay.hex", "replay_init.hex"):
                    digest = hashlib.sha256((out / name).read_bytes()).hexdigest()
                    self.assertIn(f"{digest}  {name}", hashes)

    def test_invalid_rom_never_creates_a_project(self):
        out = self.root / "project"
        for data in (b"", b"00000200000000\n", b"0000001234\n", b"00012000000000\n" * 8193):
            self.rom.write_bytes(data)
            with self.assertRaisesRegex(ValueError, "aligned 56-bit"):
                fit.prepare(out, self.rom)
            self.assertFalse(out.exists())

    def test_missing_or_truncated_initialization_rejects_the_fit(self):
        read = "Info (25395): readmemh: reading from file 'replay_init.hex'\n"
        for message in ("", read + "Warning (113028): uninitialized addresses",
                        read + "Critical Warning (127004): truncated initial content"):
            (self.root / "syn.log").write_text(message)
            with self.assertRaisesRegex(ValueError, "ROM initialization"):
                fit.check_reports(self.root, fit.ROM_TOP)
