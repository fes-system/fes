# New port versions on the DE25 kits

Eight MiSTer ports got new pins on 25 December 2026. Each package below went
through the kit queue, on kits 461 and CBL where the core reads the SDRAM: both
take its words later than J8G does, so a pass on J8G alone proves nothing there.
The tables with frame rates, sound and saves are in the pull requests; this
record keeps the logs behind them.

| Port | Package | Pull request | Checks passed / failed | Folder in the archive |
| --- | --- | --- | --- | --- |
| Mega Drive | `d4c8ae622c7c` | [1140](https://github.com/fes-system/fes/pull/1140) | 461 127 / 0, CBL 128 / 0 | `kt91/md` |
| GBA | `6d1d78b4f59c` | [1138](https://github.com/fes-system/fes/pull/1138) | 461 53 / 0, CBL 54 / 0 | `kt91/gba` |
| NES | `472fcb5f0749` | [1142](https://github.com/fes-system/fes/pull/1142) | CBL 85 / 0 | `kt91/nes` |
| SNES | `284315d4bd6a` | [1144](https://github.com/fes-system/fes/pull/1144) | 461 72 / 2 and 50 / 0, CBL 73 / 2 | `kt91/snes` |
| Neo Geo | `27e79c0a8a9f` | [1137](https://github.com/fes-system/fes/pull/1137) | 461 102 / 0, CBL 103 / 0 | `kt92/neogeo` |
| SVI-328 | `98da90baee16` | [1148](https://github.com/fes-system/fes/pull/1148) | CBL 133 / 0 | `kt93/svi` |
| Template | `1bfa8422de8c` | [1076](https://github.com/fes-system/fes/pull/1076) | 461 54 / 0 | `kt94/template` |
| Neo Geo | `c674c58b10b7` | [1164](https://github.com/fes-system/fes/pull/1164) | 461 117 / 0, CBL 118 / 0 | `kt97/neogeo` |
| GBA | `7ef0abbf9328` | [1163](https://github.com/fes-system/fes/pull/1163) | 461 53 / 0, CBL 54 / 0 | `kt97/gba` |
| PSX | `2d8f93a9d384` | [1143](https://github.com/fes-system/fes/pull/1143) | 461 PAL 59 / 0 and NTSC 69 / 0, CBL NTSC 70 / 0 | `kt97/psx` |
| PSX | `6d293c641888` | [1191](https://github.com/fes-system/fes/pull/1191) | 461 memory test 8 / 0, PAL 59 / 0 and NTSC 69 / 0, CBL NTSC 70 / 0 | `kt97/psx` |

The two failed checks of the SNES want a moving picture where the two games stand
still; the pull request shows that the published package stands still there too.

## PSX: black with the first row timing

Package `a4322e297cbd` had an SDRAM controller that keeps the chip's row timing,
and stayed black on all three kits. A start program of ours in place of the BIOS
showed why on 461: nine kinds of memory test passed, and then the CPU ran a word
that is no instruction, at jumps inside a cache line that had just been fetched.
The controller gave the CPU the first word of a line two clocks early. The
package with the controller from before passed the whole program 15 times in a
minute. The lesson is in the [SDRAM guide](../../de25-sdram.md#rows-and-refresh).

Package `6d293c641888` has the corrected controller: it keeps the row timing and
gives the first word when upstream does. It passed that program, then the games.

## The kernel that hands over a whole core

Since that day all three DE25 kits start the kernel of
[PR 1070](https://github.com/fes-system/fes/pull/1070) from their own cards: J8G
in the morning, CBL at 13:03 and 461 at 13:35 Sofia time. Until 14:10 their
kernel logs count 281 loads, the Menu's included: 193 on J8G, 60 on CBL and 28 on
461. None has the line `buffer claim failed`. They are in the archive's folder
`kernel`, with the loads of each run in `loads.csv`.

By itself that says little. The old kernel logged the line three times in about
2,960 loads, and at that rate three such days in four would pass without it. What
shows the fix is the [test of 24 December](../2026-12-24-de25-late-core-piece/summary.md):
a pause between two pieces of a core hangs the FPGA's controller, and this kernel
sends no pieces.

The logs are in the [archive](ARCHIVE.md).
