# SPDX-License-Identifier: GPL-3.0-or-later
"""Fast build and ABI checks. Exercise the actual machines with sim-fes-c64-openrom."""
from pathlib import Path
import struct
import sys
import unittest
from unittest.mock import patch

# Keep scripts/test_*.py off the discovery path for other suites.
with patch.object(sys, 'path', [str(Path(__file__).resolve().parents[1] / 'scripts'), *sys.path]):
    import build_c64_openrom as rom
    import sim_c64_openrom as sim
    from c64_gcr import offset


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
