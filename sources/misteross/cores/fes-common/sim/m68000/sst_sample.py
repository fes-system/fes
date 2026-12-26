#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Pick the vectors in vendor/singlesteptests from the full SingleStepTests set.

    python3 sst_sample.py path/to/m68000/v1 vendor/singlesteptests/sample.json.bin

Vectors are copied unchanged. For every instruction form (operation, size and
addressing modes) and every sequence of bus cycles it shows, the sample keeps
the shortest and the longest vector, or one if they take the same time.
"""
import struct
import sys
from pathlib import Path

FILE, CASE, NAME, STATE, BUS = 0x1A3F5D71, 0xABC12367, 0x89ABCDEF, 0x01234567, 0x456789AB


def block(data, at, magic):
    """Return where the body of the block at `at` starts and where the block ends."""
    size, found = struct.unpack_from("<II", data, at)
    if found != magic:
        raise ValueError(f"expected block {magic:08x} at {at}, found {found:08x}")
    return at + 8, at + size


def vectors(data):
    """Yield (bytes, opcode, clocks, kinds of the bus cycles) for each vector."""
    magic, count = struct.unpack_from("<II", data, 0)
    if magic != FILE:
        raise ValueError("not a vector file")
    start = 8
    for _ in range(count):
        at, end = block(data, start, CASE)
        _, at = block(data, at, NAME)
        body, at = block(data, at, STATE)
        opcode = struct.unpack_from("<I", data, body + 19 * 4)[0]  # after D0-A6, USP, SSP, SR and PC
        _, at = block(data, at, STATE)
        at, _ = block(data, at, BUS)
        clocks, entries = struct.unpack_from("<II", data, at)
        at += 8
        kinds = []
        for _ in range(entries):
            kind = data[at]
            at += 25 if kind else 5  # idle entries have no address or data
            if kind:
                kinds.append(kind)
        yield data[start:end], opcode, clocks, tuple(kinds)
        start = end


def form(op):
    """The opcode without its register numbers, immediate data and displacements."""
    line, operation, mode, reg = op >> 12, op >> 6 & 63, op >> 3 & 7, op & 7
    ea = (mode, reg if mode == 7 else 0)
    if line in (0x7, 0xA, 0xF):
        return (line,)
    if line == 0x6:
        return line, op >> 8 & 15, op & 0xFF == 0
    if line in (0x1, 0x2, 0x3):
        to = operation & 7
        return line, ea, to, operation >> 3 if to == 7 else 0
    if line == 0x4 and operation == 0x39:  # TRAP, LINK, UNLK, MOVE USP, RESET and the rest
        return line, operation, mode, reg if mode >= 6 else 0
    if line in (0x0, 0x4, 0x5) or line == 0xE and operation & 3 == 3:
        return line, operation, ea
    return line, operation & 7, ea


def main(source, target):
    chosen = []
    for path in sorted(Path(source).glob("*.json.bin")):
        extremes = {}
        for vector, opcode, clocks, kinds in vectors(path.read_bytes()):
            low, high = extremes.setdefault((form(opcode), kinds), [(clocks, vector)] * 2)
            if clocks < low[0]:
                low = (clocks, vector)
            if clocks > high[0]:
                high = (clocks, vector)
            extremes[form(opcode), kinds] = [low, high]
        for low, high in extremes.values():
            chosen.append(low[1])
            if high[0] != low[0]:
                chosen.append(high[1])
    Path(target).write_bytes(struct.pack("<II", FILE, len(chosen)) + b"".join(chosen))
    print(f"{len(chosen)} vectors, {sum(map(len, chosen))} bytes")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])
