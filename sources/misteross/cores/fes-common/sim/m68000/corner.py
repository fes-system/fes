#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Write vectors for operand values that random data almost never has.

    python3 corner.py OUTPUT_DIRECTORY

The SingleStepTests vectors have random operands. A zero 32-bit result, a
division by zero, a DBcc that runs out or a product of extremes is missing for
most instructions. This writes those cases in the same file format. The expected
results come from the model below, which follows the definitions in the M68000
Programmer's Reference Manual and the timing tables in the User's Manual. It
shares no method with the RTL: where the RTL works bit by bit, this uses
whole-number arithmetic.
"""
import itertools
import struct
import sys
from pathlib import Path

BASE = 0x1000  # address of the instruction; the queue already holds two words
TARGET, HANDLER, SSP, USP = 0x1800, 0x2400, 0x3000, 0x3800
AY, AX = 0x4000, 0x5000  # memory operands
X, N, Z, V, C = 16, 8, 4, 2, 1

LONGS = [0, 1, 2, 0x7E, 0x7F, 0x80, 0x81, 0xFF, 0x100, 0x7FFF, 0x8000, 0x8001, 0xFFFF, 0x10000, 0x7FFFFFFF,
         0x80000000, 0x80000001, 0xFFFF0000, 0xFFFF8000, 0xFFFFFF80, 0xFFFFFFFE, 0xFFFFFFFF, 0x12345678]
WORDS = [0, 1, 2, 3, 0x7F, 0x80, 0xFF, 0x5555, 0xAAAA, 0x7FFF, 0x8000, 0x8001, 0xFFFE, 0xFFFF]
HALVES = [0, 1, 0x8000, 0xFFFF, 0x10000, 0x80000000, 0xFFFF0000, 0xFFFFFFFF]
SIZES = [(0, 8), (1, 16), (2, 32)]


# ------------------------------------------------------------------ the file
class Group:
    """The vectors of one file."""

    def __init__(self, name):
        self.name, self.vectors = name, []

    def add(self, op, steps, before, after, ccr, ccr_after, ext=0x4E71, mem=()):
        """One instruction at BASE.

        steps: a number is idle clocks, "p" the next prefetch, ("pc", a) moves
        the prefetch address, ("r", a) and ("w", a, word) are data cycles,
        ("rp", a) reads data in program space, and ("trap", vector, clocks, pc)
        is exception processing from there on.
        before, after: register values, D0-D7 as 0-7 and A0-A6 as 8-14.
        """
        n = len(self.vectors)
        regs = [0x01010101 * (i + 0x31) for i in range(15)]
        for i, v in before.items():
            regs[i] = v
        sr = 0x700 | ccr | (n & 1) << 13
        ram = {BASE + i: (0x5A00 + 0x101 * i + n) & 0xFFFF for i in range(4, 12, 2)}
        ram.update({TARGET + i: (0x3C00 + 0x103 * i + n) & 0xFFFF for i in (0, 2)})
        ram.update(mem)
        first = {BASE: op, BASE + 2: ext, **ram}
        queue, pc, ssp, system = [op, ext], BASE + 4, SSP, sr & 0x2000
        final, bus = sr & 0xFF00 | ccr_after, []
        for step in self.expand(steps, final):
            if isinstance(step, int):
                bus.append((0, step))
            elif step == "p":
                bus.append((2, 4, 6 if system else 2, pc, ram.setdefault(pc, pc * 5 & 0xFFFF)))
                first.setdefault(pc, ram[pc])
                queue.append(ram[pc])
                pc += 2
            elif step[0] == "pc":
                pc = step[1]
            elif step[0] == "supervisor":
                system, final, ssp = 1, final | 0x2000, SSP - 6
            elif step[0] in ("r", "rp"):
                first.setdefault(step[1], ram.setdefault(step[1], 0))
                bus.append((2, 4, (4 if system else 0) + (1 if step[0] == "r" else 2), step[1], ram[step[1]]))
            else:
                first.setdefault(step[1], 0xEEEE)
                ram[step[1]] = step[2]
                bus.append((1, 4, 5 if system else 1, step[1], step[2]))
        last = list(regs)
        for i, v in after.items():
            last[i] = v
        body = self.block(0x89ABCDEF, self.text(f"{n:05} {self.name} {op:04x}"))
        body += self.state(regs + [USP, SSP, sr, BASE + 4, op, ext], first)
        body += self.state(last + [USP, ssp, final, pc] + queue[-2:], {**first, **ram})
        clocks = sum(b[1] for b in bus)
        cycles = b"".join(struct.pack("<BI", *b[:2]) + (struct.pack("<5I", *b[2:], 1, 1) if b[0] else b"")
                          for b in bus)
        body += self.block(0x456789AB, struct.pack("<II", clocks, len(bus)) + cycles)
        self.vectors.append(self.block(0xABC12367, body))

    @staticmethod
    def expand(steps, sr):
        for step in steps:
            if isinstance(step, tuple) and step[0] == "trap":
                _, vector, idle, ret = step
                yield from (idle, ("supervisor",), ("w", SSP - 2, ret & 0xFFFF), ("w", SSP - 6, sr),
                            ("w", SSP - 4, ret >> 16), ("r", vector * 4), ("r", vector * 4 + 2),
                            ("pc", HANDLER), "p", 2, "p")
            else:
                yield step

    @staticmethod
    def block(magic, body):
        return struct.pack("<II", len(body) + 8, magic) + body

    @staticmethod
    def text(s):
        return struct.pack("<I", len(s)) + s.encode()

    def state(self, words, ram):
        return self.block(0x01234567, struct.pack("<21I", *words) + struct.pack("<I", len(ram)) +
                          b"".join(struct.pack("<IH", *w) for w in sorted(ram.items())))

    def write(self, directory):
        data = struct.pack("<II", 0x1A3F5D71, len(self.vectors)) + b"".join(self.vectors)
        (directory / f"{self.name}.json.bin").write_bytes(data)


# ----------------------------------------------------------------- the model
def signed(v, n):
    return v - (1 << n) if v >> (n - 1) & 1 else v


def nz(r, n):
    return (N if r >> (n - 1) & 1 else 0) | (Z if r == 0 else 0)


def add(src, dst, x, n):
    """dst + src + x: result and XNZVC."""
    whole = dst + src + x
    r = whole & (1 << n) - 1
    v = signed(dst, n) + signed(src, n) + x != signed(r, n)
    return r, nz(r, n) | (V if v else 0) | (X | C if whole != r else 0)


def sub(src, dst, x, n):
    """dst - src - x: result and XNZVC."""
    whole = dst - src - x
    r = whole & (1 << n) - 1
    v = signed(dst, n) - signed(src, n) - x != signed(r, n)
    return r, nz(r, n) | (V if v else 0) | (X | C if whole != r else 0)


def sticky_z(flags, ccr):
    """ADDX, SUBX, NEGX and the decimal operations only ever clear Z."""
    return flags & ~Z | (Z if flags & Z and ccr & Z else 0)


def shift(kind, left, v, count, ccr, n):
    """Shifts and rotates by 0 to 63."""
    mask, x = (1 << n) - 1, ccr >> 4 & 1
    if kind == "ROX":
        ring, by = x << n | v, count % (n + 1)
        by = by if left else (n + 1 - by) % (n + 1)
        ring = (ring << by | ring >> (n + 1 - by)) & (1 << (n + 1)) - 1
        r, out = ring & mask, ring >> n
        return r, nz(r, n) | (X | C if out else 0)
    if kind == "RO":
        by = count % n if left else -count % n
        r = (v << by | v >> (n - by)) & mask
        out = count and (r & 1 if left else r >> (n - 1))
        return r, nz(r, n) | ccr & X | (C if out else 0)
    value, over = signed(v, n) if kind == "AS" else v, 0
    if left:
        r = v << count & mask
        out = v << count >> n & 1
        over = kind == "AS" and signed(v, n) << count != signed(r, n)
    else:
        r = value >> count & mask
        out = count and value >> (count - 1) & 1
    extend = (X | C if out else 0) if count else ccr & X
    return r, nz(r, n) | (V if over else 0) | extend


def divide(src, dst, is_signed):
    """(result or None on overflow, NZVC, clocks) for a divisor that is not zero."""
    if not is_signed:
        if dst >> 16 >= src:
            return None, N | V, 10
        clocks, high = 76, dst >> 16
        for i in range(15):  # each of the first 15 quotient bits
            high = high << 1 | dst >> (15 - i) & 1
            if high < src:
                clocks += 4
            else:
                clocks += 0 if high >> 16 else 2
                high -= src
        q, r = divmod(dst, src)
        return r << 16 | q, nz(q, 16), clocks
    a, b = signed(dst, 32), signed(src, 16)
    q, r = divmod(abs(a), abs(b))
    if abs(a) >> 16 >= abs(b):
        return None, N | V, 18 if a < 0 else 16
    clocks = {(0, 0): 120, (1, 0): 126, (0, 1): 122, (1, 1): 124}[a < 0, b < 0]
    clocks += 2 * sum(not q >> i & 1 for i in range(1, 16))
    q, r = -q if (a < 0) != (b < 0) else q, -r if a < 0 else r
    if not -0x8000 <= q <= 0x7FFF:
        return None, N | V, clocks
    return (r & 0xFFFF) << 16 | q & 0xFFFF, nz(q & 0xFFFF, 16), clocks


CONDITIONS = [  # in the order of the condition field; arguments are N, Z, V, C
    lambda n, z, v, c: True, lambda n, z, v, c: False,
    lambda n, z, v, c: not c and not z, lambda n, z, v, c: c or z,
    lambda n, z, v, c: not c, lambda n, z, v, c: c,
    lambda n, z, v, c: not z, lambda n, z, v, c: z,
    lambda n, z, v, c: not v, lambda n, z, v, c: v,
    lambda n, z, v, c: not n, lambda n, z, v, c: n,
    lambda n, z, v, c: n == v, lambda n, z, v, c: n != v,
    lambda n, z, v, c: not z and n == v, lambda n, z, v, c: z or n != v]


def holds(cc, ccr):
    return bool(CONDITIONS[cc](*(bool(ccr & f) for f in (N, Z, V, C))))


def merge(old, new, n):
    """Write the low n bits of a register."""
    mask = (1 << n) - 1
    return old & ~mask | new & mask


def decimal(v):
    return v // 10 << 4 | v % 10


# ------------------------------------------------- the cases, one file a group
DX, DY = 1, 2  # register operands: the opcode's upper field is 1, the lower 2


def alu_registers():
    """Dy to Dx, or Dx to Dy for EOR."""
    ops = [("ADD", 0xD000, add), ("SUB", 0x9000, sub), ("CMP", 0xB000, sub),
           ("AND", 0xC000, lambda s, d, x, n: (s & d, nz(s & d, n))),
           ("OR", 0x8000, lambda s, d, x, n: (s | d, nz(s | d, n))),
           ("EOR", 0xB100, lambda s, d, x, n: (s ^ d, nz(s ^ d, n)))]
    for name, code, f in ops:
        g = Group(name)
        to, frm = (DY, DX) if name == "EOR" else (DX, DY)
        for (ss, n), (i, (s, d)) in itertools.product(SIZES, enumerate(itertools.product(LONGS, LONGS))):
            ccr, mask = i * 7 & 31, (1 << n) - 1
            r, flags = f(s & mask, d & mask, 0, n)
            if name not in ("ADD", "SUB"):
                flags = flags & ~X | ccr & X
            after = {} if name == "CMP" else {to: merge(d, r, n)}
            idle = [] if n < 32 else [2] if name == "CMP" else [4]
            g.add(code | DX << 9 | ss << 6 | DY, ["p"] + idle, {to: d, frm: s}, after, ccr, flags)
        yield g


def extended():
    """ADDX and SUBX, between registers and between memory operands."""
    for name, code, f in (("ADDX", 0xD100, add), ("SUBX", 0x9100, sub)):
        g = Group(name)
        for (ss, n), s, d, ccr in itertools.product(SIZES, LONGS, LONGS, (0, Z, X, X | Z)):
            mask = (1 << n) - 1
            r, flags = f(s & mask, d & mask, ccr >> 4, n)
            g.add(code | DX << 9 | ss << 6 | DY, ["p"] + ([4] if n == 32 else []), {DX: d, DY: s},
                  {DX: merge(d, r, n)}, ccr, sticky_z(flags, ccr))
        for s, d, ccr in itertools.product(HALVES, HALVES, (0, Z, X, X | Z)):
            r, flags = f(s, d, ccr >> 4, 32)
            mem = {AY - 4: s >> 16, AY - 2: s & 0xFFFF, AX - 4: d >> 16, AX - 2: d & 0xFFFF}
            g.add(code | DX << 9 | 0x88 | DY, [2, ("r", AY - 2), ("r", AY - 4), ("r", AX - 2), ("r", AX - 4),
                                               ("w", AX - 2, r & 0xFFFF), "p", ("w", AX - 4, r >> 16)],
                  {8 + DX: AX, 8 + DY: AY}, {8 + DX: AX - 4, 8 + DY: AY - 4}, ccr, sticky_z(flags, ccr), mem=mem)
        yield g


def addresses():
    """ADDA, SUBA, CMPA, and ADDQ and SUBQ to an address register."""
    g = Group("ADDA")
    for (i, (s, d)), size in itertools.product(enumerate(itertools.product(LONGS, LONGS)), (0, 1)):
        ccr, src = i * 11 & 31, s if size else signed(s & 0xFFFF, 16) & 0xFFFFFFFF
        for code, f in ((0xD0C0, add), (0x90C0, sub)):
            g.add(code | DX << 9 | size << 8 | DY, ["p", 4], {8 + DX: d, DY: s},
                  {8 + DX: f(src, d, 0, 32)[0]}, ccr, ccr)
        g.add(0xB0C0 | DX << 9 | size << 8 | DY, ["p", 2], {8 + DX: d, DY: s}, {}, ccr,
              sub(src, d, 0, 32)[1] & ~X | ccr & X)
    for d, q, size, (bit, f) in itertools.product(LONGS, range(1, 9), (1, 2), ((0, add), (1, sub))):
        g.add(0x5008 | (q & 7) << 9 | bit << 8 | size << 6 | DY, ["p", 4], {8 + DY: d},
              {8 + DY: f(q, d, 0, 32)[0]}, 0x15, 0x15)
    yield g


def quick():
    g = Group("ADDQ")
    for d, q, (ss, n), (bit, f) in itertools.product(LONGS, range(1, 9), SIZES, ((0, add), (1, sub))):
        r, flags = f(q, d & (1 << n) - 1, 0, n)
        g.add(0x5000 | (q & 7) << 9 | bit << 8 | ss << 6 | DY, ["p"] + ([4] if n == 32 else []), {DY: d},
              {DY: merge(d, r, n)}, q * 3 & 31, flags)
    yield g


def moves():
    g = Group("MOVE")
    for i, (v, (ss, n)) in enumerate(itertools.product(LONGS, SIZES)):
        ccr, code = i * 5 & 31, (1, 3, 2)[ss] << 12 | DX << 9 | DY
        g.add(code, ["p"], {DY: v}, {DX: merge(0x32323232, v, n)}, ccr, nz(v & (1 << n) - 1, n) | ccr & X)
        if n > 8:
            wide = v if n == 32 else signed(v & 0xFFFF, 16) & 0xFFFFFFFF
            g.add(code | 0x40, ["p"], {DY: v}, {8 + DX: wide}, ccr, ccr)
    for v in range(256):
        wide = signed(v, 8) & 0xFFFFFFFF
        g.add(0x7000 | DX << 9 | v, ["p"], {}, {DX: wide}, v & 31, nz(wide, 32) | v & X)
    for i, v in enumerate(HALVES * 2):
        hi, lo, flags = v >> 16, v & 0xFFFF, nz(v, 32) | i & 31 & X
        mem = {AY: hi, AY + 2: lo}
        g.add(0x2080 | DX << 9 | 0x10 | DY, [("r", AY), ("r", AY + 2), ("w", AX, hi), ("w", AX + 2, lo), "p"],
              {8 + DX: AX, 8 + DY: AY}, {}, i & 31, flags, mem=mem)
        g.add(0x2080 | DX << 9 | DY, [("w", AX, hi), ("w", AX + 2, lo), "p"], {8 + DX: AX, DY: v}, {}, i & 31, flags)
        g.add(0x2010 | DX << 9 | DY, [("r", AY), ("r", AY + 2), "p"], {8 + DY: AY}, {DX: v}, i & 31, flags, mem=mem)
    yield g


def one_operand():
    """NEGX, CLR, NEG, NOT and TST on a register and on a long in memory; EXT, SWAP, TAS."""
    ops = [("NEGX", 0x4000, lambda v, c, n: (sub(v, 0, c >> 4, n)[0], sticky_z(sub(v, 0, c >> 4, n)[1], c))),
           ("CLR", 0x4200, lambda v, c, n: (0, Z | c & X)),
           ("NEG", 0x4400, lambda v, c, n: sub(v, 0, 0, n)),
           ("NOT", 0x4600, lambda v, c, n: (~v & (1 << n) - 1, nz(~v & (1 << n) - 1, n) | c & X)),
           ("TST", 0x4A00, lambda v, c, n: (v, nz(v, n) | c & X))]
    for name, code, f in ops:
        g = Group(name)
        for v, (ss, n), ccr in itertools.product(LONGS, SIZES, (0, Z, X, X | Z, 31)):
            r, flags = f(v & (1 << n) - 1, ccr, n)
            idle = [2] if n == 32 and name != "TST" else []
            g.add(code | ss << 6 | DY, ["p"] + idle, {DY: v}, {DY: merge(v, r, n)}, ccr, flags)
        for v, ccr in itertools.product(HALVES, (0, Z, X, X | Z, 31)):
            r, flags = f(v, ccr, 32)
            store = [] if name == "TST" else [("w", AY + 2, r & 0xFFFF), ("w", AY, r >> 16)]
            g.add(code | 0x90 | DY, [("r", AY), ("r", AY + 2), "p"] + store, {8 + DY: AY}, {}, ccr, flags,
                  mem={AY: v >> 16, AY + 2: v & 0xFFFF})
        yield g
    g = Group("EXT")
    for v, ccr in itertools.product(LONGS + HALVES, (0, 31)):
        word, long = signed(v & 0xFF, 8) & 0xFFFF, signed(v & 0xFFFF, 16) & 0xFFFFFFFF
        turned, byte = v << 16 & 0xFFFFFFFF | v >> 16, v & 0xFF
        g.add(0x4880 | DY, ["p"], {DY: v}, {DY: merge(v, word, 16)}, ccr, nz(word, 16) | ccr & X)
        g.add(0x48C0 | DY, ["p"], {DY: v}, {DY: long}, ccr, nz(long, 32) | ccr & X)
        g.add(0x4840 | DY, ["p"], {DY: v}, {DY: turned}, ccr, nz(turned, 32) | ccr & X)
        g.add(0x4AC0 | DY, ["p"], {DY: v}, {DY: v | 0x80}, ccr, nz(byte, 8) | ccr & X)
        g.add(0xC140 | DX << 9 | DY, ["p", 2], {DX: 0x5555AAAA, DY: v}, {DX: v, DY: 0x5555AAAA}, ccr, ccr)
    yield g


def memory_longs():
    """32-bit operands in memory whose zero or sign shows in one half only."""
    g = Group("LONGMEM")
    ops = [(0xD080, add), (0x9080, sub), (0xB080, sub), (0xC080, lambda s, d, x, n: (s & d, nz(s & d, n))),
           (0x8080, lambda s, d, x, n: (s | d, nz(s | d, n)))]
    for i, (s, d) in enumerate(itertools.product(HALVES, HALVES)):
        ccr = i * 13 & 31
        source = {AY: s >> 16, AY + 2: s & 0xFFFF}
        target = {AX: d >> 16, AX + 2: d & 0xFFFF}
        for code, f in ops:
            r, flags = f(s, d, 0, 32)
            flags = flags if code in (0xD080, 0x9080) else flags & ~X | ccr & X
            read = [("r", AY), ("r", AY + 2), "p", 2]
            g.add(code | DX << 9 | 0x10 | DY, read, {8 + DY: AY, DX: d}, {} if code == 0xB080 else {DX: r}, ccr,
                  flags, mem=source)
            if code != 0xB080:  # Dx to (Ay)
                write = [("r", AX), ("r", AX + 2), "p", ("w", AX + 2, r & 0xFFFF), ("w", AX, r >> 16)]
                g.add(code | 0x100 | DX << 9 | 0x10 | DY, write, {8 + DY: AX, DX: s}, {}, ccr, flags, mem=target)
        flags = sub(s, d, 0, 32)[1] & ~X | ccr & X
        g.add(0xB188 | DX << 9 | DY, [("r", AY), ("r", AY + 2), ("r", AX), ("r", AX + 2), "p"],
              {8 + DX: AX, 8 + DY: AY}, {8 + DX: AX + 4, 8 + DY: AY + 4}, ccr, flags, mem={**source, **target})
    yield g


def shifts():
    for code, kind in enumerate(("AS", "LS", "ROX", "RO")):
        for left in (0, 1):
            g = Group(kind + "RL"[left])
            for (ss, n), v, count, ccr in itertools.product(
                    SIZES, LONGS, (0, 1, 2, 7, 8, 9, 15, 16, 17, 31, 32, 33, 63), (Z | C, X | V)):
                r, flags = shift(kind, left, v & (1 << n) - 1, count, ccr, n)
                idle = (4 if n == 32 else 2) + 2 * count
                g.add(0xE020 | DX << 9 | left << 8 | ss << 6 | code << 3 | DY, ["p", idle],
                      {DX: count | v << 6 & 0xFFFFFFFF, DY: v}, {DY: merge(v, r, n)}, ccr, flags)
            yield g


def bits():
    g = Group("BITS")
    for bit, v, ccr in itertools.product(range(32), (0, 0xFFFFFFFF, 0x55555555), (0, 31)):
        flags, high = ccr & ~Z | (0 if v >> bit & 1 else Z), 2 * (bit > 15)
        number = {DX: bit | 0xABCDEF60 & ~31}
        for code, idle, r in ((0x0100, 2, v), (0x0140, 2 + high, v ^ 1 << bit), (0x0180, 4 + high, v & ~(1 << bit)),
                              (0x01C0, 2 + high, v | 1 << bit)):
            g.add(code | DX << 9 | DY, ["p", idle], {DY: v, **number}, {DY: r}, ccr, flags)
    yield g


def bcd():
    """Valid digits only. The manual leaves N and V undefined; N is the top bit of
    the result and V its change by the decimal correction, as in SingleStepTests."""
    values = [t * 10 + u for t in (0, 1, 4, 5, 8, 9) for u in range(10)]
    for name, code in (("ABCD", 0xC100), ("SBCD", 0x8100)):
        g = Group(name)
        for i, (s, d, x) in enumerate(itertools.product(values, values, (0, 1))):
            a, b = decimal(s), decimal(d)
            whole, binary = (d + s + x, b + a + x) if name == "ABCD" else (d - s - x, b - a - x)
            r, before, ccr = decimal(whole % 100), binary >> 7 & 1, x * X | (i >> 1 & 1) * Z
            v = (not before and r >> 7) if name == "ABCD" else (before and not r >> 7)
            flags = nz(r, 8) | (V if v else 0) | (X | C if not 0 <= whole < 100 else 0)
            g.add(code | DX << 9 | DY, ["p", 2], {DX: 0xA5A5A500 | b, DY: 0x3C3C3C00 | a}, {DX: 0xA5A5A500 | r}, ccr,
                  sticky_z(flags, ccr))
        yield g
    g = Group("NBCD")
    for d, x, z in itertools.product(range(100), (0, 1), (0, 1)):
        r, ccr = decimal((-d - x) % 100), x * X | z * Z
        v = -decimal(d) - x >> 7 & 1 and not r >> 7
        flags = nz(r, 8) | (V if v else 0) | (X | C if d + x else 0)
        g.add(0x4800 | DY, ["p", 2], {DY: 0x77777700 | decimal(d)}, {DY: 0x77777700 | r}, ccr, sticky_z(flags, ccr))
    yield g


def multiply():
    g = Group("MUL")
    for i, (s, d) in enumerate(itertools.product(WORDS, WORDS)):
        ccr = i * 3 & 31
        r = s * d
        g.add(0xC0C0 | DX << 9 | DY, ["p", 34 + 2 * bin(s).count("1")], {DX: 0xDEAD0000 | d, DY: 0xBEEF0000 | s},
              {DX: r}, ccr, nz(r, 32) | ccr & X)
        r = signed(s, 16) * signed(d, 16) & 0xFFFFFFFF
        g.add(0xC1C0 | DX << 9 | DY, ["p", 34 + 2 * bin((s ^ s << 1) & 0xFFFF).count("1")],
              {DX: 0xDEAD0000 | d, DY: 0xBEEF0000 | s}, {DX: r}, ccr, nz(r, 32) | ccr & X)
    yield g


def divides():
    g = Group("DIV")
    quotients = (0, 1, -1, 0x7FFF, 0x8000, 0x8001, 0xFFFF, 0x10000, -0x7FFF, -0x8000, -0x8001)
    pairs = set(itertools.product(WORDS, LONGS))
    for s, q, r in itertools.product(WORDS, quotients, (0, 1, -1)):
        pairs |= {(s, q * s + r & 0xFFFFFFFF), (s, q * signed(s, 16) + r & 0xFFFFFFFF)}
    zero_divide = {20: HANDLER >> 16, 22: HANDLER & 0xFFFF}
    for i, ((s, d), sign) in enumerate(itertools.product(sorted(pairs), (0, 1))):
        ccr, op = i * 7 & 31, 0x80C0 | DX << 9 | sign << 8 | DY
        if s == 0:
            g.add(op, [("trap", 5, 8, BASE + 2)], {DX: d, DY: 0xCAFE0000}, {}, ccr, ccr & X, mem=zero_divide)
            continue
        r, flags, clocks = divide(s, d, sign)
        g.add(op, [clocks - 4, "p"], {DX: d, DY: 0xCAFE0000 | s}, {} if r is None else {DX: r}, ccr, flags | ccr & X)
    # A zero divisor in every other addressing mode; D3 is the index register.
    here, high = BASE + 2, {BASE + 4: AY}
    for ea, words, ext, steps, a, mem in (
            (0x10, 1, 0x4E71, [("r", AY)], AY, {}), (0x18, 1, 0x4E71, [("r", AY)], AY + 2, {}),
            (0x20, 1, 0x4E71, [2, ("r", AY - 2)], AY - 2, {}), (0x28, 2, 0x10, ["p", ("r", AY + 0x10)], AY, {}),
            (0x30, 2, 0x3806, [2, "p", ("r", AY + 0x16)], AY, {}), (0x38, 2, AY, ["p", ("r", AY)], AY, {}),
            (0x39, 3, 0, ["p", "p", ("r", AY)], AY, high), (0x3A, 2, 0x20, ["p", ("rp", here + 0x20)], AY, {}),
            (0x3B, 2, 0x3806, [2, "p", ("rp", here + 0x16)], AY, {}), (0x3C, 2, 0, ["p"], AY, {})):
        for sign in (0, 1):
            g.add(0x80C0 | DX << 9 | sign << 8 | ea | (DY if ea < 0x38 else 0),
                  steps + [("trap", 5, 8, BASE + 2 * words)], {DX: 0x1234, 3: 0x10, 8 + DY: AY}, {8 + DY: a}, 31, X,
                  ext=ext, mem={**zero_divide, **mem})
    yield g


def check():
    """The value is compared with the bound first, then with zero, two clocks later. The
    first comparison is a subtraction, and when it overflows the trap is the early one
    too: the manual does not say so, SingleStepTests shows it."""
    g = Group("CHK")
    for i, (bound, d) in enumerate(itertools.product(WORDS, WORDS)):
        ccr, value = i * 5 & 31, signed(d, 16)
        over, flags = value - signed(bound, 16), ccr & X | (N if value < 0 else 0)
        idle = 8 if over > 0 or over < -0x8000 else 10
        steps = [("trap", 6, idle, BASE + 2)] if over > 0 or value < 0 else [6, "p"]
        g.add(0x4180 | DX << 9 | DY, steps, {DX: 0x12340000 | d, DY: 0x56780000 | bound}, {}, ccr, flags,
              mem={24: HANDLER >> 16, 26: HANDLER & 0xFFFF})
    yield g


def conditions():
    """Scc and DBcc for every condition and all 16 values of N, Z, V and C."""
    g = Group("Scc")
    for cc, ccr in itertools.product(range(16), range(32)):
        true = holds(cc, ccr)
        g.add(0x50C0 | cc << 8 | DY, ["p"] + ([2] if true else []), {DY: 0x13579B00 | ccr},
              {DY: 0x13579B00 | (0xFF if true else 0)}, ccr, ccr)
    yield g
    g = Group("DBcc")
    for cc, ccr, count in itertools.product(range(16), range(16), (0, 1, 0x7FFF, 0x8000, 0xFFFF)):
        if holds(cc, ccr):
            steps, after = [4, "p", "p"], count
        elif count:
            steps, after = [2, ("pc", TARGET), "p", "p"], count - 1
        else:  # the word at the target is fetched before the count is known to have run out
            steps, after = [2, ("pc", TARGET), "p", ("pc", BASE + 4), "p", "p"], 0xFFFF
        g.add(0x50C8 | cc << 8 | DY, steps, {DY: 0xFFFF0000 | count}, {DY: 0xFFFF0000 | after}, ccr, ccr,
              ext=TARGET - BASE - 2)
    yield g


def main(directory):
    directory.mkdir(parents=True, exist_ok=True)
    total = 0
    for part in (alu_registers, extended, addresses, quick, moves, one_operand, memory_longs, shifts, bits, bcd,
                 multiply, divides, check, conditions):
        for group in part():
            group.write(directory)
            total += len(group.vectors)
    print(f"{total} vectors")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(Path(sys.argv[1]))
