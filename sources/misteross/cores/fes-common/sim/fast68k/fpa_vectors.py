# SPDX-License-Identifier: GPL-3.0-or-later
"""Random operands for fast68k_fpa and what must come out, from the exact model of the 68882's tests.

fpa_vectors.py OUT COUNT SEED. Needs mpmath. A line: operation, precision (3: FSGL), mode, size, a, b, result, exceptions.
"""
import pathlib, random, sys
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "m68882"))
from model import *

ADD, MUL, PASS, DIV, SQRT, INT, CMP = range(7)
CODE = {ADD: 0x22, MUL: 0x23, PASS: 0x00, DIV: 0x20, SQRT: 0x04, CMP: 0x38}


def number(r, near=None):
    """80 bits. near: another number, whose exponent this one shares more or less."""
    k = r.randrange(40); s = r.getrandbits(1)
    if k == 0: return pack(s, 0, 0)
    if k == 1: return pack(s, 0x7FFF, 0)
    if k == 2: return pack(s, 0x7FFF, r.getrandbits(64) | 1)
    m = r.choice([lambda: r.getrandbits(64), lambda: r.getrandbits(8) << 56, lambda: M64 << r.randrange(64) & M64, lambda: r.getrandbits(24) << 40,
                  lambda: r.getrandbits(53) << 11, lambda: 1 << r.randrange(64) | r.getrandbits(3), lambda: M64 - r.getrandbits(12)])() | 1 << 63
    if near is not None and r.randrange(4) and 0 < near >> 64 & 0x7FFF < 0x7FFF:
        e = (near >> 64 & 0x7FFF) + r.choice([0, 0, 1, -1, r.randrange(-70, 71)])
        if r.randrange(4) == 0: m = (near & M64) ^ r.choice([0, 1, 2, 1 << r.randrange(63)]) | 1 << 63
    else:
        e = r.choice([lambda: r.randrange(0x7FFF), lambda: BIAS + r.randrange(-70, 70), lambda: r.choice([0x3F81, 0x3C01, 0x407E, 0x43FE]) + r.randrange(-70, 8),
                      lambda: r.randrange(70), lambda: 0x7FFE - r.randrange(70), lambda: BIAS // 2 + r.randrange(-40, 40), lambda: BIAS + r.randrange(-3, 34)])()
    e = min(max(e, 0), 0x7FFE)
    if e == 0: m >>= r.randrange(64)                          # denormal
    return pack(s, e, m)


def main(path, count, seed):
    r = random.Random(int(seed))
    with open(path, "w") as f:
        for _ in range(int(count)):
            op = r.choice([ADD, ADD, ADD, MUL, MUL, MUL, PASS, DIV, SQRT, INT, CMP]) if r.randrange(4) == 0 else r.choice([ADD, MUL, PASS, INT, CMP])
            prec, mode, size = r.randrange(3), r.randrange(4), r.randrange(3)
            a = number(r); b = number(r, a)
            if op == SQRT and r.randrange(8): b &= (1 << 79) - 1
            if op == MUL and r.randrange(3) == 0:             # a product near a limit of the range
                e = r.choice([0, 0x3F81, 0x3C01, 0x407E, 0x43FE, 0x7FFE]) + BIAS - (a >> 64 & 0x7FFF) + r.randrange(-66, 4)
                if 0 < e < 0x7FFF: b = pack(b >> 79, e, b & M64 | 1 << 63)
            if op == INT:
                data, exc = store((B, W, L)[size], b, 0, mode); x = int.from_bytes(data, "big")
            else:
                if op in (MUL, DIV) and r.randrange(5) == 0: prec = 3    # FSGLMUL and FSGLDIV
                out = arithmetic(CODE[op] + 4 * (prec == 3), unpack(b), a, prec % 3, mode); x, exc = out["result"], out["exc"]
                if op == CMP: x, exc = out["cc"] & 13, exc & SNAN        # the infinity bit is always clear
            f.write(f"{op} {prec} {mode} {size} {a:020x} {b:020x} {x:020x} {exc:02x}\n")


main(*sys.argv[1:])
