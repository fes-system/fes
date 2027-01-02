"""BIOS profile inputs fail closed before compiling or running the machine."""
import hashlib
import json
import shutil
import subprocess
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))
import pcxt_bios as bios
import build_pcxt_bios


class BiosInputsTest(unittest.TestCase):
    def test_top_aligned_rom_and_unpopulated_window(self):
        for size in (8192, 16384, 32768, 65536):
            rom = bytes(i & 255 for i in range(size))
            window = bios.firmware_window(rom)
            self.assertEqual(len(window), 65536)
            self.assertEqual(window[-size:], rom)
            self.assertEqual(window[:65536-size], b'\xff'*(65536-size))
        for size in (0, 8191, 8193, 65537):
            with self.assertRaises(ValueError):
                bios.firmware_window(bytes(size))

    @unittest.skipUnless(all(shutil.which(x) for x in ('as', 'ld', 'nm')), 'binutils required')
    def test_fes_xt_rom_layout_checksum_lock_and_source(self):
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            rom1, proof1 = build_pcxt_bios.build(first)
            rom2, proof2 = build_pcxt_bios.build(second)
            image = rom1.read_bytes()
            self.assertEqual(image, rom2.read_bytes())
            self.assertEqual(proof1, proof2)
            self.assertEqual(proof1['license'], 'GPL-3.0-only')
            self.assertEqual(len(image), 8192)
            self.assertEqual(image[-16:-11], bytes.fromhex('ea000000fe'))
            self.assertEqual(image[-2], 0xfe)
            self.assertEqual(sum(image) & 255, 0)
            self.assertIn(b'FES XT BIOS 1.00', image)
            self.assertEqual(proof1['sha256'], build_pcxt_bios.LOCK.read_text().strip())
            self.assertEqual(proof1['symbols']['reset'], 0xfe000)
            self.assertTrue(all(0xfe000 <= value < 0xffff0 for value in proof1['symbols'].values()))
            with patch.object(build_pcxt_bios, 'LOCK', Path(first) / 'wrong.lock'):
                build_pcxt_bios.LOCK.write_text('0' * 64 + '\n')
                with self.assertRaisesRegex(ValueError, 'differs from rom.lock'):
                    build_pcxt_bios.build(first)

    def test_the_tracked_upload_image_is_the_builders(self):
        # Kit software ships the tracked file; the catalog's copy comes from the builder.
        tracked = ROOT / 'cores/fes-pcxt/firmware/fes-xt-bios.rom'
        with tempfile.TemporaryDirectory() as temp:
            image = Path(temp) / 'image.bin'
            subprocess.run([sys.executable, str(ROOT / 'scripts/pcxt_bios.py'), '--image', str(image)], check=True)
            self.assertEqual(image.read_bytes(), tracked.read_bytes(),
                             'run scripts/pcxt_bios.py --image cores/fes-pcxt/firmware/fes-xt-bios.rom')

    def test_explicit_rom_font_and_mutated_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            rom = bytes(i & 255 for i in range(8192))
            path = work / 'rom.bin'
            path.write_bytes(rom)
            spec = {'bios': {'filename': path.name, 'size': len(rom),
                             'sha256': hashlib.sha256(rom).hexdigest()}}
            lock = work / 'bios.lock'
            lock.write_text(json.dumps(spec))
            with patch.object(bios, 'LOCK', lock):
                bios.fixture_inputs(work, path)
                restored = bytes.fromhex((work / 'font.hex').read_text())
                self.assertEqual(restored, bios.sim.cga_font())
                font = work / 'external-font.bin'
                font.write_bytes(bytes([0x42])*4096)
                bios.fixture_inputs(work, path, font)
                self.assertEqual(bytes.fromhex((work / 'font.hex').read_text()), font.read_bytes())
                font.write_bytes(bytes(4095))
                with self.assertRaisesRegex(ValueError, 'Font'):
                    bios.fixture_inputs(work, path, font)
                path.write_bytes(bytes(8192))
                with self.assertRaisesRegex(ValueError, 'differs'):
                    bios.fixture_inputs(work, path)
                path.unlink()
                with patch.object(bios.urllib.request, 'urlopen') as network:
                    with self.assertRaisesRegex(ValueError, 'missing'):
                        bios.fixture_inputs(work)
                    network.assert_not_called()


class BiosFrameTest(unittest.TestCase):
    def test_text_and_font_must_reach_video_output(self):
        cells = bytearray(80 * 25 * 2)
        font = bytearray(4096)
        label = b'GLaBIOS'
        for n, char in enumerate(label):
            cells[2 * (80 + n)] = char
            cells[2 * (80 + n) + 1] = 0x0f
            for y in range(8):
                font[char * 16 + y] = (0x81 >> (y % 4)) | (0x81 << (y % 4)) & 255
        frame = bytearray(1280 * 720 * 3)
        for y in range(720):
            sy = y * 200 // 720
            row, gy = divmod(sy, 8)
            if row != 1:
                continue
            for x in range(160, 160 + 84):
                sx = (x - 160) * 640 // 960
                col, gx = divmod(sx, 8)
                if col >= len(label):
                    continue
                if font[label[col] * 16 + gy] & (0x80 >> gx):
                    at = (y * 1280 + x) * 3
                    frame[at:at+3] = b'\xff\xff\xff'
        proof = bios.verify_post_frame(bytes(frame), bytes(cells), bytes(font))
        self.assertGreaterEqual(proof['score'], 0.9)
        # A volume label and a directory entry may contain the same text;
        # the caller must choose the actual listing row explicitly.
        duplicate = bytearray(cells)
        for n, char in enumerate(label):
            duplicate[2 * (160 + n)] = char
            duplicate[2 * (160 + n) + 1] = 0x0f
        with self.assertRaisesRegex(ValueError, 'exactly one line'):
            bios.verify_post_frame(bytes(frame), bytes(duplicate), bytes(font))
        selected = bios.verify_post_frame(bytes(frame), bytes(duplicate), bytes(font), label, 1)
        self.assertGreaterEqual(selected['score'], 0.9)
        for blank in (bytes(len(frame)), bytes([255]) * len(frame)):
            with self.assertRaisesRegex(ValueError, 'does not render'):
                bios.verify_post_frame(blank, bytes(cells), bytes(font))
        with self.assertRaisesRegex(ValueError, 'font lacks'):
            bios.verify_post_frame(bytes(frame), bytes(cells), bytes(4096))
