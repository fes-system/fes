import struct
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


CONVERTER = (Path(__file__).resolve().parents[1] /
             "cores/fes-common/rtl/holly/scene_from_flycast.py")


class DreamcastHollyReplayTests(unittest.TestCase):
    def convert(self, fog_bytes, *, context="0", render=None, ta_regs=None):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        directory = Path(tmp.name)
        (directory / f"capture.ta-{context}").write_bytes(struct.pack("<8I", *range(8)))
        with (directory / "capture.vram64").open("wb") as target:
            target.truncate(8 << 20)
        (directory / "capture.pvr_regs").write_bytes((render or bytes(0x200)) + fog_bytes)
        if ta_regs is not None:
            (directory / "capture.ta_regs").write_bytes(ta_regs)
        result = subprocess.run(
            [sys.executable, str(CONVERTER), "capture", "scene"],
            cwd=directory, text=True, capture_output=True, timeout=15,
        )
        return result, directory

    def test_list_config_comes_from_the_submitted_bank_before_background_relocation(self):
        # MDK2 has configured bank zero by the time bank four renders.
        render = [0] * 128
        render[8], render[0x0B], render[0x23] = 0x400000, 0x4E83C8, 0x01000000
        render[0x49], render[0x4C] = 0xD3200, 0xAF700
        init = [0] * 128
        init[0x49:0x4D] = [0x4D3200, 0x400000, 0x4AF800, 0x4AF700]
        init[0x4F], init[0x50], init[0x59] = 0xE0013, 0x120213, 0x4D3200
        result, directory = self.convert(bytes(0x200), context="004d3200",
                                         render=struct.pack("<128I", *render),
                                         ta_regs=struct.pack("<128I", *init))
        self.assertEqual(result.returncode, 0, result.stderr)
        lines = (directory / "scene.events").read_text().splitlines()
        written = {int(i, 16): int(v, 16) for _, i, v in
                   (line.split() for line in lines if line.startswith("S "))}
        self.assertEqual([written[i] for i in (8, 0x0B, 0x23)], [0x400000, 0x4E83C8, 0x01000000])
        self.assertEqual([written[i] for i in (0x49, 0x4A, 0x4B, 0x4C, 0x4F, 0x50, 0x59)],
                         [0x4D3200, 0x400040, 0x4AF800, 0x4AF700, 0xE0013, 0x120213, 0x4D3200])

    def test_rejects_missing_stale_or_truncated_list_config(self):
        for context, image, message in (("4d3200", None, "TA_OL_BASE"),
                                        ("4d3200", bytes(0x200), "TA_OL_BASE"),
                                        ("0", bytes(0x1FC), "first 0x200 bytes"),
                                        ("xyz", None, "hexadecimal TA context")):
            with self.subTest(context=context, error=message):
                result, directory = self.convert(bytes(0x200), context=context, ta_regs=image)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)
                self.assertFalse((directory / "scene.events").exists())
                self.assertFalse((directory / "scene.vram64").exists())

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
