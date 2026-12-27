# SPDX-License-Identifier: GPL-3.0-or-later
"""Fast build and ABI checks. Exercise the actual machines with sim-fes-c64-openrom."""
from importlib.util import find_spec
from pathlib import Path
import struct
import sys
import unittest
from unittest.mock import patch

# Keep scripts/test_*.py off the discovery path for other suites.
with patch.object(sys, 'path', [str(Path(__file__).resolve().parents[1] / 'scripts'), *sys.path]):
    import build_c64_openrom as rom
    import sim_c64_openrom as sim
    import c64_tape
    from c64_gcr import encode, offset, sector_count


class Matrix(bytearray):
    def __getitem__(self, address):
        if address != 0xdc01:
            return super().__getitem__(address)
        chord = self.before if self.sample < self.edge else self.after
        self.sample += 1
        rows = 0xff
        for index in chord:
            if not self[0xdc00] & (1 << (index // 8)):
                rows &= ~(1 << (index % 8))
        return rows


class OpenC64Tests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.parts, cls.cpu, cls.drive = rom.build()

    def test_exact_package_windows_and_reproducibility(self):
        self.assertEqual([(k, len(v)) for k, v in self.parts.items()],
                         [('basic', 8192), ('kernal', 8192), ('chargen', 4096), ('drive', 16384)])
        self.assertEqual(self.parts, rom.build()[0])
        self.assertEqual(struct.unpack_from('<HH', self.parts['basic']),
                         (self.cpu['basic_cold'], self.cpu['basic_warm']))
        self.assertEqual(struct.unpack('<HHH', self.parts['kernal'][-6:]),
                         tuple(self.cpu[name] for name in ('nmi', 'reset', 'irq')))
        self.assertEqual(struct.unpack_from('<H', self.parts['drive'], -4),
                         (self.drive['drive_reset'],))
        for label, address in dict(reset=0xfce2, irq=0xff48, nmi=0xfe43, irq_default=0xea31,
                                   irq_done=0xea81, screen_position=0xe510, clear=0xe544,
                                   color_address=0xea24,
                                   plain=0xeb81, shifted=0xebc2, logo=0xec03, control_keys=0xec78).items():
            self.assertEqual(self.cpu[label], address, label)

    def test_public_jump_table_and_ram_vectors(self):
        kernal = self.parts['kernal']
        calls = ('cint ioinit ramtas restor vector setmsg listen_sa talk_sa memtop membot '
                 'scnkey settmo acptr ciout untalk unlisten listen talk readst setlfs setnam '
                 'open_file close_file chkin chkout clrchn chrin chrout load_file save_file '
                 'settim rdtim stop getin clall udtim screensize plot iobase').split()
        indirect = ('open_file close_file chkin chkout clrchn chrin chrout '
                    'stop getin clall brk_default load_file save_file').split()
        for index, name in enumerate(calls):
            pc = 0xff81 + 3 * index
            op, address = struct.unpack_from('<BH', kernal, pc - 0xe000)
            if name in indirect:
                vector = indirect.index(name)
                self.assertEqual((op, address), (0x6c, 0x031a + 2 * vector), name)
                pos = self.cpu['default_vectors'] - 0xe000 + 6 + 2 * vector
                address = struct.unpack_from('<H', kernal, pos)[0]
            else:
                self.assertEqual(op, 0x4c, name)
            self.assertEqual(address, self.cpu[name], name)

    def test_basic_v2_tokens(self):
        text = self.parts['basic']
        words, start = [], self.cpu['RESLST'] - 0xa000
        buf = ''
        for byte in text[start:]:
            if byte == 0:
                break
            buf += chr(byte & 127)
            if byte & 128:
                words.append(buf)
                buf = ''
        self.assertEqual(words, (
            'END FOR NEXT DATA INPUT# INPUT DIM READ LET GOTO RUN IF RESTORE GOSUB RETURN '
            'REM STOP ON WAIT LOAD SAVE VERIFY DEF POKE PRINT# PRINT CONT LIST CLR CMD SYS '
            'OPEN CLOSE GET NEW TAB( TO FN SPC( THEN NOT STEP + - * / ^ AND OR > = < SGN '
            'INT ABS USR FRE POS SQR RND LOG EXP COS SIN TAN ATN PEEK LEN STR$ VAL ASC '
            'CHR$ LEFT$ RIGHT$ MID$ GO').split())

    def test_font_banks(self):
        chars = self.parts['chargen']
        for base in (0, 2048):
            bank = chars[base:base+2048]
            self.assertEqual(bank[1024:], bytes(x ^ 255 for x in bank[:1024]))
            blanks = [i for i in range(128) if not any(bank[i*8:i*8+8])]
            self.assertEqual(blanks, [32, 96])
            self.assertEqual(len({bank[p:p+8] for p in range(0, 1024, 8)}), 127)
        for i in range(1, 27):
            upper = chars[i*8:i*8+8]
            start = 2048 + i*8
            self.assertNotEqual(upper, chars[start:start+8])
            self.assertEqual(upper, chars[start+512:start+520])

    def keyboard_memory(self):
        base = Matrix(65536)
        base[0xe000:] = self.parts['kernal']
        struct.pack_into('<H', base, 0x028f, self.cpu['translate'])
        base[0x0289], base[0xc5] = 10, 64
        return base

    def run_until(self, cpu, pc):
        for _ in range(5000):
            if cpu.pc == pc:
                return
            cpu.step()
        self.fail(f'expected ${pc:04x}, stopped at ${cpu.pc:04x}')

    @unittest.skipUnless(find_spec('py65'), 'install py65 to exercise the screen pointer calls')
    def test_plot_and_cc65_color_address(self):
        from py65.devices.mpu6502 import MPU

        memory = bytearray(65536)
        memory[0xe000:] = self.parts['kernal']
        cpu = MPU(memory=memory)
        for page in (0x04, 0x40, 0x9c, 0xc8):
            memory[0x288] = page
            for row in range(25):
                cpu.x, cpu.y = row, 23
                cpu.p &= ~cpu.CARRY
                screen = struct.pack('<H', (page << 8) + row * 40)
                color = struct.pack('<H', 0xd800 + row * 40)
                for address in (0xfff0, 0xea24):
                    memory[0xf3:0xf5] = b'\x00\x00'
                    cpu.pc = address
                    cpu.stPushWord(0xc000 - 1)
                    self.run_until(cpu, 0xc000)
                    self.assertEqual((cpu.x, cpu.y, cpu.sp), (row, 23, 255))
                    self.assertEqual(memory[0xd1:0xd3], screen)
                    self.assertEqual(memory[0xf3:0xf5], color)

    @unittest.skipUnless(find_spec('py65'), 'install py65 to time the RUN/STOP shortcut')
    def test_shortcut_arrives_after_clock_sample(self):
        from py65.devices.mpu6502 import MPU

        memory = self.keyboard_memory()
        memory[0xcc] = 1  # cursor disabled
        # The clock sees STOP up. SCNKEY sees the full chord in the same IRQ.
        memory.sample, memory.edge = 0, 1
        memory.before, memory.after = (), (15, 63)
        cpu = MPU(memory=memory, pc=self.cpu['irq_service'])
        cpu.p |= cpu.INTERRUPT
        self.run_until(cpu, self.cpu['irq_ack'])
        self.assertEqual((memory[0x91], memory[0xc6], memory[0x277]), (255, 1, 131))

        cpu.p &= ~cpu.INTERRUPT
        cpu.pc = self.cpu['dequeue']
        cpu.stPushWord(0xc000 - 1)
        self.run_until(cpu, 0xc000)
        self.assertEqual(cpu.a, 131)
        cpu.pc = self.cpu['queue_run']
        for held in ((15, 63), (63,)):
            memory.after = held
            for _ in range(250):
                self.assertNotEqual(cpu.pc, self.cpu['accept'])
                cpu.step()
            self.assertEqual(memory[0xc6], 0)
        memory.after = ()
        self.run_until(cpu, self.cpu['accept'])
        self.assertEqual((memory[0x91], memory[0xdc00], cpu.sp), (255, 0, 255))
        self.assertFalse(cpu.p & cpu.INTERRUPT)
        self.assertEqual((memory[0xc6], memory[0x277:0x27b]), (4, b'RUN\r'))

        # A separate STOP press can interrupt the transfer.
        memory.after = (63,)
        cpu.pc = self.cpu['irq_service']
        cpu.p |= cpu.INTERRUPT
        self.run_until(cpu, self.cpu['irq_ack'])
        self.assertEqual(memory[0x91] & 0x80, 0)

    @unittest.skipUnless(find_spec('py65'), 'install py65 to exercise SCNKEY at every sample')
    def test_key_chords_across_matrix_reads(self):
        from py65.devices.mpu6502 import MPU

        def scan(memory, before, after, edge, interrupts):
            memory.before, memory.after = before, after
            memory.sample, memory.edge = 0, edge
            cpu = MPU(memory=memory, pc=0xff9f)
            if interrupts:
                cpu.p &= ~cpu.INTERRUPT
            else:
                cpu.p |= cpu.INTERRUPT
            cpu.stPushWord(0xc000 - 1)
            self.run_until(cpu, 0xc000)
            self.assertEqual((cpu.sp, memory[0xdc00]), (255, 0))
            self.assertEqual(bool(cpu.p & cpu.INTERRUPT), not interrupts)

        base = self.keyboard_memory()
        # Both shifts, STOP, quotes, CTRL and logo colours, A, cursor keys,
        # insert and a shifted digit. One idle check and two passes of 8.
        chords = [((15, 55), 63), ((52, 55), 63), ((15, 63), 131), ((15, 59), 34),
                  ((58, 56), 144), ((61, 56), 129), ((10,), 65), ((15, 2), 157),
                  ((15, 7), 145), ((15, 0), 148), ((15, 8), 35)]
        for chord, code in chords:
            for edge in range(18):
                for release in (False, True):
                    for interrupts in (False, True):
                        with self.subTest(keys=chord, edge=edge, release=release, irq=interrupts):
                            memory = Matrix(base)
                            scan(memory, (), chord, 0 if release else edge, interrupts)
                            scan(memory, chord, (), edge if release else 17, interrupts)
                            scan(memory, (), (), 0, interrupts)
                            self.assertEqual(memory[0x0277:0x0277+memory[0xc6]], bytes([code]))
                            self.assertEqual((memory[0xc5], memory[0x028d]), (64, 0))

    @unittest.skipUnless(find_spec('py65'), 'install py65 to exercise the sector writer')
    def test_gcr_write_buffer(self):
        from py65.devices.mpu6502 import MPU

        memory = bytearray(65536)
        memory[0xc000:] = self.parts['drive']
        cpu = MPU(memory=memory)
        for data in (bytes(range(256)), bytes([0xa9]) * 255 + b'\x11'):
            memory[0x500:0x600] = data
            struct.pack_into('<H', memory, self.drive['write_ptr'], 0x500)
            cpu.pc = self.drive['encode']
            cpu.stPushWord(0xc000 - 1)
            for _ in range(60000):
                if cpu.pc == 0xc000:
                    break
                cpu.step()
            self.assertEqual((cpu.pc, cpu.sp), (0xc000, 255))
            check = 0
            for value in data:
                check ^= value
            self.assertEqual(memory[0x300:0x445], encode(b'\x07' + data + bytes([check, 0, 0])))
            self.assertEqual(memory[0x500:0x600], data)

    def test_empty_disk_and_tape_frames(self):
        disk = sim.disk(blank=True)
        self.assertEqual(len(disk), 174848)
        directory = offset(18, 1)
        self.assertEqual(disk[directory:directory+256], b'\0\xff' + bytes(254))
        for track in range(1, 36):
            pos = offset(18, 0) + 4 * track
            free = (1 << sector_count(track)) - 1
            if track == 18:
                free &= ~3
            self.assertEqual(int.from_bytes(disk[pos+1:pos+4], 'little'), free)
            self.assertEqual(disk[pos], bin(free).count('1'))
        tape = c64_tape.tape(sim.program(), b'START')
        self.assertEqual(tape[:16], b'C64-TAPE-RAW\1\0\0\0')
        self.assertEqual(len(tape) - 20, int.from_bytes(tape[16:20], 'little'))
        self.assertEqual(tape[20:40], bytes([45] * 20))
        self.assertEqual(tape[20 + 106*256:40 + 106*256],
                         bytes([86, 65, 65, 45, 45, 65, 45, 65, 65, 45,
                                45, 65, 45, 65, 45, 65, 65, 45, 45, 65]))  # $89
        for prg, name in ((b'\1\x08', b'N'), (b'\xff\xffX', b'N'), (sim.program(), b'N' * 17)):
            with self.assertRaises(ValueError):
                c64_tape.tape(prg, name)

    def test_synthetic_media_visits_every_zone_and_reaches_the_last_routine(self):
        d64 = sim.disk()
        self.assertEqual(len(d64), 174848)
        directory = offset(18, 1)
        self.assertEqual(d64[directory+2], 0x82)
        track, sector = d64[directory+3:directory+5]
        loaded = bytearray()
        for expected in ((1, 20), (25, 17), (35, 16)):
            self.assertEqual((track, sector), expected)
            block = offset(track, sector)
            track, sector = d64[block:block+2]
            loaded.extend(d64[block+2:block+(256 if track else sector+1)])
        self.assertEqual(track, 0)
        self.assertEqual(loaded, sim.program())
        self.assertEqual(loaded[:2], b'\x01\x08')
        self.assertEqual(loaded[2+0x0a00-0x0801:], b'\xa9\xd1\x8d\x00\xc0\x60')


if __name__ == '__main__':
    unittest.main()
