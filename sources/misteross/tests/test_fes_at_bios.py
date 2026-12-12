# SPDX-License-Identifier: GPL-3.0-only
"""FES AT ROM layout and optional live QEMU checks. Run with --qemu for the latter."""
import contextlib
import importlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from types import SimpleNamespace
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
bios = importlib.import_module('cores.fes-pc386.firmware.fes_at.build')
from scripts import build_pc386_firmware as firmware
from scripts import build_pc386_freedos_image as freedos

LIVE = __name__ == '__main__' and '--qemu' in sys.argv
DOWNLOAD = LIVE and '--download' in sys.argv


class RomTest(unittest.TestCase):
    def setUp(self):
        try:
            bios.assembler(DOWNLOAD)
        except ValueError as exc:
            if LIVE:
                raise
            self.skipTest(str(exc))

    def test_build(self):
        with tempfile.TemporaryDirectory() as work:
            rom = bios.build(Path(work)).read_bytes()
            self.assertEqual(len(rom), 65536)
            self.assertEqual(sum(rom) % 256, 0)
            self.assertEqual(rom[-16:-11], bytes.fromhex('ea 5b e0 00 f0'))
            self.assertEqual(rom[-2], 0xfc)
            self.assertRegex(rom[-11:-3], rb'^\d\d/\d\d/\d\d$')
            self.assertEqual(rom, bios.build(Path(work)).read_bytes())
            for name in ('probe', 'policy'):
                disk = bios.probe_image(Path(work), name=name)
                self.assertEqual(disk.read_bytes()[510:512], b'\x55\xaa')
            bios.probe_image(Path(work), cpu_reset=True)

    def test_wrong_vga_refused(self):
        with tempfile.TemporaryDirectory() as work, mock.patch.object(firmware, 'BUILD', Path(work)):
            (Path(work) / firmware.read_lock()['images']['vgabios']['file']).write_bytes(bytes(32768))
            with self.assertRaisesRegex(ValueError, 'does not match firmware.lock'):
                bios.simulation_rom(Path(work))
            self.assertFalse((Path(work) / 'fes-at.hex').exists())


class Machine:
    """QEMU's ISA machine, no APIC, fixed RTC, and the same C0000h bytes as the RTL."""
    def __init__(self, process, work):
        self.process, self.work = process, work
        self.command('qmp_capabilities')

    def command(self, operation, **args):
        request = {'execute': operation, 'arguments': args}
        self.process.stdin.write(json.dumps(request) + '\n')
        self.process.stdin.flush()
        for line in self.process.stdout:
            response = json.loads(line)
            if 'return' in response:
                return response['return']
            if 'error' in response:
                raise RuntimeError(response)
        raise RuntimeError('QEMU stopped')

    def keys(self, *names):
        for name in names:
            self.monitor(f'sendkey {name} 25')
            time.sleep(0.08)

    def monitor(self, command):
        error = self.command('human-monitor-command', **{'command-line': command})
        if error:
            raise RuntimeError(error)

    def cells(self):
        path = self.work / 'vram'
        self.command('pmemsave', val=0xb8000, size=4000, filename=str(path))
        return path.read_bytes()

    def wait(self, needle, timeout=6):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            screen = self.cells()[::2].decode('cp437')
            if needle in screen:
                return screen
            time.sleep(0.03)
        raise AssertionError(f'No {needle!r} in display:\n' +
                             '\n'.join(screen[n:n+80] for n in range(0, 2000, 80)))

    def capture(self, name):
        self.command('screendump', filename=str(bios.BUILD / (name + '.ppm')))

    def guest_report(self, line=0):
        for _ in range(150):
            output = (self.work / 'guest.log').read_text()
            if output.count('\n') > line:
                return output.splitlines()[line]
            time.sleep(0.03)
        raise AssertionError(f'No guest report {line} in {output!r}')


@contextlib.contextmanager
def machine(rom, disk=None, cpu='pentium', *, instruction_clock=False):
    with tempfile.TemporaryDirectory() as temp:
        work = Path(temp)
        command = bios.qemu_command(work, rom, disk, cpu)
        command += ['-display', 'none', '-rtc', 'base=1995-08-24T09:30:00',
                    '-qmp', 'stdio', '-debugcon', f'file:{work}/guest.log']
        if instruction_clock:
            # Keep host scheduling delays out of the PIT measurements.
            command += ['-icount', 'shift=6,sleep=off']
        with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as process:
            try:
                pc = Machine(process, work)
                yield pc
                pc.command('quit')
                process.wait(timeout=5)
            finally:
                if process.poll() is None:
                    process.terminate()
                    process.wait(timeout=5)


@unittest.skipUnless(LIVE, 'run this file with --qemu for the live firmware checks')
class BootTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        bios.simulation_rom(download=DOWNLOAD)
        cls.rom = bios.BUILD / 'fes-at.bin'
        cls.disk = bios.probe_image(bios.BUILD, DOWNLOAD)

    def test_setup_and_disk(self):
        with machine(self.rom, self.disk) as pc:
            post = pc.wait('to enter SETUP')
            self.assertIn('Pentium', post)
            self.assertIn('16384K', post)
            self.assertIn('08/24/1995', post)
            pc.capture('post')
            pc.keys('delete')
            pc.wait('CMOS SETUP UTILITY')
            pc.keys('down', 'ret')
            pc.wait('[Off]')
            self.assertEqual(pc.cells()[2*(11*80+4)+1], 0x70)
            pc.capture('setup')
            pc.keys('f10')
            pc.wait('Save to CMOS')
            pc.keys('y')
            self.assertEqual(pc.guest_report(), 'AT BIOS PASS')
            pc.command('system_reset')
            pc.wait('to enter SETUP')
            pc.keys('f2')
            pc.wait('[Off]')
            pc.keys('f6')
            pc.wait('[On]')
            pc.keys('esc')
            pc.wait('Discard changes')
            pc.keys('y')
            self.assertEqual(pc.guest_report(1), 'AT BIOS PASS')
            pc.command('system_reset')
            pc.wait('to enter SETUP')
            pc.keys('f2')
            pc.wait('[Off]')

    def test_setup_disk_policy(self):
        disk = bios.probe_image(bios.BUILD, DOWNLOAD, name='policy')
        with machine(self.rom, disk) as pc:
            pc.wait('to enter SETUP')
            pc.keys('delete')
            pc.wait('CMOS SETUP UTILITY')
            pc.keys('ret', 'down', 'down', 'ret', 'down', 'ret')
            pc.wait('[Blocked]')
            pc.keys('f10', 'y')
            self.assertEqual(pc.guest_report(), 'CHS and EDD blocked')
            pc.command('system_reset')
            pc.wait('Base RAM Sample : Passed')
            pc.keys('f2')
            pc.wait('[Blocked]')
            pc.keys('up', 'left', 'up', 'right', 'up', 'pgup')
            pc.wait('[Fast]')
            pc.wait('[3 sec]')
            pc.keys('f10', 'y')
            self.assertEqual(pc.guest_report(1), 'CHS blocked, EDD absent')

    def test_no_disk_and_unsigned_mbr(self):
        with tempfile.TemporaryDirectory() as work:
            blank = Path(work) / 'blank.img'
            blank.write_bytes(bytes(4 << 20))
            for disk, identity in ((None, 'None'), (blank, 'QEMU HARDDISK')):
                with self.subTest(disk=disk), machine(self.rom, disk, '486') as pc:
                    screen = pc.wait('to enter SETUP')
                    self.assertIn('486', screen)
                    pc.keys('ret')
                    self.assertIn(identity, pc.wait('Disk boot failure'))
                    pc.keys('delete')
                    pc.wait('CMOS SETUP UTILITY')

    def test_freedos(self):
        with machine(self.rom, freedos.image(DOWNLOAD), '486') as pc:
            pc.wait('C:\\>', 12)
            pc.keys('v', 'e', 'r', 'ret')
            pc.wait('C:\\>ver')
            pc.keys('m', 'd', 'spc', 'a', 't', 'ret', 'c', 'd', 'spc', 'a', 't', 'ret')
            pc.wait('C:\\AT>')
            pc.capture('freedos')

    def test_dos_keyboard_and_mouse(self):
        from scripts import sim_fes_pc386 as sim
        args = SimpleNamespace(download=DOWNLOAD, jobs=4)
        with tempfile.TemporaryDirectory() as work, mock.patch.object(sim, 'OUTPUT', Path(work)):
            disk = sim.fixture_with(args, 'input', 'input_test.asm', 'INPUT.COM')
            disk = sim.fixture_with(args, 'c2xx', 'c2xx_test.asm', 'C2XX.COM', disk)
            with machine(self.rom, disk) as pc:
                pc.wait('C:\\>', 12)
                pc.keys('i', 'n', 'p', 'u', 't', 'ret')
                pc.wait('MOUSE READY')
                pc.monitor('mouse_move 12 -5')
                pc.keys('up', 'f1', 'delete', 'shift-a', 'q')
                screen = pc.wait('KEYS 48E0 3B00 53E0 1E41')
                self.assertIn('MOUSE X=+12 Y=+5', screen)
                pc.keys(*'c2xx', 'ret', *'abcdefghijklmnopq')
                pc.wait('C2 DONE ok')

    def test_dos_timing(self):
        from scripts import sim_fes_pc386 as sim
        args = SimpleNamespace(download=DOWNLOAD, jobs=4)
        with tempfile.TemporaryDirectory() as work, mock.patch.object(sim, 'OUTPUT', Path(work)):
            disk = sim.fixture_with(args, 'wait', 'wait_test.asm', 'WAIT.COM')
            disk = sim.fixture_with(args, 'speaker', 'speaker_test.asm', 'SPEAKER.COM', disk)
            with machine(self.rom, disk, instruction_clock=True) as pc:
                pc.wait('to enter SETUP', 12)
                pc.keys('ret')
                pc.wait('C:\\>', 30)
                pc.keys(*'wait', 'ret')
                pc.wait('WAIT DONE ok', 12)
                pc.keys(*'speaker', 'ret')
                pc.wait('SPK DONE ok')


if __name__ == '__main__':
    unittest.main(argv=[sys.argv[0]], verbosity=2)
