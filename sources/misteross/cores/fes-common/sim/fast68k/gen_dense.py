#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Like m68020/gen.py, but each test is a run of instructions that use few registers, often in a loop, so that they
depend on each other and the branch cache is at work.

  gen_dense.py IMAGE EXPECTED --count N --seed S
"""
import os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "m68020"))
import gen
import unicorn, unicorn.m68k_const
vars(gen).update({k: v for m in (unicorn, unicorn.m68k_const) for k, v in vars(m).items() if k.isupper() or k == "Uc" or k == "UcError"})
W = gen.w
PLAIN = [(n, f, k) for n, (f, k) in gen.KINDS.items() if n not in ("link", "unlk")]
MORE = {"move": 8, "alu_to_reg": 6, "movea": 2, "tst": 2, "lea": 3, "branch": 4, "movem": 1, "mul_long": 1, "div_long": 1, "div_word": 1, "bitfield": 1}


class Few(random.Random):
    """Three registers of eight most of the time."""
    few = None
    def randrange(self, a, *b):
        if a == 8 and not b and self.few and self.random() < 0.75: return self.choice(self.few)
        return super().randrange(a, *b)


def dense():
    R = gen.R
    if not isinstance(R, Few): R = gen.R = Few(R.getrandbits(32))
    R.few = [super(Few, R).randrange(8) for _ in range(3)]
    body = b""
    for _ in range(R.randrange(3, 14)):
        n, f, k = R.choices(PLAIN, [MORE.get(n, k) for n, f, k in PLAIN])[0]
        code, mask = f()
        if n == "div_word": code = bytes([code[0] & 0xFE]) + code[1:]      # signed ones can crash the model: 80000000 / -1
        if n == "div_long": code = code[:2] + bytes([code[2] & 0xF7]) + code[3:]
        body += code
        if mask != 31: body += W(0x44FC, R.getrandbits(5))              # no undefined flags for the next one
    R.few = None
    if R.random() < 0.4:
        body = W(0x31FC, R.randrange(1, 6), 0x7880) + body + W(0x5378, 0x7880, 0x6A00, -(len(body) + 6))
    return body, 31


gen.KINDS.clear(); gen.KINDS["dense"] = (dense, 1)
gen.main()
