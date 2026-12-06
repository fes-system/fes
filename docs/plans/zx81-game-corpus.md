# ZX81 family game corpus

Status: **approved** as written on 30 November 2026
([#2329 comment](https://github.com/DeanoC/fes/issues/2329#issuecomment-7290365195)), with the
[reference amendment](#amendment-1-december-2026-reference-rom) below. Part of [#2329](https://github.com/DeanoC/fes/issues/2329)
(Machines → ZX81 family). The ZX81 family has no game corpus on any board.
DE10 doesn't have one either. A tier 1 cell needs "a precommitted game corpus
[that] passes against a reference emulator" ([forward plan](forward-plan.md),
quality tiers), so this page proposes the one both boards will share.

This page is the precommitted matrix: the cases, their media, their declared
objectives and the pass rule. It follows the Spectrum, C64 and Atari ST
acceptance records in `docs/validation/*-game-acceptance/`. As there, the
matrix is frozen before the first kit claim, and any change after a kit run
is posted as an amendment before the runs it covers. The results go in a dated
`docs/validation/<date>-zx81-game-acceptance/` record (`summary.md` and
`kit-runs.json`). This page is not rewritten with them.

## What the corpus must cover

| Model | Core ID | ROM on DE10 | ROM on DE25 | Internal RAM | Video | Tape |
| --- | --- | --- | --- | --- | --- | --- |
| ZX81 | `fes.zx81` | user's Sinclair ZX81 ROM (`machine-rom`) | FES open ZX81 ROM, linked | 1 KiB | PAL | `.p` load and SAVE |
| TS1000 | `fes.ts1000` | user's TS1000 ROM | FES open ZX81 ROM, linked | 2 KiB | NTSC | `.p` load and SAVE |
| TS1500 | `fes.ts1500` | user's TS1500 ROM | FES open ZX81 ROM, linked | 16 KiB | NTSC | `.p` load and SAVE |
| ZX80 | `fes.zx80` | user's Sinclair ZX80 ROM (`zx80-rom`) | FES open ZX80 ROM, linked | 1 KiB | PAL | `.o` load only |

These are the model's built-in RAM sizes in the standard core. The registered
ZX81-family packages do not include a RAM-pack expansion. In particular, the
baseline ZX81 has 1 KiB; the DE25 diagnostic wrapper's 16 KiB RAM is not the
standard package used by this corpus.

The DE25 packages carry the open ROMs in the bitstream
(`boards/de25nano/zx81/firmware.py`). The DE10 packages splice the user's ROM
at launch. So one title can pass on DE10 and fail on DE25 for a ROM reason
alone. The corpus therefore picks titles that stress the two things a ROM swap
can break:

- **Machine code that leans on the ROM.** Titles that use the ROM's display
  driver (the `$0281` and `$02BB` entry points), `KEYBOARD`/`DECODE`, `PRINT
  AT`, `CLS` and `FAST`/`SLOW`.
- **BASIC that the open ROM must run.** Titles that are partly or wholly
  BASIC, and saved programs with their system variables.

The draft matrix uses 1 KiB titles for ZX81 and TS1000, TS1500's built-in 16 KiB
for Quack!, and a 1 KiB ZX80 `.o` image. It proposes the same small `.p` titles
on ZX81 and TS1000 to compare their different ROM and video configurations.
That ZX81 use must pass the EightyOne feasibility gate below before the matrix
freezes. If either image does not run on the 1 KiB ZX81, replace it with a
verified title that fits before any kit claim.

Out of scope, as in the tracker: Zon X sound and 16K RAM-pack carts, which wait
on the expansions ([#1568](https://github.com/DeanoC/fes/issues/1568),
[#1875](https://github.com/DeanoC/fes/issues/1875)). The baseline cell has no
sound hardware, so no case has an audio objective. Every case still checks
that the audio stream stays silent and never glitches the session. None of
these titles needs a joystick: the Bob's Stuff titles read a ZXpand joystick,
which the baseline cell does not have, so their keyboard controls are used.

## Media

All titles are author-provided free downloads in Deano's library on Powerboat
(`/mnt/emuhd/Games/ZX81`, `ZX80`, `Timex`), retrieved 24–25 October 2026 with
their source pages and `PROVENANCE.json`. A free download is not a grant to
redistribute, so nothing is committed: no media, no ROM, no frame. The run
record pins each media file by SHA-256, as the Spectrum and C64 records do.

Each run also records which ROM the board and EightyOne each ran:

- **DE25.** The board runs the open ROM, built from GPL source in this
  repository, so its SHA-256 goes in `kit-runs.json`. It is the `rom_sha256`
  the package's build writes to its `firmware.json`
  (`boards/de25nano/zx81/firmware.py`). EightyOne runs the model's Sinclair or
  Timex ROM (see the [amendment](#amendment-1-december-2026-reference-rom)),
  which is not committed and whose hash is not published. The private
  evidence on Powerboat keeps the digest of the file EightyOne loaded.
  `kit-runs.json` names the two ROMs as distinct, by model, and says where
  that evidence is. They are not expected to be equal.
- **DE10.** The user's ROM is not committed and its hash is not published.
  The private evidence on Powerboat keeps the DE10 launch's ROM-link receipt
  digest and the digest of the file EightyOne loaded. `kit-runs.json`
  records only that the two were equal, and where that evidence is. A run
  where they differ is invalid.

| Title | Author | File | Size | RAM |
| --- | --- | --- | --- | --- |
| Quack! | Bob's Stuff | `quack.p` | 8.2 KiB | 16K |
| 1K Tetris | Adrian Pilko | `1K_Tetris.p` | 729 B | 1K |
| Slicer | Adrian Pilko | `slicer1k.p` | 840 B | 1K |
| Complex Maths… WITH DRAGONS! (Addition) | Jim Waterman | `…- 1K Addition.o` | 1K | 1K, ZX80 4K ROM |

The following 16 KiB ZX81 titles are deferred, not corpus cases: Boulder
Logic (`BoulderL.p`), Miner Man (`MinerMan.p`), Shrooms (`Shrooms.p`) and
Virus (`Virus.p`). They cannot run on the baseline ZX81's 1 KiB RAM. Reconsider
them only after a 16 KiB expansion is included in the registered package, or
replace them with titles verified to fit the baseline.

## Matrix

Each case runs on both boards: DE10 on Kit A or B, DE25 on Kit D25. Each case
has two independent library launches per board. A launch is a fresh library
game, a tape load and the scripted path. The TS1500 16K case plays for at least
10 minutes after the load. A 1K case plays for at least 5 minutes, since those
titles repeat on their own. The four deferred ZX81 titles are not run or counted
as passing cases on the baseline package.

| Case | Model | Title | Controls | Declared objective |
| --- | --- | --- | --- | --- |
| Z1 | ZX81 | 1K Tetris | O/P, Q/W | The game auto-starts. Move and rotate pieces both ways, clear at least one line, lose, and see the game restart. |
| Z2 | ZX81 | Slicer | Z/M/N | Reach the bottom of the screen past the moving bars once, and die on a bar once. DE25: amended 3 December 2026, below. |
| Z3 | TS1000 | 1K Tetris | O/P, Q/W | The game auto-starts. Move and rotate pieces both ways, clear at least one line, lose, and see the game restart. |
| Z4 | TS1000 | Slicer | Z/M/N | Reach the bottom of the screen past the moving bars once, and die on a bar once. DE25: amended 3 December 2026, below. |
| Z5 | TS1500 | Quack! | keys from its front end | Start a game, score, lose a life, game over, back to the front end. |
| Z6 | ZX80 | Complex Maths… WITH DRAGONS! (Addition) | keyboard, `RUN` | Load the `.o`, `RUN`, answer one sum correctly (real and imaginary parts) and one wrongly, and see the program's two different responses. Stop, relaunch and `LIST` the program after a reload. |

Z1–Z4 use the two 1 KiB images on both the ZX81 and TS1000 models. Z5 uses
TS1500's built-in 16 KiB. Z6 is the only ZX80 title the library holds; it is
BASIC for the original 4K ROM, so on DE25 it tests whether the open ZX80 ROM
runs a third party's program.

Every case also covers, with no separate objective:

- **Load.** The mounted tape loads through the core's trap (`$0347`, or
  `$0207` on the ZX80) to the title's first screen.
- **Stop and relaunch.** Stop leaves the session and agent idle. A relaunch
  cold-boots to the ROM's K cursor, and the same tape reloads.
- **Cadence.** A 20 s, 60 fps capture during play shows no black frames
  beyond the title's own blanking. `FAST` mode blanks the ZX81 display by
  design, and the reference shows the same blanking.

Persistence is not in the corpus. The ZX81 family declares cassette SAVE, and
conformance covers it (`config/de25-conformance.json`: SAVE, Stop, relaunch,
LOAD the saved tape, `LIST`). No corpus title saves to tape.

## Reference: EightyOne

The reference emulator is **EightyOne** (Windows; run under Wine on a host
that is not the kit). Each case runs in EightyOne with the same media and the
model's Sinclair or Timex ROM, from the same private `~/roms` store HILQ uses,
for both boards. On DE10 that is the ROM the board's package runs too. On DE25
the board runs the FES open ROM instead; the
[amendment](#amendment-1-december-2026-reference-rom) says why EightyOne
cannot run the open ROM.

On DE25 the reference therefore includes a ROM difference. An open-ROM run
that fails where the Sinclair ROM run passes is an open ROM finding against `cores/fes-zx81/openrom*`, not a
core defect. It still blocks the DE25 cell.

EightyOne settings per model:

- ZX81 or ZX80 machine; TS1000 or TS1500 for the Timex models (NTSC);
- model's built-in RAM: 1 KiB for ZX81 and ZX80, 2 KiB for TS1000, and 16 KiB
  for TS1500; no RAM pack beyond it;
- no ZXpand and no sound device;
- real-speed tape off: instant load stands for the core's trap.

The run record pins the EightyOne version and the configuration file's
SHA-256.

**Feasibility gate (before the matrix freezes).** EightyOne has no headless or
scripted mode. The harness has to drive it under Wine on a virtual X display
(`Xvfb`) with synthesised key events, and grab frames from that display. Before
any kit claim, one title (Z3, the shortest) must show in the harness that it:

1. starts EightyOne with a fixed configuration and the tape on the command
   line, with no dialog;
2. plays a key pattern whose timing is logged;
3. dumps a 256×192 frame at given frame counts.

If that gate fails, this page is amended before any run, as a reference
change needs Deano's approval. The harness and its Wine prefix stay off the kit
host and off Powerboat's harness paths. It never runs a browser login (see
[AGENTS.md](../../AGENTS.md)).

The gate must also show Z1 and Z2 loading and reaching their first playable
screens on an EightyOne ZX81 configured with 1 KiB. If either needs more RAM,
replace it with a verified 1 KiB title before the matrix freezes.

## Amendment, 1 December 2026: reference ROM

Approved by Deano on [#2329](https://github.com/DeanoC/fes/issues/2329#issuecomment-7290649897)
before any kit claim.

**Gate result.** EightyOne 1.41 under Wine, on `Xvfb`, passed the gate on the
Sinclair ROM. It started from a fixed configuration with the tape on the command
line and no dialog. It played a logged key pattern, and it dumped 256×192 frames
at given times. 1K Tetris and Slicer load and play on a 1 KiB ZX81. On the FES
open ROMs the gate fails, because EightyOne loads nothing. Its tape hooks are
keyed on the Sinclair ROM's bytes (ZX81 GET-BYTE at `$0356`, ZX80 at `$0222`).
The open ROMs carry only the stub at `$0347` (ZX81) or `$0207` (ZX80) that the
FES core's tape trap replaces while it copies the `.p` or `.o` into RAM. So
`LOAD ""` on an open ROM in EightyOne ends with report `0/0` and nothing loaded.
This is by design, not a core or ROM fault.

**Change.** EightyOne running the Sinclair ROM (TS1500: the Timex ROM) is the
game-behaviour reference for the DE25 runs too, not only DE10. The board keeps
its own ROM: on DE25 that is the open ROM linked in the package. Each record
states the ROM difference. The open ROM's BASIC, LOAD and SAVE stay covered by
the per-model conformance on Kit D25 (`config/de25-conformance.json`).

**Comparison.** The Sinclair and open character sets differ (12 of the 64
glyphs are the same), so a cell is compared by its character code, not by its
64 pixels. Each picture is reduced to codes with its own ROM's character set
(`$1E00` on the ZX81, `$0E00` on the ZX80), and inverse codes stay apart from
normal ones. The 95% rule for static screens applies to codes.

The first Kit D25 run found an open-ROM blocker, tracked in
[#2527](https://github.com/DeanoC/fes/issues/2527). Its results go in a dated
validation record when the corpus is rerun, not in this plan.

## Amendment, 1 December 2026: Z1–Z4 deferred on DE25

Approved by Deano on 1 December 2026, before the runs it covers.

**Finding.** 1K Tetris and Slicer keep machine code inside the system
variables, and the open ZX81 ROM writes those bytes for its own use. Both
titles were run in the RTL simulation of the core (`sim-fes-zx81-openrom`'s
machine), once with the Sinclair ROM and once with the open ROM. With the
Sinclair ROM both titles play, so the core is not at fault. With the open ROM:

- **Slicer** gets as far as `RAND USR 16514`. The open ROM has already
  overwritten some system-variable bytes before the game's code starts:
  - its floating-point scratch in MEMBOT (`$405D`–`$4063`);
  - its workspace pointer in SPARE2 (`$407B`–`$407C`).

  The game's code runs into those bytes, and the game stops with report `4/20`.
- **1K Tetris** fails for three reasons:
  - It saves VERSN as `$26`, which the open ROM reads as no load.
  - It autostarts from NXTLIN `$4009`, below the program area, which the open
    ROM refuses.
  - It runs code through `$4009`, `$4021`, `$4034` and PRBUFF. The open ROM
    writes its output flags to `$4021` and uses PRBUFF as text scratch. The
    game also executes the low byte of FRAMES as an instruction, so it depends
    on the Sinclair ROM's frame count between the load and `USR`.

Falken's Maze 1K, another free title by the same author, fails the same way on
the open ROM. So does any 1K title that writes over the system variables,
which Masken 1k's author says it does. No title in the library could replace
these cases.

**Change.** On DE25, Z1–Z4 are deferred until the open-ROM fix for #2527
merges. Then they run unchanged, with the objectives above. Until then:

- The DE25 ZX81 and TS1000 cells have no passing corpus and stay `sealed`.
- The TS1500 (Z5) and ZX80 (Z6) cells are judged on their own cases, as the
  pass rule already allows.
- DE10 runs all six cases. Its packages run the user's Sinclair or Timex ROM.

**Lifted, 3 December 2026.** The open-ROM fix,
[#2536](https://github.com/DeanoC/fes/pull/2536), merged. The first claim
on its packages found a second cause: every DE25 ZX81-family package ran
16 KiB of RAM, and both titles fail at 16 KiB on either ROM. Deano approved
giving each DE25 model its stock RAM (1 KiB ZX81 and ZX80, 2 KiB TS1000,
16 KiB TS1500), which the EightyOne settings above already assume. The
packages are resealed with both fixes, and Z1–Z4 run on DE25 unchanged, with
the objectives above. The DE25 ZX81 and TS1000 cells are judged on them like
the other cells. The Slicer objective on DE25 is amended below.

## Amendment, 3 December 2026: Slicer objective on DE25

Approved by Deano on 3 December 2026, before the runs it covers.

**Finding.** Slicer moves the player one row for each game tick that N is
held (a tick is about 79 ms at 50 Hz). Crossing a bar takes N held for
exactly two ticks: one tick or three loses the player. On Kit D25 the
controller sends keys through the host's session input API. In claim K7 the
key reached the core with about a tick of jitter
([#2613](https://github.com/DeanoC/fes/issues/2613)), although the holds
sent were steady. About half the crossings succeeded, against about 90% in
EightyOne with the same controller logic. Two runs made 52 crossings each, with 54 and 55
losses, and never reached the bottom. A
physical keyboard has not been measured.

**Change.** On DE25, Z2 and Z4 have this objective: **cross at least three
bars with one player (it stands in row 7 or lower), and die on a bar once.**
At the kit's measured rate, three crossings in a row happen many times in a
5-minute run: the K7 runs reached rows 9, 9 and 13.

EightyOne meets the amended objective in all four reference runs, without a
rerun. In each run of Z2 and Z4 a player reached row 19 and landed twice. It
also met the original objective.

DE10 keeps the original objective. Controls, play time, two launches, Stop
and relaunch, and the cadence check are unchanged. When #2613 is fixed, the
original objective comes back on DE25.

## Comparison and pass rule

The ZX81 picture is 32×24 character cells of 8×8 pixels, black on white. Each
compared frame is reduced to that grid from the HDMI capture or the
EightyOne display. After thresholding, each cell is decoded to its character
code with the character set of the ROM that drew it (`$1E00` on the ZX81, `$0E00`
on the ZX80), and a cell matches when the codes are equal. The Sinclair and
open character sets differ, so pixels are not compared. Inverse codes are kept
apart from normal ones. No brightness or "not black" check is used. Comparisons are
by game state, as in the other corpora:

- the screens reached (front end, level, game over);
- the on-screen counters: score, lives and level where the title has them;
- the outcome of each input in the scripted path, compared with the same
  pattern in EightyOne.

A static screen (front end, level start, Z6's prompts) must match EightyOne in
at least 95% of cells, with any mismatch explained (moving sprites, a counter
or a timer). A screen in play is judged by state, not by cell count.

A **case passes on a board** when both launches reach its declared objective,
each with its minimum play time after the load, and Stop and relaunch behave
as above. The play window is from the first game input to the end of play,
recorded per run in `kit-runs.json`. Time a title spends in its own name entry
or menu doesn't count. A launch that never got its media or package (a driver
or host failure) is invalid and is rerun, not counted. A case that reaches only
part of its objective is **inconclusive**, not a pass, until two runs show the
whole objective or an amendment changes it.

The **corpus passes for a cell** (model, board) when every case on that model
passes on that board. For DE25 this is the "matches the DE10 game corpus
against the reference emulator" condition of tier 1. Each cell needs:

- ZX81: Z1 and Z2;
- TS1000: Z3 and Z4;
- TS1500: Z5;
- ZX80: Z6.

The TS1500 and ZX80 have one title each, because the library holds only one
that fits. Deano approved the matrix with one title each, so Z5 and Z6 alone
are the frozen corpus for those models.

## Kit path

Runs use the normal library flow through a private FogCast host, as in the
Spectrum and C64 records:

1. Import the exact package. On DE10, link the model's firmware.
2. Create a fresh library game, select the tape, launch.
3. Send keys through `/api/v1/session/input`.
4. Stop, then relaunch the same game.

Kit rules are those of [AGENTS.md](../../AGENTS.md) and
[`docs/de25-kit-hil.md`](../de25-kit-hil.md). Claim the kit in its status file
before a run, restore the baseline image and bundle afterwards, and log the
verified restore. Never substitute a DE10 kit for D25 or the other way round.

## Items closed before the first kit claim

- The DE25 ZX80, TS1000 and TS1500 packages landed in
  [#2433](https://github.com/DeanoC/fes/pull/2433). They were resealed and
  passed smoke and conformance on Kit D25 in
  [#2510](https://github.com/DeanoC/fes/pull/2510).
- The EightyOne feasibility gate: see the amendment above.
- Second TS1500 and ZX80 titles: not needed. Deano approved the matrix with
  one title each.
- Z5 (Quack!) keys: any key leaves the front end, and a tap at "TAP TO FLY"
  starts the game. Each later tap flaps the duck. A game ends at the first
  collision ("GAME OVER"), so "lose a life" and "game over" are the same event.
  Left alone, the game goes back to the front end.
- Deano's approval of the matrix:
  [#2329](https://github.com/DeanoC/fes/issues/2329#issuecomment-7290365195).
