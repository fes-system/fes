#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Make a standard-speed C64 program tape from a PRG with a load address."""
import argparse
from functools import reduce
from operator import xor
from pathlib import Path
import struct

# One byte denotes a full period in units of eight Phi2 clocks.
SHORT, MEDIUM, LONG = 45, 65, 86
MAGIC = b'C64-TAPE-RAW'


def encoded_byte(value):
    parity = 1
    data = bytearray((LONG, MEDIUM))
    for bit in range(9):
        one = (value >> bit) & 1 if bit != 8 else parity
        data.extend((MEDIUM, SHORT) if one else (SHORT, MEDIUM))
        parity ^= one
    return bytes(data)


CODES = tuple(encoded_byte(value) for value in range(256))


def record(data, leader):
    check = reduce(xor, data, 0)
    payload = b''.join(CODES[b] for b in (*data, check))
    waves = bytearray([SHORT]) * leader
    for start in (0x89, 0x09):
        for value in range(start, start - 9, -1):
            waves.extend(CODES[value])
        waves.extend(payload)
        waves.append(LONG)
        waves.extend(bytes([SHORT]) * 80)
    return bytes(waves)


def tape(prg, name, *, absolute=False):
    """Include both copies of the 192-byte header and the program."""
    if not 1 <= len(name) <= 16 or any(c < 32 or c > 126 for c in name):
        raise ValueError('use a printable 1..16 byte cassette name')
    start = int.from_bytes(prg[:2], 'little')
    end = start + len(prg) - 2
    if not start < end <= 65535:
        raise ValueError('expected a nonempty PRG with a 16-bit exclusive end')
    header = struct.pack('<BHH', 3 if absolute else 1, start, end) + name.ljust(187, b' ')
    waves = record(header, 106 * 256) + record(prg[2:], 21 * 256)
    return MAGIC + struct.pack('<BBBBI', 1, 0, 0, 0, len(waves)) + waves


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('prg', type=Path)
    parser.add_argument('output', type=Path)
    parser.add_argument('--name', help='cassette name, defaults to the PRG stem')
    parser.add_argument('--absolute', action='store_true', help='use a non-relocatable header')
    args = parser.parse_args()
    try:
        name = args.prg.stem if args.name is None else args.name
        with args.prg.open('rb') as src:
            data = tape(src.read(65538), name.upper().encode('ascii'), absolute=args.absolute)
        with args.output.open('xb') as dest:
            dest.write(data)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))


if __name__ == '__main__':
    main()
