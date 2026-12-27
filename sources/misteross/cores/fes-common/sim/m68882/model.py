# SPDX-License-Identifier: GPL-3.0-or-later
"""What an MC68882 computes, from Motorola's manuals: a model with exact arithmetic for the tests.

It knows nothing of the RTL. A finite number is (sign, m, e, tail): the integer m times 2**e, and
tail if there is something more, smaller than one unit of m.
"""
from mpmath import mp, mpf
import mpmath, sys

mp.prec = 260
sys.set_int_max_str_digits(0)
BIAS = 16383
SNAN, OPERR, OVFL, UNFL, DZ, INEX2, INEX1 = 64, 32, 16, 8, 4, 2, 1
DEFAULT_NAN = (0x7FFF << 64) | (1 << 64) - 1
M64 = (1 << 64) - 1
L, S, X, P, W, D, B, PD = range(8)
SIZE = {L: 4, S: 4, X: 12, P: 12, W: 2, D: 8, B: 1, PD: 12}
RN, RZ, RM, RP = range(4)


class Val:
    """kind: 'num', 'zero', 'inf' or 'nan'."""
    def __init__(self, kind, s=0, m=0, e=0, nan=0): self.kind, self.s, self.m, self.e, self.nan = kind, s, m, e, nan


def unpack(x):
    """An extended number of 80 bits."""
    s, e, m = x >> 79, x >> 64 & 0x7FFF, x & M64
    if e == 0x7FFF: return Val("nan", s, nan=m) if m & M64 >> 1 else Val("inf", s)
    return Val("num", s, m, e - BIAS - 63) if m else Val("zero", s)


def pack(s, e, m): return s << 79 | e << 64 | m


def rounded(num, prec, mode, wide=False):
    """Rounds to 0 extended, 1 single or 2 double and returns the 80 bits and the exceptions."""
    s, m, e, tail = num
    if m == 0 and not tail: return pack(s, 0, 0), 0
    bits, low, high = {0: (64, 0, 0x7FFE), 1: (24, 0x3F81, 0x407E), 2: (53, 0x3C01, 0x43FE)}[prec]
    if wide: low, high = 0, 0x7FFE
    if m.bit_length() < 140: k = 140 - m.bit_length(); m <<= k; e -= k; assert k == 0 or not tail or m >> 100
    exc = 0
    top = m.bit_length() - 1 + e + BIAS                       # the biased exponent
    if top < low: exc |= UNFL
    unit = max(top, low) - BIAS - (bits - 1)                  # the weight of the last bit that stays
    cut = unit - e
    q, r = (m >> cut, m & (1 << cut) - 1)
    half = 1 << cut - 1
    if r or tail:
        exc |= INEX2
        if mode == RN: up = r > half or (r == half and (tail or q & 1))
        else: up = mode == (RM if s else RP)
        q += up
    if q == 0: return pack(s, 0, 0), exc
    top = q.bit_length() - 1 + unit + BIAS
    if top > high:
        exc |= OVFL
        if mode == RN or mode == (RM if s else RP): return pack(s, 0x7FFF, 0), exc
        return pack(s, high, ((1 << bits) - 1) << 64 - bits), exc
    m = q << unit + 63 + BIAS - max(top, 0) if unit + 63 + BIAS - max(top, 0) >= 0 else q >> -(unit + 63 + BIAS - max(top, 0))
    return pack(s, max(top, 0), m), exc


def cc_of(x):
    v = unpack(x)
    return v.s << 3 | (v.kind == "zero") << 2 | (v.kind == "inf") << 1 | (v.kind == "nan")


# Operands in memory. ------------------------------------------------------------------
def signed(v, bits): return v - (1 << bits) if v >> bits - 1 else v


def load(fmt, data, mode):
    """The bytes of an operand as (Val, exceptions)."""
    v = int.from_bytes(data, "big")
    if fmt in (L, W, B):
        i = signed(v, 8 * SIZE[fmt])
        return (Val("num", i < 0, abs(i), 0) if i else Val("zero")), 0
    if fmt in (S, D):
        eb, fb = (8, 23) if fmt == S else (11, 52)
        s, e, f = v >> eb + fb, v >> fb & (1 << eb) - 1, v & (1 << fb) - 1
        if e == (1 << eb) - 1: return (Val("nan", s, nan=1 << 63 | f << 63 - fb) if f else Val("inf", s)), 0
        if e == 0 and f == 0: return Val("zero", s), 0
        return Val("num", s, f | (e != 0) << fb, max(e, 1) - (1 << eb - 1) + 1 - fb), 0
    if fmt == X: return unpack(v >> 80 << 64 | v & M64), 0
    # Packed decimal.
    s, digits = v >> 95, [v >> 4 * i & 15 for i in range(24)]
    if v >> 80 & 0x7FFF == 0x7FFF: return (Val("nan", s, nan=v & M64) if v & M64 else Val("inf", s)), 0
    m = 0
    for i in range(16, -1, -1): m = m * 10 + digits[i]
    if m == 0: return Val("zero", s), 0
    e = digits[22] * 100 + digits[21] * 10 + digits[20]
    e = (-e if v >> 94 & 1 else e) - 16
    x, exc = rounded(ratio(s, m * 10 ** max(e, 0), 10 ** max(-e, 0)), 0, mode)
    return unpack(x), INEX1 if exc & INEX2 else 0


def ratio(s, a, b, more=0):
    """a / b with at least 150 bits."""
    k = max(0, 150 + b.bit_length() - a.bit_length()); q, r = divmod(a << k, b)
    return s, q, -k + more, r != 0


# Instructions. --------------------------------------------------------------------------
SIN, COS = 0x0E, 0x1D
TRANSCENDENTAL = {0x02: mpmath.sinh, 0x06: lambda x: mpmath.log1p(x), 0x08: mpmath.expm1, 0x09: mpmath.tanh, 0x0A: mpmath.atan,
                  0x0C: mpmath.asin, 0x0D: mpmath.atanh, 0x0E: mpmath.sin, 0x0F: mpmath.tan, 0x10: mpmath.exp,
                  0x11: lambda x: mpf(2) ** x, 0x12: lambda x: mpf(10) ** x, 0x14: mpmath.log, 0x15: mpmath.log10,
                  0x16: lambda x: mpmath.log(x, 2), 0x19: mpmath.cosh, 0x1C: mpmath.acos, 0x1D: mpmath.cos}
DYADIC = {0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x38}
TRIGONOMETRIC = {0x0E, 0x0F, 0x1D, *range(0x30, 0x38)}
OPS = sorted(set(TRANSCENDENTAL) | DYADIC | {0x00, 0x01, 0x03, 0x04, 0x18, 0x1A, 0x1E, 0x1F, 0x3A} | set(range(0x30, 0x38)))


def real(v): return mpf((v.s, v.m, v.e, v.m.bit_length()))


def function(op, v):
    """A transcendental function of a finite number."""
    x = real(v); big = v.m.bit_length() + v.e; old = mp.prec
    try:
        if op in (0x02, 0x08, 0x09, 0x10, 0x11, 0x12, 0x19) and big > (6 if op == 0x09 or (op == 0x08 and v.s) else 15):           # far out of range
            if op == 0x09: return v.s, (1 << 200) - 1, -200, True
            if op == 0x08 and v.s: return 1, (1 << 200) - 1, -200, True
            up = not v.s or op in (0x02, 0x19)
            return (v.s if op == 0x02 else 0), 1 << 200, 40000 if up else -40000, True
        if op in (0x0E, 0x0F, 0x1D): mp.prec = 260 + max(0, 2 * big)
        else: mp.prec = 260 + max(0, -2 * big) if big > -200 else 700
        if big < -200 and op in (0x02, 0x06, 0x08, 0x09, 0x0A, 0x0C, 0x0D, 0x0E, 0x0F, 0x10, 0x11, 0x12, 0x19, 0x1D):
            # x(1 + c x) or x(1 + c x^2), or 1 + c x: the next term only gives the direction.
            grows = {0x02: 1, 0x06: v.s, 0x08: not v.s, 0x09: 0, 0x0A: 0, 0x0C: 1, 0x0D: 1, 0x0E: 0, 0x0F: 1, 0x10: not v.s, 0x11: not v.s, 0x12: not v.s,
                     0x19: 1, 0x1D: 0}[op]
            if op in (0x10, 0x11, 0x12, 0x19, 0x1D): s, m, e = 0, 1, 0
            else: s, m, e = v.s, v.m, v.e
            m <<= 200; e -= 200
            return s, m if grows else m - 1, e, True
        r = TRANSCENDENTAL[op](x)
        s, m, e, _ = mpf(r)._mpf_
        exact = r == 0 or (op == 0x11 and x == mpmath.floor(x)) or (op == 0x16 and r == mpmath.nint(r))
        return s, int(m), e, not exact
    finally: mp.prec = old


def arithmetic(op, v, d, prec, mode, exc=0):
    """v is the source's Val, d the destination's 80 bits. Returns a dict."""
    y, dy = unpack(d), op in DYADIC
    out = {"exc": exc, "quotient": None, "write": op not in (0x38, 0x3A), "tolerance": op in TRANSCENDENTAL}
    def done(x, e=0): out["result"] = x; out["exc"] |= e; out["cc"] = cc_of(x); return out
    if 0x30 <= op < 0x38:
        c = arithmetic(COS, v, d, prec, mode, exc); r = arithmetic(SIN, v, d, prec, mode, exc)
        r["cosine"] = c["result"]; r["exc"] |= c["exc"]; return r
    if op in (0x21, 0x25): out["quotient"] = (v.s ^ y.s) << 7
    if v.kind == "nan" or (dy and y.kind == "nan"):
        t = y if dy and y.kind == "nan" else v
        bad = any(k.kind == "nan" and not k.nan >> 62 & 1 for k in ([v, y] if dy else [v]))
        return done(pack(t.s, 0x7FFF, t.nan | 1 << 62), SNAN if bad else 0)
    def error(): return done(DEFAULT_NAN, OPERR)
    def zero(s): return done(pack(s, 0, 0))
    def inf(s, e=0): return done(pack(s, 0x7FFF, 0), e)
    def number(n, wide=False, p=None): x, e = rounded(n, prec if p is None else p, mode, wide); return done(x, e)
    def const(f, s=0):
        _, m, e, _ = f._mpf_; return number((s, int(m), e, f != mpmath.nint(f)))
    k, s = v.kind, v.s
    if not dy:
        if op in (0x18, 0x1A): s = 0 if op == 0x18 else s ^ 1
        size = None if k != "num" else (v.m > 1 << -v.e) - (v.m < 1 << -v.e) if v.e < 0 else (1 if v.m << v.e > 1 else 0)
        if op in (0x00, 0x18, 0x1A, 0x3A):
            if op == 0x3A and k == "num": return done(rounded((s, v.m, v.e, False), 0, RN)[0])
            return inf(s) if k == "inf" else zero(s) if k == "zero" else number((s, v.m, v.e, False))
        if op in (0x01, 0x03):
            if k != "num": return inf(s) if k == "inf" else zero(s)
            if v.e >= 0: return number((s, v.m, v.e, False))
            q, r, h = v.m >> -v.e, v.m & (1 << -v.e) - 1, 1 << -v.e - 1
            md = RZ if op == 3 else mode
            if r: q += (r > h or (r == h and q & 1)) if md == RN else md == (RM if s else RP); out["exc"] |= INEX2
            return number((s, q, 0, False)) if q else zero(s)
        if op == 0x04:
            if k == "zero": return zero(s)
            if s: return error()
            if k == "inf": return inf(0)
            t = 300 + (v.e & 1); r = mpmath.libmp.isqrt(v.m << t); return number((0, r, (v.e - t) // 2, r * r != v.m << t))
        if op in (0x1E, 0x1F):
            if k == "inf": return error()
            if k == "zero": return zero(s)
            e = v.m.bit_length() - 1 + v.e
            if op == 0x1F: return number((s, v.m, 1 - v.m.bit_length(), False))
            return number((e < 0, abs(e), 0, False)) if e else zero(0)
        if k == "inf":
            if op in (0x02,): return inf(s)
            if op in (0x06, 0x14, 0x15, 0x16): return error() if s else inf(0)
            if op == 0x08: return const(mpf(1), 1) if s else inf(0)
            if op == 0x09: return const(mpf(1), s)
            if op == 0x0A: return const(mpmath.pi / 2, s)
            if op in (0x10, 0x11, 0x12): return zero(0) if s else inf(0)
            if op == 0x19: return inf(0)
            return error()
        if k == "zero":
            if op in (0x14, 0x15, 0x16): return inf(1, DZ)
            if op in (0x10, 0x11, 0x12, 0x19, 0x1D): return const(mpf(1))
            if op == 0x1C: return const(mpmath.pi / 2)
            return zero(s)
        if op in (0x14, 0x15, 0x16) and s: return error()
        if op == 0x06 and s and size >= 0: return error() if size else inf(1, DZ)
        if op in (0x0C, 0x0D, 0x1C) and size > 0: return error()
        if op == 0x0D and size == 0: return inf(s, DZ)
        n = function(op, v)
        return number(n) if n[1] else zero(0)
    ks, kd, sx = k, y.kind, s ^ y.s
    if op in (0x20, 0x24):
        if ks == kd and ks != "num": return error()
        if kd == "inf": return inf(sx)
        if ks == "zero": return inf(sx, DZ)
        if ks == "inf" or kd == "zero": return zero(sx)
        n = ratio(sx, y.m, v.m, y.e - v.e); return number(n, op == 0x24, 1 if op == 0x24 else None)
    if op in (0x23, 0x27):
        if {ks, kd} == {"inf", "zero"}: return error()
        if "inf" in (ks, kd): return inf(sx)
        if "zero" in (ks, kd): return zero(sx)
        if op == 0x23: return number((sx, v.m * y.m, v.e + y.e, False))
        def short(m): return m >> max(0, m.bit_length() - 24) << max(0, m.bit_length() - 24)
        return number((sx, short(v.m) * short(y.m), v.e + y.e, False), True, 1)
    if op in (0x22, 0x28, 0x38):
        if op != 0x22: s ^= 1
        if op == 0x38 and (ks == kd == "inf" or ks == kd == "zero"):
            if ks == "zero" or s != y.s: out["exc"] = exc; done(0); out["cc"] = 4 | y.s << 3; return out
        if ks == kd == "inf": return inf(s) if s == y.s else error()
        if "inf" in (ks, kd):
            inf(y.s if kd == "inf" else s)
            if op == 0x38: out["cc"] = (y.s if kd == "inf" else s) << 3
            return out
        e = min(v.e if ks == "num" else 1 << 20, y.e if kd == "num" else 1 << 20) if ks == "num" or kd == "num" else 0
        t = (v.m << v.e - e) * (-1) ** s if ks == "num" else 0
        u = (y.m << y.e - e) * (-1) ** y.s if kd == "num" else 0
        r = t + u
        if op == 0x38: done(0); out["cc"] = 8 if r < 0 else 0 if r else 4 | y.s << 3; return out
        if r == 0: return zero(s if ks == kd == "zero" and s == y.s else mode == RM)
        return number((r < 0, abs(r), e, False))
    if op in (0x21, 0x25):
        if ks == "zero" or kd == "inf": return error()
        if kd == "zero": return zero(y.s)
        if ks == "inf": return number((y.s, y.m, y.e, False))
        e = min(v.e, y.e); a, b = y.m << y.e - e, v.m << v.e - e
        q, r = divmod(a, b); sr = y.s
        if op == 0x25 and (2 * r > b or (2 * r == b and q & 1)): q += 1; r -= b
        if r < 0: sr ^= 1; r = -r
        out["quotient"] = sx << 7 | q & 127
        return number((sr, r, e, False)) if r else zero(y.s)
    if op == 0x26:
        if ks == "inf": return error()
        if kd != "num": return zero(y.s) if kd == "zero" else inf(y.s)
        i = 0 if ks == "zero" else v.m << v.e if v.e >= 0 else v.m >> -v.e
        i = min(i, 50000) * (-1) ** s
        return number((y.s, y.m, y.e + i, False))
    raise KeyError(op)


# FMOVECR. ------------------------------------------------------------------------------
def rom(offset):
    """The constant's 64 bits and what lies behind them. The first five are those that Motorola published."""
    given = {0x00: (0x4000, 0xC90FDAA22168C234, 0.77), 0x0B: (0x3FFD, 0x9A209A84FBCFF798, 0.1), 0x0C: (0x4000, 0xADF85458A2BB4A9A, 0.1),
             0x0D: (0x3FFF, 0xB8AA3B295C17F0BB, 0.74), 0x0E: (0x3FFD, 0xDE5BD8A937287195, 0.1)}
    if offset in given: e, m, t = given[offset]; return 0, m << 64 | int(t * 2 ** 64), e - BIAS - 127, True
    if offset in (0x30, 0x31): _, m, e, _ = mpmath.log(2 if offset == 0x30 else 10)._mpf_; return 0, int(m), e, True
    if offset >= 0x32: return 0, 1 if offset == 0x32 else 10 ** (1 << offset - 0x33), 0, False
    return 0, 0, 0, False


# FMOVE to memory. -----------------------------------------------------------------------
def store(fmt, x, k, mode):
    """Returns the bytes and the exceptions."""
    v = unpack(x); exc = 0
    if v.kind == "nan" and not v.nan >> 62 & 1: exc |= SNAN
    nan = v.nan | 1 << 62
    if fmt in (L, W, B):
        bits = 8 * SIZE[fmt]; top = (1 << bits - 1) - 1
        if v.kind == "nan": return (nan >> 64 - bits).to_bytes(SIZE[fmt], "big"), exc | OPERR
        r = 0 if v.kind == "zero" else top + 10 if v.kind == "inf" else None
        if r is None:
            i = arithmetic(1, v, 0, 0, mode); w = unpack(i["result"]); r = 0 if w.kind == "zero" else w.m << w.e if w.e >= 0 else w.m >> -w.e
            exc |= i["exc"] & INEX2
        r = -r if v.s else r
        if not -top - 1 <= r <= top: r = -top - 1 if v.s else top; exc = OPERR
        return (r & (1 << bits) - 1).to_bytes(SIZE[fmt], "big"), exc
    if fmt == X:
        if v.kind == "nan": x |= 1 << 62
        return (x >> 64 << 80 | x & M64).to_bytes(12, "big"), exc
    if fmt in (S, D):
        eb, fb, p, low = (8, 23, 1, 0x3F80) if fmt == S else (11, 52, 2, 0x3C00)
        if v.kind in ("nan", "inf"): e, f = (1 << eb) - 1, (nan >> 63 - fb & (1 << fb) - 1 if v.kind == "nan" else 0)
        elif v.kind == "zero": e = f = 0
        else:
            r, more = rounded((v.s, v.m, v.e, False), p, mode); exc |= more; w = unpack(r)
            if w.kind == "inf": e, f = (1 << eb) - 1, 0
            elif w.kind == "zero": e = f = 0
            else:
                e = (r >> 64 & 0x7FFF) - low; f = (w.m >> 63 - fb)
                if e <= 0: f >>= 1 - e; e = 0
                f &= (1 << fb) - 1
        return (v.s << eb + fb | e << fb | f).to_bytes(SIZE[fmt], "big"), exc
    # Packed decimal.
    if v.kind in ("nan", "inf"): return (v.s << 95 | 0x7FFF << 80 | (nan if v.kind == "nan" else 0)).to_bytes(12, "big"), exc
    if v.kind == "zero": return (v.s << 95).to_bytes(12, "big"), exc
    if k > 17: exc |= OPERR
    a, b = (v.m << v.e, 1) if v.e >= 0 else (v.m, 1 << -v.e)
    log = len(str(a)) - len(str(b)) if a >= b else -(len(str(b)) - len(str(a)))
    while a * 10 ** max(-log, 0) < b * 10 ** max(log, 0): log -= 1
    while a * 10 ** max(-log - 1, 0) >= b * 10 ** max(log + 1, 0): log += 1
    n = min(17, max(1, k if k > 0 else log + 1 - k)); t = n - 1 - log
    q, r = divmod(a * 10 ** max(t, 0), b * 10 ** max(-t, 0)); h = 2 * r - b * 10 ** max(-t, 0)
    if r: exc |= INEX2; q += (h > 0 or (h == 0 and q & 1)) if mode == RN else mode == (RM if v.s else RP)
    if q == 10 ** n: q //= 10; log += 1
    digits, e = int(str(q * 10 ** (17 - n)), 16), int(str(abs(log)), 16)
    if e > 0xFFF: exc |= OPERR
    return (v.s << 95 | (log < 0) << 94 | (e & 0xFFF) << 80 | e >> 12 << 76 | digits).to_bytes(12, "big"), exc
