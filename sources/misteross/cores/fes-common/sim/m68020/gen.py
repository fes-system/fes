#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Random 68020 instructions, with the results of an independent processor model.

The model is Unicorn (pip install unicorn), which is QEMU's 68020 as a library.
This script writes a memory image and the memory that the program leaves
behind. Every test loads all registers, runs one instruction and stores the
registers and flags, so the image runs on any 68020. Flags that Motorola calls
undefined are masked out by the program itself.

  gen.py IMAGE EXPECTED --count N --seed S [--only NAME]
"""
import argparse, random, struct, sys
if __name__ == "__main__":                 # gen_cp.py uses the rest of this without it
    from unicorn import *
    from unicorn.m68k_const import *

CODE, ARENA, ARENA_SIZE, OUT = 0x10000, 0x800000, 0x10000, 0xA00000
X, N, Z, V, C = 16, 8, 4, 2, 1
R = None


def w(*v): return b"".join(struct.pack(">H", x & 0xFFFF) for x in v)
def l(v): return struct.pack(">I", v & 0xFFFFFFFF)


DATA = "d (a) (a)+ -(a) d16 ix w l pc pcix #"
MEMALT = "(a) (a)+ -(a) d16 ix w l"
DALT = "d " + MEMALT
CTL = "(a) d16 ix w l pc pcix"
CTLALT = "(a) d16 ix w l"
ALL = "a " + DATA


def full_ext():
    """An extension word for an index mode, with what follows it."""
    da, reg, scale = R.getrandbits(1), R.randrange(8), R.randrange(4)
    if R.random() < 0.4:
        return w(da << 15 | reg << 12 | R.getrandbits(1) << 11 | scale << 9 | R.randrange(256))
    bs, is_ = int(R.random() < 0.3), int(R.random() < 0.3)
    bd = R.randrange(1, 4)
    iis = R.choice([0, 0, 1, 2, 3] if is_ else [0, 0, 1, 2, 3, 5, 6, 7])
    out = w(da << 15 | reg << 12 | R.getrandbits(1) << 11 | scale << 9 | 0x100 | bs << 7 | is_ << 6 | bd << 4 | iis)
    if bd == 2: out += w(R.randrange(-300, 300))
    if bd == 3: out += l(R.choice([R.randrange(-3000, 3000), ARENA + R.randrange(ARENA_SIZE)]))
    if iis & 3 == 2: out += w(R.randrange(-300, 300))
    if iis & 3 == 3: out += l(R.randrange(-3000, 3000))
    return out


def ea(modes, size):
    """(mode and register bits, extension words)"""
    m = R.choice(modes.split())
    r = R.randrange(8)
    a = R.randrange(7) if R.random() < 0.9 else 7
    return {"d": lambda: (r, b""), "a": lambda: (0o10 | a, b""), "(a)": lambda: (0o20 | a, b""),
            "(a)+": lambda: (0o30 | a, b""), "-(a)": lambda: (0o40 | a, b""),
            "d16": lambda: (0o50 | a, w(R.randrange(-2000, 2000))), "ix": lambda: (0o60 | a, full_ext()),
            "w": lambda: (0o70, w(0x7000 + R.randrange(0x800))),
            "l": lambda: (0o71, l(ARENA + R.randrange(ARENA_SIZE))),
            "pc": lambda: (0o72, w(R.randrange(-2000, 2000))), "pcix": lambda: (0o73, full_ext()),
            "#": lambda: (0o74, w(R.getrandbits(8)) if size == 0 else w(R.getrandbits(16)) if size == 1
                          else l(R.getrandbits(32)))}[m]()


def imm(size): return w(R.getrandbits(8)) if size == 0 else w(R.getrandbits(16)) if size == 1 else l(special())
def special():
    return R.choice([0, 1, 0xFFFFFFFF, 0x80000000, 0x7FFFFFFF, 0x8000, 0x7FFF, 0xFFFF, 0x80, 0x7F, 0xFF, 0xFFFF8000,
                     R.getrandbits(32), R.getrandbits(32), R.getrandbits(32), R.getrandbits(8), R.getrandbits(16),
                     -R.getrandbits(8) & 0xFFFFFFFF])


KINDS = {}
def kind(weight=1):
    def f(g): KINDS[g.__name__] = (g, weight); return g
    return f
# Each returns (code, mask of defined flags[, preparation of registers]).

@kind(6)
def move():
    s = R.randrange(3)
    e, x = ea(DATA if s == 0 else ALL, s)
    m, y = ea(DALT, s)
    return w((1, 3, 2)[s] << 12 | (m & 7) << 9 | (m >> 3) << 6 | e) + x + y, 31
@kind(1)
def movea():
    s = R.randrange(1, 3); e, x = ea(ALL, s)
    return w((1, 3, 2)[s] << 12 | R.randrange(8) << 9 | 1 << 6 | e) + x, 31
@kind(1)
def moveq(): return w(0x7000 | R.randrange(8) << 9 | R.randrange(256)), 31
@kind(3)
def alu_to_reg():
    s = R.randrange(3); op = R.choice([8, 9, 0xB, 0xC, 0xD])
    e, x = ea(DATA if s == 0 or op in (8, 0xC) else ALL, s)
    return w(op << 12 | R.randrange(8) << 9 | s << 6 | e) + x, 31
@kind(3)
def alu_to_mem():
    s = R.randrange(3); op = R.choice([8, 9, 0xC, 0xD, 0xB]); e, x = ea(DALT if op == 0xB else MEMALT, s)
    return w(op << 12 | R.randrange(8) << 9 | 0x100 | s << 6 | e) + x, 31
@kind(2)
def alu_addr():
    s = R.randrange(2); op = R.choice([9, 0xB, 0xD]); e, x = ea(ALL, s + 1)
    return w(op << 12 | R.randrange(8) << 9 | s << 8 | 3 << 6 | e) + x, 31
@kind(3)
def alu_imm():
    s = R.randrange(3); op = R.choice([0, 2, 4, 6, 0xA, 0xC]); e, x = ea(DALT + (" pc pcix" if op == 0xC else ""), s)
    return w(op << 8 | s << 6 | e) + imm(s) + x, 31
@kind(2)
def quick():
    s = R.randrange(3); e, x = ea(DALT if s == 0 else "a " + DALT, s)
    return w(0x5000 | R.randrange(8) << 9 | R.getrandbits(1) << 8 | s << 6 | e) + x, 31
@kind(2)
def unary():
    s = R.randrange(3); op = R.choice([0x40, 0x42, 0x44, 0x46]); e, x = ea(DALT, s)
    return w(op << 8 | s << 6 | e) + x, 31
@kind(1)
def tst():
    s = R.randrange(3); e, x = ea(ALL if s else DATA, s)
    return w(0x4A00 | s << 6 | e) + x, 31
@kind(2)
def extended():
    s = R.randrange(3); op = R.choice([0x9100, 0xD100])
    n = 8 if s else 7                                              # the model moves A7 by one for a byte
    return w(op | R.randrange(n) << 9 | s << 6 | R.getrandbits(1) << 3 | R.randrange(n)), 31
@kind(1)
def cmpm():
    s = R.randrange(3); n = 8 if s else 7
    return w(0xB108 | R.randrange(n) << 9 | s << 6 | R.randrange(n)), 31
@kind(2)
def bits():
    op = R.randrange(4)
    if R.getrandbits(1):
        e, x = ea(DATA if op == 0 else DALT, 0); return w(0x100 | R.randrange(8) << 9 | op << 6 | e) + x, 31
    e, x = ea(DALT + (" pc pcix" if op == 0 else ""), 0); return w(0x800 | op << 6 | e, R.randrange(256)) + x, 31
@kind(4)
def shift(): return w(0xE000 | R.getrandbits(12) & 0xF3F | R.randrange(3) << 6), 31
@kind(1)
def shift_mem():
    e, x = ea(MEMALT, 1)                      # rotates; the model mixes up the shifts, see program.S
    return w(0xE4C0 | R.randrange(4) << 8 | e) + x, 31
@kind(1)
def misc_reg(): return w(R.choice([0x4840, 0x4880, 0x48C0, 0x49C0]) | R.randrange(8)), 31
@kind(1)
def exg():
    return w(0xC100 | R.choice([0x40, 0x48, 0x88]) | R.randrange(8) << 9 | R.randrange(8)), 31
@kind(1)
def scc():
    e, x = ea(DALT, 0); return w(0x50C0 | R.randrange(16) << 8 | e) + x, 31
@kind(1)
def tas():
    e, x = ea(DALT, 0); return w(0x4AC0 | e) + x, 31
@kind(1)
def lea():
    e, x = ea(CTL, 2); return w(0x41C0 | R.randrange(8) << 9 | e) + x, 31
@kind(1)
def pea():
    e, x = ea(CTL, 2); return w(0x4840 | e) + x, 31
@kind(3)
def movem():
    s = R.getrandbits(1); mask = R.getrandbits(16) & R.getrandbits(16)
    if R.getrandbits(1):
        e, x = ea(CTL + " (a)+", 1 + s); return w(0x4C80 | s << 6 | e, mask) + x, 31
    e, x = ea(CTLALT + " -(a)", 1 + s); return w(0x4880 | s << 6 | e, mask) + x, 31
@kind(1)
def movep(): return w(0x108 | R.randrange(8) << 9 | R.randrange(4) << 6 | R.randrange(7), R.randrange(-2000, 2000)), 31
@kind(2)
def mul_word():
    e, x = ea(DATA, 1); return w(0xC0C0 | R.randrange(8) << 9 | R.getrandbits(1) << 8 | e) + x, 31
@kind(3)
def mul_long():
    a, b = R.sample(range(8), 2)
    e, x = ea(DATA, 2); return w(0x4C00 | e, a << 12 | R.getrandbits(2) << 10 | b) + x, 31
@kind(2)
def div_word():
    e, x = ea(DATA, 1); return w(0x80C0 | R.randrange(8) << 9 | R.getrandbits(1) << 8 | e) + x, "div"
@kind(3)
def div_long():
    a, b = R.sample(range(8), 2)
    if R.random() < 0.2: b = a
    e, x = ea(DATA, 2); return w(0x4C40 | e, a << 12 | R.getrandbits(2) << 10 | b) + x, "div"
@kind(4)
def bitfield():
    op = R.randrange(8)
    e, x = ea("d " + (CTL if op in (0, 1, 3, 5) else CTLALT), 0)
    o = R.randrange(32) if R.getrandbits(1) else 32 | R.randrange(8)
    if op == 5 and e < 8: o &= 31                                  # BFFFO: the model reduces the offset in Dn
    d = R.randrange(32) if R.getrandbits(1) else 32 | R.randrange(8)
    return w(0xE8C0 | op << 8 | e, (R.randrange(8) << 12 if op & 1 else 0) | o << 6 | d) + x, 31
@kind(1)
def cas():
    s = R.randrange(3); e, x = ea(MEMALT, s)
    if s == 0 and e in (0o37, 0o47): e ^= 1                        # the model moves A7 by one
    return w(0x08C0 | (s + 1) << 9 | e, R.randrange(8) << 6 | R.randrange(8)) + x, 31
@kind(1)
def cmp2():
    s = R.randrange(3); e, x = ea(CTL, s); return w(0x00C0 | s << 9 | e, R.randrange(16) << 12) + x, X | Z | C
@kind(1)
def link():                                                        # the model gets A7 wrong
    if R.getrandbits(1): return w(0x4E50 | R.randrange(7), R.randrange(-3000, 3000)), 31
    return w(0x4808 | R.randrange(7)) + l(R.randrange(-3000, 3000)), 31
@kind(1)
def unlk(): return w(0x4E58 | R.randrange(7)), 31          # the model gets A7 wrong
@kind(1)
def ccr():
    if R.getrandbits(1): return w(R.choice([0x003C, 0x023C, 0x0A3C]), R.getrandbits(8)), 31
    e, x = ea(DATA, 1); return w(0x44C0 | e) + x, 31
@kind(1)
def from_ccr():
    e, x = ea(DALT, 1); return w(0x42C0 | e) + x, 31
@kind(2)
def bcd():
    x, y = R.sample(range(8), 2)
    digits = lambda: R.randrange(10) << 4 | R.randrange(10)
    set_ = lambda r, v: w(0x103C | r << 9, v)
    flags = w(0x44FC, R.getrandbits(5))
    op = R.choice([0xC100, 0x8100])
    if R.getrandbits(1): return set_(x, digits()) + set_(y, digits()) + flags + w(op | x << 9 | y), X | Z | C
    return set_(x, digits()) + flags + w(0x4800 | x), X | Z | C
@kind(2)
def branch():
    k = R.randrange(3); body = w(0x7055, 0x7266)
    c = R.choice([0] + list(range(2, 16)))
    return (w(0x6004 | c << 8) if k == 0 else w(0x6000 | c << 8, 6) if k == 1 else w(0x60FF | c << 8) + l(8)) + body, 31
@kind(1)
def dbcc(): return w(0x50C8 | R.randrange(16) << 8 | R.randrange(8), 6, 0x7055, 0x7266), 31
@kind(1)
def calls():
    # bsr over a branch to an rts, rtr or rtd
    k = R.randrange(3)
    if k == 0: return w(0x6102, 0x6004, 0x7033, 0x4E75), 31
    if k == 1: return w(0x6102, 0x6006, 0x7033, 0x4E74, R.randrange(-500, 500) * 2), 31
    return w(0x487A, 10, 0x3F3C, R.getrandbits(5), 0x4E77, 0x7033, 0x7044), 31


def snippet(at, body, mask, regs, ccr_in, out):
    """Load registers from a table behind the code, run body, store at out."""
    save = w(0x42F9) + l(out + 64) + w(0x48F9, 0xFFFF) + l(out)         # MOVE CCR,out+64; MOVEM.L D0-A7,out
    save += w(0x0279, mask) + l(out + 64)                              # ANDI.W #mask,out+64
    size = 8 + 4 + len(body) + len(save)
    table = at + size + 6
    code = w(0x4CF9, 0xFFFF) + l(table) + w(0x44FC, ccr_in) + body + save + w(0x4EF9) + l(table + 64)
    return code + b"".join(l(v) for v in regs)


def main():
    global R
    p = argparse.ArgumentParser()
    p.add_argument("image"); p.add_argument("expected")
    p.add_argument("--count", type=int, default=20000); p.add_argument("--seed", type=int, default=1)
    p.add_argument("--only"); p.add_argument("--list")
    o = p.parse_args()
    R = random.Random(o.seed)
    uc = Uc(UC_ARCH_M68K, UC_MODE_BIG_ENDIAN)
    uc.ctl_set_cpu_model(UC_CPU_M68K_M68020)
    uc.mem_map(0, 1 << 24)
    image = bytearray(1 << 24)
    # Interrupts return at once. The tests run in user mode, so that interrupts
    # have a stack of their own.
    image[0:8] = l(0x7F0000) + l(0x500)
    for v in range(24, 32): image[4 * v:4 * v + 4] = l(0x510)
    image[0x500:0x510] = w(0x7001, 0x4E7B, 2, 0x46FC, 0, 0x4EF9) + l(CODE); image[0x510:0x512] = w(0x4E73)
    for i in range(ARENA_SIZE + 0x4000): image[ARENA - 0x2000 + i] = R.getrandbits(8) if R.random() < 0.8 else 0
    # Pointers for the memory indirect modes, all over the arena.
    for i in range(ARENA, ARENA + ARENA_SIZE, 4):
        if R.random() < 0.6: image[i:i + 4] = l(ARENA + 0x1000 + R.randrange(ARENA_SIZE - 0x2000))
    uc.mem_write(0, bytes(image))
    bad = []; writer = {}                                         # who wrote a byte last
    allowed = [0, 0]
    written = []                                                   # (address, old bytes) of the test
    def hook(u, access, addr, size, value, _):
        if access == UC_MEM_WRITE and addr < OUT: written.append((addr, bytes(u.mem_read(addr, size))))
        if ARENA <= addr and addr + size <= ARENA + ARENA_SIZE: return
        if access == UC_MEM_READ and allowed[0] <= addr and addr + size <= allowed[1]: return
        if OUT <= addr: return
        if 0x7000 <= addr and addr + size <= 0x7900: return
        bad.append(addr); u.emu_stop()
    uc.hook_add(UC_HOOK_MEM_READ | UC_HOOK_MEM_WRITE, hook)
    names = list(KINDS) if not o.only else o.only.split(",")
    weights = [KINDS[n][1] for n in names]
    at, out, count, tests, skipped = CODE, OUT, 0, [], 0
    while count < o.count:
        name = R.choices(names, weights)[0]
        body, mask = KINDS[name][0]()
        regs = [special() if R.random() < 0.6 else R.randrange(-2000, 2000) & 0xFFFFFFFF for _ in range(8)]
        regs += [ARENA + 0x4000 + R.randrange(0x8000) for _ in range(8)]
        regs = [v & 0xFFFFFFFF for v in regs]
        regs[15] &= ~1
        divide = mask == "div"
        code = snippet(at, body, 31 if divide else mask, regs, R.getrandbits(5), out)
        allowed[:] = [CODE, at + len(code)]
        def undo():
            for a, old in reversed(written): uc.mem_write(a, old)
            written.clear()
        written.clear()
        ok = False
        for attempt in range(2):
            uc.mem_write(at, code); uc.ctl_remove_cache(at, at + 512); bad.clear()
            uc.reg_write(UC_M68K_REG_SR, 0)
            try:
                uc.emu_start(at, at + len(code), count=400)
                ok = not bad and uc.reg_read(UC_M68K_REG_PC) == at + len(code)
            except UcError: ok = False
            if divide and ok and attempt == 0 and uc.mem_read(out + 65, 1)[0] & V:
                # An overflow leaves N and Z undefined. Once more, without them.
                code = snippet(at, body, X | V | C, regs, R.getrandbits(5), out)
                undo(); continue
            break
        if not ok:
            undo(); skipped += 1; continue
        image[at:at + len(code)] = code
        tests.append((name, at, out, body, len(code)))
        for a, old in written:
            for i in range(len(old)): writer[a + i] = count
        at += len(code); out += 68; count += 1
        if at > ARENA - 0x3000 or out > 0xFFF000: break
    end = w(0x33FC, 1) + l(0xFFFFF0) + w(0x60FE)
    image[at:at + len(end)] = end
    uc.mem_write(at, end)
    expected = bytearray(uc.mem_read(0, 1 << 24)); expected[0xFFFFF0:0xFFFFF2] = b"\0\1"
    open(o.image, "wb").write(image); open(o.expected, "wb").write(expected)
    with open(o.expected + ".list", "w") as f:
        for t in tests: print(t[0], hex(t[1]), hex(t[2]), t[3].hex(), t[4], file=f)
    with open(o.expected + ".writers", "w") as f:
        for a, t in writer.items(): print(hex(a), t, file=f)
    print(f"{count} tests, {skipped} rejected")


if __name__ == "__main__":
    main()
