# SPDX-License-Identifier: GPL-3.0-only
"""FES AT ROM layout and optional live QEMU checks. Run with --qemu for the latter."""
import contextlib
import hashlib
import importlib
import json
from pathlib import Path
import secrets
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


class AssemblerTest(unittest.TestCase):
    def test_pinned_assembler_ignores_path(self):
        pinned = Path('/toolchain/nasm')
        with mock.patch.object(bios.shutil, 'which', return_value='/usr/bin/nasm'), \
                mock.patch('scripts.test_fes_i386_test386.nasm', return_value=pinned) as resolve:
            self.assertEqual(bios.assembler(download=True, pinned=True), pinned)
            resolve.assert_called_once_with(True, 4)
            self.assertEqual(bios.assembler(), '/usr/bin/nasm')

    def test_combined_rom_cli_requests_the_pinned_assembler(self):
        with mock.patch.object(sys, 'argv', ['build.py', '--rom', '--download']), \
                mock.patch.object(bios, 'simulation_rom', side_effect=ValueError('assembly intercepted')) as assemble:
            with self.assertRaisesRegex(ValueError, 'assembly intercepted'):
                bios.main()
            assemble.assert_called_once_with(download=True, pinned=True)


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
            for name in ('probe', 'policy', 'video_test'):
                disk = bios.probe_image(Path(work), name=name)
                self.assertEqual(disk.read_bytes()[510:512], b'\x55\xaa')
            bios.probe_image(Path(work), cpu_reset=True)

    def test_vga(self):
        with tempfile.TemporaryDirectory() as work:
            output = Path(work)
            vga = bios.vga_image(output).read_bytes()
            self.assertEqual(len(vga), 32768)
            self.assertEqual(vga[:3], bytes.fromhex('55 aa 40'))
            self.assertEqual(sum(vga) % 256, 0)
            image = bios.simulation_rom(output)
            self.assertEqual(vga, (output / 'fes-vga.bin').read_bytes())
            self.assertEqual(image.read_text(), firmware.rom_hex({
                'bios': output / 'fes-at.bin', 'vgabios': output / 'fes-vga.bin'}))
            for height in (8, 14, 16):
                font = bios.font(height)
                self.assertEqual(len(font), 256 * height)
                self.assertIn(font, vga)
                self.assertEqual(font[219*height:220*height], b'\xff' * height)
                self.assertEqual(font[196*height + height//2], 255)
                self.assertEqual(font[32*height:33*height], bytes(height))
            self.assertEqual(bios.font(16)[ord('D')*16+13:ord('D')*16+15], bytes(2))


    def test_vga286_has_its_own_locked_rom_without_changing_super_vga(self):
        import tomllib
        with tempfile.TemporaryDirectory() as work:
            output = Path(work)
            super_vga = bios.vga_image(output).read_bytes()
            vga286 = bios.vga_image(output, cpu286=True).read_bytes()
            self.assertEqual(len(vga286), 32768)
            self.assertEqual(vga286[:3], bytes.fromhex('55 aa 40'))
            self.assertEqual(sum(vga286) & 255, 0)
            self.assertIn(b'FES VGA/286 1.00', vga286)
            self.assertNotIn(b'VESA', vga286)
            lock286 = ROOT / 'cores/fes-pc286/firmware/fes_at286/vga.lock'
            self.assertEqual(hashlib.sha256(vga286).hexdigest(), lock286.read_text().strip())
            lock386 = tomllib.loads((bios.SOURCE / 'roms.lock').read_text())
            self.assertEqual(hashlib.sha256(super_vga).hexdigest(), lock386['vgabios'])
            self.assertEqual(vga286, bios.vga_image(output, cpu286=True).read_bytes())

    def test_vbe_pm_interface_table(self):
        import re, struct
        with tempfile.TemporaryDirectory() as work:
            output = Path(work)
            vga = bios.vga_image(output).read_bytes()
            lst = (output / 'fes-vga.lst').read_text().splitlines()
            want = {
                'pm_table',
                'pm_set_window',
                'pm_set_display_start',
                'pm_set_palette_data',
                'pm_ports',
                'pm_end',
            }
            labels = {}
            pending = []
            for line in lst:
                m_off = re.match(r'^\s*\d+\s+([0-9A-F]{8})\s+(?:<\d+>\s+)?(.*)$', line)
                if m_off:
                    off = int(m_off.group(1), 16)
                    for name in pending:
                        labels[name] = off
                    pending = []
                    m_lbl = re.match(r'^([a-zA-Z0-9_]+):', m_off.group(2).strip())
                    if m_lbl and m_lbl.group(1) in want:
                        labels[m_lbl.group(1)] = off
                else:
                    m_lbl = re.match(r'^\s*\d+\s+(?:<\d+>\s+)?([a-zA-Z0-9_]+):', line)
                    if m_lbl and m_lbl.group(1) in want:
                        pending.append(m_lbl.group(1))
            self.assertEqual(set(labels), want)
            table = labels['pm_table']
            size = labels['pm_end'] - table
            self.assertGreaterEqual(size, 8)
            self.assertLessEqual(size, 512)
            o_win, o_disp, o_pal, o_ports = struct.unpack_from('<4H', vga, table)
            self.assertEqual(o_win, labels['pm_set_window'] - table)
            self.assertEqual(o_disp, labels['pm_set_display_start'] - table)
            self.assertEqual(o_pal, labels['pm_set_palette_data'] - table)
            self.assertEqual(o_ports, labels['pm_ports'] - table)
            win = vga[labels['pm_set_window']:labels['pm_set_display_start']]
            self.assertEqual(win[-1], 0xC3)
            self.assertNotIn(0xC3, win[:-1])
            self.assertEqual(vga[labels['pm_end'] - 4:labels['pm_end']], b'\xff\xff\xff\xff')
            ports_bytes = vga[labels['pm_ports']:labels['pm_end']]
            self.assertEqual(
                struct.unpack(f'<{len(ports_bytes) // 2}H', ports_bytes),
                (0x01ce, 0x01cf, 0x01d0, 0x03c8, 0x03c9, 0x03da, 0xffff, 0xffff),
            )

    def test_keyboard_irq_chained_int09_contract(self):
        with tempfile.TemporaryDirectory() as work:
            output = Path(work)
            rom_path = bios.build(output)
            rom = rom_path.read_bytes()
            # keyboard_irq must test AUX_OBF (0x20) rather than requiring OBF=1 (and al, 0x21; cmp al, 1)
            # so chained INT 09h handlers that read port 0x60 first still populate INT 16h.
            src = (bios.SOURCE / 'keyboard.inc').read_text()
            irq_block = src.split('keyboard_irq:', 1)[1].split('clear_irq1:', 1)[0]
            self.assertIn('test al, 0x20', irq_block)
            self.assertNotIn('cmp al, 1', irq_block)
            self.assertIn('in al, 0x60', irq_block)
            # BIOS polling paths must clear any already-consumed pending IRQ1 before returning.
            self.assertIn('clear_irq1:', src)
            init_block = src.split('init_keyboard:', 1)[1].split('keyboard_irq:', 1)[0]
            self.assertIn('call clear_irq1', init_block)
            rate_block = src.split('.rate_done:', 1)[1].split('.exit:', 1)[0]
            self.assertIn('call clear_irq1', rate_block)
            finish_block = src.split('.finish:', 1)[1].split('.return:', 1)[0]
            self.assertIn('call clear_irq1', finish_block)
            # Confirm the assembled handler bytes (50 e4 64 a8 20 75) are present without depending on
            # the pinned NASM version's full-ROM SHA-256.
            self.assertIn(bytes.fromhex('50 e4 64 a8 20 75'), rom)
            self.assertNotIn(bytes.fromhex('50 e4 64 24 21 3c 01 75'), rom)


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
def machine(rom, disk=None, cpu='pentium', *, instruction_clock=False, ram_mib=16):
    with tempfile.TemporaryDirectory() as temp:
        work = Path(temp)
        command = bios.qemu_command(work, rom, disk, cpu, ram_mib=ram_mib)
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
            self.assertIn('VGA / VESA 2.0 2048K', post)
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

    def test_32mib_ram(self):
        with machine(self.rom, self.disk, ram_mib=32) as pc:
            post = pc.wait('to enter SETUP')
            self.assertIn('32768K', post)
            self.assertIn('31744K', post)
            pc.keys('ret')
            self.assertEqual(pc.guest_report(), 'AT BIOS PASS')

    def test_video(self):
        from scripts import pc386_wfw as screens
        disk = bios.probe_image(bios.BUILD, DOWNLOAD, name='video_test')
        with machine(self.rom, disk) as pc:
            pc.wait('to enter SETUP')
            pc.keys('ret')
            self.assertEqual(pc.guest_report(), 'VGA VBE PASS')
            pc.capture('vesa')
            frame = screens.parse_ppm((bios.BUILD / 'vesa.ppm').read_bytes())
            self.assertEqual((frame.width, frame.height), (800, 600))
            chart = {frame.pixel(x*22+11, y*100+50) for x in range(36) for y in range(6)}
            self.assertEqual(len(chart), 216)

    def test_scroll(self):
        from scripts import sim_fes_pc386 as sim
        args = SimpleNamespace(download=DOWNLOAD, jobs=4)
        with tempfile.TemporaryDirectory() as work, mock.patch.object(sim, 'OUTPUT', Path(work)):
            disk = sim.fixture_with(args, 'scroll', 'scroll_test.asm', 'SCROLLT.COM')
            with machine(self.rom, disk) as pc:
                pc.wait('C:\\>', 12)
                pc.keys(*'scrollt', 'ret')
                pc.wait('SCR DONE ok', 12)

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

    @unittest.skipUnless(LIVE and '--wfw' in sys.argv, 'add --wfw to exercise the private wfw-msdos drive')
    def test_wfw(self):
        """WfW 3.11 enhanced mode. QEMU writes only to a disposable overlay."""
        from scripts import build_pc386_game_drive as drives
        from scripts import pc386_wfw as screens
        from scripts.pc386_wfw_kit_acceptance import caption_target, cursor_tip

        def frame():
            path = pc.work / 'private.ppm'
            pc.command('screendump', filename=str(path))
            return screens.parse_ppm(path.read_bytes())

        def desktop(maximized=False):
            deadline = time.monotonic() + 20
            consecutive = 0
            reason = 'no 640x480 frame'
            while time.monotonic() < deadline:
                picture = frame()
                if (picture.width, picture.height) == (640, 480):
                    result = screens.program_manager(picture)
                    reason = result['reason']
                    if result['found'] and result['maximized'] == maximized:
                        consecutive += 1
                        if consecutive == 2:
                            return result
                    else:
                        consecutive = 0
                else:
                    consecutive = 0
                time.sleep(0.2)
            self.fail(f'Program Manager (maximized={maximized}) did not settle. Last result was {reason}')

        def move(dx, dy, count):
            for _ in range(count):
                pc.monitor(f'mouse_move {dx} {dy}')
                time.sleep(0.015)
            time.sleep(0.2)

        def mouse():
            target = caption_target(desktop())
            move(-20, -20, 40)
            parked = frame()
            move(2, 2, 40)
            moved = frame()
            tip = cursor_tip(parked, moved, (0, 0))
            self.assertTrue(tip and min(tip) > 0, 'PS/2 pointer did not move')
            for axis in (0, 1):
                count = round(40 * (target[axis] - tip[axis]) / tip[axis])
                step = 2 if count > 0 else -2
                move(step if not axis else 0, step if axis else 0, abs(count))
            for button in (1, 0, 1, 0):
                pc.monitor(f'mouse_button {button}')
                time.sleep(0.065)
            desktop(maximized=True)
            pc.keys('alt-spc', 'r')
            desktop()

        def enter(text):
            names = {' ': 'spc', '.': 'dot', ':': 'shift-semicolon', '\\': 'backslash', '>': 'shift-dot'}
            pc.keys(*(names.get(char, char) for char in text), 'ret')

        def run(text):
            pc.keys('alt-f')
            time.sleep(0.5)
            pc.keys('r')
            time.sleep(1)
            enter(text)

        disk, record = drives.resolve('wfw-msdos')
        for cpu in ('486', 'pentium'):
            with self.subTest(cpu=cpu), machine(self.rom, disk, cpu) as pc:
                pc.wait('to enter SETUP')
                pc.keys('ret')
                pc.wait('C:\\>', 15)
                enter('win')
                # QEMU advances the sector register after the last word.
                # Detect just that WDCTRL failure. Do not dismiss arbitrary
                # errors or feed a key to the FES machine simulation.
                deadline = time.monotonic() + 12
                while time.monotonic() < deadline:
                    cells = pc.cells()[::2]
                    if b'WDCTRL' in cells and b'phase 07, 02' in cells:
                        time.sleep(0.8)
                        pc.keys('ret')
                        break
                    time.sleep(0.1)
                mouse()
                nonce = secrets.token_hex(5)
                run('dosprmpt.pif')
                pc.wait('>', 15)
                self.assertEqual(frame().height, 400)
                enter(f'echo dos{nonce}>c:\\wfwdos.txt')
                pc.wait(nonce)
                enter('exit')
                desktop()
                run('notepad c:\\wfwnote.txt')
                time.sleep(3)
                pc.keys('ret')                       # create the new file
                time.sleep(1)
                enter('note' + nonce)
                pc.keys('alt-f', 's')
                time.sleep(1)
                pc.keys('alt-f', 'x')
                desktop()
                pc.keys('alt-f', 'x')
                time.sleep(1)
                pc.keys('ret')
                time.sleep(2)
                pc.wait('C:\\>', 15)
                self.assertEqual(frame().height, 400)
                for label in ('note', 'dos'):
                    enter(f'type c:\\wfw{label}.txt')
                    pc.wait(label + nonce)
        self.assertEqual(hashlib.sha256(disk.read_bytes()).hexdigest(), record['sha256'])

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
