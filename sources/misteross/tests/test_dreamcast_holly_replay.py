import struct
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


CONVERTER = (Path(__file__).resolve().parents[1] /
             "cores/fes-common/rtl/holly/scene_from_flycast.py")


class DreamcastHollyReplayTests(unittest.TestCase):
    def convert(self, fog_bytes):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        directory = Path(tmp.name)
        (directory / "capture.ta-0").write_bytes(struct.pack("<8I", *range(8)))
        with (directory / "capture.vram64").open("wb") as target:
            target.truncate(8 << 20)
        (directory / "capture.pvr_regs").write_bytes(bytes(0x200) + fog_bytes)
        result = subprocess.run(
            [sys.executable, str(CONVERTER), "capture", "scene"],
            cwd=directory, text=True, capture_output=True, timeout=15,
        )
        return result, directory

    def test_replays_all_fog_entries_before_ta(self):
        fog = [0] * 128
        fog[0], fog[19], fog[127] = 0x1234A48E, 0x8E79, 0x9000FFFF
        result, directory = self.convert(struct.pack("<128I", *fog))
        self.assertEqual(result.returncode, 0, result.stderr)
        lines = (directory / "scene.events").read_text().splitlines()
        first_fog = next(i for i, line in enumerate(lines) if line.startswith("F "))
        self.assertEqual(lines[first_fog:first_fog + 128], [
            f"F {i:x} {word & 0xFFFF:x}" for i, word in enumerate(fog)
        ])
        self.assertEqual(lines[first_fog + 128:first_fog + 130], ["R 2 51 80000000", "T 4 0 0"])
        self.assertEqual((directory / "scene.vram64").stat().st_size, 8 << 20)

    def test_replays_full_palette_before_ta(self):
        entries = [(i * 0x3905a27) & 0xffffffff for i in range(1024)]
        result, directory = self.convert(bytes(0xe00) + struct.pack("<1024I", *entries))
        self.assertEqual(result.returncode, 0, result.stderr)
        lines = (directory / "scene.events").read_text().splitlines()
        start = lines.index("P 0 0")
        self.assertEqual(lines[start:start + 1024], [f"P {i:x} {word:x}" for i, word in enumerate(entries)])
        self.assertEqual(lines[start + 1024], "R 2 51 80000000")

    def test_rejects_missing_or_incomplete_fog_table(self):
        for fog in (b"", bytes(0x200 - 4)):
            with self.subTest(fog_size=len(fog)):
                result, directory = self.convert(fog)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("must include all 128 fog-table words", result.stderr)
                self.assertFalse((directory / "scene.events").exists())
                self.assertFalse((directory / "scene.vram64").exists())


if __name__ == "__main__":
    unittest.main()
