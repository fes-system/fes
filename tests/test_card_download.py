import gzip
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import unittest

from scripts import card_download as download

ROOT = Path(__file__).resolve().parents[1]
REVISION = 'a' * 40
FAT_START, FAT_SECTORS = 2048, 16384
IMAGE_SECTORS = FAT_START + FAT_SECTORS + 2048


@unittest.skipUnless(all(shutil.which(n) for n in ('mformat', 'mmd', 'mcopy', 'mdel', 'mdir')), 'mtools required')
class CardDownloadTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.image = self.root / 'card.img'
        self.output = self.root / 'out'
        self.write_image([(0x0B, FAT_START, FAT_SECTORS), (0x83, FAT_START + FAT_SECTORS, 1024)])
        self.fat = f'{self.image}@@{FAT_START * 512}'
        subprocess.run(['mformat', '-i', self.fat, '-T', str(FAT_SECTORS), '-h', '16', '-s', '32', '::'], check=True)
        for directory in ('fogcast', 'fogcast/ssh', 'FES', 'linux'):
            subprocess.run(['mmd', '-i', self.fat, '::/' + directory], check=True)
        self.put('linux/u-boot.txt', b'v=loglevel=4\n')

    def write_image(self, entries):
        mbr = bytearray(512)
        for index, (kind, start, count) in enumerate(entries):
            mbr[446 + index * 16 + 4] = kind
            struct.pack_into('<II', mbr, 446 + index * 16 + 8, start, count)
        mbr[510:] = b'\x55\xaa'
        with self.image.open('r+b' if self.image.exists() else 'w+b') as stream:
            stream.write(mbr)
            stream.truncate(IMAGE_SECTORS * 512)

    def put(self, path, content):
        source = self.root / 'source'
        source.write_bytes(content)
        subprocess.run(['mcopy', '-o', '-i', self.fat, source, '::/' + path], check=True)

    def pack(self, board='de25-nano', version='0.3.0'):
        return download.pack(self.image, board, version, REVISION, self.output, level=1)

    def refused(self, message, **arguments):
        with self.assertRaisesRegex(ValueError, message):
            self.pack(**arguments)
        self.assertFalse(self.output.exists())

    def test_packs_the_exact_image_with_its_checksums(self):
        release = self.pack()
        name = 'fes-de25-nano-0.3.0.img.gz'
        self.assertEqual({p.name for p in self.output.iterdir()}, {name, name + '.sha256', 'release.json', 'README.txt'})
        packed = (self.output / name).read_bytes()
        self.assertEqual(gzip.decompress(packed), self.image.read_bytes())
        self.assertEqual(json.loads((self.output / 'release.json').read_text()), release)
        self.assertEqual(release['download']['sha256'], hashlib.sha256(packed).hexdigest())
        self.assertEqual(release['image'], {'size': IMAGE_SECTORS * 512, 'sha256': download.digest(self.image)})
        self.assertEqual((self.output / (name + '.sha256')).read_text(),
                         f"{release['download']['sha256']}  {name}\n")
        self.assertEqual(release['boot_volume_sha256'],
                         {'linux/u-boot.txt': hashlib.sha256(b'v=loglevel=4\n').hexdigest()})
        readme = (self.output / 'README.txt').read_text()
        self.assertIn(name, readme)
        self.assertNotIn('{', readme)
        # The README must keep naming what the flash setup really shows.
        page = (ROOT / 'platform/internal/flashsetup/page.go').read_text()
        for words in ('Set up this board', 'Done and checked', 'HPS_LED'):
            self.assertIn(words, page)
            self.assertIn(words, readme)
        # A board that can't read its card shows no page, only a light that doesn't blink.
        for words in ('has not blinked at all five minutes', 'another SD card'):
            self.assertIn(words, readme)
        setup = (ROOT / 'platform/cmd/fes-flash-setup/main_linux.go').read_text()
        for name in ('fes-setup.local', 'FLASH-SETUP.TXT'):
            self.assertIn(name, setup)
            self.assertIn(name, readme)
        with self.assertRaisesRegex(ValueError, 'already exists'):
            self.pack()

    def test_refuses_files_that_belong_to_one_card(self):
        for path in ('fogcast/agent.toml', 'fogcast/launcher.json', 'fogcast/target-id',
                     'fogcast/dev-mode.json', 'fogcast/ssh/dropbear_ed25519_host_key',
                     'FES/AGENT.JSN', 'FES/AGENT.TOK', 'FES/BOOTSEED.BIN',
                     'FES/SSH.JSON', 'FES/SSH_HOST.KEY', 'FES/NET.JSON'):
            with self.subTest(path):
                self.put(path, b'x')
                self.refused('belongs to one card')
                subprocess.run(['mdel', '-i', self.fat, '::/' + path], check=True)
        self.pack()

    def test_refuses_a_stored_ethernet_address(self):
        self.put('linux/u-boot.txt', b'v=loglevel=4\nethaddr=02:46:43:00:00:01\n')
        self.refused('Ethernet address')

    def test_refuses_a_credential_left_in_free_space(self):
        for content in (b'listen_address = "0.0.0.0:8182"\ntoken = "' + b'k' * 32 + b'"\n',
                        b'{"token":"' + b'k' * 32 + b'"}',
                        b"token = '" + b'k' * 32 + b"'\n",
                        b'listen_address = "0.0.0.0:8182"\ntoken = "test-token"\n',
                        b"token = 'x'\nlisten_address = '0.0.0.0:8182'\n"):
            with self.subTest(content[:12]):
                self.put('note.txt', content)
                subprocess.run(['mdel', '-i', self.fat, '::/note.txt'], check=True)
                self.refused('contains a')

    def test_ignores_code_that_only_mentions_tokens(self):
        self.put('note.txt', b'listen_address = %q\ntoken = %q\nunrecognized token: "%s"\n')
        self.put('other.txt', b'token = "short"\n' + bytes(8192) + b'listen_address = "0.0.0.0:8182"\n')
        self.pack()

    def test_refuses_another_board_or_a_used_card(self):
        self.refused('not a new de10-nano card', board='de10-nano')
        self.write_image([(0x0B, FAT_START, FAT_SECTORS), (0x83, FAT_START + FAT_SECTORS, 1024),
                          (0x83, FAT_START + FAT_SECTORS + 1024, 1024)])
        self.refused('no data partition')

    def test_refuses_a_malformed_version(self):
        self.refused('malformed', version='../0.3.0')


if __name__ == '__main__':
    unittest.main()
