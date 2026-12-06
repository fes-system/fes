# pc386: Windows 95 OSR2.5 on the RTL 486SX, 2 December 2026

Step 2 of [#2548](https://github.com/DeanoC/fes/issues/2548), Windows 95 on
the DE25 486SX (tracker [#1962](https://github.com/DeanoC/fes/issues/1962)).
It boots the `win95-osr2` drive from the
[oracle record](../2026-12-01-pc386-win95-oracle/summary.md) on pc386's
machine with `fes_i386_cpu` at `I486 = 1` (the 486SX identity, no 387) as the
CPU. It changes no RTL.

**Result.**
- **Windows 95 reaches the desktop on the RTL, from reset.** With no handover
  and no oracle step, the RTL runs the BIOS and MS-DOS 7.1 to `C:\>`. It then
  runs `win`, the per-boot configuration update and Windows' load, through to
  the idle desktop. The suite's verdict is `PASS game`, and the run ends at
  its 16.0 s limit, not at a prompt. The RTL report shows 508,859,609
  instructions retired, 204,631,408 of them in protected mode across 3
  protected-mode entries, with 0 oracle steps, 0 protected steps, no stops and
  no CPU resets.
- **Its frames match the oracle's.** Of the 32 frames (every 0.5 s), 23 are
  byte-identical to the oracle run's frames at the same simulated second.
  That includes the desktop at 11.0 s and the idle desktop from 15.0 s to
  16.0 s. The other 9 differ only in timing (below).
- **A handover run agrees.** A second run, in which the oracle boots DOS and
  the RTL takes over at `C:\>`, also passes. Its RTL retired 247,249,839
  instructions with 0 oracle steps, and 27 of its 32 frames match the
  oracle's.

This is the rule of the
[486 games record](../2026-11-23-pc386-486-games/summary.md#the-rtl-runs):
from reset, at `I486 = 1`, no 387, no handover. The handover run is a
cross-check and a speed experiment, not evidence under that rule.

## The runs

Both ran at main `81e7a63aa` on chip-30x0-ai-dev with Verilator 5.032,
under `nice`, with `FES_PC386_DRIVES` set to the private store that holds
`win95-osr2` (`4365ef01…`).

**From reset** (the evidence), in this worktree:

```sh
python3 scripts/sim_fes_pc386.py --suite game --game win95 --drive win95-osr2 \
  --cpu rtl --cpu-level 4 --limit-seconds 16 --frame-every 0.5 --download --jobs 4
```

It took 7 h 20 min of wall time. [`report-reset.json`](report-reset.json) is
its report, trimmed the same way as the oracle record's: the screen text and
frame paths are removed, BIOS debug lines are kept as counts, and the RTL's
self-modifying-code event list is kept as a count.

**Handover at `C:\>`** (the cross-check), the same command with
`--rtl-at-prompt` and `--jobs 8`, run alongside the first in a scratch
worktree at the same commit. That worktree also had a scratch change, not
committed, that added `--threads 4` to the bench's two Verilator builds (the
CPU library and the machine). The RTL took over at cycle 445,012,439
(4.45 s). The run took 3 h 28 min. [`report-handover.json`](report-handover.json)
is its report, trimmed the same way.

Both reports log the same BIOS debug lines as the oracle run: one `IDE time
out`, APM `5300h` and the `F963h` probe unsupported, and 16 `EISA BIOS not
present`. There are no panics and no bench failures.

## Frames against the oracle

The frames stay on scratch. Each was compared byte for byte with the oracle
run's frame at the same simulated second
([oracle record](../2026-12-01-pc386-win95-oracle/summary.md#the-run)).

| Frame | From reset | Handover | What differs |
| ---: | --- | --- | --- |
| 1.0, 2.5, 9.0 s | differs | 1.0 and 2.5 match; 9.0 matches | a 9×2-pixel block at the start of a text line: the text cursor in another blink phase |
| 5.0 s | differs | matches | 204 bytes in the bottom text row, cols 47–71 px: the `win` line being echoed, a few clocks apart |
| 10.5 s | differs | differs | the oracle is still in 720×400 text; the RTL has switched to 640×480 |
| 13.0, 14.5 s | differs | differs | the pointer area at about (314–341, 230–258): the hourglass |
| 13.5 s | differs | differs | the oracle has drawn the icons; the RTL is still on the bare teal desktop (from reset: no pointer yet; handover: the hourglass) |
| 14.0 s | differs | differs | from reset: 315 bytes, none in the icon column; handover: 20,026 bytes spread across the screen, while the desktop is still being drawn |
| every other frame | matches | matches | — |

From 15.0 s on, both RTL runs match the oracle's desktop exactly. The
differences are the RTL running slightly ahead of or behind the oracle in
time. That is expected, because the two CPUs take a different number of
clocks per instruction. No frame shows wrong content.

## Simulation speed

| Stretch | 1 thread (from reset) | 4 threads (handover) |
| --- | ---: | ---: |
| Oracle CPU, BIOS and DOS boot | about 2.5 wall min per simulated s (oracle record) | about 7.4 |
| RTL CPU, 5–7 s | about 24 | about 15.5 |

Both runs shared the host with each other and with a Quartus fit, so the
numbers are rough. With the RTL as the CPU, four Verilator threads ran about
1.5× faster than one. With the oracle as the CPU they ran about 3× slower:
each clock has too little work to split. A `--threads` option for long RTL
runs is a separate bench change, not part of this record.

## What this does not cover

- **The kit.** Step 3 of #2548 runs the drive on Kit D25 with the `486sx`
  package.
- **Sound and the 32-bit disk driver.** These are as in the oracle record:
  the drive has no Sound Blaster driver, and whether `ESDI_506.PDR` took the
  disk is unknown.
- **Beyond the idle desktop.** No program was opened. The runs end 5 s after
  the desktop appears.
