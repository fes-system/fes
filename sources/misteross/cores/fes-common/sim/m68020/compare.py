#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compares the memory after a run with gen.py's expectation, test by test."""
import collections, sys
got, want = open(sys.argv[1], "rb").read(), open(sys.argv[2], "rb").read()
names = [f"d{i}" for i in range(8)] + [f"a{i}" for i in range(8)]
wrong = collections.Counter(); total = collections.Counter(); shown = 0
for line in open(sys.argv[2] + ".list"):
    name, at, out, body, size = line.split(); at, out = int(at, 16), int(out, 16)
    total[name] += 1
    if got[out:out + 68] == want[out:out + 68]: continue
    wrong[name] += 1
    if wrong[name] <= int(sys.argv[3] if len(sys.argv) > 3 else 1) and shown < 60:
        shown += 1
        end = at + int(size) - 64
        g, e = got[out:out + 68], want[out:out + 68]
        diff = [f"{names[i]} {g[4*i:4*i+4].hex()} not {e[4*i:4*i+4].hex()}" for i in range(16) if g[4*i:4*i+4] != e[4*i:4*i+4]]
        if g[64:] != e[64:]: diff.append(f"ccr {g[65]:05b} not {e[65]:05b}")
        regs = [want[end + 4 * i:end + 4 * i + 4].hex() for i in range(16)]
        print(f"{name} at {at:x}: {body}  ccr {want[at+11]:05b}\n   in  {' '.join(regs)}\n   " + "; ".join(diff))
rest = [i for i in range(0x7000, 0xA00000)
        if got[i] != want[i] and i >> 16 != 0x7E] if got[0x7000:0xA00000] != want[0x7000:0xA00000] else []
tests = [x.split() for x in open(sys.argv[2] + ".list")]
writers = dict(x.split() for x in open(sys.argv[2] + ".writers"))
for i in rest[:8]:
    t = tests[int(writers[hex(i)])] if hex(i) in writers else None
    print(f"byte {i:x} is {got[i]:02x}, not {want[i]:02x}, last written by {t and (t[0], t[1], t[3])}")
print(f"{sum(total.values())} tests, {sum(wrong.values())} wrong {dict(wrong)}, {len(rest)} bytes of data wrong")
sys.exit(bool(wrong or rest))
