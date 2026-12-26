#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Clock counts of the 68EC020 against the "cache case" of Motorola's tables.

  timing.py IMAGE --build [--cross m68k-linux-gnu-]     assembles the program
  timing.py IMAGE --sim SIMULATION [--all]              runs it and compares

Each instruction runs from the cache between two NOPs, which wait for its last
write. The numbers are the cache case of section 8 of the MC68020 User's Manual,
instruction and address added up. Lines that differ are printed; the known ones
are listed in KNOWN with the reason.
"""
import argparse, re, subprocess, sys, tempfile

FEA = {"(%a0)": 4, "(%a0)+": 4, "-(%a0)": 5, "8(%a0)": 5, "0x4000.w": 4, "0x404000.l": 4, "(8,%a0,%d6.l)": 7,
       "(0x100,%a0,%d6.l)": 7, "(0x12344,%a0,%d6.l)": 13, "([%a1])": 12, "([8,%a1],%d6.l,4)": 16}
CEA = {"(%a0)": 2, "(%a0)+": 2, "-(%a0)": 2, "8(%a0)": 2, "0x4000.w": 2, "0x404000.l": 4, "(8,%a0,%d6.l)": 4,
       "(0x100,%a0,%d6.l)": 6, "(0x12344,%a0,%d6.l)": 12, "([%a1])": 11, "([8,%a1],%d6.l,4)": 15}
T = [("nop", 2), ("move.l %d0,%d1", 2), ("movea.l %d0,%a2", 2), ("moveq #1,%d0", 2), ("add.l %d0,%d1", 2), ("addq.l #1,%d0", 2),
     ("addi.w #300,%d0", 4), ("addi.l #300000,%d0", 6), ("andi.w #3,(%a0)", 10), ("move.w #1,%d0", 4), ("move.l #1000,%d0", 6),
     ("cmpa.l %d0,%a2", 4), ("exg %d0,%d1", 2), ("swap %d0", 4), ("ext.l %d0", 4), ("clr.l %d0", 2), ("not.l %d0", 2),
     ("tst.l %d0", 2), ("seq %d0", 4), ("nbcd %d0", 6), ("abcd %d0,%d1", 4), ("abcd -(%a0),-(%a2)", 16), ("addx.l %d0,%d1", 2),
     ("addx.l -(%a0),-(%a2)", 12), ("cmpm.l (%a0)+,(%a2)+", 9), ("lsl.l #1,%d0", 4), ("lsl.l %d1,%d0", 6), ("asl.l #1,%d0", 8),
     ("asr.l #1,%d0", 6), ("rol.l #1,%d0", 8), ("roxl.l #1,%d0", 12), ("asl.w (%a0)", 10), ("lsr.w (%a0)", 9), ("ror.w (%a0)", 11),
     ("btst #1,%d0", 4), ("bset %d1,%d0", 4), ("bset %d1,(%a0)", 8), ("mulu.w %d1,%d0", 27), ("mulu.l %d1,%d0", 43),
     ("divu.w %d5,%d0", 44), ("divs.w %d5,%d0", 56), ("divu.l %d5,%d0", 78), ("divs.l %d5,%d0", 90),
     ("bfextu %d0{#3:#9},%d1", 8), ("bfextu (%a0){#3:#9},%d1", 15), ("bfextu (%a0){#3:#32},%d1", 20), ("bfins %d1,%d0{#3:#9}", 10),
     ("bfins %d1,(%a0){#3:#9}", 16), ("bfins %d1,(%a0){#3:#32}", 22), ("bfffo %d0{#3:#9},%d1", 18), ("bfset %d0{#3:#9}", 12),
     ("bfset (%a0){#3:#9}", 18), ("bftst %d0{#3:#9}", 6), ("tas %d0", 4), ("tas (%a0)", 14),
     ("cas.l %d0,%d1,(%a0)", 14), ("chk.w %d5,%d6", 8), ("cmp2.l (%a0),%d0", 20), ("pack %d0,%d1,#0", 6), ("unpk %d0,%d1,#0", 8),
     ("pack -(%a0),-(%a2),#0", 13), ("link %a2,#-8\n unlk %a2", 11), ("pea (%a0)", 7), ("bsr 1f\n1:", 7), ("jsr (%pc,1f)\n1:", 11),
     ("bra 1f\n nop\n1:", 6), ("beq.b 9b", 4), ("beq.w 9b", 6), ("dbra %d4,1f\n1:", 6), ("jmp (%pc,1f)\n nop\n1:", 8),
     ("movem.l %d0-%d3,(%a0)", 18), ("movem.l (%a0),%d0-%d3", 26), ("movem.l (%a0)+,%d0/%d1", 18),
     ("movep.w %d0,1(%a0)", 11), ("movep.l 1(%a0),%d0", 18), ("movec %vbr,%d0", 6), ("move.w %ccr,%d0", 4), ("move.w %d0,%ccr", 4),
     ("andi.b #255,%ccr", 12), ("move.w %d3,%sr", 8), ("move.l %usp,%a2", 2), ("trapv", 4), ("lea 1f(%pc),%a2\n1:", 4)]
for ea, c in FEA.items():
    T += [(f"move.l {ea},%d0", c + 2), (f"add.l {ea},%d0", c + 2), (f"add.l %d0,{ea}", c + 4), (f"tst.l {ea}", c + 2)]
    T += [(f"move.l {ea},(%a2)", c + 3), (f"move.l {ea},-(%a2)", c + 3)]
for ea, c in CEA.items():
    T += [(f"clr.l {ea}", c + 4)]
    if "+" not in ea and "-" not in ea: T += [(f"lea {ea},%a2", c + 2)]
for ea, c in {"(%a0)": 4, "(%a0)+": 4, "-(%a0)": 5, "8(%a0)": 5, "0x4000.w": 5, "0x404000.l": 7, "(8,%a0,%d6.l)": 7}.items():
    T += [(f"move.l %d0,{ea}", c), (f"move.w #1,{ea}", c + 2)]
KNOWN = {"movem.l %d0-%d3,(%a0)": "one step too many",
         "movep.l 1(%a0),%d0": "one step too many"}

p = argparse.ArgumentParser(); p.add_argument("image"); p.add_argument("--sim"); p.add_argument("--build", action="store_true")
p.add_argument("--cross", default="m68k-linux-gnu-"); p.add_argument("--all", action="store_true")
o = p.parse_args()
src = [" .cpu 68020", " .long 0x700000, start", " .org 0x400", "start: moveq #9,%d0", " movec %d0,%cacr", " moveq #0,%d6", " move.l #0x2700,%d3"]
for i, (t, _) in enumerate([("", 0)] + T):
    src += [" .balignw 256,0x4e71", f" moveq #2,%d7", "9: lea 0x400100,%a0", " lea 0x400200,%a1", " move.l %a0,(%a1)", " move.l %a0,8(%a1)", " lea 0x400400,%a2", " moveq #3,%d5",
            " moveq #2,%d4", " moveq #0,%d6", " move.l #0x2700,%d3", " moveq #-1,%d0", " moveq #1,%d1", " nop", " nop", " move.w %d0,0xFFFFD0", " nop", " " + t, " nop", " move.w %d0,0xFFFFD0", " nop", " subq.w #1,%d7", " bne 9b"]
src += [" move.w #1,0xFFFFF0", " bra ."]
if o.build:
    with tempfile.TemporaryDirectory() as d:
        open(d + "/t.S", "w").write("\n".join(src) + "\n")
        subprocess.run([o.cross + "as", "-o", d + "/t.o", d + "/t.S"], check=True)
        subprocess.run([o.cross + "ld", "-Ttext", "0", "-e", "0", "-o", d + "/t.elf", d + "/t.o"], check=True)
        subprocess.run([o.cross + "objcopy", "-O", "binary", d + "/t.elf", o.image], check=True)
if not o.sim: sys.exit()
out = subprocess.run([o.sim, o.image, "--max", "1000000"], capture_output=True, text=True).stdout
marks = [int(x) for x in re.findall(r"mark (\d+)", out)]
if len(marks) != 4 * (len(T) + 1): sys.exit(f"{len(marks)} marks for {len(T)} tests, stopped at or after {[t for t in T][max(0, len(marks) // 4 - 1):][:1]}\n" + out[-300:])
span = [marks[4 * i + 3] - marks[4 * i + 2] for i in range(len(T) + 1)]
bad = 0
for (t, want), s in zip(T, span[1:]):
    got = s - span[0]
    if got != want: bad += t not in KNOWN
    if got != want or o.all: print(f"{t!r:45} {got:4} clocks, the manual says {want}" + (f"  ({KNOWN[t]})" if t in KNOWN else ""))
print(f"{len(T)} clock counts, {bad} differ")
sys.exit(bad != 0)
