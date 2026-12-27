#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Boot FES Open C64 with HID input and an original three-sector D64.

No PRG injection, ROM traps, monitor calls or writes to guest memory.
The same small disk can be used to check the firmware on a kit.
"""
import argparse
from pathlib import Path
import subprocess
import sys

import build_c64_openrom as rom
from c64_gcr import offset, sector_count

HZ = 52_224_000
TRACKS = ((1, 20), (25, 17), (35, 16))
MESSAGE = 'OPEN DISK OK'
START = 0x0801
ROUTINE = 0x0a00


def program():
    """Tokenized BASIC sums squares and calls a subroutine in the last sector."""
    lines = [
        (10, b'\x81I\xb21\xa45:S\xb2S\xaaI\xacI:\x82'),  # FOR I=1 TO 5:S=S+I*I:NEXT
        (20, b'\x9e2560'),  # SYS 2560
        (30, b'\x99"' + MESSAGE.encode() + b'";S'),  # PRINT
        (40, b'\x80'),  # END
    ]
    text = bytearray()
    for number, body in lines:
        text.extend((START + len(text) + len(body) + 5).to_bytes(2, 'little'))
        text.extend(number.to_bytes(2, 'little') + body + b'\0')
    text.extend(b'\0\0')
    # Non-uniform padding exercises every byte value on the serial bus.
    text.extend(i & 255 for i in range(ROUTINE - START - len(text)))
    text.extend(b'\xa9\xd1\x8d\x00\xc0\x60')  # LDA #$D1 / STA $C000 / RTS
    return START.to_bytes(2, 'little') + text


def disk(*, blank=False):
    raw = bytearray(174848)
    bam = offset(18, 0)
    raw[bam:bam+4] = bytes([18, 1, 65, 0])
    used = {(18, 0), (18, 1)}
    if not blank:
        used.update(TRACKS)
    for t in range(1, 36):
        available = [s for s in range(sector_count(t)) if (t, s) not in used]
        pos = bam + 4 * t
        raw[pos] = len(available)
        for s in available:
            raw[pos + 1 + s // 8] |= 1 << (s % 8)
    raw[bam+144:bam+171] = b'FES OPEN DISK'.ljust(18, b'\xa0') + b'FE\xa02A' + b'\xa0' * 4
    first = offset(18, 1)
    if blank:
        raw[first+1] = 255
        return bytes(raw)
    raw[first:first+5] = bytes([0, 255, 0x82, *TRACKS[0]])
    raw[first+5:first+21] = b'START'.ljust(16, b'\xa0')
    raw[first+30] = len(TRACKS)
    prg = program()
    for n, ts in enumerate(TRACKS):
        sector = offset(*ts)
        data, prg = prg[:254], prg[254:]
        link = TRACKS[n+1] if prg else (0, len(data) + 1)
        raw[sector:sector+2+len(data)] = bytes(link) + data
    return bytes(raw)


def check(ram, ntsc):
    def require(condition, reason):
        if not condition:
            raise ValueError(reason)

    require(len(ram) == 65536, 'incomplete RAM capture')
    screen = [bytes(c & 127 for c in ram[p:p+40]).strip(b' ') for p in range(1024, 2024, 40)]
    rows = [''.join(chr(c+64 if c < 32 else c) for c in line) for line in screen if line]
    require('42' in rows, f'keyboard or arithmetic failed, saw {rows}')
    require(ram[0x02a6] == int(not ntsc), 'incorrect PAL/NTSC detection')
    data = program()[2:]
    require(ram[START:START+len(data)] == data, 'loaded program differs from disk')
    require(ram[0xc000] == 0xd1, 'SYS did not reach the third sector')
    require(rows[-2:] == [MESSAGE + ' 55', 'READY.'], f'program failed, saw {rows}')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--ntsc', action='store_true')
    media = parser.add_mutually_exclusive_group()
    media.add_argument('--disk-only', type=Path, help='write just the kit fixture here')
    media.add_argument('--blank-disk', type=Path, help='create a new formatted, empty 35-track D64')
    args = parser.parse_args()
    if args.blank_disk:
        with args.blank_disk.open('xb') as dest:
            dest.write(disk(blank=True))
        return
    if args.disk_only:
        args.disk_only.write_bytes(disk())
        return
    model = 'ntsc' if args.ntsc else 'pal'
    output = rom.OUTPUT / model
    rom.write_roms(output)
    media = output / 'open.d64'
    media.write_bytes(disk())
    command = [sys.executable, Path(__file__).with_name('c64_boot_observe.py'),
               '--late-video', '--output', output, '--disk', media, '--cycles', str(4 * HZ)]
    for name in ('basic', 'kernal', 'chargen', 'drive'):
        flag = '--drive-rom' if name == 'drive' else '--' + name
        command.extend((flag, output / f'{name}.rom'))
    if args.ntsc:
        command.append('--ntsc')
    # Type ?6*7 and RETURN, then Shift+RUN/STOP. Release Shift first
    # to catch a spurious slash or a LOAD aborted by the original STOP.
    release_delay = {0x38: HZ // 40, 0x29: HZ // 2}
    keys = [(0xe1, 0x38), (0x23,), (0x30,), (0x24,), (0x28,), (0xe1, 0x29)]
    for index, chord in enumerate(keys):
        for state in (1, 0):
            cycle = HZ // 5 + (2 * index + 1 - state) * (HZ // 25)
            for key in chord:
                event = cycle if state else cycle + release_delay.get(key, 0)
                command.extend(('--key-event', str(event), str(key), str(state)))
    subprocess.run(command, check=True)
    check((output / 'boot-ram.bin').read_bytes(), args.ntsc)
    print(f'PASS FES Open C64 {model.upper()} keyboard, BASIC, 1541 LOAD and SYS')


if __name__ == '__main__':
    main()
