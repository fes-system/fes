#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""The microprogram and the constants of the FES 68882: writes ../../rtl/m68882/m68882_rom.sv.

  ucode.py            write the file (needs pip install mpmath)
  ucode.py --check    fail if the file is not what this script writes

A microinstruction does one operation of m68882_engine.sv on registers of 80-bit significands.
Every routine below ends with a word marked `last`, whose result is rounded into the destination.
"""
import pathlib, sys
from mpmath import mp, mpf, floor, log, pi, exp, factorial, atan, frexp, ldexp, nint

mp.prec = 400
OUT = pathlib.Path(__file__).resolve().parents[2] / "rtl/m68882/m68882_rom.sv"
BIAS = 16383

# Constants. ---------------------------------------------------------------------------
consts, const_at = [], {}


def encode(v, jam=False, bits=80):
    """Sign, 18-bit exponent with bias 16383, 80-bit significand (rounded to nearest)."""
    v = mpf(v)
    if v == 0: return 0
    m, e = frexp(abs(v))                                      # m in [1/2, 1)
    q = int(nint(ldexp(m, bits))) << (80 - bits)
    if q >> 80: q >>= 1; e += 1
    if jam: q |= 1
    return (v < 0) << 98 | (e - 1 + BIAS) << 80 | q


def const(name, v, **kw):
    const_at[name] = len(consts); consts.append(encode(v, **kw))


def raw(name, e, m, sticky=1):
    """A constant of FMOVECR: 64 bits, and if there is more behind them."""
    const_at[name] = len(consts); consts.append(e << 80 | m << 16 | sticky)


def split(name, v):
    """v in two parts of 54 bits and one of 80, so that a product with 26 bits is exact."""
    for i in (1, 2):
        m, e = frexp(v); part = ldexp(floor(ldexp(m, 54)), e - 54)
        const(f"{name}{i}", part); v -= part
    const(f"{name}3", v)


# Tables come first, at multiples of 32: they are indexed with the low five bits of n.
ln2 = log(2)
for i in range(32): const(f"EXP{i}", mpf(2) ** (mpf(i) / 32))
for i in range(32):
    c = i if i >= 22 else i + 32
    const(f"LN{i}", log(mpf(c) / 32) if c <= 46 else 0)
for i in range(17): const(f"ATAN{i}", atan(mpf(i) / 16))
for i in range(13): const(f"P10_{i}", mpf(10) ** (2 ** i), jam=2 ** i > 34)
const("ONE", 1); const("PIO2", pi / 2)                                             # m68882_engine.sv knows these places
# The 68881's own constants. e, log2(e) and log10(2) are below their nearest value or above it as in Motorola's
# published constants for these offsets.
raw("K_PI", 0x4000, 0xC90FDAA22168C234, 0xC4C7); raw("K_LOG10_2", 0x3FFD, 0x9A209A84FBCFF798)
raw("K_E", 0x4000, 0xADF85458A2BB4A9A); raw("K_LOG2E", 0x3FFF, 0xB8AA3B295C17F0BB, 0xBE88)
raw("K_LOG10E", 0x3FFD, 0xDE5BD8A937287195); const("K_LN2", ln2, jam=True); const("K_LN10", log(10), jam=True)
for k in range(1, 17): const(f"F{k}", 1 / factorial(k))                          # exponential
for k in range(3, 23): const(f"S{k}", (-1) ** (k // 2) / factorial(k))           # sine and cosine
for k in range(3, 17, 2): const(f"T{k}", (-1) ** (k // 2) / mpf(k))              # arc tangent
for k in range(3, 15, 2): const(f"L{k}", 1 / mpf(k))                             # logarithm
c = ldexp(floor(ldexp(pi / 2, 79)), -79); const("PIO2_1", c); const("PIO2_2", pi / 2 - c)
split("LN2X_", ln2 / 32)
split("LG2X_", log(2, 10) / 32)
const("INVLN2X", 32 / ln2); const("LOG2_10X", 32 * log(10, 2))
const("LN2", ln2); const("LN10", log(10))
const("LOG2E", 1 / ln2); const("LOG10E", 1 / log(10)); const("LOG10_2", log(2, 10))
const("SQRT2", mpf(2) ** 0.5); const("HALF", 0.5); const("TWO", 2); const("TEN", 10); const("C17", 17)
const_at["HUGE"] = len(consts); consts.append((BIAS + 60000) << 80 | 1 << 79 | 1)
const_at["TINY"] = len(consts); consts.append((BIAS - 60000 & 0x3FFFF) << 80 | 1 << 79 | 1)
const_at["BELOW1"] = len(consts); consts.append((BIAS - 1) << 80 | (1 << 80) - 1)
assert len(consts) <= 256, len(consts)

# The assembler. ------------------------------------------------------------------------
OPS = "ADD MUL DIV SQRT MOD INT MOV XS SCI SCN EXPO NTOF MANT NADD BCDI BCDO BR CALL RET STC LDC".split()
CONDS = "ALWAYS NEG POS ZERO NONZERO GE LT BIT NOBIT".split()
REGS = {"S": 8, "D": 9, "R": 10, "YS": 11, "YC": 12, "Z": 13, "P": 14, "A": 15, "B": 16, "C": 17, "N": 18, "T": 19, "K": 20, "L": 21, "I": 22, "E": 23, "V": 24}
words, labels = [None] * 0x43, {}
RN, RZ, FPCR, INEXACT = 0, 1, 2, 4
# How the last word ends: 1 = its result can't be exact, 2 = single significand, 4 = quotient, 8 = compare, 16 = no result.
JAM, SGL, QUOTIENT, COMPARE, NONE = 1, 2, 4, 8, 16


def reg(x): return REGS[x] if isinstance(x, str) else x


def emit(op, dst="S", a="S", b=None, imm=0, last=None, idx=False, at=None):
    sa, sb, bv = 0, 0, 0
    if isinstance(a, str) and a[0] in "-|": sa = 1 if a[0] == "-" else 2; a = a.strip("-|")
    if isinstance(b, str):
        if b[0] == "-": sb = 1; b = b[1:]
        bv = 256 + const_at[b[1:]] if b[0] == "#" else REGS[b]
    elif b is not None: bv = b & 511
    w = [OPS.index(op), reg(dst), reg(a), sa, bv, sb, int(idx), last, imm]
    if at is None: words.append(w)
    else: assert words[at] is None; words[at] = w


def label(name): assert name not in labels, name; labels[name] = len(words)
def br(cond, target, a="S", b=None): emit("BR", dst=CONDS.index(cond), a=a, b=b, imm=target)
def jump(target, at=None): emit("BR", dst=0, imm=target, at=at)
def call(target): emit("CALL", imm=target)
def ret(): emit("RET")
def add(d, a, b, **k): emit("ADD", d, a, b, **k)
def mul(d, a, b, **k): emit("MUL", d, a, b, **k)
def div(d, a, b, **k): emit("DIV", d, a, b, **k)
def mov(d, a, **k): emit("MOV", d, a, **k)
def ldc(d, b, **k): emit("LDC", d, b=b, **k)
def horner(d, z, names):
    """d = names[0] + z * (names[1] + z * ...)"""
    mul(d, z, "#" + names[-1])
    for n in names[-2:0:-1]: add(d, d, "#" + n); mul(d, d, z)
    add(d, d, "#" + names[0])


# One-word instructions sit at their opcode; the others jump. S is the source and D the destination.
mov("R", "S", at=0x00, last=0)
emit("INT", "R", "S", imm=FPCR | INEXACT, at=0x01, last=0)
emit("INT", "R", "S", imm=RZ | INEXACT, at=0x03, last=0)
emit("SQRT", "R", "S", at=0x04, last=0)
mov("R", "|S", at=0x18, last=0)
mov("R", "-S", at=0x1A, last=0)
emit("MANT", "R", "S", at=0x1F, last=0)
div("R", "D", "S", at=0x20, last=0)
add("R", "D", "S", at=0x22, last=0)
mul("R", "D", "S", at=0x23, last=0)
div("R", "D", "S", at=0x24, last=SGL)
mul("R", "D", "S", at=0x27, last=SGL)
add("R", "D", "-S", at=0x28, last=0)
add("R", "D", "-S", at=0x38, last=COMPARE)
mov("R", "S", at=0x3A, last=COMPARE)
for code, name in {0x02: "SINH", 0x06: "LOGNP1", 0x08: "ETOXM1", 0x09: "TANH", 0x0A: "ATAN", 0x0C: "ASIN", 0x0D: "ATANH",
                   0x0E: "SIN", 0x0F: "TAN", 0x10: "ETOX", 0x11: "TWOTOX", 0x12: "TENTOX", 0x14: "LOGN", 0x15: "LOG10",
                   0x16: "LOG2", 0x19: "COSH", 0x1C: "ACOS", 0x1D: "COS", 0x1E: "GETEXP", 0x21: "MOD", 0x25: "REM",
                   0x26: "SCALE", 0x40: "PACKIN", 0x41: "PACKOUT", 0x42: "TOINT", **{0x30 + i: "SINCOS" for i in range(8)}}.items():
    jump(name, at=code)

label("GETEXP"); emit("EXPO", a="S"); emit("NTOF", "R", last=0)
label("SCALE"); emit("INT", "A", "S", imm=RZ); emit("SCN", "R", "D", imm=1, last=0)
label("TOINT"); emit("INT", "R", "S", imm=FPCR | INEXACT, last=NONE)

# Remainders. n is the quotient.
label("MOD"); emit("MOD", "A", "|D", "S"); emit("XS", "R", "A", "D", last=QUOTIENT)
label("REM"); emit("MOD", "A", "|D", "S"); mov("B", "|S"); emit("SCI", "C", "A", imm=1); add("C", "C", "-B")
br("NEG", "REM_LESS", "C"); br("NONZERO", "REM_MORE", "C"); br("NOBIT", "REM_LESS", b=0)
label("REM_MORE"); add("A", "A", "-B"); emit("NADD", imm=1)
label("REM_LESS"); emit("XS", "R", "A", "D", last=QUOTIENT)

# Sine and cosine: S = n * pi/2 + A, then both series. The remainder is exact for the first 80 bits of pi/2, and the
# rest of pi/2 is subtracted n times.
label("REDUCE"); mov("A", "S"); emit("INT", "N", "S", imm=RZ); br("LT", "KERNEL", "S", -1)
ldc("C", "#PIO2_1"); emit("MOD", "A", "|S", "C"); emit("SCI", "B", "A", imm=1); add("B", "B", "-C"); br("NEG", "REDUCE_LOW", "B")
add("A", "A", "-C"); emit("NADD", imm=1)
label("REDUCE_LOW"); emit("NTOF", "N"); emit("XS", "N", "N", "S"); emit("XS", "A", "A", "S"); mul("T", "N", "#PIO2_2"); add("A", "A", "-T"); emit("INT", "N", "N", imm=RZ)
label("KERNEL"); mul("Z", "A", "A")
horner("P", "Z", [f"S{k}" for k in range(3, 22, 2)]); mul("P", "P", "Z"); mul("P", "P", "A"); add("YS", "A", "P")
horner("P", "Z", [f"S{k}" for k in range(4, 23, 2)]); mul("P", "P", "Z"); add("P", "P", "-#HALF"); mul("P", "P", "Z"); add("YC", "P", "#ONE")
ret()
label("COS"); call("REDUCE"); emit("NADD", imm=1); jump("SINE")
label("SIN"); call("REDUCE")
label("SINE"); br("BIT", "SINE_C", b=0); br("BIT", "SINE_NS", b=1); mov("R", "YS", last=JAM)
label("SINE_NS"); mov("R", "-YS", last=JAM)
label("SINE_C"); br("BIT", "SINE_NC", b=1); mov("R", "YC", last=JAM)
label("SINE_NC"); mov("R", "-YC", last=JAM)
label("SINCOS"); call("REDUCE"); br("BIT", "SC_ODD", b=0); br("BIT", "SC_2", b=1)
emit("STC", a="YC"); mov("R", "YS", last=JAM)
label("SC_2"); emit("STC", a="-YC"); mov("R", "-YS", last=JAM)
label("SC_ODD"); br("BIT", "SC_3", b=1); emit("STC", a="-YS"); mov("R", "YC", last=JAM)
label("SC_3"); emit("STC", a="YS"); mov("R", "-YC", last=JAM)
label("TAN"); call("REDUCE"); br("BIT", "TAN_ODD", b=0); div("R", "YS", "YC", last=JAM)
label("TAN_ODD"); div("R", "-YC", "YS", last=JAM)

# Exponentials: S = n * ln2/32 + A, and 2^(n/32) comes from the table. V is the operand.
label("ETOX"); mov("V", "S"); call("EXP"); mov("R", "R", last=JAM)
label("EXP"); br("GE", "EXP_BIG", "V", 15); mul("N", "V", "#INVLN2X"); emit("INT", "N", "N", imm=RN); mov("A", "V")
for i in (1, 2): mul("T", "N", f"#LN2X_{i}"); add("A", "A", "-T")
label("EXP_A"); horner("P", "A", [f"F{k}" for k in range(1, 10)]); mul("P", "P", "A")
mul("R", "P", "#EXP0", idx=True); add("R", "R", "#EXP0", idx=True); emit("SCN", "R", "R", imm=0); ret()
label("EXP_BIG"); br("NEG", "EXP_TINY", "V"); ldc("R", "#HUGE"); ret()
label("EXP_TINY"); ldc("R", "#TINY"); ret()
label("TWOTOX"); mov("V", "S"); br("GE", "EXP_LIMIT", "S", 15); emit("SCI", "A", "S", imm=5); emit("INT", "N", "A", imm=RN)
add("A", "A", "-N"); br("ZERO", "TWO_EXACT", "A"); emit("SCI", "A", "A", imm=-5); mul("A", "A", "#LN2"); call("EXP_A"); mov("R", "R", last=JAM)
label("TWO_EXACT"); ldc("R", "#EXP0", idx=True)
emit("SCN", "R", "R", imm=0); br("NOBIT", "TWO_INT", b=0); mov("R", "R", last=JAM)
label("TWO_INT")
for b in (1, 2, 3, 4): br("BIT", "TWO_FRACTION", b=b)
mov("R", "R", last=0)
label("TWO_FRACTION"); mov("R", "R", last=JAM)
label("EXP_LIMIT"); call("EXP_BIG"); mov("R", "R", last=JAM)
label("TENTOX"); mov("V", "S"); br("GE", "EXP_LIMIT", "S", 15); mul("N", "S", "#LOG2_10X"); emit("INT", "N", "N", imm=RN); mov("A", "S")
for i in (1, 2): mul("T", "N", f"#LG2X_{i}"); add("A", "A", "-T")
mul("A", "A", "#LN10"); call("EXP_A"); mov("R", "R", last=JAM)
label("ETOXM1"); mov("V", "S"); call("EXPM1"); mov("R", "R", last=JAM)
label("EXPM1"); br("LT", "EXPM1_NEAR", "V", -2); call("EXP"); add("R", "R", "-#ONE"); ret()
label("EXPM1_NEAR"); horner("P", "V", [f"F{k}" for k in range(2, 17)]); mul("P", "P", "V"); mul("P", "P", "V"); add("R", "V", "P"); ret()
label("SINH"); mov("V", "|S"); call("EXPM1"); add("A", "R", "#ONE"); div("A", "R", "A"); add("R", "R", "A"); emit("SCI", "R", "R", imm=-1)
emit("XS", "R", "R", "S", last=JAM)
label("COSH"); mov("V", "|S"); call("EXP"); ldc("B", "#ONE"); div("A", "B", "R"); add("R", "R", "A"); emit("SCI", "R", "R", imm=-1, last=JAM)
label("TANH"); br("GE", "TANH_ONE", "S", 6); emit("SCI", "V", "|S", imm=1); call("EXPM1"); add("A", "R", "#TWO"); div("R", "R", "A"); emit("XS", "R", "R", "S", last=JAM)
label("TANH_ONE"); ldc("A", "#BELOW1"); emit("XS", "R", "A", "S", last=JAM)

# Logarithms: V = 2^E * n/32 * (1+A)/(1-A); the series is that of atanh. B = ln(n/32) + 2 atanh(A).
label("LOG"); emit("EXPO", a="V"); emit("MANT", "A", "V"); add("B", "A", "-#SQRT2"); br("NEG", "LOG_LOW", "B")
emit("NADD", imm=1); emit("SCI", "A", "A", imm=-1)
label("LOG_LOW"); emit("NTOF", "E"); emit("SCI", "A", "A", imm=5); emit("INT", "C", "A", imm=RN); add("T", "A", "C"); add("A", "A", "-C"); div("A", "A", "T")
call("LOG_A"); add("B", "R", "#LN0", idx=True); ret()
label("LOG_A"); mul("Z", "A", "A"); horner("P", "Z", [f"L{k}" for k in range(3, 14, 2)]); mul("P", "P", "Z"); mul("P", "P", "A"); add("R", "A", "P"); emit("SCI", "R", "R", imm=1); ret()
label("LOGN"); mov("V", "S")
label("LOGN_V"); call("LOG"); mul("E", "E", "#LN2"); add("R", "B", "E", last=JAM)
label("LOG2"); mov("V", "S"); call("LOG"); br("ZERO", "LOG2_EXACT", "B"); mul("B", "B", "#LOG2E"); add("R", "B", "E", last=JAM)
label("LOG2_EXACT"); mov("R", "E", last=0)
label("LOG10"); mov("V", "S"); call("LOG"); mul("E", "E", "#LOG10_2"); mul("B", "B", "#LOG10E"); add("R", "B", "E", last=JAM)
label("LOGNP1"); br("LT", "LOGNP1_NEAR", "S", -5); add("V", "S", "#ONE"); jump("LOGN_V")
label("LOGNP1_NEAR"); add("T", "S", "#TWO"); div("A", "S", "T"); call("LOG_A"); mov("R", "R", last=JAM)
label("ATANH"); br("LT", "ATANH_NEAR", "S", -6); add("A", "S", "#ONE"); add("B", "-S", "#ONE"); div("V", "A", "B"); call("LOG")
mul("E", "E", "#LN2"); add("R", "B", "E"); emit("SCI", "R", "R", imm=-1, last=JAM)
label("ATANH_NEAR"); mov("A", "S"); call("LOG_A"); emit("SCI", "R", "R", imm=-1, last=JAM)

# Arc functions: V = n/16 + ..., R = atan(V) for V >= 0.
label("ATAN"); mov("V", "|S"); call("ARC"); emit("XS", "R", "R", "S", last=JAM)
label("ARC"); br("LT", "ARC_IN", "V", 0); ldc("B", "#ONE"); div("V", "B", "V"); call("ARC_IN"); add("R", "-R", "#PIO2"); ret()
label("ARC_IN"); emit("SCI", "B", "V", imm=4); emit("INT", "C", "B", imm=RN); br("ZERO", "ARC_NEAR", "C"); emit("SCI", "C", "C", imm=-4)
mul("T", "V", "C"); add("T", "T", "#ONE"); add("A", "V", "-C"); div("A", "A", "T"); jump("ARC_A")
label("ARC_NEAR"); mov("A", "V")
label("ARC_A"); mul("Z", "A", "A"); horner("P", "Z", [f"T{k}" for k in range(3, 16, 2)]); mul("P", "P", "Z"); mul("P", "P", "A"); add("R", "A", "P")
add("R", "R", "#ATAN0", idx=True); ret()
label("ASIN"); add("A", "S", "#ONE"); add("B", "-S", "#ONE"); mul("A", "A", "B"); emit("SQRT", "A", "A"); div("V", "|S", "A"); call("ARC"); emit("XS", "R", "R", "S", last=JAM)
label("ACOS"); add("A", "S", "#ONE"); add("B", "-S", "#ONE"); div("A", "B", "A"); emit("SQRT", "V", "A"); call("ARC"); emit("SCI", "R", "R", imm=1, last=JAM)

# Packed decimal. L = 10^|I|; K is the k-factor and I the decimal exponent.
label("POWER"); emit("INT", "L", "|I", imm=RN); ldc("L", "#ONE")
for i in range(13): br("NOBIT", f"POWER{i}", b=i); mul("L", "L", f"#P10_{i}"); label(f"POWER{i}")
ret()
label("PACKIN"); emit("BCDI", imm=1); emit("NTOF", "I"); emit("BCDI", imm=0); emit("NTOF", "A"); emit("XS", "A", "A", "S"); call("POWER"); br("NEG", "PACKIN_DIV", "I")
mul("S", "A", "L", last=0)
label("PACKIN_DIV"); div("S", "A", "L", last=0)
# The estimate of I is right or one too small.
label("PACKOUT"); emit("NTOF", "K"); emit("EXPO", a="S"); emit("NTOF", "E"); emit("MANT", "A", "|S"); add("A", "A", "-#ONE"); add("A", "A", "E"); mul("A", "A", "#LOG10_2")
emit("INT", "E", "A", imm=RZ); br("POS", "PO_AGAIN", "A"); add("B", "E", "-A"); br("ZERO", "PO_AGAIN", "B"); add("E", "E", "-#ONE")
# E = decimal exponent, N = digits: K, or E + 1 - K if K <= 0; at least 1 and at most 17.
label("PO_AGAIN"); mov("N", "K"); br("ZERO", "PO_FIXED", "K"); br("POS", "PO_DIGITS", "K")
label("PO_FIXED"); add("N", "E", "#ONE"); add("N", "N", "-K")
label("PO_DIGITS"); add("B", "N", "-#C17"); br("NEG", "PO_MIN", "B"); ldc("N", "#C17")
label("PO_MIN"); add("B", "N", "-#ONE"); br("POS", "PO_SCALE", "B"); ldc("N", "#ONE")
label("PO_SCALE"); add("I", "N", "-E"); add("I", "I", "-#ONE"); call("POWER"); br("NEG", "PO_DIV", "I"); mul("A", "S", "L"); jump("PO_ROUND")
label("PO_DIV"); div("A", "S", "L")
label("PO_ROUND"); mov("I", "N"); call("POWER"); mov("T", "|A"); add("T", "T", "-L"); br("NEG", "PO_FITS", "T"); add("E", "E", "#ONE"); jump("PO_AGAIN")
label("PO_FITS"); emit("INT", "C", "A", imm=FPCR | INEXACT); mov("B", "|C"); add("T", "B", "-L"); br("NEG", "PO_OUT", "T")
div("B", "B", "#TEN"); add("E", "E", "#ONE")                    # rounded up to a power of ten
label("PO_OUT"); add("I", "-N", "#C17"); call("POWER"); mul("B", "B", "L"); emit("INT", "B", "B", imm=RN); emit("BCDO", imm=0)
emit("INT", "B", "|E", imm=RN); emit("BCDO", a="E", imm=1, last=NONE)

# Output. --------------------------------------------------------------------------------
def pack(w):
    if w is None: return 0
    op, dst, a, sa, b, sb, idx, last, imm = w
    if isinstance(imm, str): imm = labels[imm]
    flags = 0 if last is None else last
    return op << 38 | dst << 33 | a << 28 | sa << 26 | b << 17 | sb << 16 | idx << 15 | (last is not None) << 14 | flags << 9 | imm & 511


def text():
    out = ["// SPDX-License-Identifier: GPL-3.0-or-later", "// Written by sim/m68882/ucode.py: the microprogram and the constants of the FES 68882.",
           "module m68882_ucode (", "    input  logic        clk,", "    input  logic [8:0]  at,", "    output logic [42:0] word", ");",
           '    (* ramstyle = "M20K" *) logic [42:0] rom [512];', "    always_ff @(posedge clk) word <= rom[at];", "    initial begin"]
    full = [pack(w) for w in words]; assert len(full) <= 512, len(full); full += [0] * (512 - len(full))
    out += [f"        rom[{i}] = 43'h{w:011X};" for i, w in enumerate(full)]
    out += ["    end", "endmodule", "", "module m68882_constants (", "    input  logic        clk,", "    input  logic [7:0]  at,", "    output logic [98:0] value", ");",
            '    (* ramstyle = "M20K" *) logic [98:0] rom [256];', "    always_ff @(posedge clk) value <= rom[at];", "    initial begin"]
    out += [f"        rom[{i}] = 99'h{c:025X};" for i, c in enumerate(consts + [0] * (256 - len(consts)))]
    out += ["    end", "endmodule", ""]
    return "\n".join(out)


if __name__ == "__main__":
    assert [const_at[k] for k in ("P10_0", "ONE", "PIO2", "K_PI", "K_LN10")] == [81, 94, 95, 96, 102]
    if "--list" in sys.argv:
        for n, a in labels.items(): print(hex(a), n)
        print({k: v for k, v in const_at.items() if k.startswith("K_") or k in ("PIO2", "ONE", "P10_0", "ATAN0", "LN0")}, len(consts), len(words))
    elif "--check" in sys.argv: sys.exit(OUT.read_text() != text() and "m68882_rom.sv is not what ucode.py writes")
    else: OUT.write_text(text())
