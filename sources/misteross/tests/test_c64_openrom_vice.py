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
    import c64_basic_media
    import c64_tape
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

    def boot(self, *commands, disk=None, writable=False, tape=None, record=False,
             model='pal', cycles=8_000_000):
        """Freeze only after BASIC reaches a final SYS. No ROM traps or injected PRGs."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        work = Path(tmp.name)
        (work / 'disk.d64').write_bytes(sim.disk() if disk is None else disk)
        monitor = 'bsave "ram" 0 0000 ffff\nquit\n'
        start = '0xc000'
        args = [os.environ['FES_C64_X64SC'], '-console', '-default', '-' + model]
        if tape is not None:
            # Press the actual transport button at BASIC cold start. A
            # monitor breakpoint resumes, without changing guest memory.
            (work / 'tape.tap').write_bytes(tape)
            args.extend(('-1', 'tape.tap'))
            start = hex(rom.build()[1]['basic_cold'])
            monitor = f'tapectrl {4 if record else 1}\nbreak $c000\nx\n' + monitor
        (work / 'monitor').write_text(monitor)
        if os.environ.get('FES_C64_VICE_DATA'):
            args.extend(('-directory', os.environ['FES_C64_VICE_DATA']))
        # Keep each paste in the normal empty-buffer path. A nonzero
        # delay makes VICE append RETURN at a random cycle even while
        # the emulated CPU is moving a key with interrupts disabled.
        args.extend(('-kernal', self.root / 'kernal.rom', '-basic', self.root / 'basic.rom',
                     '-chargen', self.root / 'chargen.rom', '-dos1541', self.root / 'drive.rom',
                     '-dos1541II', self.root / 'drive.rom', '-drive8type', '1541',
                     '-drive8truedrive', '+virtualdev8', '+sound', '-warp',
                     '-attach8rw' if writable else '-attach8ro', '-8', 'disk.d64',
                     '-limitcycles', str(cycles), '-keybuf-delay', '0',
                     '-keybuf', '\\n'.join((*commands, 'sys49152', '')).lower(),
                     '-initbreak', start, '-moncommands', 'monitor'))
        result = subprocess.run(args, cwd=work, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=60)
        self.assertEqual(result.returncode, 0, result.stdout[-1600:])
        self.saved_disk = (work / 'disk.d64').read_bytes()
        if tape is not None:
            self.saved_tape = (work / 'tape.tap').read_bytes()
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

    def test_directory_resumes_after_untalk_and_a_file_read(self):
        # Two matching names on different sectors with a hidden entry between.
        disk = bytearray(sim.disk())
        first, second = offset(18, 1), offset(18, 2)
        track = offset(18, 0) + 4 * 18
        disk[track] -= 1
        disk[track+1] &= ~(1 << 2)
        disk[first:first+2] = bytes((18, 2))
        disk[second:second+2] = bytes((0, 255))
        for pos, name in ((first+32, b'NOT SELECTED'), (second, b'SECOND FILE HERE')):
            disk[pos+2:pos+32] = disk[first+2:first+32]
            disk[pos+5:pos+21] = name.ljust(16, b'\xa0')
        disk[second+2] |= 0x40  # locked

        # GET# releases the bus after each byte. At byte 40 a competing
        # PRG read takes the sector buffer in the middle of the first name.
        ram, rows = self.boot('10 OPEN1,8,0,"$0:S*"',
                              '20 GET#1,A$:E=ST',
                              '30 POKE49408+N,ASC(A$+CHR$(0)):N=N+1',
                              '40 IF N=40 THEN OPEN2,8,2,"START":GET#2,B$:CLOSE2',
                              '50 IF E=0 AND N<160 THEN 20',
                              '60 PRINT N;E;ASC(B$):CLOSE1',
                              '70 OPEN1,8,0,"$":GET#1,C$:GET#1,D$:CLOSE1:PRINT ASC(C$);ASC(D$)',
                              'RUN', disk=disk, cycles=25_000_000)
        expected = (b'\x01\x08\x01\x01\x00\x00\x12"FES OPEN DISK   " FE 2A\x00'
                    b'\x01\x01\x03\x00   "START"            PRG\x00'
                    b'\x01\x01\x03\x00   "SECOND FILE HERE" PRG<\x00'
                    b'\x01\x01\x95\x02BLOCKS FREE.\x00\x00\x00')
        self.assertIn(f'{len(expected)}  64  1', rows)
        self.assertIn('1  8', rows)
        self.assertEqual(ram[0xc100:0xc100+len(expected)], expected)

    def test_save_reload_and_replace(self):
        _, rows = self.boot('LOAD"START",8', 'SAVE"MANY",8', 'VERIFY"MANY",8',
                            writable=True, cycles=25_000_000)
        self.assertIn('OK', rows)
        image = self.saved_disk
        entry = offset(18, 1) + 32
        self.assertEqual(image[entry+2:entry+9], b'\x82\x11\0MANY')
        self.assertEqual(image[entry+30:entry+32], b'\3\0')
        expected = sim.program()
        for sector in range(3):
            start = offset(17, sector)
            chunk, expected = expected[:254], expected[254:]
            link = bytes([17, sector+1]) if expected else bytes([0, len(chunk)+1])
            self.assertEqual(image[start:start+256], (link + chunk).ljust(256, b'\0'))
        # A fresh emulator process rules out a success from cached drive RAM.
        ram, rows = self.boot('LOAD"MANY",8', 'RUN', 'SAVE"MANY",8',
                              disk=image, writable=True, cycles=18_000_000)
        self.assertIn('OPEN DISK OK 55', rows)
        self.assertIn('?FILE EXISTS ERROR', rows)
        self.assertEqual(self.saved_disk, image)
        self.assertEqual(ram[0xc000], 209)
        _, rows = self.boot('10 PRINT 245', 'SAVE"@0:MANY",8', 'NEW',
                            'LOAD"MANY",8', 'RUN', disk=image, writable=True, cycles=22_000_000)
        self.assertIn('245', rows)
        row = offset(18, 0) + 4*17
        self.assertEqual(self.saved_disk[row:row+4], bytes([20, 0xf7, 0xff, 0x1f]))

    def test_command_close_finishes_writer(self):
        # CLALL closes the last logical file first. Put 15 last to
        # exercise the same drive path as an explicit CLOSE15.
        for opening, closing in [('OPEN15,8,15:OPEN2,8,2,"TEST,S,W"', 'CLOSE15'),
                                 ('OPEN2,8,2,"TEST,S,W":OPEN15,8,15', 'SYS65511')]:
            with self.subTest(closing=closing):
                _, rows = self.boot('10 ' + opening, '20 PRINT#2,"DATA":' + closing,
                                    '30 CLOSE2:OPEN3,8,3,"TEST,S,R"',
                                    '40 INPUT#3,A$:PRINT A$:CLOSE3', 'RUN',
                                    disk=sim.disk(blank=True), writable=True, cycles=18_000_000)
                self.assertIn('DATA', rows)
                first = offset(18, 1)
                self.assertEqual(self.saved_disk[first+2:first+9], b'\x81\x11\0TEST')
                start = offset(17, 0)
                self.assertEqual(self.saved_disk[start:start+7], b'\0\6DATA\r')

    def test_d64_sequential_rename_and_scratch(self):
        _, rows = self.boot('10 OPEN15,8,15:OPEN2,8,2,"TEST,S,W"',
                            '20 PRINT#2,"LOOK":PRINT#2,"THIS":CLOSE2',
                            '30 PRINT#15,"R0:NEW=TEST":CLOSE15', 'RUN',
                            disk=sim.disk(blank=True), writable=True, cycles=20_000_000)
        image = self.saved_disk
        first = offset(18, 1)
        self.assertEqual(image[first+2:first+8], b'\x81\x11\0NEW', rows)
        start = offset(17, 0)
        self.assertEqual(image[start:start+12], b'\0\x0bLOOK\rTHIS\r')
        _, rows = self.boot('10 OPEN15,8,15:OPEN2,8,2,"NEW,S,R"',
                            '20 INPUT#2,A$,B$:PRINT A$;" ";B$:CLOSE2',
                            '30 PRINT#15,"S:NEW":INPUT#15,E,M$,T,S:PRINT E;M$',
                            '40 CLOSE15', 'RUN', disk=image, writable=True, cycles=22_000_000)
        self.assertIn('LOOK THIS', rows)
        self.assertIn('1 FILES SCRATCHED', rows)
        self.assertEqual(self.saved_disk[first+2], 0)
        self.assertEqual(self.saved_disk[first-256:first], sim.disk(blank=True)[first-256:first])

    def test_reject_unsafe_writes(self):
        bam = offset(18, 0)
        for failure in ('full', 'cycle', 'broken BAM', 'locked'):
            with self.subTest(failure=failure):
                data = bytearray(sim.disk())
                if failure == 'full':
                    for track in range(1, 36):
                        if track != 18:
                            data[bam+track*4:bam+track*4+4] = bytes(4)
                elif failure == 'cycle':
                    first = offset(*sim.TRACKS[0])
                    data[first:first+2] = bytes(sim.TRACKS[0])
                elif failure == 'broken BAM':
                    data[bam+4] += 1
                else:
                    data[offset(18, 1)+2] |= 64
                _, rows = self.boot('10 PRINT 1', 'SAVE"@0:START",8', writable=True,
                                    disk=data, cycles=14_000_000)
                error = '?DISK FULL ERROR' if failure == 'full' else '?FILE ERROR'
                self.assertIn(error, rows)
                self.assertEqual(self.saved_disk, data)

    def test_exact_sector_and_directory_extension(self):
        image = bytearray(sim.disk(blank=True))
        first = offset(18, 1)
        for i in range(8):
            pos = first + i * 32
            image[pos+2:pos+5] = bytes([0x82, 16, i])
            image[pos+5:pos+21] = f'FILE{i}'.encode().ljust(16, b'\xa0')
            image[pos+30] = 1
            image[offset(16, i)+1] = 3
        bam = offset(18, 0)
        image[bam+64:bam+66] = bytes([13, 0])
        _, rows = self.boot('10 OPEN2,8,2,"FULL,U,W"',
                            '20 FOR I=1 TO 254:PRINT#2,CHR$(I);:NEXT',
                            '30 CLOSE2', 'RUN', disk=image, writable=True, cycles=24_000_000)
        second = offset(18, 2)
        self.assertEqual(self.saved_disk[first:first+2], b'\x12\x02', rows)
        self.assertEqual(self.saved_disk[first+2:second], image[first+2:second])
        self.assertEqual(self.saved_disk[second:second+9], b'\0\xff\x83\x11\0FULL')
        self.assertEqual(self.saved_disk[second+30:second+32], b'\1\0')
        self.assertEqual(self.saved_disk[bam+72:bam+74], bytes([16, 0xf8]))
        start = offset(17, 0)
        self.assertEqual(self.saved_disk[start:start+256], b'\0\xff' + bytes(range(1, 255)))

    def test_replacement_does_not_fit(self):
        # One free block. The third sector of START must still run after
        # an error midway through writing the replacement.
        data = bytearray(sim.disk())
        bam = offset(18, 0)
        for track in range(1, 36):
            if track != 18:
                data[bam+track*4:bam+track*4+4] = bytes(4)
        data[bam+68:bam+70] = bytes([1, 1])
        _, rows = self.boot('LOAD"START",8', 'SAVE"@0:START",8', 'NEW',
                            'LOAD"START",8', 'RUN', disk=data, writable=True,
                            cycles=24_000_000)
        self.assertIn('?DISK FULL ERROR', rows)
        self.assertIn('OPEN DISK OK 55', rows)
        self.assertEqual(self.saved_disk, data)

    def test_direct_write_on_each_density(self):
        data = bytearray(sim.disk())
        page = offset(18, 9)
        data[page:page+256] = bytes(range(256))
        addresses = [(17, 20), (24, 17), (30, 14), (35, 12)]
        for t, s in addresses:
            with self.subTest(track=t, sector=s):
                _, rows = self.boot('10 OPEN15,8,15:OPEN5,8,3,"#"',
                                    '20 PRINT#15,"U1:3,0,18,9"',
                                    f'30 PRINT#15,"U2:3,0,{t},{s}"',
                                    '40 INPUT#15,E,M$,T,S:PRINT E;M$', '50 CLOSE5:CLOSE15',
                                    'RUN', disk=data, writable=True, cycles=12_000_000)
                self.assertIn('0 OK', rows)
                expected = data.copy()
                start = offset(t, s)
                expected[start:start+256] = bytes(range(256))
                self.assertEqual(self.saved_disk, expected)

    def test_basic_lab_chains_to_field_notes_and_reopens_a_page(self):
        disk = c64_basic_media.basic_lab()
        for model in ('pal', 'ntsc'):
            with self.subTest(model=model):
                def menu(image, keys):
                    return self.boot('LOAD"*",8', 'RUN', '4' + keys, disk=image, writable=True,
                                     model=model, cycles=130_000_000)[1]

                rows = menu(disk, '1FIRST FIELD NOTE\nW1Q')
                self.assertIn('SAVED FES NOTE 1.', rows)
                written = self.saved_disk
                self.assertNotEqual(written, disk)
                rows = menu(written, 'R1Q')
                self.assertIn('LOADED FES NOTE 1.', rows)
                self.assertTrue(any('FIRST FIELD NOTE' in row for row in rows))
                self.assertEqual(self.saved_disk, written)

    def test_field_notes_disk_reopens_a_page_on_cold_boot(self):
        listing = Path(__file__).resolve().parents[1] / 'firmware/c64/examples/NOTES.bas'
        disk = c64_basic_media.disk([listing], 'FIELD NOTES 64')
        for model in ('pal', 'ntsc'):
            with self.subTest(model=model):
                def notebook(image, keys):
                    return self.boot('LOAD"NOTES",8', 'RUN', keys, disk=image, writable=True,
                                     model=model, cycles=50_000_000)[1]

                rows = notebook(disk, '1FIRST SNOW\n8RAIN, WIND AND CLOUD\nW1Q')
                self.assertIn('SAVED FES NOTE 1.', rows)
                written = self.saved_disk
                self.assertNotEqual(written, disk)
                rows = notebook(written, 'R1Q')
                self.assertIn('LOADED FES NOTE 1.', rows)
                self.assertTrue(any('RAIN, WIND AND CLOUD' in row for row in rows))
                self.assertTrue(any('FIRST SNOW' in row for row in rows))
                self.assertEqual(self.saved_disk, written)
                self.assertTrue(any('FILE EXISTS' in row for row in notebook(written, 'W1Q')))
                self.assertEqual(self.saved_disk, written)

    def test_field_notes_preserves_a_full_page_and_handles_read_errors(self):
        listing = Path(__file__).resolve().parents[1] / 'firmware/c64/examples/NOTES.bas'
        blank = c64_basic_media.disk([listing], 'FIELD NOTES 64')
        lines = ['0123456789ABCDEF' * 2, '  A:B, C? YES!', 'FES 64', 'OPEN THAT FIELD',
                 'W AND R', '8 7 6 5 4 3 2 1', 'END.', 'LAST LINE']
        # A full line must ignore additional keystrokes, including the three 9s.
        keys = ''.join(f"{i}{line}{'999' if i == 1 else ''}\n" for i, line in enumerate(lines, 1))
        for model in ('pal', 'ntsc'):
            with self.subTest(model=model):
                def notebook(image, controls, writable=True):
                    return self.boot('LOAD"NOTES",8', 'RUN', controls, disk=image, writable=writable,
                                     model=model, cycles=90_000_000)[1]

                # Decline clear, read and quit, then cancel one write and save to slot 5.
                self.assertIn('SAVED FES NOTE 5.', notebook(blank, keys + 'CNRNQNWXW5Q'))
                saved = self.saved_disk
                entry = offset(18, 1) + 32
                self.assertEqual(saved[entry+2], 0x81)
                self.assertEqual(saved[entry+5:entry+21].rstrip(b'\xa0'), b'FES NOTE 5')
                first = offset(*saved[entry+3:entry+5])
                last = offset(*saved[first:first+2])
                self.assertEqual(saved[last], 0)
                data = saved[first+2:first+256] + saved[last+2:last+1+saved[last+1]]
                self.assertEqual(data, b'FESNOTE1\r' + b''.join(
                    b'"' + line.encode().ljust(32) + b'"\r' for line in lines))

                for controls, writable, message in (('R5R1Q', True, 'FILE NOT FOUND'),
                                                     ('R5W2Q', False, 'WRITE PROTECT')):
                    rows = notebook(saved, controls, writable)
                    self.assertTrue(any(message in row for row in rows), rows)
                    for line in lines:
                        self.assertTrue(any(line in row for row in rows), rows)
                    self.assertEqual(self.saved_disk, saved)

                # A nonprinting byte on the last line must not expose a partial page.
                bad = bytearray(saved)
                bad[last+5] = 128
                rows = notebook(bad, 'R5Q')
                self.assertIn('DISK  NOT A NOTE', rows)
                self.assertNotIn(lines[0], ' '.join(rows))
                self.assertEqual(self.saved_disk, bad)

    def test_cassette_record_and_reopen(self):
        for model in ('pal', 'ntsc'):
            with self.subTest(model=model):
                blank = c64_tape.MAGIC + b'\1\0\0\0\x80\0\0\0' + bytes([45] * 128)
                ram, rows = self.boot('10 PRINT "TAPE 64"', 'SAVE"OPEN",1', model=model,
                                      tape=blank, record=True, cycles=32_000_000)
                self.assertEqual(ram[0x90], 0, rows)
                end = int.from_bytes(ram[0x2d:0x2f], 'little')
                expected = c64_tape.tape(b'\x01\x08' + ram[0x801:end], b'OPEN')[20:]
                recorded = self.saved_tape
                self.assertEqual(int.from_bytes(recorded[16:20], 'little'), len(recorded) - 20)
                # The motor run-up is an extended pulse. Check every
                # subsequent symbol including parity, both copies and XOR.
                self.assertEqual(recorded[20], 0)
                periods = bytes(45 if p < 55 else 65 if p < 74 else 86 for p in recorded[24:])
                self.assertEqual(periods, expected[1:])
                _, rows = self.boot('LOAD"OPEN",1', 'RUN', tape=recorded,
                                    model=model, cycles=32_000_000)
                self.assertIn('TAPE 64', rows)

    def test_cassette_parity_and_checksum_recovery(self):
        # Omit most of the pilot to keep each independent playback short.
        data = b'\x01\x08\x11\x08\x0a\0\x99 "TAPE 64"\0\0\0'
        reference = c64_tape.tape(data, b'OPEN')
        pulses = bytearray(reference[20+106*256-1000:])
        copy_len = 20 * (9 + len(data) - 2 + 1) + 81
        for bad in range(3):
            if bad == 1:  # corrupt the parity pair in the first copy
                pulses[-2*copy_len + 9*20 + 18] = 86
            if bad == 2:  # valid byte framing but bad XOR in the second
                pulses[-101:-81] = c64_tape.CODES[0]
            tape = reference[:16] + len(pulses).to_bytes(4, 'little') + pulses
            _, rows = self.boot('LOAD"",1', 'LIST', tape=tape, cycles=20_000_000)
            if bad == 2:
                self.assertIn('?LOAD ERROR', rows)
            else:
                self.assertIn('10 PRINT "TAPE 64"', rows)

    def test_errors_and_cyclic_disk(self):
        _, rows = self.boot('10 OPEN15,8,15:OPEN5,8,2,"MISSING"',
                            '20 INPUT#15,E,M$,T,S:PRINT E;M$',
                            '30 CLOSE5:CLOSE15', 'RUN', 'PRINT#1,2',
                            'LOAD"ABSENT",8', 'SAVE"NEW",8')
        self.assertIn('62 FILE NOT FOUND', rows)
        self.assertIn('?FILE NOT OPEN ERROR', rows)
        self.assertIn('?FILE NOT FOUND ERROR', rows)
        self.assertIn('?WRITE PROTECT ERROR', rows)
        self.assertEqual(self.saved_disk, sim.disk())
        bad = bytearray(sim.disk())
        first = offset(*sim.TRACKS[0])
        bad[first:first+2] = bytes(sim.TRACKS[0])
        _, rows = self.boot('LOAD"*",8,1', disk=bad)
        self.assertIn('?LOAD ERROR', rows)


if __name__ == '__main__':
    unittest.main()
