#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Random programs for the 68030 with the FES 68882, and the memory that they have to leave.

Every test loads registers, runs one FPU instruction in user mode, waits for its exceptions with FNOP and
stores all registers. model.py says what they are. The handlers are in handlers.S.

  gen.py IMAGE EXPECTED HANDLERS --count N --seed S [--only NAME]
"""
import argparse, random
import model as M

CODE, DATA, OUT, OUT_SIZE, LOG, LOG_AT = 0x10000, 0x800000, 0xA00000, 120, 0xD80000, 0xFFFE00
HANDLERS = 0xC00
R = None


def w(*a): return b"".join((x & 0xFFFF).to_bytes(2, "big") for x in a)
def l(*a): return b"".join((x & 0xFFFFFFFF).to_bytes(4, "big") for x in a)
def x96(v): return (v >> 64 << 80 | v & M.M64).to_bytes(12, "big")


def extended():
    """A number, with a taste for the difficult ones."""
    c, s = R.random(), R.getrandbits(1)
    m = R.choice([1 << 63, M.M64, 1 << 63 | 1, R.getrandbits(64) | 1 << 63, R.getrandbits(64) | 1 << 63, (R.getrandbits(24) | 1 << 23) << 40,
                  (R.getrandbits(53) | 1 << 52) << 11, (R.getrandbits(8) | 128) << 56])
    if c < .04: return M.pack(s, 0, 0)
    if c < .08: return M.pack(s, 0x7FFF, 0)
    if c < .12: return M.pack(s, 0x7FFF, R.getrandbits(64) | 1)
    if c < .15: return M.pack(s, 0, R.getrandbits(R.randrange(1, 64)))
    if c < .18: return M.pack(s, R.randrange(0x7FFF), m)
    if c < .21: return M.pack(s, R.choice([0, 1, 2, 0x7FFE, 0x7FFD, 0x3F6A, 0x3F80, 0x3F81, 0x407E, 0x407F, 0x3BCD, 0x3C00, 0x3C01, 0x43FE, 0x43FF]), m)
    if c < .23: return M.pack(s, R.randrange(1, 0x7FFE), m >> R.randrange(1, 60))
    if c < .60: return M.pack(s, 0x3FFF + R.randrange(-6, 7), m)
    if c < .75: i = R.randrange(1, 5000); return M.pack(s, 0x3FFE + i.bit_length(), i << 64 - i.bit_length())
    return M.pack(s, 0x3FFF + R.randrange(-70, 70), m)


def packed():
    if R.random() < .06: return bytes.fromhex(R.choice(["7FFF" + "0" * 20, "FFFF" + "0" * 20, "7FFF00004000000000000001", "7FFF00000000000000000001", "8" + "0" * 23]))
    e = R.choice([R.randrange(1000), R.randrange(30)])
    d = R.randrange(10 ** 17) if R.random() < .7 else R.randrange(100) * 10 ** R.randrange(15)
    return bytes.fromhex(f"{R.getrandbits(2) << 2:x}{e:03d}000{d:017d}")


class Programs:
    def __init__(self, image):
        self.image, self.memory = image, {}                             # memory: what the tests write
        self.at, self.out, self.data = CODE, OUT, DATA
        self.fp, self.loose = [M.DEFAULT_NAN] * 8, [0] * 8
        self.fpcr = self.fpsr = self.fpiar = 0; self.log, self.tests = LOG, []

    def emit(self, code): self.image[self.at:self.at + len(code)] = code; self.at += len(code)

    def place(self, data, size=0):
        """A fresh piece of memory, anywhere on its long word."""
        a = self.data + R.randrange(4); self.data += (len(data) or size) + 8 & ~3
        self.image[a:a + len(data)] = data; return a

    def begin(self, load, fpcr=0, fpsr=0):
        """Loads FPCR, FPSR and the registers in `load`, a dictionary."""
        self.start = self.at
        self.emit(w(0xF23C, 0x9800) + l(fpcr, fpsr)); self.fpcr, self.fpsr = fpcr, fpsr
        if load:
            names = sorted(load); a = self.place(b"".join(x96(load[n]) for n in names))
            self.emit(w(0xF239, 0xD000 | sum(128 >> n for n in names)) + l(a))
            for n in names: self.fp[n] = load[n]; self.loose[n] = 0
        self.d = [R.getrandbits(32), R.randrange(-1000, 1000) & 0xFFFFFFFF]

    def ea(self, size, data=None, modes="ind post pre disp index abs"):
        """An addressing mode for `size` bytes: (field, extension words, address or None). Sets D0, A0 and what A0 is afterwards."""
        m = R.choice(modes.split()); self.a0 = self.a1 = R.randrange(1 << 24)
        if m == "dn":
            if data is not None: self.d[0] = int.from_bytes(data + l(self.d[0])[len(data):], "big") if size == 4 else self.d[0] >> 8 * size << 8 * size | int.from_bytes(data, "big")
            return 0o00, b"", None
        if m == "imm": return 0o74, b"\0" * (size & 1) + data, None
        a = self.place(data or b"", size); self.a0 = self.a1 = a
        if m == "ind": return 0o20, b"", a
        if m == "post": self.a1 = a + size; return 0o30, b"", a
        if m == "pre": self.a0 = a + size; return 0o40, b"", a
        if m == "disp": k = R.randrange(-4000, 4000); self.a0 = self.a1 = a - k; return 0o50, w(k), a
        if m == "index":
            k, sc = R.randrange(-128, 128), R.randrange(4); i = M.signed(self.d[1], 32)
            self.a0 = self.a1 = a - k - (i << sc) & 0xFFFFFFFF; return 0o60, w(0x1800 | sc << 9 | k & 255), a
        return 0o71, l(a), a

    def registers(self): self.emit(w(0x203C) + l(self.d[0]) + w(0x223C) + l(self.d[1]) + w(0x207C) + l(self.a0))

    def exceptions(self, exc, pc, mid=False):
        """The exceptions of an instruction at pc: FPSR, and what the handler writes down."""
        self.fpsr = self.fpsr & 0xFFFF00FF | exc << 8
        iop, inex = exc & 0xE0, exc & 0x13
        self.fpsr |= (iop != 0) << 7 | (exc & 0x10) << 2 | (exc & 0x0A == 0x0A) << 5 | (exc & 4) << 2 | (inex != 0) << 3
        enabled = exc & self.fpcr >> 8
        if self.fpcr >> 8: self.fpiar = pc
        if enabled:
            vector = next(v for bit, v in ((0x40, 54), (0x20, 52), (0x10, 53), (0x08, 51), (0x04, 50), (0x03, 49)) if enabled & bit)
            self.write(self.log, w((0x9000 if mid else 0) + 4 * vector) + l(self.at)); self.log += 6

    def write(self, a, data):
        for i, b in enumerate(data): self.memory[a + i] = b

    def end(self, name, d0=None):
        """FNOP takes an exception that is pending. Then everything is stored."""
        self.emit(w(0xF280, 0) + w(0x23C0) + l(self.out) + w(0x23C8) + l(self.out + 4) + w(0xF239, 0xBC00) + l(self.out + 8) + w(0xF239, 0xF0FF) + l(self.out + 20))
        self.write(self.out, l(self.d[0] if d0 is None else d0, self.a1, self.fpcr, self.fpsr, self.fpiar) + b"".join(x96(v) for v in self.fp))
        self.tests.append((name, self.start, self.out, self.loose[:])); self.out += OUT_SIZE

    # The tests. ----------------------------------------------------------------------
    def control(self):
        enable = R.getrandbits(7) & R.getrandbits(7) if R.random() < 0.25 else 0    # BSUN is in fpu.S
        self.mode, self.prec = R.randrange(4), R.randrange(3)
        return enable << 8 | self.prec << 6 | self.mode << 4

    def arithmetic(self, op):
        s, d = extended(), extended()
        if R.random() < .1: s = d
        ps, pd = R.sample(range(8), 2) if R.random() < .95 else [R.randrange(8)] * 2
        if ps == pd: s = d
        memory = R.random() < .5
        fmt = R.choice([M.L, M.S, M.X, M.P, M.W, M.D, M.B]); exc = 0
        if memory:
            data = packed() if fmt == M.P else x96(s) if fmt == M.X else M.store(fmt, s, 0, 0)[0] if fmt in (M.S, M.D) and R.random() < .8 else R.randbytes(M.SIZE[fmt])
        fpcr = self.control(); v = M.unpack(s)
        if memory: v, exc = M.load(fmt, data, self.mode)
        if op in M.TRIGONOMETRIC and v.kind == "num" and v.m.bit_length() + v.e > 62: return        # README.md, "What differs"
        r = M.arithmetic(op, v, d, self.prec, self.mode, exc)
        if r["tolerance"] and self.prec and r["exc"] & M.UNFL: return           # one unit in the last place is more there
        self.begin({ps: s, pd: d}, fpcr, R.getrandbits(28) & 0x0FFFFFF8)
        self.a0 = self.a1 = 0; cosine = op & 7
        if memory: f, ext, _ = self.ea(M.SIZE[fmt], data, "ind post pre disp index abs imm" + " dn dn" * (M.SIZE[fmt] <= 4))
        self.registers(); pc = self.at
        if memory: self.emit(w(0xF200 | f, 0x4000 | fmt << 10 | pd << 7 | op) + ext)
        else: self.emit(w(0xF200, ps << 10 | pd << 7 | op))
        blocked = r["exc"] & fpcr >> 8 & (M.SNAN | M.OPERR | M.DZ)
        loose = (1, 1 << 40, 1 << 11)[self.prec] if r["tolerance"] else 0
        if r["write"] and not blocked:
            if "cosine" in r: self.fp[cosine] = r["cosine"]; self.loose[cosine] = loose
            self.fp[pd] = r["result"]; self.loose[pd] = loose
        self.fpsr = self.fpsr & 0x00FFFFFF | r["cc"] << 24
        if r["quotient"] is not None: self.fpsr = self.fpsr & 0xFF00FFFF | r["quotient"] << 16
        self.exceptions(r["exc"], pc); self.end(f"op{op:02x}")

    def store(self, _):
        fmt = R.choice([M.L, M.S, M.X, M.P, M.P, M.PD, M.W, M.D, M.B]); n, v = R.randrange(8), extended()
        k = R.randrange(-64, 64) if R.random() < .3 else R.randrange(-5, 19)
        self.begin({n: v}, self.control(), R.getrandbits(28) & 0x0FFFFFF8)
        f, ext, a = self.ea(M.SIZE[fmt], None, "ind post pre disp index abs" + " dn dn" * (M.SIZE[fmt] <= 4))
        low = k & 127
        if fmt == M.PD: self.d[1] = self.d[1] & ~127 | low if f != 0o60 else self.d[1]; low = 1 << 4; k = M.signed(self.d[1] & 127, 7)
        elif fmt != M.P: low = 0
        self.registers(); pc = self.at; self.emit(w(0xF200 | f, 0x6000 | fmt << 10 | n << 7 | low) + ext)
        data, exc = M.store(fmt, v, k, self.mode); d0 = self.d[0]
        if a is None: d0 = d0 >> 8 * len(data) << 8 * len(data) | int.from_bytes(data, "big")
        else: self.write(a, data)
        self.exceptions(exc, pc, True); self.end(f"store{fmt}", d0)

    def constant(self, _):
        self.begin({}, self.control()); n = R.randrange(8); o = R.choice([0, 11, 12, 13, 14] + list(range(0x30, 0x40)))
        self.a0 = self.a1 = 0; self.registers(); pc = self.at; self.emit(w(0xF200, 0x5C00 | n << 7 | o))
        self.fp[n], exc = M.rounded(M.rom(o), self.prec, self.mode); self.loose[n] = 0
        self.fpsr |= M.cc_of(self.fp[n]) << 24; self.exceptions(exc, pc); self.end("constant")

    def condition(self, _):
        """FScc, FDBcc and FBcc: D0 tells."""
        self.begin({}, 0, R.getrandbits(28) & 0x0FFFFFF8); p = R.randrange(32); self.a0 = self.a1 = 0; self.registers()
        n, z, u = self.fpsr >> 27 & 1, self.fpsr >> 26 & 1, self.fpsr >> 24 & 1
        true = [0, z, not (u or z or n), z or not (u or n), n and not (u or z), z or (n and not u), not (u or z), not u,
                u, u or z, u or not (n or z), u or z or not n, u or (n and not z), u or z or n, not z, 1][p & 15]
        kind, d0 = R.randrange(4), self.d[0]
        if kind == 0: self.emit(w(0xF240, p)); d0 = d0 & ~255 | 255 * bool(true)
        elif kind == 1: self.emit(w(0xF280 | p, 4, 0x5280)); d0 += not true                       # over ADDQ.L #1,D0
        elif kind == 2: self.emit(w(0xF2C0 | p, 0, 6, 0x5280)); d0 += not true
        else:
            self.emit(w(0xF248, p, 4, 0x5280))
            if true: d0 += 1
            else:
                low = d0 - 1 & 0xFFFF; d0 = d0 & ~0xFFFF | low
                if low == 0xFFFF: d0 += 1
        if p & 16 and u: self.fpsr |= 0x8080
        self.end("condition", d0 & 0xFFFFFFFF)

    def several(self, _):
        """FMOVEM of data registers, with a fixed list or one in D1."""
        self.begin({i: extended() for i in range(8)}); regs = [i for i in range(8) if R.getrandbits(1)]
        load, dynamic = R.getrandbits(1), R.random() < .3
        data = [extended() for _ in regs]; size = 12 * len(regs)
        f, ext, a = self.ea(size, b"".join(map(x96, data)) if load else None, "ind disp index abs " + ("post" if load else "pre"))
        if f == 0o60: dynamic = False
        pre = f == 0o40; mask = sum((1 << i) if pre else 128 >> i for i in regs)
        if dynamic: self.d[1] = self.d[1] & ~255 | mask; mask = 0x10
        self.registers(); self.emit(w(0xF200 | f, 0xC000 | (not load) << 13 | (not pre) << 12 | dynamic << 11 | mask) + ext)
        if load:
            for i, v in zip(regs, data): self.fp[i] = v
        else: self.write(a, b"".join(x96(self.fp[i]) for i in regs))
        self.end("several")

    def controls(self, _):
        """FMOVE and FMOVEM of FPCR, FPSR and FPIAR."""
        self.begin({}, R.getrandbits(4) << 4, R.getrandbits(28) & 0x0FFFFFF8); which = R.randrange(1, 8); n = bin(which).count("1"); load = R.getrandbits(1)
        values = [R.getrandbits(8) & 0xF0, R.getrandbits(28) & 0x0FFFFFF8, R.getrandbits(32)]; regs = [i for i in range(3) if which & 4 >> i]
        f, ext, a = self.ea(4 * n, l(*(values[i] for i in regs)) if load else None, "ind disp index abs post pre" + " dn" * (n == 1) + " imm" * load)
        self.registers(); self.emit(w(0xF200 | f, 0x8000 | (not load) << 13 | which << 10) + ext); d0 = self.d[0]
        now = [self.fpcr, self.fpsr, self.fpiar]
        if load:
            for i in regs: now[i] = values[i]
            self.fpcr, self.fpsr, self.fpiar = now
        elif a is None: d0 = now[regs[0]]
        else: self.write(a, l(*(now[i] for i in regs)))
        self.end("controls", d0)


def main():
    global R
    p = argparse.ArgumentParser()
    p.add_argument("image"); p.add_argument("expected"); p.add_argument("handlers")
    p.add_argument("--count", type=int, default=3000); p.add_argument("--seed", type=int, default=1); p.add_argument("--only")
    o = p.parse_args(); R = random.Random(o.seed)
    image = bytearray(1 << 24); handlers = open(o.handlers, "rb").read()[:0x300]
    image[0:8] = l(0x7F0000, 0x500)
    for v in range(2, 64): image[4 * v:4 * v + 4] = l(HANDLERS + (0 if 24 <= v < 32 else 0x100 if 48 <= v < 55 else 0x200))
    image[HANDLERS:HANDLERS + len(handlers)] = handlers; image[LOG_AT:LOG_AT + 5] = l(LOG) + b"\1"
    start = w(0x7001, 0x4E7B, 2, 0x46FC, 0, 0x4EF9) + l(CODE); image[0x500:0x500 + len(start)] = start      # the cache, user mode
    t = Programs(image)
    kinds = {**{f"op{op:02x}": (t.arithmetic, 3 if op in M.DYADIC or op == 0 else 1) for op in M.OPS}, "store": (t.store, 25), "constant": (t.constant, 2),
             "condition": (t.condition, 6), "several": (t.several, 5), "controls": (t.controls, 5)}
    names = o.only.split(",") if o.only else list(kinds)
    while len(t.tests) < o.count and t.at < 0x5FF000 and t.data < OUT - 0x200:
        n = R.choices(names, [kinds[n][1] for n in names])[0]; kinds[n][0](int(n[2:], 16) if n[:2] == "op" else 0)
    t.emit(w(0x33FC, 1) + l(0xFFFFF0) + w(0x60FE))
    open(o.image, "wb").write(image)
    with open(o.expected, "w") as f:                                    # what the program writes, and how sure it is
        for name, at, out, loose in t.tests:
            print(name, f"{at:x} {out:x}", bytes(t.memory.pop(out + i) for i in range(OUT_SIZE - 4)).hex(), ",".join(map(str, loose)), file=f)
        a = sorted(t.memory); i = 0
        while i < len(a):
            j = i
            while j + 1 < len(a) and a[j + 1] == a[j] + 1: j += 1
            print("memory", f"{a[i]:x} {a[i]:x}", bytes(t.memory[k] for k in a[i:j + 1]).hex(), "-", file=f); i = j + 1
    print(f"{len(t.tests)} tests")


if __name__ == "__main__": main()
