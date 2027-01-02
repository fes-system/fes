# SPDX-License-Identifier: GPL-3.0-or-later
import shutil
import struct
import subprocess
import tempfile
import unittest
from pathlib import Path

from scripts.de25_dsiware_saves import prepare


@unittest.skipUnless(all(shutil.which(x) for x in ("mformat", "mcopy", "mtype")), "requires mtools")
class TitleSaveTests(unittest.TestCase):
    def test_separate_volumes_survive_reopen(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            title = root / "example.nds"
            header = bytearray(0x240)
            header[0x12] = 3
            struct.pack_into("<4I", header, 0x230, 0x54455354, 0x30004, 16384, 8192)
            title.write_bytes(header)
            data = prepare(title, root)
            self.assertEqual(data, root / "title/00030004/54455354/data")
            marker = root / "marker"
            for name in ("public", "private"):
                marker.write_text(name)
                subprocess.run(["mcopy", "-i", data / (name + ".sav"), marker, "::TEST.TXT"], check=True)
            self.assertEqual(prepare(title, root), data)
            for name in ("public", "private"):
                self.assertEqual(subprocess.check_output(["mtype", "-i", data / (name + ".sav"), "::TEST.TXT"]), name.encode())
            struct.pack_into("<I", header, 0x238, 32768)
            title.write_bytes(header)
            with self.assertRaises(ValueError):
                prepare(title, root)
            self.assertEqual((data / "public.sav").stat().st_size, 16384)
