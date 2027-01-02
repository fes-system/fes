#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Random coprocessor instructions, with both sides of the dialogue.

The model here follows chapter 10 of the MC68030 User's Manual and nothing of the
RTL. Every test loads all registers, runs one coprocessor instruction in user mode and stores
the registers and flags, as in gen.py. The image holds the list of accesses to the
coprocessor's registers that image_main.cpp plays and checks.
What needs the supervisor or ends in an exception is in copro.S.

  gen_cp.py IMAGE EXPECTED --count N --seed S [--only NAME]
"""
import argparse, random
import gen
from gen import w, l, snippet, special, CODE, ARENA, ARENA_SIZE, OUT

TAPE, TAPE_END = 0xC00000, 0xDFFF00
R = None
M32 = 0xFFFFFFFF


class Reject(Exception): pass


def sx(v, bits): v &= (1 << bits) - 1; return v - (1 << bits) if v >> (bits - 1) else v


class Test:
    """One instruction. body grows as the dialogue asks for more words."""
    def __init__(self, mem, at, regs, ccr, caar):
        self.mem, self.at, self.regs, self.ccr, self.caar = mem, at, list(regs), ccr, caar
        self.cp = R.randrange(1, 8)
        self.body, self.tape, self.writes, self.previous = b"", [], {}, None

    # The program and the memory.
    def scan(self): return self.at + len(self.body)
    def rd(self, a, n):
        a &= M32
        if not (ARENA <= a and a + n <= ARENA + ARENA_SIZE or 0x7000 <= a and a + n <= 0x7900 or CODE <= a and a + n <= self.at - 12):
            raise Reject
        return bytes(self.writes.get(a + i, self.mem[a + i]) for i in range(n))
    def wr(self, a, data):
        a &= M32
        if not (ARENA <= a and a + len(data) <= ARENA + ARENA_SIZE or 0x7000 <= a and a + len(data) <= 0x7900): raise Reject
        for i, b in enumerate(data): self.writes[a + i] = b
    def rl(self, a): return int.from_bytes(self.rd(a, 4), "big")

    # The coprocessor's registers.
    def cir(self, write, reg, data):
        self.tape.append(w(0x8000 | write << 14 | len(data) << 10 | self.cp << 5 | reg, 0) + data.ljust(4, b"\0"))
    def put(self, reg, data): self.cir(1, reg, data)
    def get(self, reg, n):
        data = R.randbytes(n); self.cir(0, reg, data); return data
    def respond(self, prim, ca=True, pc=None):
        """A response primitive. It says if the processor comes back for another."""
        pc = R.random() < 0.15 if pc is None else pc
        self.cir(0, 0, w(prim | ca << 15 | pc << 14))
        if pc: self.put(0x18, l(self.at))
    def to_cp(self, data):
        for i in range(0, len(data), 4): self.put(0x10, data[i:i + 4])
    def from_cp(self, n): return b"".join(self.get(0x10, min(4, n - i)) for i in range(0, n, 4))

    # Effective addresses.
    def ea(self, ir, n):
        """The address for n bytes; takes the extension words."""
        mode, r = ir >> 3 & 7, ir & 7
        step = 2 if r == 7 and n == 1 else n
        if mode == 2: return self.regs[8 + r]
        if mode == 3: a = self.regs[8 + r]; self.regs[8 + r] = a + step & M32; return a
        if mode == 4: self.regs[8 + r] = self.regs[8 + r] - step & M32; return self.regs[8 + r]
        base = self.regs[8 + r] if mode != 7 else self.scan()
        if mode == 5 or (mode == 7 and r == 2):
            d = R.randrange(-2000, 2000); self.body += w(d); return base + d & M32
        if mode == 7 and r == 0: a = 0x7000 + R.randrange(0x700); self.body += w(a); return a
        if mode == 7 and r == 1: a = ARENA + R.randrange(ARENA_SIZE); self.body += l(a); return a
        words = gen.full_ext(); self.body += words
        x = int.from_bytes(words[:2], "big"); rest = words[2:]
        i = self.regs[x >> 12]
        if not x & 0x800: i = sx(i, 16)
        i <<= x >> 9 & 3
        if not x & 0x100: return base + sx(x, 8) + i & M32
        def disp(size):
            nonlocal rest
            if size < 2: return 0
            v = sx(int.from_bytes(rest[:2 * size - 2], "big"), 16 * size - 16); rest = rest[2 * size - 2:]; return v
        if x & 0x80: base = 0
        if x & 0x40: i = 0
        bd = disp(x >> 4 & 3); od = disp(x & 3)
        if not x & 7: return base + bd + i & M32
        if x & 4: return self.rl(base + bd) + i + od & M32
        return self.rl(base + bd + i) + od & M32

    # The primitives. Each one ends with the last thing that it does.
    def null(self, ca): self.respond(0x0800 | R.getrandbits(1) << 8 | R.getrandbits(2), True)
    def transfer_operation_word(self, ca):
        self.respond(0x0700, ca); self.put(8, self.body[:2])
    def instruction_stream(self, ca):
        n = 2 * R.choice([0, 1, 1, 2, 2, 3, 5, 6, 12]); data = R.randbytes(n)
        self.respond(0x0F00 | n, ca); self.body += data; self.to_cp(data)
    def address(self, ca):
        if self.ir >> 3 & 7 in (0, 1, 3, 4) or self.ir & 0o77 > 0o71: raise Reject
        self.respond(0x0A00, ca); a = self.ea(self.ir, 0); self.put(0x1C, l(a)); self.previous = a
    def data(self, ca):
        mode, r = self.ir >> 3 & 7, self.ir & 7
        out = R.getrandbits(1)
        n = R.choice([1, 2, 4]) if mode < 2 else R.choice([1, 2, 3, 4, 5, 7, 8, 10, 12, 12, 16, 96, R.randrange(256)])
        control = mode in (2, 5, 6, 7) and (mode, r) != (7, 4); alterable = mode < 7 or r < 2
        if out and not alterable: raise Reject
        if (mode, r) == (7, 4) and n > 1: n &= ~1
        kinds = [(alterable and control, 0), (alterable and mode != 1, 1), (alterable and mode > 1, 2), (alterable, 3),
                 (control, 4), (mode != 1, 5), (mode > 1, 6), (True, 7)]
        self.respond(0x1000 | out << 13 | R.choice([k for ok, k in kinds if ok]) << 8 | n, ca)
        if mode < 2:
            x = self.ir & 15
            if not out: self.to_cp(l(self.regs[x])[4 - n:]); return
            data = int.from_bytes(self.from_cp(n), "big")
            if mode == 1: self.regs[x] = sx(data, 8 * n) & M32
            else: self.regs[x] = self.regs[x] >> 8 * n << 8 * n | data
        elif (mode, r) == (7, 4):
            data = R.randbytes(n + n % 2); self.body += data; self.to_cp(data[n % 2:])
        else:
            a = self.previous = self.ea(self.ir, n)
            if out: self.move_out(a, n)
            else: self.move_in(a, n)
    def move_in(self, a, n): self.to_cp(self.rd(a, n))
    def move_out(self, a, n):
        for i in range(0, n, 4): self.wr(a + i, self.get(0x10, min(4, n - i)))
    def previous_address(self, ca):
        if self.previous is None: raise Reject
        n = R.randrange(20); self.respond(0x2000 | n, ca); self.move_out(self.previous, n)
    def given_address(self, ca):
        a = l(ARENA + R.randrange(ARENA_SIZE - 300)); n = R.choice([1, 2, 4, 8, 12, R.randrange(256)]); out = R.getrandbits(1)
        self.respond(0x0500 | out << 13 | n, ca); self.cir(0, 0x1C, a); a = int.from_bytes(a, "big")
        if out: self.move_out(a, n)
        else: self.move_in(a, n)
    def stack(self, ca):
        n = R.choice([1, 2, 4]); out = R.getrandbits(1); self.respond(0x0E00 | out << 13 | n, ca)
        a = self.ea(0o47 if out else 0o37, n)
        if out: self.move_out(a, n)
        else: self.move_in(a, n)
    def register(self, ca):
        x = R.randrange(16); out = R.getrandbits(1); self.respond(0x0C00 | out << 13 | x, ca)
        if out: self.regs[x] = int.from_bytes(self.get(0x10, 4), "big")
        else: self.put(0x10, l(self.regs[x]))
    def control_register(self, ca):
        code, out = R.choice([(0x802, 1), (0x802, 0), (0x800, 1), (0x800, 0), (0x801, 0), (0x804, 0)])
        self.respond(0x0D00 | out << 13, ca); self.cir(0, 0x14, w(code))
        if out:
            v = int.from_bytes(self.get(0x10, 4), "big")
            if code == 0x800: self.regs[15] = v
            else: self.caar = v
        else: self.put(0x10, l({0x800: self.regs[15], 0x801: 0, 0x802: self.caar, 0x804: 0x7F0000}[code]))
    def registers(self, ca):
        out = R.getrandbits(1); self.respond(0x0600 | out << 13, ca)
        mask = R.getrandbits(16) & R.getrandbits(16); self.cir(0, 0x14, w(mask))
        for x in range(16):
            if mask >> x & 1:
                if out: self.regs[x] = int.from_bytes(self.get(0x10, 4), "big")
                else: self.put(0x10, l(self.regs[x]))
    def coprocessor_registers(self, ca):
        mode, r = self.ir >> 3 & 7, self.ir & 7; out = R.getrandbits(1)
        if mode < 2 or (mode, r) == (7, 4) or (out and (mode == 3 or (mode == 7 and r > 1))) or (not out and mode == 4): raise Reject
        n = 2 * R.choice([1, 2, 4, 6, 6, 6, 5, 3]); mask = R.getrandbits(8) & R.getrandbits(8)
        if R.getrandbits(1): mask <<= 8
        self.respond(0x0100 | out << 13 | n, ca)
        x = 8 + r
        a = self.regs[x] if mode in (3, 4) else self.ea(self.ir, 0)
        self.cir(0, 0x14, w(mask))
        for _ in range(bin(mask).count("1")):
            if mode == 4: a = a - n
            if out: self.move_out(a, n)
            else: self.move_in(a, n)
            if mode == 4: self.regs[x] = a & M32
            else: a += n
        if mode == 3: self.regs[x] = a & M32
        self.previous = None                                  # the manual does not say what it is now
    def status(self, ca):
        out, both = R.getrandbits(1), R.getrandbits(1); self.respond(0x0200 | out << 13 | both << 8, ca)
        if out:
            self.ccr = R.getrandbits(5); self.cir(0, 0x10, w(self.ccr))
            if both:
                skip = R.randbytes(2 * R.randrange(6)); self.body += skip; self.cir(0, 0x18, l(self.scan()))
        else:
            if both: self.put(0x18, l(self.scan()))
            self.put(0x10, w(self.ccr))

    def talk(self, names):
        for _ in range(R.choice([0, 0, 1, 1, 2, 3, 5])): getattr(self, R.choice(names))(True)

    # The instructions.
    def busy(self, reg, data):
        for _ in range(R.choice([0, 0, 0, 1, 2])):
            self.put(reg, data); self.respond(0x2400)
        self.put(reg, data)
    def general(self):
        self.ir = 0xF000 | self.cp << 9 | R.choice([R.randrange(0o72), 0o70 + R.randrange(5), R.randrange(0o20, 0o50)])
        command = w(R.getrandbits(16)); self.body = w(self.ir) + command
        self.busy(0x0A, command)
        self.talk(GENERAL)
        if R.random() < 0.5: self.respond(0x0800 | R.getrandbits(9) & 0x103, False)
        else: getattr(self, R.choice(GENERAL[2:]))(False)
    def condition(self, cond):
        self.busy(0x0E, cond); self.talk(CONDITIONAL)
        true = R.getrandbits(1); self.respond(0x0800 | true | R.getrandbits(1) << 8 | R.getrandbits(1) << 1, False); return true
    def branch(self):
        long = R.getrandbits(1); self.ir = 0xF080 | self.cp << 9 | long << 6 | R.getrandbits(6); self.body = w(self.ir)
        true = self.condition(w(self.ir)); base = self.scan(); far = 2 * R.randrange(1, 12)
        size = 4 if long else 2; self.body += l(size + far) if long else w(size + far)
        self.body += w(*[0x5240 + R.randrange(8) for _ in range(far // 2)]) if true else b""
        if not true: self.count(far)
    def count(self, far):
        """Instructions that a branch would have jumped over: ADDQ.W #1,An leaves the flags alone."""
        for _ in range(far // 2):
            r = R.randrange(8); self.body += w(0x5248 + r); self.regs[8 + r] = self.regs[8 + r] + 1 & M32
    def scc(self):
        m = R.choice([0o00, 0o20, 0o30, 0o40, 0o50, 0o60, 0o70]); self.ir = 0xF040 | self.cp << 9 | m | (R.randrange(8) if m != 0o70 else R.randrange(2))
        cond = w(R.getrandbits(16)); self.body = w(self.ir) + cond
        true = self.condition(cond); v = 255 * true
        if m: self.wr(self.ea(self.ir, 1), bytes([v]))
        else: r = self.ir & 7; self.regs[r] = self.regs[r] & ~255 | v
    def dbcc(self):
        r = R.randrange(8); self.ir = 0xF048 | self.cp << 9 | r; cond = w(R.getrandbits(16)); self.body = w(self.ir) + cond
        true = self.condition(cond); far = 2 * R.randrange(1, 12); self.body += w(2 + far)
        jump = False
        if not true:
            low = self.regs[r] - 1 & 0xFFFF; self.regs[r] = self.regs[r] & ~0xFFFF | low; jump = low != 0xFFFF
        if jump: self.body += w(*[0x5240 + R.randrange(8) for _ in range(far // 2)])
        else: self.count(far)
    def trapcc(self):                                                 # the trap itself is in copro.S
        mode = R.randrange(2, 5); self.ir = 0xF078 | self.cp << 9 | mode; cond = w(R.getrandbits(16)); self.body = w(self.ir) + cond
        self.busy(0x0E, cond); self.talk(CONDITIONAL); self.respond(0x0800, False)
        self.body += R.randbytes({2: 2, 3: 4, 4: 0}[mode])


CONDITIONAL = "null null instruction_stream given_address stack register control_register registers transfer_operation_word".split()
GENERAL = CONDITIONAL + "address data data data data previous_address previous_address coprocessor_registers coprocessor_registers status status".split()
KINDS = {"general": 10, "branch": 2, "scc": 2, "dbcc": 2, "trapcc": 1}


def main():
    global R
    p = argparse.ArgumentParser()
    p.add_argument("image"); p.add_argument("expected")
    p.add_argument("--count", type=int, default=3000); p.add_argument("--seed", type=int, default=1); p.add_argument("--only")
    o = p.parse_args()
    R = gen.R = random.Random(o.seed)
    image = bytearray(1 << 24)
    image[0:8] = l(0x7F0000) + l(0x500)
    # MOVEQ #1,D0; MOVEC D0,CACR; the list of the coprocessor; CAAR; user mode.
    start = w(0x7001, 0x4E7B, 2, 0x7001, 0x4E7B, 0x802, 0x23FC) + l(TAPE) + l(0xFFFF80) + w(0x46FC, 0, 0x4EF9) + l(CODE)
    image[0x500:0x500 + len(start)] = start; image[0x528:0x52A] = w(0x4E73)
    for v in range(24, 32): image[4 * v:4 * v + 4] = l(0x528)
    for i in range(ARENA_SIZE + 0x4000): image[ARENA - 0x2000 + i] = R.getrandbits(8) if R.random() < 0.8 else 0
    for i in range(ARENA, ARENA + ARENA_SIZE, 4):
        if R.random() < 0.6: image[i:i + 4] = l(ARENA + 0x1000 + R.randrange(ARENA_SIZE - 0x2000))
    memory = bytearray(image); writer = {}
    names = list(KINDS) if not o.only else o.only.split(",")
    at, out, tape, tests, tapes, rejected, caar = CODE, OUT, TAPE, [], [], 0, 1
    while len(tests) < o.count:
        name = R.choices(names, [KINDS[n] for n in names])[0]
        regs = [(special() if R.random() < 0.6 else R.randrange(-2000, 2000)) & M32 for _ in range(8)]
        regs += [ARENA + 0x4000 + R.randrange(0x8000) for _ in range(8)]; regs[15] &= ~1
        ccr = R.getrandbits(5)
        t = Test(memory, at + 12, regs, ccr, caar)
        try: getattr(t, name)()
        except Reject: rejected += 1; continue
        code = snippet(at, t.body, 31, regs, ccr, out); spoken = b"".join(t.tape)
        if at + len(code) > ARENA - 0x3000 or tape + len(spoken) > TAPE_END: break
        caar = t.caar
        image[at:at + len(code)] = code; memory[at:at + len(code)] = code
        image[tape:tape + len(spoken)] = spoken; tapes.append(tape); tape += len(spoken)
        for a, b in t.writes.items(): memory[a] = b; writer[a] = len(tests)
        memory[out:out + 66] = b"".join(l(v) for v in t.regs) + w(t.ccr)
        tests.append((name, at, out, t.body, len(code))); at += len(code); out += 68
    end = w(0x33FC, 1) + l(0xFFFFF0) + w(0x60FE)
    image[at:at + len(end)] = end; memory[at:at + len(end)] = end
    open(o.image, "wb").write(image); open(o.expected, "wb").write(memory)
    with open(o.expected + ".list", "w") as f:
        for t in tests: print(t[0], hex(t[1]), hex(t[2]), t[3].hex(), t[4], file=f)
    with open(o.expected + ".writers", "w") as f:
        for a, t in writer.items(): print(hex(a), t, file=f)
    with open(o.expected + ".tapes", "w") as f:                        # to find the test of a tape address
        for t, a in zip(tests, tapes): print(hex(a), hex(t[1]), file=f)
    print(f"{len(tests)} tests, {(tape - TAPE) // 8} accesses to the coprocessor, {rejected} rejected")


main()
