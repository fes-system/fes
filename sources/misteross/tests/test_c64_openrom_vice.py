# SPDX-License-Identifier: GPL-3.0-or-later
"""Optional independent system tests. Set FES_C64_X64SC to a VICE executable."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

# Keep scripts/test_*.py off the discovery path for other suites.
with patch.object(sys, 'path', [str(Path(__file__).resolve().parents[1] / 'scripts'), *sys.path]):
    import build_c64_openrom as rom
    import sim_c64_openrom as sim
    from c64_gcr import offset


@unittest.skipUnless(os.environ.get('FES_C64_X64SC'), 'set FES_C64_X64SC for true-drive tests')
class OpenC64SystemTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        cls.root = Path(tmp.name)
        rom.write_roms(cls.root)

    def boot(self, *commands, disk=None, cycles=8_000_000):
        """Freeze only after BASIC reaches a final SYS. No ROM traps or injected PRGs."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        work = Path(tmp.name)
        (work / 'disk.d64').write_bytes(sim.disk() if disk is None else disk)
        (work / 'monitor').write_text('bsave "ram" 0 0000 ffff\nquit\n')
        args = [os.environ['FES_C64_X64SC'], '-console', '-default']
        if os.environ.get('FES_C64_VICE_DATA'):
            args.extend(('-directory', os.environ['FES_C64_VICE_DATA']))
        # Keep each paste in the normal empty-buffer path. A nonzero
        # delay makes VICE append RETURN at a random cycle even while
        # the emulated CPU is moving a key with interrupts disabled.
        args.extend(('-kernal', self.root / 'kernal.rom', '-basic', self.root / 'basic.rom',
                     '-chargen', self.root / 'chargen.rom', '-dos1541', self.root / 'drive.rom',
                     '-dos1541II', self.root / 'drive.rom', '-drive8type', '1541',
                     '-drive8truedrive', '+virtualdev8', '+sound', '-warp',
                     '-8', 'disk.d64', '-limitcycles', str(cycles), '-keybuf-delay', '0',
                     '-keybuf', '\\n'.join((*commands, 'sys49152', '')).lower(),
                     '-initbreak', '0xc000', '-moncommands', 'monitor'))
        result = subprocess.run(args, cwd=work, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=60)
        self.assertEqual(result.returncode, 0, result.stdout[-1600:])
        ram = (work / 'ram').read_bytes()
        self.assertEqual(len(ram), 65536)
        rows = []
        for pos in range(1024, 2024, 40):
            codes = (c & 127 for c in ram[pos:pos + 40])
            rows.append(''.join(chr(c+64 if c < 32 else c) for c in codes).strip())
        return ram, [row for row in rows if row]

    def test_interpreter_and_screen(self):
        _, rows = self.boot('10 DIM A$(3):READ A$(1):DEF FNF(X)=X*X+1',
                            '20 PRINT MID$(A$(1),2,3);FNF(5);SQR(81)',
                            '30 DATA HELLO', 'LIST', 'RUN', 'PRINT 1/0', 'PRINT 6*7')
        self.assertIn('30 DATA HELLO', rows)
        self.assertIn('ELL 26  9', rows)
        self.assertIn('?DIVISION BY ZERO ERROR', rows)
        self.assertIn('42', rows)
        _, rows = self.boot('10 PRINT "' + 'X' * 69 + '"', 'RUN')
        self.assertEqual(rows[-4:-2], ['X' * 40, 'X' * 29])

    def test_directory_wildcard_verify_and_chain(self):
        ram, rows = self.boot('LOAD"$",8', 'LIST', 'LOAD"0:ST?R*",8,1', 'VERIFY"*",8', 'RUN')
        self.assertIn('661 BLOCKS FREE.', rows)
        self.assertIn('OK', rows)
        self.assertIn('OPEN DISK OK 55', rows)
        self.assertEqual(ram[0xc000], 209)
        _, rows = self.boot('10 LOAD"*",8', 'RUN')
        self.assertIn('OPEN DISK OK 55', rows)

    def test_direct_and_command_channels(self):
        _, rows = self.boot('10 OPEN15,8,15:OPEN5,8,3,"#"',
                            '20 PRINT#15,"U1:3,0,18,0":PRINT#15,"B-P:3,144"',
                            '30 FOR I=1 TO 8:GET#5,A$:PRINT A$;:NEXT:PRINT',
                            '40 PRINT#15,"S:START":INPUT#15,E,M$,T,S:PRINT E;M$',
                            '50 CLOSE5:CLOSE15', 'RUN')
        self.assertIn('FES OPEN', rows)
        self.assertIn('26 WRITE PROTECT ON', rows)

    def test_get_resumes_after_untalk_and_observes_eoi(self):
        _, rows = self.boot('10 OPEN2,8,2,"START"',
                            '20 GET#2,A$:N=N+1:IF ST=0 THEN 20',
                            '30 PRINT N;ST:CLOSE2', 'RUN', cycles=25_000_000)
        self.assertIn(f'{len(sim.program())}  64', rows)

    def test_errors_and_cyclic_disk(self):
        _, rows = self.boot('10 OPEN15,8,15:OPEN5,8,2,"MISSING"',
                            '20 INPUT#15,E,M$,T,S:PRINT E;M$',
                            '30 CLOSE5:CLOSE15', 'RUN', 'PRINT#1,2',
                            'LOAD"ABSENT",8', 'SAVE"NEW",8')
        self.assertIn('62 FILE NOT FOUND', rows)
        self.assertIn('?FILE NOT OPEN ERROR', rows)
        self.assertIn('?FILE NOT FOUND ERROR', rows)
        self.assertIn('?WRITE PROTECT ERROR', rows)
        bad = bytearray(sim.disk())
        first = offset(*sim.TRACKS[0])
        bad[first:first+2] = bytes(sim.TRACKS[0])
        _, rows = self.boot('LOAD"*",8,1', disk=bad)
        self.assertIn('?LOAD ERROR', rows)


if __name__ == '__main__':
    unittest.main()
