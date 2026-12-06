# PC/XT tier 1 closure on Kit D25 (2026-11-30)

Tracker [#2329](https://github.com/DeanoC/fes/issues/2329), PC/XT. This
reruns the [qualification plan](../2026-11-29-de25-pcxt-qualification/plan.md)
on the [sealed package](../2026-11-30-de25-pcxt-sealed/summary.md) of #2509.
The [29 November qualification](../2026-11-29-de25-pcxt-qualification/summary.md)
ran on the package before it. This record also closes the cases that run left
open:

- the Alley Cat tones, now compared with MAME like for like;
- the Rogue partial;
- the SDRAM under load at 100 MHz.

With these cases passing, `fes.pcxt-dos` moves from `sealed` to
`kit-accepted` under `de25_tier1` in
[support-matrix.json](../../support-matrix.json).
[`acceptance-receipt.json`](acceptance-receipt.json) records the
identities and verdicts, and [`analysis.json`](analysis.json) records every
speed and pitch figure.

## Result

| Case | Verdict |
| --- | --- |
| Smoke and FreeDOS conformance (7 steps) | **PASS** in both claims |
| 1. COM/DOS baseline | **PASS** |
| 2. Library Save, Stop, relaunch, readback | **PASS** |
| 3. Unsaved write, then Stop and relaunch | **PASS** against policy: Stop saved the bound disk |
| 4. Ctrl+Alt+Del at `A:\>` | **PASS** |
| 5. Paratrooper, 2 × 10 min | **PASS** |
| 6. Alley Cat, 2 × 10 min | **PASS** for movement, jumps, lives lost and new games; window objective **INCONCLUSIVE** |
| 7. Rogue play | **PASS** for the map, movement and the eight directions; stairs objective **INCONCLUSIVE** |
| 8. Rogue save and restore across a relaunch | **PASS** |
| 9. Speed and speaker pitch against MAME `ibm5150` | **PASS**, every figure measured the same way on the kit and on MAME |
| SDRAM at 100 MHz under load (`FESMEM`, 40 min) | **PASS**: 153 passes over 444 KB, 0 errors |

The plan scores a random objective that isn't reached as INCONCLUSIVE, not
FAIL. Under that rule the corpus passes.

## Package, kit and claims

- **Package.** `fes.pcxt-dos` `3c9dc0b2…`, `.fcore` SHA-256
  `9bdd51815d305748f2699443b835290ea530320eb6047a7ffa11757da414c32a`,
  sealed at main `3f0965af`.
  - Its [smoke receipt](../2026-11-30-de25-pcxt-sealed/smoke-receipt.json)
    and [conformance receipt](../2026-11-30-de25-pcxt-conformance/conformance-receipt.json)
    are for these same bytes.
  - The runner used the seal run's own copy on Powerboat
    (`/data/projects/fes-quartus/runs/3f0965afa5a8-20261129T215018Z-pcxt-hdmi-reseal-c594ad/package/`).
    It checked that copy's digest before taking the kit.
- **Kit.** Image `a1c51ac3…`, with boot ID `7fe4f294…` throughout.
  - The kit software was built at `af9d79f7` (main) and activated as bundle
    `e8219e6a…`.
  - The baseline bundle `cbf46803…` was restored after each claim.
- **Runner.** A local copy of `scripts/powerboat/hil-de25-core.sh` at
  `af9d79f7` ([diff](kit/hil-pcxt-closure.diff)). It holds the claim after
  the smoke and conformance, for an operator driver, as the
  [ST corpus](../2026-11-30-de25-atari-st-reacceptance/summary.md) did. The
  runner took the ledger claim, ran the smoke and conformance, held, then
  restored and verified the kit before it logged J8G FREE.

| Claim | In use | Free (baseline verified) | Smoke | Conformance | Restore |
| --- | --- | --- | --- | --- | --- |
| C1 | 30 Nov 22:30:21 | 30 Nov 22:36:18 | PASS | 7/7 | 21/21 |
| C2 | 30 Nov 22:39:31 | 1 Dec 01:07:16 | PASS | 7/7 | 21/21 |

Times are +02:00.

C1's hold ended after 90 s, before any case ran. The ST driver's command
client cut replies at 1,500 characters, so the first `save-disk` reply didn't
parse, and the case script then quit the hold. This is the same fault the
29 November record describes. The client now prints whole replies
([`cmd.py`](kit/cmd.py)), and a failed case no longer ends the hold. Every
case below is from C2.

The drivers are in [`kit/`](kit/):

- [`xt_drv.py`](kit/xt_drv.py), the ST hold driver with the video options
  added;
- [`cases.py`](kit/cases.py), the cases;
- [`wait-run.sh`](kit/wait-run.sh), [`hold-cases.sh`](kit/hold-cases.sh) and
  [`rerun.sh`](kit/rerun.sh).

The evidence is on Powerboat in `/data/claude-pcxt-closure/claim-b1`. Only
DOS and FES frames are committed. Game frames, audio and disks stay there,
and no game or ROM hash is recorded.

## Disks

These are the plan's disks:

- the COM disk, rebuilt bit for bit with `pcxt_acceptance_media.py com`
  (image `ad4783e8…`);
- each game disk, which is the COM disk plus `TROOPER.COM`, the CGA
  `CAT.EXE` or `ROGUE.EXE` from Deano's eXoDOS 6.04 zips;
- the `FESMEM` disk, which is the COM disk plus `FESMEM.COM`.

Every launch used a fresh library entry bound to one disk, with the
package's firmware selected.

## Cases

### 1–4. DOS, Save, Stop and reset: PASS

- **Case 1.** GLaBIOS cold-boots (640 KB, 8088, CGA), and `FESCOM` prints
  `FES COM PASS` ([frame](frames/q-com-pass.png)).
- **Case 2.** After `save-disk`, Stop and a cold relaunch, `TYPE SAVED.TXT`
  prints `FES2329 CLOSURE SAVED`
  ([frame](frames/q-com-saved-readback.png)).
- **Case 3.** An unsaved write survives Stop and relaunch, as the policy
  says it should ([frame](frames/q-com-unsaved-readback.png)).
- **Case 4.** Ctrl+Alt+Del gives `Boot [WARM]`
  ([frame](frames/q-com-cad-post.png)).
  - `DIR` then lists both marker files
    ([frame](frames/q-com-after-reset-dir.png)).
  - The next library launch counts RAM from cold (`Boot [COLD]`;
    [frame](frames/q-com-relaunch-1.png)).

### 5. Paratrooper: PASS

In both 10-minute games:

- the turret swings both ways and fires;
- helicopters and paratroopers are shot down;
- the game reaches a game over, and new games start.

### 6. Alley Cat: PASS, window objective INCONCLUSIVE

Games 1 and 2 never left the `joystick (Y/N)?` prompt. The driver's `N` was
an 80 ms tap. The game doesn't take a key that short, and MAME needs a longer
hold too (see [MAME reference](#mame-reference)). These games don't count.

Games 3 and 4 held `N` and `K` for 1.5 s each, then played 10 minutes of
seeded arrow-key input:

- the cat runs, jumps onto the bins and fence, and climbs the washing lines;
- the lives count, read from the 30 s grabs, falls and then jumps back up
  several times in both games, so games end and new games start. In game 3
  it goes from 1 to 3; in game 4 it goes from 2 to 3 and from 1 to 2. A grab
  can fall after a new game has already lost a life;
- no grab shows the cat inside a room, so the window objective is
  **INCONCLUSIVE**, as on 7 and 29 November.

### 7. Rogue: PASS, stairs objective INCONCLUSIVE

- **Directions.** The
  [eight-direction check](../2026-11-30-de25-pcxt-rogue-directions/summary.md)
  ran key by key on this package on 30 November and passed. That was the
  part that left the 29 November case PARTIAL.
- **Play.** C2 played four 5-minute tries, with seeded runs and Space
  pressed to clear `--More--`.
  - The rooms, doors, corridors and `@` draw, and the player moves between
    rooms, picks up gold and fights.
  - All four tries stayed on Level 1, so the stairs objective is
    **INCONCLUSIVE**. On the previous package, Rogue reached Level 2.

### 8. Rogue save and restore: PASS

1. `Shift+S` saved the game, and Rogue exited to DOS.
2. The driver ran `save-disk`, then Stop and relaunch.
3. `DIR ROGUE.SAV` lists the 40,448-byte save
   ([frame](frames/rogues-dir.png)).
4. `ROGUE ROGUE.SAV` restores it and redraws the same room with `@` in the
   same place.

### 9. Speed and pitch against MAME: PASS

On 29 November, Alley Cat's tone bins couldn't be compared. The DE10 record
gave three bins but no medians or method. So this record measures every
figure the same way on the kit's HDMI audio and video and on a fresh MAME
run, using the committed tools:

- [`heli.py`](kit/heli.py) for helicopter speed;
- [`tones.py`](kit/tones.py) for tone clusters;
- [`notes.py`](kit/notes.py) for tune notes.

**Paratrooper helicopter speed** is in CGA pixels per second, from a 60 s
clip of each game. The kit capture's 30 fps is nominal, as before.

| | Kit | MAME | Difference |
| --- | --- | --- | --- |
| Game 1 | 72.99 (25 tracks) | 72.83 (21 tracks) | +0.22% |
| Game 2 | 72.89 (14 tracks) | 72.83 (16 tracks) | +0.08% |

The tracker drops tracks that don't fit a straight line to within 2 CGA
pixels. That rule removes helicopters linked with their own debris after
they are shot. The clean tracks fit to 1.33 px or better, and the dropped
ones are worse than 3.1 px. On MAME's frames, the tracker gives 72.83 to
72.84, which is the figure in the DE10 record (72.84 and 72.83). The rule
is within 1%.

**Paratrooper tones.** Each figure is a cluster median, game 1 then game 2.

| MAME | Kit | Cents |
| --- | --- | --- |
| 920.66 / 920.65 Hz | 919.93 / 919.99 | −1.37 / −1.24 |
| 1380.74 / 1380.71 Hz | 1379.85 / 1379.79 | −1.12 / −1.15 |
| 329.61 Hz | 329.50 | −0.58 |
| 439.96 Hz | 439.65 / 439.66 | −1.22 / −1.18 |
| 587.98 / 587.81 Hz | 587.08 / 587.06 | −2.65 / −2.21 |

The rule is within 5 cents. The kit runs about 1 cent flat, as on
29 November.

**Alley Cat title tune.** The tune plays after `CAT`, before the joystick
prompt takes a key. `notes.py` splits it into notes and measures each note's
pitch from its cycle periods. It gives 112 to 113 notes on both the kit and
MAME, in the same order.

| Kit game | Notes | Cents vs MAME (median, range) | Onsets | Tune length |
| --- | --- | --- | --- | --- |
| 1 | 112 | −0.13 (−1.77 to +1.88) | within 40 ms | 20.12 s vs 20.11 s |
| 3 | 112 | −0.14 (−1.42 to +2.21) | within 20 ms | 20.12 s vs 20.11 s |
| 4 | 113 | −0.09 (−3.29 to +1.93) | within 20 ms | 20.32 s vs 20.32 s |

Every note is within 5 cents. MAME's two runs give identical notes.

**Alley Cat gameplay.** Most gameplay sound is sweeps and clicks, whose
cluster medians depend on what the play did. Two tones are fixed: their
medians agree to 0.02 Hz between MAME's two games.

| Tone | Kit game 3 | Kit game 4 | MAME (games 1, 2) | Cents |
| --- | --- | --- | --- | --- |
| 1164 Hz | 1164.24 | 1164.09 | 1164.59, 1164.59 | −0.52, −0.74 |
| 1308 Hz | 1306.67 | 1306.69 | 1307.90, 1307.92 | −1.63, −1.60 |

Both recordings also share the 59.88 Hz and 66.9 Hz clicks. The speaker sounds
in 27.9% and 27.0% of the kit's 50 ms windows, against 27.8% in both MAME
games. This is the like-for-like comparison case 9 lacked, and it passes.

### SDRAM at 100 MHz under load: PASS

The merged board tester on DE25 (#2257) drives the board SDRAM at a fixed
50 MHz. The DE10 tester at 100 MHz (#2504) is DE10 only. So this case loads
the SDRAM through the PC/XT's own memory path, which runs at its 100 MHz
machine clock.

[`fesmem.S`](kit/fesmem.S) is an 8086 DOS program, assembled like
`FESCOM` with `as --32` and `ld --oformat binary` (`FESMEM.COM` SHA-256
`596bc6691abcae309bcb2769c0cf9fe6144c596361d42c2e8384942ec53fc36e`, 586
bytes). Each pass, over every paragraph from 64 KB above its own segment to
the top of conventional memory (444 KB), it:

- writes and verifies 0000h, FFFFh, 5555h and AAAAh with `REP STOSW` and
  `REPE SCASW`;
- writes and verifies a word that depends on its address and on the pass.

It prints a running error count after each pass.

On the kit, `FESMEM` ran for 40 minutes: 153 passes and 0 errors, ending in
`FESMEM OK` ([frame at 20 min](frames/mem-m020.png),
[end](frames/mem-done.png)). In MAME it also reports 0 errors.

This is the most traffic the 8088 can put through the SDRAM: back-to-back
string moves, with refresh and video running. It isn't a bandwidth stress
of the SDRAM itself.

**Finding: memory-bound code is slower than in MAME.** The kit takes 15.8 s
a pass. MAME takes 9.4 s (32 passes between 100 s and 400 s). A cycle count
for a 4.77 MHz 8088 comes to about 10 to 11 s.

- Timer-paced code isn't affected: Paratrooper's speed and the title tune's
  timing match MAME.
- The DE10 qualification recorded a similar ratio for an I/O-heavy loop:
  39.7 µs against 23.5 µs, put down to ISA I/O wait. `FESMEM` does no I/O,
  so the slowdown is in memory access.
- The DE25 build runs the DE10 core's RTL and clocks unchanged, but `FESMEM`
  hasn't been run on a DE10 kit.

So this record doesn't say whether the gap is the core's (shared with DE10)
or the DE25's. It isn't one of the corpus's pass rules, and it is left open
below.

## MAME reference

[`kit/mame/`](kit/mame/) holds the reference's Dockerfile and Lua input
scripts:

- MAME 0.276 from Debian trixie, the same version as the DE10 record;
- the `ibm5150` driver with the `isa4` slot empty and 640 KB;
- the same disks as the kit.

The `ibm5150` ROM set matches the DE10 record's. The Keytronic keyboard ROM
the DE10 run used isn't on emuhd, so MAME used the EC-1841 keyboard, whose
ROM matches MAME's CRC. The keyboard changes only how keys are entered, not
the machine's timing or sound.

Alley Cat takes a key only when it is held. MAME needed 1.5 s holds, as the
kit did (case 6). MAME's speaker output also has a 59.88 Hz component.
`-nosamples` doesn't remove it, and the kit's recordings show it too.

## What is left

- **Power loss and cold power cycle.** These need Deano at the kit. The
  DE10 set passed them on 7 November.
- **Raw (unbound) insert and repeated relaunch from the TV menu.** These
  are outside the plan: this kit's host flow binds every library disk, and
  the DE25 menu path is tenfoot work.
- **The random objectives on this package.** These are the Alley Cat
  window and the Rogue stairs, which reached Level 2 on the previous
  package.
- **Memory-bound speed against DE10.** Run `FESMEM` on a DE10 kit with the
  DE10 package. If DE10 also takes about 15.8 s a pass, the gap against
  MAME is the core's, shared with DE10; if not, it is a DE25 fault.
- **A reproducible Quartus compile for this package** (#2182).
