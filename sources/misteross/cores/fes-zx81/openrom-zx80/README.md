# Open ZX80 ROM (work in progress)

A clean-room, GPL-2.0-or-later integer BASIC for the ZX80 model of `fes.zx81`, written
for FES like the [open ZX81 ROM](../openrom). It fits the ZX80's 4 KiB ROM:
`make zx80-openrom` (in `sources/misteross`) writes `build/zx80-openrom/`
with 5 bytes free beside the 512-byte character set (`$0E00`), and
`make sim-fes-zx80-openrom` replays the recorded scripts on the RTL. Select
the 4096-byte file as the `fes.zx81` package's `machine-rom`; FogCast puts it in
the ZX80 half of the image.

On Kit A (2026-11-06, the sealed `fes.zx80` 0.1.0 package `219d43bc`, keys
through the kit agent's USB keyboard stream) it boots to the K cursor and
runs the `for`, `gosub` and `if` regression programs and LIST with the same
screens as the harness. That run found a USB keyboard's SHIFT, pressed just
before its key, typing shifted keys twice; `wait_key` now decodes the keys
at the moment it reads them.

## What it does

The 4 KiB image matches the Sinclair ZX80 ROM on every recorded probe
(memory and screen dumps in `dev/ref`), apart from the deliberate differences
below, both in the fast harness and on the
FES ZX80 RTL (`dev/build_probe.sh`). The RTL comparator also loads
`dev/ref/prog3.o` through the machine's `$0207` trap and checks its program,
variables and screen against `dev/regress.expected`. The fast-harness
regressions in `dev/regress.py` cover:

- the published interface: system variables, program and variable record
  formats, character codes and keywords, `.o` images loaded through the
  core's trap at `$0207` (back at `$0203`), INT display at `$0038`;
- the K/L cursor and the edit-time syntax check (inverse S, NEWLINE refused),
  which, as on the original, also marks nesting too deep for the stack;
- listing with the current-line marker, EDIT, cursor left/right/up/down,
  HOME, RUBOUT; INPUT with its line after the program's output;
- all statements; integer arithmetic with overflow (report 6); strings,
  `TL$`, `CODE`, `CHR$`, `STR$`; one-dimensional arrays; `FOR`, `GOSUB`;
  `RND`/`RANDOMISE` with the original's sequence; `PEEK`, `POKE`, `USR`;
  reports `m/n`, `CONTINUE`, BREAK; 1 KiB and 16 KiB RAM, including a 1 KiB
  `.o` whose listing fills the RAM: a typed key first drops the editor's
  display file (`out_trim`), so `RUN` still goes in.

The display has no NMI on the ZX80: border lines are counted by the same
INT/HALT mechanism as the character rows, and an idle frame takes the same
time whatever is pressed. On the RTL, `dev/zx80_probe_tb.cpp geometry`
gives what the original gives: 310 lines, 6 of sync, the cursor cell at
lines 243-250, pixels 36-43 (`TOP_LINES`, `BOT_LINES` and `VSYNC_PAD` in
`hw.asm` set them).

Deliberate differences: SAVE does nothing (the core keeps no ZX80 tape
output); an error, overflow included, stops its statement at once (the
original carries on with effects suppressed, so a comma in PRINT still moves
on and a later error in the statement replaces the report: `DELIBERATE` in
`dev/compare.py` holds the one recording that shows it); the listing pages rather than scrolling by one line; the edit line is not emptied while a report shows; a line that was never
checked (only a hand-made image can hold one) stops at a wrong symbol with
report 0.

## Working on it

    dev/build_dev.sh                                   # build/zx80-openrom-dev/dev.bin
    python3 dev/regress.py ../../../build/zx80-openrom/zx80-openrom.bin ../../../build/zx80-openrom/zx80-openrom.sym
    python3 dev/compare.py ../../../build/zx80-openrom/zx80-openrom.bin ../../../build/zx80-openrom/zx80-openrom.sym

(paths from this directory). The harness needs the `z80` Python package. On
the RTL, `dev/build_probe.sh ROM.hex OUTDIR` builds `zx80_probe_tb.cpp`;
`OUTDIR/Vzx81_machine probe "KEYS"` dumps memory and screen after typing, and
`dev/rtl_compare.py OUTDIR/Vzx81_machine` replays every recorded script and
types some with SHIFT pressed first, as a USB keyboard does.

The fit is tight. The source asks the assembler for `floatorder 28`, the
layout (from a seeded search) that keeps the most `jr` short and packs the
gaps; with another seed, or a few more bytes of code, it may not fit, and
`dev/build_dev.sh` (an 8 KiB image the harness can run whatever the size)
still works. Each seed takes about half a minute to try.
