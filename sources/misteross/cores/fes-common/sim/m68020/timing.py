#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Clock counts of the 68EC020 and 68EC030 against the "cache case" of Motorola's tables.

  timing.py IMAGE --build [--cross m68k-linux-gnu-]     assembles the program, the same for both
  timing.py IMAGE --sim SIMULATION [--cpu 030] [--all]  runs it and compares
                            [--wait N]              68030: some of it with N wait states

Each instruction runs from the cache between two NOPs, which wait for its last
write. The numbers are the cache case of section 8 of the MC68020 User's Manual
and section 11.6 of the MC68030 User's Manual, instruction and address added up,
less their overlap. The 68030 reads and writes in two clocks, without its data cache.
Lines that differ are printed; the known ones are listed in KNOWN with the reason.
"""
import argparse, re, subprocess, sys, tempfile

FEA = {"(%a0)": 4, "(%a0)+": 4, "-(%a0)": 5, "8(%a0)": 5, "0x4000.w": 4, "0x404000.l": 4, "(8,%a0,%d6.l)": 7,
       "(0x100,%a0,%d6.l)": 7, "(0x12344,%a0,%d6.l)": 13, "([%a1])": 12, "([8,%a1],%d6.l,4)": 16}
CEA = {"(%a0)": 2, "(%a0)+": 2, "-(%a0)": 2, "8(%a0)": 2, "0x4000.w": 2, "0x404000.l": 4, "(8,%a0,%d6.l)": 4,
       "(0x100,%a0,%d6.l)": 6, "(0x12344,%a0,%d6.l)": 12, "([%a1])": 11, "([8,%a1],%d6.l,4)": 15}
# The 68030's: fetch, calculate, and both with an immediate word before the address.
FEA3 = dict(zip(FEA, (3, 3, 4, 4, 4, 4, 6, 6, 12, 10, 12)))
CEA3 = dict(zip(CEA, (2, 2, 2, 2, 2, 4, 4, 6, 12, 10, 12)))
FIEA = dict(zip(FEA, (3, 5, 4, 4, 6, 6, 8, 8, 14, 12, 14)))
CIEA = dict(zip(CEA, (2, 4, 2, 4, 4, 6, 6, 8, 14, 12, 14)))
# Instruction, 68020, 68030. None is not checked.
T = [("nop", 2, 2), ("move.l %d0,%d1", 2, 2), ("movea.l %d0,%a2", 2, 2), ("moveq #1,%d0", 2, 2), ("add.l %d0,%d1", 2, 2), ("addq.l #1,%d0", 2, 2),
     ("addi.w #300,%d0", 4, 4), ("addi.l #300000,%d0", 6, 6), ("andi.w #3,(%a0)", 10, 6), ("move.w #1,%d0", 4, 4), ("move.l #1000,%d0", 6, 6),
     ("cmpa.l %d0,%a2", 4, 4), ("exg %d0,%d1", 2, 4), ("swap %d0", 4, 4), ("ext.l %d0", 4, 4), ("clr.l %d0", 2, 2), ("not.l %d0", 2, 2),
     ("tst.l %d0", 2, 2), ("seq %d0", 4, 4), ("nbcd %d0", 6, 6), ("abcd %d0,%d1", 4, 4), ("abcd -(%a0),-(%a2)", 16, 13), ("addx.l %d0,%d1", 2, 2),
     ("addx.l -(%a0),-(%a2)", 12, 9), ("cmpm.l (%a0)+,(%a2)+", 9, 8), ("lsl.l #1,%d0", 4, 4), ("lsl.l %d1,%d0", 6, 6), ("asl.l #1,%d0", 8, 6),
     ("asr.l #1,%d0", 6, 4), ("rol.l #1,%d0", 8, 6), ("roxl.l #1,%d0", 12, 12), ("asl.w (%a0)", 10, 9), ("lsr.w (%a0)", 9, 7), ("ror.w (%a0)", 11, 9),
     ("btst #1,%d0", 4, 4), ("bset %d1,%d0", 4, 6), ("bset %d1,(%a0)", 8, 9), ("mulu.w %d1,%d0", 27, 28), ("mulu.l %d1,%d0", 43, 46),
     ("divu.w %d5,%d0", 44, 44), ("divs.w %d5,%d0", 56, 56), ("divu.l %d5,%d0", 78, 80), ("divs.l %d5,%d0", 90, 92), ("bfextu %d0{#3:#9},%d1", 8, 12),
     ("bfextu (%a0){#3:#9},%d1", 15, 14), ("bfextu (%a0){#3:#32},%d1", 20, 20), ("bfins %d1,%d0{#3:#9}", 10, 14), ("bfins %d1,(%a0){#3:#9}", 16, 14),
     ("bfins %d1,(%a0){#3:#32}", 22, 20), ("bfffo %d0{#3:#9},%d1", 18, 22), ("bfset %d0{#3:#9}", 12, 16), ("bfset (%a0){#3:#9}", 18, 16),
     ("bftst %d0{#3:#9}", 6, 10), ("tas %d0", 4, 4), ("tas (%a0)", 14, 14), ("cas.l %d0,%d1,(%a0)", 14, 13), ("chk.w %d5,%d6", 8, 8),
     ("cmp2.l (%a0),%d0", 20, 23), ("pack %d0,%d1,#0", 6, 6), ("unpk %d0,%d1,#0", 8, 8), ("pack -(%a0),-(%a2),#0", 13, 11),
     ("link %a2,#-8\n unlk %a2", 11, 9), ("pea (%a0)", 7, 6), ("bsr 1f\n1:", 7, 6), ("jsr (%pc,1f)\n1:", 11, 8), ("bra 1f\n nop\n1:", 6, 6),
     ("beq.b 9b", 4, 4), ("beq.w 9b", 6, 6), ("dbra %d4,1f\n1:", 6, 6), ("jmp (%pc,1f)\n nop\n1:", 8, 8), ("movem.l %d0-%d3,(%a0)", 18, 14),
     ("movem.l (%a0),%d0-%d3", 26, 26), ("movem.l (%a0)+,%d0/%d1", 18, 20), ("movep.w %d0,1(%a0)", 11, 10), ("movep.l 1(%a0),%d0", 18, 14),
     ("movec %vbr,%d0", 6, 6), ("move.w %ccr,%d0", 4, 4), ("move.w %d0,%ccr", 4, 4), ("andi.b #255,%ccr", 12, 12), ("move.w %d3,%sr", 8, 8),
     ("move.l %usp,%a2", 2, 4), ("trapv", 4, 4), ("lea 1f(%pc),%a2\n1:", 4, 4)]
T += [("lsl.l %d0,%d1", None, 8), ("asr.l %d0,%d1", None, 10), ("asl.l %d1,%d0", None, 8), ("ror.l %d1,%d0", None, 8), ("movec %d1,%dfc", None, 12),
      ("movec %d1,%caar", None, 6), ("chk2.w 0x10.w,%d6", None, 24), ("cas.l %d6,%d1,(%a1)+", None, 15), ("cas.l %d0,%d1,(%a2)", None, 13),
      ("adda.w %d0,%a2", None, 4), ("suba.w (%a0),%a2", None, 7), ("cmpa.l (%a0),%a2", None, 7), ("cmpi.w #3,(%a0)", None, 5), ("btst #1,(%a0)", None, 7),
      ("seq (%a0)", None, 7), ("move.w %ccr,(%a0)", None, 6), ("move.w (%a0),%ccr", None, 7), ("not.w (%a0)", None, 6),
      ("bfchg (%a0){#3:#32}", None, 24), ("bfffo (%a0){#3:#9},%d1", None, 24), ("bftst (%a0){#3:#32}", None, 16), ("movep.l %d0,1(%a0)", None, 14),
      ("link.l %a2,#-8\n unlk %a2", None, 11), ("link.w %a2,#-8\n add.l %d1,%d2\n unlk %a2", None, 11),
      ("cas2.l %d0:%d1,%d1:%d1,(%a0):(%a1)", None, 24), ("pea 1f(%pc)\n rts\n1:", None, 14), ("pea 1f(%pc)\n move.w %d0,-(%sp)\n rtr\n1:", None, 21),
      ("moves.l (%a0),%d1", None, 9), ("moves.l %d1,(%a0)", None, 7), ("movem.l %d0-%d1,-(%a0)", None, 10), ("lea 1f(%pc),%a2\n jmp (%a2)\n1:", 10, 10),
      ("jmp (1f).l\n1:", 6, 6), ("jmp 1f(%pc,%d6.l)\n1:", 10, 10), ("unpk -(%a0),-(%a2),#0", None, 11), ("sbcd -(%a0),-(%a2)", None, 13),
      ("clr.l (%a0)", 6, 5), ("bset %d1,(%a0)\n bset %d1,(%a0)", None, 18)]
# Each of these with an instruction behind it that starts in the last clock of a write.
TAIL = ("andi.w #3,(%a0)", "seq (%a0)", "not.w (%a0)", "clr.l (%a0)", "moves.l %d1,(%a0)", "pea (%a0)", "pea (%a0)")     # PEA: two clocks
T += [(t + "\n add.l %d1,%d2", None, c3 + 2 - TAIL.count(t) - (t.endswith("-(%a2)") or t.endswith("-(%a2),#0"))) for t, _, c3 in T]
for ea in FEA:
    f, f3 = FEA[ea], FEA3[ea]
    T += [(f"move.l {ea},%d0", f + 2, f3 + 2), (f"add.l {ea},%d0", f + 2, f3 + 2), (f"add.l %d0,{ea}", f + 4, f3 + 3), (f"tst.l {ea}", f + 2, f3 + 2)]
    T += [(f"move.l {ea},(%a2)", f + 3, CEA3[ea] + 4), (f"move.l {ea},-(%a2)", f + 3, CEA3[ea] + 4), (f"move.l {ea},0x4000.l", None, f3 + 6)]
    T += [(f"addi.w #3,{ea}", None, FIEA[ea] + 3), (f"mulu.w {ea},%d0", None, CEA3[ea] + 28), (f"mulu.l {ea},%d0", None, CIEA[ea] + 44),
          (f"cmpa.w {ea},%a2", None, f3 + 4)]
for ea in CEA:
    T += [(f"clr.l {ea}", CEA[ea] + 4, CEA3[ea] + 3)]
    if "+" not in ea and "-" not in ea:
        T += [(f"lea {ea},%a2", CEA[ea] + 2, CEA3[ea] + 2), (f"bfextu {ea}{{#3:#9}},%d1", None, CIEA[ea] + 12)]
FIEAL = {"(%a0)": 4, "(%a0)+": 7, "-(%a0)": 4, "8(%a0)": 6, "0x4000.w": 8, "0x404000.l": 8, "(8,%a0,%d6.l)": 10, "([%a1])": 14}
T += [(f"eori.l #3,{ea}", None, c + 3) for ea, c in FIEAL.items()]
# MOVE to memory, from a register and from an immediate word.
for ea, c, a, b in [("(%a0)", 4, 3, 6), ("(%a0)+", 4, 3, 6), ("-(%a0)", 5, 4, 6), ("8(%a0)", 5, 4, 6), ("0x4000.w", 5, 4, 6), ("0x404000.l", 7, 6, 8),
                    ("(8,%a0,%d6.l)", 7, 6, 8), ("(0x100,%a0,%d6.l)", None, 8, 10), ("(0x12344,%a0,%d6.l)", None, 14, 16), ("([%a1])", None, 10, 12),
                    ("([8,%a1],%d6.l,4)", None, 12, 14)]:
    T += [(f"move.l %d0,{ea}", c, a), (f"move.w #1,{ea}", c and c + 2, b)]
# Address forms that FEA and CEA do not have.
T += [("move.l 9b+2(%pc),%d0", None, 6), ("cmpi.w #3,9b+2(%pc)", None, 6), ("cmpi.l #3,(9b+2,%pc,%d6.l)", None, 12), ("mulu.l #3,%d0", None, 50),
      ("mulu.l 9b+2(%pc),%d0", None, 48), ("bfextu 9b+2(%pc){#3:#9},%d1", None, 16), ("move.l (0x4000.w,%za0,%d6.l),%d0", None, 10),
      ("move.l ([0x400200.l,%za0]),%d0", None, 18), ("move.l ([8.w,%a1,%d6.l]),%d0", None, 14), ("move.l %d0,([%a1],0x12344.l)", None, 14),
      ("bfffo (%a0){#3:#32},%d1", None, 30)]
# Two instructions, the second in the tail of the first.
T += [("move.l %d0,(%a0)\n add.l %d1,%d2", None, 4), ("move.l %d0,(%a0)\n move.l (%a0),%d1", None, 7), ("move.l %d0,(%a0)\n move.l %d1,(%a0)", None, 6),
      ("move.l %d0,(%a0)+\n move.l (%a0)+,%d1", None, 8), ("move.l (%a0),%d1\n add.l %d1,%d2", None, 7), ("move.l (%a0),(%a2)\n add.l %d1,%d2", None, 8),
      ("add.l %d0,(%a0)\n move.l 8(%a0),%d1", None, 11), ("move.l %d0,-(%a0)\n add.l %d1,%d2", None, 4),
      ("clr.l (%a0)\n clr.l %d1\n clr.l %d2", None, 8),
      ("move.l %d0,(%a0)\n tst.l %d1", None, 5), ("move.l %d0,(%a0)\n abcd %d0,%d1", None, 7), ("move.l %d0,(%a0)\n nbcd %d0", None, 9),
      ("move.l %d0,(%a0)\n cmpm.l (%a0)+,(%a2)+", None, 11), ("move.l %d0,(%a0)\n link.w %a2,#-8\n unlk %a2", None, 12),
      ("move.l %d0,(%a0)\n clr.l (%a0)+", None, 8), ("move.l %d0,(%a0)\n move.l %d1,-(%a0)", None, 7), ("move.l %d0,(%a0)\n move.l %d1,8(%a0)", None, 6),
      ("move.l %d0,(%a0)\n addi.w #3,%d1", None, 6)]
KNOWN = {"020": {"movem.l %d0-%d3,(%a0)": "one step too many",
                 "movep.l 1(%a0),%d0": "one step too many"},
         "030": {"movep.l 1(%a0),%d0": "one step too many",
                 "movep.l 1(%a0),%d0\n add.l %d1,%d2": "one step too many",
                 "moves.l %d1,(%a0)\n add.l %d1,%d2": "no overlap",
                 "pea (%a0)\n add.l %d1,%d2": "tail of one clock, not two",
                 "move.l %d0,-(%a0)\n add.l %d1,%d2": "tail of one clock, not two"}}

p = argparse.ArgumentParser(); p.add_argument("image"); p.add_argument("--sim"); p.add_argument("--build", action="store_true")
p.add_argument("--cross", default="m68k-linux-gnu-"); p.add_argument("--wait", type=int, default=0, choices=(0, 1, 2)); p.add_argument("--all", action="store_true"); p.add_argument("--cpu", default="020", choices=("020", "030"))
o = p.parse_args()
src = [" .cpu 68020", " .long 0x700000, start", " .org 0x400", "start: moveq #9,%d0", " movec %d0,%cacr", " moveq #0,%d6", " move.l #0x2700,%d3"]
for t, _, _ in [("", 0, 0)] + T:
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
out = subprocess.run([o.sim, o.image, "--max", "1000000"] + (["--steady", "--wait", str(o.wait)] if o.cpu == "030" else []), capture_output=True, text=True).stdout
marks = [int(x) for x in re.findall(r"mark (\d+)", out)]
if len(marks) != 4 * (len(T) + 1): sys.exit(f"{len(marks)} marks for {len(T)} tests, stopped at or after {[t for t in T][max(0, len(marks) // 4 - 1):][:1]}\n" + out[-300:])
span = [marks[4 * i + 3] - marks[4 * i + 2] for i in range(len(T) + 1)]
bad = 0
known = KNOWN[o.cpu]
if o.wait:                                      # with wait states only these are checked
    late = {"move.l (%a0),%d0": o.wait, "add.l 8(%a0),%d0": o.wait, "cmpm.l (%a0)+,(%a2)+": 2 * o.wait,
            "movem.l (%a0),%d0-%d3": 0, "movem.l (%a0)+,%d0/%d1": 0}      # MOVEM has two clocks to spare
    T = [(t, c, c3 + late[t] if t in late else None) for t, c, c3 in T]
checked = 0
for (t, *wants), s in zip(T, span[1:]):
    got, want = s - span[0], wants[o.cpu == "030"]
    if want is None: continue
    checked += 1
    if got != want: bad += t not in known
    if got != want or o.all: print(f"{t!r:45} {got:4} clocks, the manual says {want}" + (f"  ({known[t]})" if t in known else ""))
print(f"{checked} clock counts, {bad} differ")
sys.exit(bad != 0)
