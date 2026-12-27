# SPDX-License-Identifier: GPL-3.0-or-later
"""Build a C64 starter disk using the same inputs as the catalog."""
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
LISTING = ROOT / 'firmware/c64/NOTES.bas'
with patch.object(sys, 'path', [str(ROOT / 'scripts'), *sys.path]):
    import c64_basic_media
    from c64_gcr import offset, sector_count


class BasicDiskTests(unittest.TestCase):
    def test_notebook_can_be_rebuilt_from_its_text(self):
        image = c64_basic_media.disk([LISTING], 'Field Notes 64')
        self.assertEqual(len(image), 174848)
        bam = image[offset(18, 0):][:256]
        self.assertEqual(bam[144:160], b'FIELD NOTES 64\xa0\xa0')
        entry = image[offset(18, 1):][:256]
        self.assertEqual(entry[:3], b'\x00\xff\x82')
        self.assertEqual(entry[5:21], b'NOTES'.ljust(16, b'\xa0'))
        self.assertFalse(any(entry[32:]))
        link = tuple(entry[3:5])
        used = {(18, 0), (18, 1)}
        prg = bytearray()
        while link[0]:
            self.assertNotIn(link, used)
            used.add(link)
            start = offset(*link)
            link = tuple(image[start:start+2])
            prg += image[start+2:start+(256 if link[0] else link[1]+1)]
        self.assertEqual(int.from_bytes(entry[30:32], 'little'), len(used)-2)
        self.assertEqual(prg, c64_basic_media.program(LISTING))
        self.assertEqual(prg[:2], b'\x01\x08')
        pos = 2
        for line in LISTING.read_text().splitlines():
            address, number = struct.unpack_from('<HH', prg, pos)
            self.assertEqual(number, int(line.split()[0]))
            pos = prg.index(0, pos+4)+1
            self.assertEqual(address, 0x0801+pos-2)
        self.assertEqual(prg[pos:], b'\0\0')
        for t in range(1, 36):
            available = [s for s in range(sector_count(t)) if (t, s) not in used]
            self.assertEqual(bam[t*4], len(available))
            self.assertEqual(int.from_bytes(bam[t*4+1:t*4+4], 'little'), sum(1 << s for s in available))

    def test_quoted_data_comments_and_channels(self):
        self.assertEqual(c64_basic_media.tokenize('data GOTO,"PRINT:END":?pi'),
                         b'\x83 GOTO,"PRINT:END":\x99PI')
        self.assertEqual(c64_basic_media.tokenize('REM print 10'), b'\x8f PRINT 10')
        self.assertEqual(c64_basic_media.tokenize('INPUT#2,A$:PRINT#2,"GET"'), b'\x842,A$:\x982,"GET"')

    def test_bad_text_and_duplicate_names_fail(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / 'test.bas'
            for text in ('', '1 X\n1 Y', '64000 END', '10 ?"', '1 '+90*'Y', '10 ?€'):
                with self.subTest(text=text), self.assertRaises(ValueError):
                    path.write_text(text)
                    c64_basic_media.program(path)
            path.write_text('1 END')
            with self.assertRaisesRegex(ValueError, 'duplicate'):
                c64_basic_media.disk([path, path], 'DEMO')
            with self.assertRaises(ValueError):
                c64_basic_media.disk([path], 'OVERLONG VOLUME LABEL')

    def test_cli_will_not_overwrite_a_notebook(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / 'NOTES.d64'
            path.write_bytes(b'local notes')
            command = [sys.executable, str(ROOT / 'scripts/c64_basic_media.py'), str(path), str(LISTING)]
            self.assertNotEqual(subprocess.run(command, capture_output=True, timeout=30).returncode, 0)
            self.assertEqual(path.read_bytes(), b'local notes')
