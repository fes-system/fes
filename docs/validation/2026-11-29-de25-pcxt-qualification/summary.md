# PC/XT qualification on Kit D25

Tracker [#2329](https://github.com/DeanoC/fes/issues/2329), PC/XT. This runs
the [plan](plan.md), committed before the runs, on Kit D25 (`de25-j8g`,
serial `TRWU8J8G`). It repeats the DE10 qualification
([7 November](../2026-11-07-pcxt-qualification/summary.md),
[8–10 November reruns](../2026-11-08-pcxt-qualification-reruns/summary.md))
on the sealed DE25 package.

## Result

| Case | Verdict | Run |
| --- | --- | --- |
| 1. COM/DOS baseline | **PASS** | 1 |
| 2. Library Save, Stop, relaunch, readback | **PASS** | 1 |
| 3. Unsaved write, then Stop and relaunch | **PASS** against policy: Stop saved the bound disk | 1 |
| 4. Ctrl+Alt+Del at `A:\>` | **PASS** | 1 |
| 5. Paratrooper, 2 × 10 min | **PASS** | 1 |
| 6. Alley Cat, 2 × 10 min | **PASS** for movement, jumps, lives lost and new games; window objective **INCONCLUSIVE** | 2 |
| 7. Rogue play runs | **PARTIAL**: map and movement PASS, and one of five tries reached Level 2 by the stairs; the eight-direction check **INCONCLUSIVE** | 1, 2 |
| 8. Rogue save and restore across a relaunch | **PASS** | 1 |
| 9. Speed and speaker pitch against MAME `ibm5150` | **PARTIAL**: PASS for Paratrooper speed and tones and Alley Cat's title-tune timing; Alley Cat's tone bins **INCONCLUSIVE** (not compared) | 1, 2 |

The plan's exclusions stand. These were not run:

- raw (unbound) insert;
- repeated relaunch from the TV menu;
- power loss and cold power cycle;
- the SDRAM at 100 MHz under sustained load (#2068).

## Package, kit and runs

- **Package.** `fes.pcxt-dos` `0f30e76382a4ca9c052b75f6d2ff271147e9270b530f1651b34d4aba4c65a8cf`,
  with `.fcore` SHA-256 `c1c1c5849ac6bf929247abe2e0331ce97ee366e0e8a50dfa0d858df584ac29d6`.
  It has a [smoke receipt](../2026-11-29-de25-pcxt-sealed/smoke-receipt.json)
  and a [conformance receipt](../2026-11-29-de25-pcxt-conformance/conformance-receipt.json).
- **Kit.** Image `a1c51ac3…`, with boot ID
  `7fe4f294-65e1-48d7-a6a7-f74d70355ed7` throughout. The baseline bundle is
  `cbf46803…`. Both runs installed exact-head kit software as bundle
  `1eb73934…`.
- **Runs.** There were two `scripts/powerboat/hil-de25-core.sh` runs at this
  branch's plan head `321fbb5c4c40713eb223a593d2a9dc948740f56a`. Each had
  the operator hold the plan describes. Each run:
  1. claimed J8G in the ledger;
  2. ran the smoke (PASS) and the `fes.pcxt-dos` conformance (PASS);
  3. held the kit for the driver;
  4. restored the baseline bundle and verified 21 of 21 restore checks;
  5. logged J8G FREE.

| Run | Claimed | Hold | Released FREE, baseline verified | Cases |
| --- | --- | --- | --- | --- |
| 1 | 05:29:09 | 05:33–06:55 | 06:56:18 | 1–5, 7 (two tries), 8, 9 |
| 2 | 08:59:03 | 09:03–09:59 | 09:59:39 | 6, 7 (three tries), 9 (Alley Cat) |

Times are 29 November 2026, +02:00. Run 2 repeats the cases that run 1's
driver didn't finish (see [Driver faults](#driver-faults)). The evidence
directories on Powerboat are `/data/claude-pcxt-t1/qrun-20261129-052826`
and `/data/claude-pcxt-t1/qrun-20261129-085825`.

[`qualification-receipt.json`](qualification-receipt.json) records the
identities and verdicts. Only DOS and FES frames are committed. Game frames,
audio and the game disks stay on Powerboat, and no game hashes are recorded.

## Disks

The disks are as in the plan:

- **COM disk.** `pcxt_acceptance_media.py com` at the plan head.
- **Game disks.** Each is the COM disk plus one game's files from Deano's
  eXoDOS 6.04 zips: `TROOPER.COM`, the CGA `CAT.EXE`, or `ROGUE.EXE`.
- **Launches.** Every launch used a fresh library entry bound to one disk,
  with the package's firmware selected.

## Cases

Text was read from the HDMI frames with tesseract. The automatic OCR
verdicts misread the multi-column screens (for example "hack" for "back"),
so every case below is judged by eye from its frames, as the plan allows.

### 1. COM/DOS baseline: PASS

GLaBIOS POSTs a cold boot (`Boot [COLD]`, 640 KB, 8088, CGA), and FreeDOS
reaches `A:\>`. `FESCOM` prints `FES COM READY (PRESS K)`, `K` gives
`FES COM PASS`, and `DIR` lists the disk ([frame](frames/q-com-pass.png)).

### 2. Library Save, Stop, relaunch, readback: PASS

The driver:

1. wrote `SAVED.TXT`;
2. called `save-disk`;
3. stopped the session and relaunched.

After a cold boot, `TYPE SAVED.TXT` prints `FES2329 SAVED MARKER`
([frame](frames/q-com-saved-readback.png)).

### 3. Unsaved write, then Stop and relaunch: PASS against policy

The driver wrote `UNSAVED.TXT` with no Save, then stopped and relaunched.
`TYPE UNSAVED.TXT` prints `FES2329 UNSAVED MARKER`
([frame](frames/q-com-unsaved-readback.png)). The write survived Stop, as
the documented policy says it should: Stop saves a bound disk.

### 4. Ctrl+Alt+Del: PASS

Ctrl+Alt+Del at `A:\>` gives a warm POST (`Boot [WARM]`) and a fresh
`A:\>` ([frame](frames/q-com-ctrl-alt-del.png)). `DIR` then lists
`KERNEL.SYS`, `COMMAND.COM`, `FESCOM.COM`, `SAVED.TXT` and `UNSAVED.TXT`
([frame](frames/q-com-after-reset-dir.png)). The next library launch
cold-boots (`Boot [COLD]`).

### 5. Paratrooper, 2 × 10 minutes: PASS

In both games:

- the turret swings both ways and fires;
- helicopters and paratroopers are shot down, and the score rises;
- the game reaches a game over and a new game starts.

The high scores were 21 and 37.

### 6. Alley Cat, 2 × 10 minutes: PASS, window objective INCONCLUSIVE

Both games were played in run 2. The driver waited for the
`joystick (Y/N)?` prompt, answered `N`, picked Kitten with `K`, then sent
10 minutes of scripted input.

- The alley, fence, bins, washing lines and windows draw.
- The cat runs along the alley and jumps onto the bins and the fence.
- The lives count falls as lives are lost, and play resumes each time.
- Each game reaches a game over and a new game starts, so the count goes
  back to 3.
- No grab shows the cat inside a room, so the window objective is
  **INCONCLUSIVE**, as on 7 November. The 8 November DE10 rerun reached a
  room by chance; the game's random events decide it.

### 7. Rogue play runs: PARTIAL

There were five tries: two in run 1 and three in run 2. In each, the driver
started `ROGUE`, named the player `fes`, pressed `h j k l y u b n` once
each, then sent random Shift+direction runs.

- In every try the map draws (rooms, doors, corridors, `@`), and the player
  moves between rooms.
- **Try 4** (run 2) reached the stairs: the status line reads `Level:2`
  15 s into play.
- Try 1 died, killed by a kestrel. Tries 2, 3 and 5 stayed on Level 1.
- In tries 3 to 5, a `--More--` prompt stopped play partway through. The
  driver doesn't press space to clear it. This is a driver limit, not the
  core: the screen was static and the game was waiting for its key.
- The plan's eight-direction check isn't shown key by key. The driver
  pressed the eight keys and took one grab after them, and a wall can block
  a step. The record shows movement, but not each direction on its own, so
  that part is **INCONCLUSIVE**, and case 7 as a whole is **PARTIAL**.

### 8. Rogue save and restore: PASS

In a game, `Shift+S` saved to `ROGUE.SAV`. The driver called `save-disk`,
stopped and relaunched. `ROGUE ROGUE.SAV` then printed "Hello fes, Welcome
back to the Dungeons of Doom!" and redrew the saved map.

### 9. Speed and pitch against MAME: PARTIAL

The MAME figures are from the DE10 record. MAME wasn't run again.

**Paratrooper helicopter speed.** Measured from a 60 s clip of each
Paratrooper game, by tracking helicopter positions in the two lanes across
gameplay frames.

| | Kit D25 | MAME | Difference |
| --- | --- | --- | --- |
| Game 1 (3 tracks) | 72.49 CGA px/s | 72.84 | −0.5% |
| Game 2 (6 tracks) | 72.46 CGA px/s | 72.83 | −0.5% |

The rule is within 1%. The capture's frame timestamps are synthetic
(30 fps), so the measurement is no finer than that.

**Paratrooper speaker tones.** Measured from each game's HDMI audio
(48 kHz):

- each 50 ms window's tone is its FFT peak, zero-padded to 2^17 with
  parabolic interpolation;
- only windows with RMS ≥ 300 count;
- the table gives the median of the windows within ±50 cents of each MAME
  tone.

| MAME | Game 1 | Game 2 | Cents |
| --- | --- | --- | --- |
| 920.63 Hz | 920.02 | 920.00 | −1.15, −1.19 |
| 1380.82 Hz | 1379.77 | 1379.75 | −1.32, −1.34 |
| 329.61 Hz | 329.50 | 329.50 | −0.58 |
| 439.98 Hz | 439.64 | 439.64 | −1.34 |

All are within the 5-cent rule. The kit runs about 1 cent flat, which
matches the PC/XT audio master's +564 ppm.

**Alley Cat title tune.** In both Alley Cat games, the title tune's first
14 note intervals are:

> 0.33, 0.33, 0.33, 0.33, 0.21–0.22, 0.11, 0.22, 0.33, 0.10–0.12,
> 0.10–0.11, 0.11, 0.44, 0.66, 0.65–0.66 s

These match the 7 November intervals (kit and MAME) to within the 10 ms
step used here, so the note timing matches.

**Alley Cat tone bins: not compared.** The DE10 record gives three gameplay
bins (2316, 4631 and 1158 Hz), but no medians, and doesn't describe its
zero-crossing binning well enough to repeat. With the FFT method above:

- the medians near those bins are 2285, 4568 and 1164 Hz;
- each comes from only 15 to 34 windows;
- most sounding windows are low-frequency clicks.

That isn't a like-for-like comparison, so this part is **INCONCLUSIVE**,
and case 9 as a whole is **PARTIAL**, not PASS.

## Driver faults

The automatic driver is a local Powerboat script and isn't committed. Run
1's driver had two faults:

- **Truncated replies.** Its command client cut replies at 1,500
  characters, so the first `save-disk` reply didn't parse, and cases 2 to 4
  and 8 were skipped in the first pass. After a fix, they ran later in the
  same run 1 hold, on the same package and kit software.
- **Early Alley Cat keys.** It sent Alley Cat's keys before the joystick
  prompt appeared, so the game never left its menu. Run 2 waits for the
  prompt.

Neither fault touches the core or the kit software. Both runs' smoke,
conformance and restore passed.

## What is left

- The SDRAM at 100 MHz under sustained load (#2068). This overlaps F6. The
  game runs exercise the SDRAM but aren't a stress test.
- Power loss and cold power cycle, which need Deano at the kit.
- Raw (unbound) insert and repeated relaunch from the TV menu (see the
  plan).
- The Alley Cat window objective, which depends on the game's random
  events.
- A like-for-like Alley Cat tone-bin comparison with MAME, which case 9
  needs to pass.
- A key-by-key Rogue eight-direction check, which case 7 needs to pass.
- A reproducible Quartus compile for this package (#2182).
