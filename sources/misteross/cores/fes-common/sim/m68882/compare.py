#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compares the memory after a run with gen.py's expectation. The result of a transcendental function may differ by one
unit in the last place, and then so may nothing else."""
import collections, sys


def order(x):
    """An extended number as an integer that counts units in the last place."""
    v = int.from_bytes(x, "big"); e, m = v >> 80 & 0x7FFF, v & (1 << 64) - 1
    return (-1) ** (v >> 95) * ((e << 63) + (m & (1 << 63) - 1))


got = open(sys.argv[1], "rb").read()
wrong, total, near = collections.Counter(), collections.Counter(), 0
fields = ["d0", "a0", "fpcr", "fpsr", "fpiar"]
for line in open(sys.argv[2]):
    name, at, out, want, loose = line.split(); out = int(out, 16); want = bytes.fromhex(want); have = got[out:out + len(want)]
    total[name] += 1
    if have == want: continue
    if name == "memory":
        i = next(i for i in range(len(want)) if have[i] != want[i]) // 12 * 12
        diff = [f"at {out + i:x} {have[i:i + 12].hex()} not {want[i:i + 12].hex()}"]
    else:
        diff = [f"{fields[i]} {have[4 * i:4 * i + 4].hex()} not {want[4 * i:4 * i + 4].hex()}" for i in range(5) if have[4 * i:4 * i + 4] != want[4 * i:4 * i + 4]]
        for i, ulp in enumerate(map(int, loose.split(","))):
            h, x = have[20 + 12 * i:32 + 12 * i], want[20 + 12 * i:32 + 12 * i]
            if h == x: continue
            if ulp and abs(order(h) - order(x)) <= ulp: near += 1
            else: diff.append(f"fp{i} {h.hex()} not {x.hex()}")
    if not diff: continue
    wrong[name] += 1
    if wrong[name] <= int(sys.argv[3] if len(sys.argv) > 3 else 1): print(f"{name} at {at}: " + "; ".join(diff))
print(f"{sum(total.values()) - total['memory']} tests, {sum(wrong.values())} wrong {dict(wrong) or ''}, {near} last places of transcendental functions differ")
sys.exit(bool(wrong))
