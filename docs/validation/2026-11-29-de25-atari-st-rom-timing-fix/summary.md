# DE25 Atari ST: ROM reads at DE10 speed

**Result.** With ROM reads launched in the CPU's phase slot (#2437), the
timing boot sector of the [cycle record](../2026-11-29-de25-atari-st-cycle-timing/summary.md)
gives the DE10's counts on Kit D25. `ROM` is 78,777 iterations a second,
against 78,778 on the DE10 and 59,443 on DE25 before. `RAM`, `REG` and `FRAME`
are within one of the DE10. `XBIOS` is 29 below the DE10 and 10 below Hatari.

## Cause

On DE25 the TOS ROM is in board SDRAM. `st_memory` serves a CPU read only in
the CPU's phase slot. A RAM read launches on the clock edge that sees the
address strobe (`early_ram_read` in `st_machine`) and catches that slot. A ROM
read launched a clock later, from the latched cycle, missed the slot, and
waited a whole four-cycle bus slot for the next one. On the DE10, `st_rom` is
block RAM and answers within the cycle, so the late launch costs nothing there.

The fix is in the DE25 derivation only (`boards/de25nano/atari-st/derive.py`).
`st_machine` there now launches a ROM read on the same edge, decoded as the
normal decoder's ROM branch: the supervisor reset-vector overlay, and
`fc0000`–`feffff`. It completes the read the way a RAM read completes. The
DE10's `st_machine.sv` is unchanged, so no DE10 build moves.

## Simulation

`standard_tb.cpp` times every CPU read of the diagnostic run, from address
strobe to release, in CPU clocks after the first, by target. It requires the
usual ROM read to take as long as the usual RAM read, for at least 99% of ROM
reads:

| Derivation | ROM reads (clocks: reads) | RAM reads | Check |
| --- | --- | --- | --- |
| Before | 4: 331, 5: 2, 6: 318 | 3: 22, 6: 6 | fails |
| With the fix | 3: 648, 5: 2, 6: 1 | 3: 28 | passes |

## Kit D25

The exact-head package is sealed from `563c01b43591e138d3f6ab1cdfdfc6df0e495016`:

- package `e8b1fbc97540b36cd7c984d4ae38612e0d965942312cb17a4cc680408b3fadba`
- `.fcore` SHA-256 `b49c3469d5f8cdc8eca79b5aef53ec59e42e73de92b2eb85d3e58514f7ab19da`
- BUILD_ID `1be808bbf392fc7544385d242c48eda0`, timing admitted

**The claim.** One claim, 29 November 11:09–11:17 EET, through
`scripts/powerboat/hil-de25-core.sh` at this head. The operator hold from the
[game acceptance record](../2026-11-29-de25-atari-st-game-acceptance/summary.md)
was added (`kit/hil-st-corpus.diff` there; the runner is unchanged since).

**Result.** All 22 checks of the smoke passed. Conformance is one of them,
and it passed with nothing pending. In the hold, `timing-run.py` from that record launched the timing
disk twice, with user-supplied TOS 1.04 UK, and grabbed the screen at 60, 90
and 120 s. All six frames are byte-identical. The runner then restored the
baseline, verified the restore and MENU, and logged Kit D25 FREE (baseline
verified) at 11:17:58.

Counts from the third pass. The other passes are within one of these.

| Test | Hatari 2.4.1 | DE10, Kit A | DE25 before | DE25, this PR |
| --- | --- | --- | --- | --- |
| `RAM` | 78,778 | 78,774 | 78,460 | 78,773 |
| `ROM` | 78,779 | 78,778 | 59,443 | 78,777 |
| `REG` | 63,532 | 63,531 | 63,280 | 63,530 |
| `XBIOS` | 6,248 | 6,267 | 5,165 | 6,238 |
| `FRAME` | 63,473 | 63,463 | 63,213 | 63,462 |
| `VBL5S` | 250 | 250 | 250 | 250 |

**`XBIOS`.** `XBIOS` differs between all three machines, Hatari and the DE10
included. `Random()` multiplies its seed with `mulu`, whose time depends on
its operand. Each machine seeds from `_hz_200` at its first call, so the work
per call can differ; that is a likely cause, not a measured one. The bus-path
tests (`RAM`, `ROM`, `REG`, `FRAME`) do not depend on a seed, and they match.

![DE25 Kit D25 with this PR](frames/de25-d25.png)
