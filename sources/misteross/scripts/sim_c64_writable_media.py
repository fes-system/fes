#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Three cold boots with only keyboard input, Open C64 and blank media."""
import argparse
from pathlib import Path
import subprocess
import sys
import tempfile

import build_c64_openrom as rom
from c64_gcr import offset
from c64_tape import tape
from sim_c64_openrom import HZ, START, disk


def print_prg(argument):
    # 10 PRINT <argument>. The final two zero bytes terminate the program.
    line = b'\x0a\x00\x99' + argument + b'\0'
    return (START.to_bytes(2, 'little') +
            (START + len(line) + 2).to_bytes(2, 'little') + line + b'\0\0')


def saved_disk(blank, prg):
    """Expected bytes for the first single-sector PRG on a fresh drive 8."""
    image = bytearray(blank)
    data = offset(17, 0)
    image[data:data+2+len(prg)] = bytes((0, len(prg)+1)) + prg
    bam = offset(18, 0) + 17 * 4
    image[bam] -= 1
    image[bam+1] &= 0xfe
    entry = offset(18, 1)
    image[entry+2:entry+21] = b'\x82\x11\x00A' + b'\xa0' * 15
    image[entry+30] = 1
    return bytes(image)


def check(ram, ntsc, prg, result):
    if len(ram) != 65536 or ram[0x02a6] != int(not ntsc):
        raise ValueError('missing RAM snapshot or incorrect region detection')
    if ram[START:START + len(prg) - 2] != prg[2:]:
        raise ValueError('BASIC text does not match the program')
    screen = [bytes(c & 127 for c in ram[i:i+40]).strip(b' ') for i in range(1024, 2024, 40)]
    rows = [''.join(chr(c+64 if c < 32 else c) for c in line) for line in screen if line]
    if rows[-2:] != [result, 'READY.'] or any('ERROR' in row for row in rows):
        raise ValueError(f'expected {result!r} and READY., got {rows}')


def exercise(root, ntsc):
    rom.write_roms(root)
    blank = disk(blank=True)
    source = root / 'work.d64'
    source.write_bytes(blank)
    saved = root / 'save' / 'snapshot.d64'
    on_disk = print_prg(b' 1234')
    on_tape = print_prg(b'"REAL TAPE 42"')
    cassette = root / 'hello.tap'
    cassette.write_bytes(tape(on_tape, b'HELLO'))

    def boot(name, medium, seconds, keys, *options):
        dest = root / name
        command = [sys.executable, Path(__file__).with_name('c64_boot_observe.py'),
                   '--output', dest, '--disk', medium, '--late-video',
                   '--cycles', str(seconds * HZ), '--type-command', keys, *options]
        for part in ('basic', 'kernal', 'chargen', 'drive'):
            flag = '--drive-rom' if part == 'drive' else '--' + part
            command.extend((flag, root / (part + '.rom')))
        if ntsc:
            command.append('--ntsc')
        print(f'Cold boot for {name} ({seconds} simulated seconds)', flush=True)
        subprocess.run(command, check=True)
        return (dest / 'boot-ram.bin').read_bytes()

    boot('save', source, 11, '10 PRINT 1234\nSAVE"A",8\n', '--writable-disk')
    if source.read_bytes() != blank or saved.read_bytes() != saved_disk(blank, on_disk):
        raise ValueError('unexpected change to base disk, data, directory or allocation map')
    # A new process has neither the BASIC text nor the 1541 cache from SAVE.
    ram = boot('reload', saved, 8, 'LOAD"A",8\n',
               '--then-command', 'RUN\n', '--then-at-cycles', str(7 * HZ))
    check(ram, ntsc, on_disk, '1234')
    # Leave the saved disk in drive 8. Bare LOAD must use unit 1.
    ram = boot('tape', saved, 24, 'LOAD\n', '--tap', cassette,
               '--then-command', 'RUN\n', '--then-at-cycles', str(23 * HZ))
    check(ram, ntsc, on_tape, 'REAL TAPE 42')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--ntsc', action='store_true')
    parser.add_argument('--output', type=Path, help='retain captures in a new directory')
    args = parser.parse_args()
    if args.output:
        args.output.mkdir()
        exercise(args.output.resolve(), args.ntsc)
    else:
        with tempfile.TemporaryDirectory(prefix='open-c64-media-') as name:
            exercise(Path(name), args.ntsc)
    print('PASS Open C64', 'NTSC' if args.ntsc else 'PAL', 'SAVE, disk restart and cassette LOAD')


if __name__ == '__main__':
    main()
