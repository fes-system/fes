#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Random programs for the fast 680x0's FPU, and the memory that they have to leave.

Runs of instructions that a 68040 has in hardware, with few registers, so that they depend on each other and overtake each
other; and single ones with exceptions enabled. The programs and the exact model are the 68882's (../m68882).

  gen_fpu.py IMAGE EXPECTED HANDLERS --count N --seed S
"""
import argparse, os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "m68882"))
import gen, model as M
from gen import w, l, x96

LOG, LOG_AT = 0xD78000, 0xD7FE00
# Opcode: the 68882's operation and the precision that it asks for, or None for FPCR's.
OPS = {0x00: (0, None), 0x04: (4, None), 0x18: (0x18, None), 0x1A: (0x1A, None), 0x20: (0x20, None), 0x22: (0x22, None), 0x23: (0x23, None), 0x24: (0x24, None), 0x27: (0x27, None), 0x28: (0x28, None),
       0x38: (0x38, None), 0x3A: (0x3A, None), 0x40: (0, 1), 0x41: (4, 1), 0x44: (0, 2), 0x45: (4, 2), 0x58: (0x18, 1), 0x5A: (0x1A, 1), 0x5C: (0x18, 2), 0x5E: (0x1A, 2),
       0x60: (0x20, 1), 0x62: (0x22, 1), 0x63: (0x23, 1), 0x64: (0x20, 2), 0x66: (0x22, 2), 0x67: (0x23, 2), 0x68: (0x28, 1), 0x6C: (0x28, 2)}

raw_extended = gen.extended


def normal():
    """FMOVEM loads an unnormal number as the normal one of the same value: the registers hold nothing else."""
    x = raw_extended(); s, e, m = x >> 79, x >> 64 & 0x7FFF, x & M.M64
    while e not in (0, 0x7FFF) and m and not m >> 63: m <<= 1; e -= 1
    return M.pack(s, e if m or e == 0x7FFF else 0, m)


gen.extended = normal


class Dense(gen.Programs):
    def exceptions(self, exc, pc):
        self.fpsr = self.fpsr & 0xFFFF00FF | exc << 8; iop, inex = exc & 0xE0, exc & 0x13
        self.fpsr |= (iop != 0) << 7 | (exc & 0x10) << 2 | (exc & 0x0A == 0x0A) << 5 | (exc & 4) << 2 | (inex != 0) << 3
        self.fpiar = pc; enabled = exc & self.fpcr >> 8
        if enabled:                                                         # taken by the next FPU instruction, before it
            vector = next(v for bit, v in ((0x40, 54), (0x20, 52), (0x10, 53), (0x08, 51), (0x04, 50), (0x03, 49)) if enabled & bit)
            assert not self.due; self.due = vector

    def fpu(self, pc):
        if self.due: self.write(self.log, w(4 * self.due)); self.write(self.log + 2, l(pc)); self.log += 6; self.due = 0

    def one(self, few):
        R = gen.R; code = R.choices(list(OPS), [4 if o in (0x22, 0x23, 0) else 1 for o in OPS])[0]; op, forced = OPS[code]
        prec = self.prec if forced is None else forced
        memory = R.random() < .4; ps, pd = R.choice(few), R.choice(few); fmt = R.choice([M.L, M.S, M.X, M.W, M.D, M.D, M.B])
        if memory:
            s = raw_extended(); data = x96(s) if fmt == M.X else M.store(fmt, s, 0, 0)[0] if fmt in (M.S, M.D) and R.random() < .8 else R.randbytes(M.SIZE[fmt])
            v, exc = M.load(fmt, data, self.mode)
            f, ext, _ = self.ea(M.SIZE[fmt], data, "ind post pre disp index abs imm" + " dn dn" * (M.SIZE[fmt] <= 4)); self.registers()
        else: v = M.unpack(self.fp[ps])
        r = M.arithmetic(op, v, self.fp[pd], prec, self.mode); pc = self.at; self.fpu(pc)
        if memory: self.emit(w(0xF200 | f, 0x4000 | fmt << 10 | pd << 7 | code) + ext)
        else: self.emit(w(0xF200, ps << 10 | pd << 7 | code))
        if r["write"] and not r["exc"] & self.fpcr >> 8 & (M.SNAN | M.OPERR | M.DZ): self.fp[pd] = r["result"]
        self.fpsr = self.fpsr & 0x00FFFFFF | (r["cc"] & (13 if op == 0x38 else 15)) << 24; self.exceptions(r["exc"], pc)

    def out_one(self, few):
        R = gen.R; fmt = R.choice([M.L, M.S, M.X, M.W, M.D, M.D, M.B]); n = R.choice(few)
        f, ext, a = self.ea(M.SIZE[fmt], None, "ind post pre disp index abs" + " dn dn" * (M.SIZE[fmt] <= 4)); self.registers()
        pc = self.at; self.fpu(pc); self.emit(w(0xF200 | f, 0x6000 | fmt << 10 | n << 7) + ext); data, exc = M.store(fmt, self.fp[n], 0, self.mode)
        if a is None:
            self.d[0] = self.d[0] >> 8 * len(data) << 8 * len(data) | int.from_bytes(data, "big")
            b = self.place(b"", 4); self.write(b, l(self.d[0])); self.emit(w(0x23C0) + l(b))
        else: self.write(a, data)
        self.exceptions(exc, pc)

    def branch(self):
        """Over an integer instruction, or not. D1 counts."""
        R = gen.R; p = R.randrange(32); n, z, u = self.fpsr >> 27 & 1, self.fpsr >> 26 & 1, self.fpsr >> 24 & 1
        true = [0, z, not (u or z or n), z or not (u or n), n and not (u or z), z or (n and not u), not (u or z), not u,
                u, u or z, u or not (n or z), u or z or not n, u or (n and not z), u or z or n, not z, 1][p & 15]
        self.emit(w(0xF280 | p, 4, 0x5282)); self.count += not true
        if p & 16 and u: self.fpsr |= 0x8080

    def dense(self, enable=0, length=0):
        R = gen.R; few = R.sample(range(8), R.choice([2, 3, 4])); self.mode, self.prec = R.randrange(4), R.randrange(3); self.count = 0
        self.a0 = self.a1 = self.due = 0; self.begin({i: gen.extended() for i in few}, enable << 8 | self.prec << 6 | self.mode << 4, R.getrandbits(28) & 0x0FFFFFF8)
        self.emit(w(0x7400)); self.registers()
        for _ in range(length or R.randrange(2, 16)): R.choices([lambda: self.one(few), lambda: self.out_one(few), self.branch], [6, 1.5, 1])[0]() if not enable else R.choice([self.one, self.out_one])(few)
        self.emit(w(0x23C2) + l(self.out + 116)); self.write(self.out + 116, l(self.count))
        self.fpu(self.at); self.end(f"dense{bool(enable)}")


def main():
    p = argparse.ArgumentParser()
    p.add_argument("image"); p.add_argument("expected"); p.add_argument("handlers"); p.add_argument("--count", type=int, default=3000); p.add_argument("--seed", type=int, default=1)
    o = p.parse_args(); R = gen.R = random.Random(o.seed)
    image = bytearray(1 << 24); handlers = open(o.handlers, "rb").read()[:0x400]
    image[0:8] = l(0x7F0000, 0x500)
    for v in list(range(24, 32)) + list(range(48, 55)): image[4 * v:4 * v + 4] = l(gen.HANDLERS + (0 if v < 32 else 0x100))
    image[gen.HANDLERS:gen.HANDLERS + len(handlers)] = handlers; image[LOG_AT:LOG_AT + 5] = l(LOG) + b"\1"
    t = Dense(image); t.log = LOG
    kinds = [(t.dense, 10), (lambda: t.dense(R.getrandbits(7) or 64, R.randrange(1, 4)), 1), (lambda: t.several(0), 1), (lambda: t.controls(0), 1), (lambda: t.condition(0), 1)]
    while len(t.tests) < o.count and t.at < 0x5FF000 and t.data < gen.OUT - 0x2000 and t.out < LOG - 0x1000 and t.log < LOG_AT - 200: R.choices([k for k, _ in kinds], [n for _, n in kinds])[0]()
    t.emit(w(0xF280, 0, 0x33FC, 1) + l(0xFFFFF0) + w(0x60FE))
    open(o.image, "wb").write(image)
    with open(o.expected, "w") as f:
        for name, at, out, _ in t.tests: print(name, f"{at:x} {out:x}", bytes(t.memory.pop(out + i) for i in range(gen.OUT_SIZE - 4)).hex(), "0,0,0,0,0,0,0,0", file=f)
        a = sorted(t.memory); i = 0
        while i < len(a):
            j = i
            while j + 1 < len(a) and a[j + 1] == a[j] + 1: j += 1
            print("memory", f"{a[i]:x} {a[i]:x}", bytes(t.memory[k] for k in a[i:j + 1]).hex(), "-", file=f); i = j + 1
    print(f"{len(t.tests)} tests")


if __name__ == "__main__": main()
