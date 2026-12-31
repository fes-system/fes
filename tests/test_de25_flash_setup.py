"""The flash setup in the factory image, and its start script. No hardware."""
import gzip
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'image/de25-nano'))
import flash_setup  # noqa: E402
from test_kernel_modules import elf  # noqa: E402
from scripts import de25_flash_table as table  # noqa: E402

RELEASE = '6.12.11-fes-de25-owner'
BOOT_ID_FILE = Path('/proc/sys/kernel/random/boot_id')
BOOT_ID = BOOT_ID_FILE.read_text().strip() if BOOT_ID_FILE.exists() else ''
NO_TRIAL = f'{{"boot_id":"{BOOT_ID}","image_sha256":"{"a" * 64}","trial":false}}\n'
DESIGN = 'e' * 40
SAME_KERNEL = hashlib.sha256(b'build ID').hexdigest() + '  {notes}\n'


class Bundle(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        factory = bytes(table.SIZE)
        target = b'x' * table.BLOCK + factory[table.BLOCK:]
        self.manifest = table.make(factory, target, table.parse_order('0-0x1000'))
        self.blocks = b''.join(hashlib.sha256(image[:table.BLOCK]).digest() for image in (factory, target))
        for name, data in (('module', self.module()), ('manifest', json.dumps(self.manifest).encode()), ('target', target),
                           ('design', json.dumps({'fes_revision': DESIGN}).encode())):
            (self.root / name).write_bytes(data)
        self.kernel = {'release': RELEASE, 'kernel_notes_sha256': 'c' * 64, 'files': {'Image': {'sha256': 'a' * 64}}}

    def module(self, release=RELEASE, built_for='fes_kernel_notes=' + 'c' * 64 + '\0'):
        return elf('fes_flash_setup', kernel=release, extra=built_for) + self.blocks

    def pack(self, name='bundle'):
        return flash_setup.pack(*(self.root / n for n in ('module', 'manifest', 'target', 'design')), self.kernel, self.root / name)

    def test_install_and_verify(self):
        files = self.pack()
        bundle, image, program = self.root / 'bundle', self.root / 'image', self.root / 'program'
        program.write_bytes(b'program')
        sha256 = hashlib.sha256(b'program').hexdigest()
        self.assertEqual(files, flash_setup.load(bundle, self.kernel))
        self.assertEqual(flash_setup.verify(image, False, bundle, None), [])
        flash_setup.install(image, bundle, program)
        self.assertEqual(len(flash_setup.verify(image, True, bundle, sha256)), 6)
        with self.assertRaisesRegex(ValueError, 'unselected'):
            flash_setup.verify(image, False, bundle, None)
        with self.assertRaisesRegex(ValueError, 'differs'):
            flash_setup.verify(image, True, bundle, 'b' * 64)
        (image / flash_setup.SHARE / 'manifest.json').write_text('{}')
        with self.assertRaisesRegex(ValueError, 'differs'):
            flash_setup.verify(image, True, bundle, sha256)

    def test_names_the_commit_of_the_design(self):
        self.pack()
        path = self.root / 'bundle/bundle.json'
        record = json.loads(path.read_text())
        self.assertEqual(flash_setup.design_revision(record), DESIGN)
        # A bundle from before the commit was recorded has format 1 and no commit.
        old = {name: value for name, value in record.items() if name != 'design_fes_revision'}
        for name, changed, message in (
                ('none', old, 'names no source commit'), ('old', {**old, 'format': 1}, 'names no source commit'),
                ('short', {**record, 'design_fes_revision': DESIGN[:12]}, 'names no source commit'),
                ('null', {**record, 'design_fes_revision': None}, 'names no source commit'),
                ('old format', {**record, 'format': 1}, 'differs from its record')):
            path.write_text(json.dumps(changed))
            with self.subTest(name), self.assertRaisesRegex(ValueError, message):
                flash_setup.load(self.root / 'bundle', self.kernel)
        # The build record of uncommitted sources has base_revision instead.
        for name, design in (('uncommitted', {'base_revision': DESIGN}), ('unknown', {'fes_revision': None})):
            (self.root / 'design').write_text(json.dumps(design))
            with self.subTest(name), self.assertRaisesRegex(ValueError, 'names no source commit'):
                self.pack(name)
            self.assertFalse((self.root / name).exists())

    def test_refusals(self):
        self.pack()
        bundle = self.root / 'bundle'
        with self.assertRaisesRegex(ValueError, 'selected kernel'):
            flash_setup.load(bundle, {**self.kernel, 'files': {'Image': {'sha256': 'b' * 64}}})
        with self.assertRaisesRegex(ValueError, 'another build ID'):
            flash_setup.load(bundle, {**self.kernel, 'kernel_notes_sha256': 'd' * 64})
        (bundle / 'flash.bin.gz').write_bytes(gzip.compress(b'other'))
        with self.assertRaisesRegex(ValueError, 'differs from its record'):
            flash_setup.load(bundle, self.kernel)
        (bundle / 'flash.bin.gz').unlink()
        with self.assertRaisesRegex(ValueError, 'incomplete'):
            flash_setup.load(bundle, self.kernel)
        # The same version name doesn't make it the same kernel.
        other = 'fes_kernel_notes=' + 'd' * 64 + '\0'
        for name, module, message in (
                ('other-table', self.module()[:-64], 'lacks block 0'),
                ('other-release', self.module('6.1'), 'not for the selected kernel'),
                ('other-kernel', self.module(built_for=other), 'built against a kernel with another build ID'),
                ('no-kernel', self.module(built_for=''), 'built against a kernel with another build ID')):
            (self.root / 'module').write_bytes(module)
            with self.subTest(name), self.assertRaisesRegex(ValueError, message):
                self.pack(name)


class StartScript(unittest.TestCase):
    """The script must end for every program that does not say "hold"."""

    def start(self, program=None, module=True, seconds=1, wait=8, insmod='exit 0', record=SAME_KERNEL,
              ticket=NO_TRIAL):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            if module:
                (root / 'fes_flash_setup.ko').write_bytes(b'not a module')
            notes = root / 'notes'
            notes.write_bytes(b'build ID')
            if record is not None:
                (root / flash_setup.NOTES).write_text(record.format(notes=notes))
            if ticket is not None:
                (root / 'boot.json').write_text(ticket)
            for name, body in (('insmod', insmod), ('rmmod', 'exit 0')):  # the real ones need a board
                (root / name).write_text('#!/bin/sh\n' + body + '\n')
                (root / name).chmod(0o755)
            script = root / 'script'
            text = flash_setup.INIT.read_text()
            script.write_text(text.replace('/sbin/insmod', str(root / 'insmod')).replace('/sbin/rmmod', str(root / 'rmmod')))
            if program is not None:
                (root / 'setup-test-program').write_text('#!/bin/sh\nstatus=$4\n' + program)
                (root / 'setup-test-program').chmod(0o755)
            begin = time.monotonic()
            result = subprocess.run(['sh', script, 'start'], timeout=wait, stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env={
                **os.environ, 'FES_FLASH_SETUP_DATA': str(root), 'FES_FLASH_SETUP': str(root / 'setup-test-program'),
                'FES_FLASH_SETUP_STATUS': str(root / 'status'), 'FES_FLASH_SETUP_LOG': str(root / 'log'),
                'FES_FLASH_SETUP_TICKET': str(root / 'boot.json'), 'FES_FLASH_SETUP_SECONDS': str(seconds)})
            self.assertEqual(result.returncode, 0, result.stdout)
            return time.monotonic() - begin, result.stdout.decode()

    def test_goes_on(self):
        for name, program in (('no program', None), ('error', 'exit 1'), ('crash', 'kill -SEGV $$'),
                              ('go', 'echo go >$status'), ('crash after hold', 'echo hold >$status; sleep 1; kill -9 $$')):
            with self.subTest(name):
                self.assertLess(self.start(program)[0], 5)
        self.assertEqual(self.start('exit 1', module=False)[1], '')

    def test_hang(self):
        self.assertIn('no answer', self.start('exec sleep 5')[1])

    def test_holds(self):
        self.assertGreater(self.start('echo hold >$status; sleep 3; echo go >$status')[0], 2.5)

    def test_other_kernel(self):
        for name, record in (('another build ID', '0' * 64 + '  {notes}\n'), ('no build ID', '0' * 64 + '  {notes}-none\n'),
                             ('empty record', ''), ('no record', None)):
            with self.subTest(name):
                # The program would hold the start: the driver isn't even loaded.
                seconds, output = self.start('echo hold >$status; sleep 9', record=record)
                self.assertLess(seconds, 3)
                self.assertIn('running kernel is not the one of this image, going on', output)

    def test_trial(self):
        for name, ticket in (('trial', NO_TRIAL.replace('false', 'true')), ('of another start', NO_TRIAL.replace(BOOT_ID, '0' * 36)),
                             ('cut off', NO_TRIAL[:60]), ('empty', ''), ('missing', None)):
            with self.subTest(name):
                seconds, output = self.start('echo hold >$status; sleep 9', ticket=ticket, insmod='echo loaded; exit 0')
                self.assertLess(seconds, 3)
                self.assertIn('this start is a trial, or its record is missing: going on', output)
                self.assertNotIn('loaded', output)

    def test_no_driver(self):
        self.assertIn('no driver, going on', self.start(insmod='exit 1')[1])


if __name__ == '__main__':
    unittest.main()
