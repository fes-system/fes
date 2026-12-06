# Atari ST game acceptance on Kit D25, 29 November 2026

Piece 1 of the Atari ST row in the DE25 tier 1 tracker
([#2329](https://github.com/DeanoC/fes/issues/2329)), and the ST half of
[#2042](https://github.com/DeanoC/fes/issues/2042). This record runs the DE10
game corpus of the
[7 November record](../2026-11-07-atari-st-game-acceptance/summary.md) and
its [main-package rerun](../2026-11-08-atari-st-main-package/summary.md) on
the DE25-Nano, Kit D25 (`de25-j8g`, serial `TRWU8J8G`): a 520ST (8 MHz 68000,
512 KiB) with user-supplied TOS 1.04 UK and the same private disks, judged
against Hatari 2.4.1 as before.

**Result.** The DE10 corpus passes on Kit D25. All four cases pass in two
claims each, on one exact-main package, with at least 10 minutes of play per
run and the declared objective: joystick (Xenon), mouse (Gomoku), keyboard
with a disk save that survives Stop (The Lurking Horror), and a disk swap
inside a running session (Terramex). Conformance passed in both claims, and
both claims restored Kit D25 to its baseline. The Lurking Horror saves differ
from the 7 November Hatari reference, and that is the reference's doing: one
of its keystrokes was eaten by a `[MORE]` prompt. Hatari given the kit's
keystrokes saves the kit's bytes ([below](#the-save-against-hatari)).

| Case | Run 1 (claim `C1`) | Run 2 (claim `C2`) | Case |
| --- | --- | --- | --- |
| 1. Xenon (joystick) | **PASS**: 11 min of play; the stage scrolls and the score reaches 500; Stop, relaunch to "GAME OVER PRESS FIRE TO START", and fire starts a game | **PASS**: 17.7 min of play; score 250 → 1,850, lives 2 → 1. Stop and relaunch ran (session idle, then active) after the recording had ended, so they are not evidenced in this run | **PASS** |
| 2b. Gomoku and Renju (mouse) | **PASS**: 8 complete games (7 won by White, 1 by Black), 13 min 5 s of board play | **PASS**: 8 complete games (7 won by White, 1 by Black), 19 min 15 s of board play | **PASS** |
| 3. The Lurking Horror (keyboard, disk save) | **PASS**: SAVE, Stop, two relaunches with RESTORE; about 12 min of play; the saved disk equals Hatari's, given the same keystrokes, except the directory time byte | **PASS**: the same flow on a fresh entry, about 12 min of play; the save survives Stop; the saved disk equals Hatari's on the same keystrokes (another seed) except the directory time byte | **PASS** |
| 4. Terramex (disk swap, joystick) | **PASS**: two launches, each swapping to disk 2 at the game's prompt inside the running session, then 11 min of play | **PASS**: the same two launches; both prompt frames byte-identical to run 1's; inserts in 10.5 s each | **PASS** |

Case 2 (Logical) stays retired, as on the DE10: its start control is unknown
in Hatari as well, and case 2b replaced it.

The conformance run of `config/de25-conformance.json` passed in both claims
(see [Conformance](#conformance)); the corpus needs no new step there.

## Package, kit and software

- **Package.** Sealed for this work from main
  `e40c41731512a08fd66264c78bd3123b6be9e942` with Quartus Pro 26.3 (HILQ's
  `de25-seal-remote.sh`, selection `de25:fes.atari-st@520st`), model
  `520st`: package
  `aad66eedfb7069b690142570980cccc248525022a4e697983ca24b2f3e8f540d`, `.fcore`
  SHA-256 `2f42ff77f8ba34c5cdd59362c0013ba2b6f986b5770622a6165075f6f46a8009`,
  `core.rbf` SHA-256
  `b5318152bf9af0b5d1d250a367ce48860041f10b0a65f1237afcb801da35bc7c`,
  BUILD_ID `f8bd385c7e52cce271fb6aea8ddb8f7c`, classification
  `de25-atari-st-package-candidate`, timing admitted. This PR changes no
  package input: `scripts/de25_seal_plan.py --select auto` at its head moves
  no DE25 package against `e40c41731` or current main.
- **Firmware.** TOS 1.04 UK (192 KiB), the corpus ROM, from HILQ's ROM table;
  no ROM bytes or hashes are recorded here.
- **Disks.** The same `.st` images as the DE10 record (its
  [disk table](../2026-11-07-atari-st-game-acceptance/summary.md#disks)),
  checked against its published hashes before the runs: Xenon, Gomoku and
  Renju, The Lurking Horror r203, and Terramex disks 1 and 2.
- **Kit software.** Each claim built and activated the exact-head managed
  bundle (`2892e4ef…`, built from the same head in both claims), with the running
  `mister-runtime` checked against its manifest, and reactivated the
  baseline bundle `cbf46803…` afterwards. No image change and no reboot: the
  boot ID `7fe4f294…` is the same before and after both claims.
- **Runner.** A copy of `scripts/powerboat/hil-de25-core.sh` with one
  addition ([`kit/hil-st-corpus.diff`](kit/hil-st-corpus.diff)): after the
  package smoke and conformance, and before Stop and restore, it runs the
  operator driver [`kit/st_drv.py`](kit/st_drv.py) (the DE10 record's driver,
  pointed at the runner's private host, `de25` target and the MS2109
  capture) until the driver quits. Everything else is the runner's own
  claim, exact-head software, private host, restore and MENU check.
  [`kit/wait-run.sh`](kit/wait-run.sh) waits for Kit D25 to be FREE before
  each claim.
- **Capture.** `/dev/v4l/by-id/fes-ms2109-hil` at 1920×1080, recordings at
  640×360 h264 with `live.png` at 960×540 for the players, and stereo
  48 kHz audio from `hw:CARD=MS2109`. The ST picture sits at the same place
  in the frame as on the DE10 kits, so the DE10 players' coordinates carried
  over unchanged. As in the DE10 record, nothing from a disk, ROM or game
  frame is committed; frames and recordings stay in the Powerboat evidence
  (`/data/de25-st-t1/C1`, `/data/de25-st-t1/C2` and `runs/` beside them).

| Claim | Kit D25 IN USE | FREE (baseline verified) | Smoke | Restore |
| --- | --- | --- | --- | --- |
| `C1` | 01:07:47 EET | 03:23:16 | PASS, 22 checks | `de25_restore.py` passed, MENU seen on HDMI |
| `C2` | 03:29:17 | 05:15:06 | PASS, 22 checks | `de25_restore.py` passed, MENU seen on HDMI |

## How the cases ran

[`kit/runall.sh`](kit/runall.sh) runs every case inside one hold:
[`kit/setup-entries.py`](kit/setup-entries.py) imports the five disks and
makes one library entry each on the smoke's package with TOS 1.04 selected,
then [`kit/timing-run.py`](kit/timing-run.py) runs the cycle record's timing
disk, and the case scripts run in turn, each with its own recording. `C1` ran the
cases one at a time by hand, with the fixes below; `C2` ran `runall.sh`
unattended.

### What had to change from the DE10 tools

Three DE10 helpers assumed DE10 timing or colours. Each attempt they
spoiled is kept in the evidence and named here; none is counted.

- **One recorder at a time.** The capture node serves one reader. Gomoku's
  first attempt in `C1` started its recorder while Xenon's still ran, so
  `live.png` froze at 01:33 and games 3 to 7 were played against a stale
  frame (games 1 and 2 were good but are not counted). In `C2` the Lurking
  Horror recorder started while Gomoku's was still closing and saw black.
  Every case now stops its own recorder, waits for it to exit, and waits for
  a fresh `live.png` before it plays. In `C2`, `runall.sh` was stopped (its
  own PID) while Terramex ran, so it never sent its quit, and
  [`kit/c2-finish.sh`](kit/c2-finish.sh) reran the Lurking Horror on a fresh
  entry after Terramex, checked the disk records and closed the hold.
- **Typed-row check.** The Lurking Horror player reads the typed row 0.6 s
  after the last key. The DE25 capture shows it later, so the first try read
  one character short and gave up. The settle is now 1.5 s
  ([`kit/lhrun.py`](kit/lhrun.py), [`kit/selname.py`](kit/selname.py)), and
  a half-written `live.png` is read again.
- **Terramex title.** The DE10 player found the character screen by a grey
  pixel. On DE25 that background reads darker (15 against more than 20), so
  the first attempt never chose a character. [`kit/tmplay4.sh`](kit/tmplay4.sh)
  finds the blue TERRAMEX logo instead.

## Case 1: Xenon

[`kit/case-xenon.sh`](kit/case-xenon.sh): Library Play boots the disk to the
title, fire starts a game, and [`kit/xplay.py`](kit/xplay.py) (seed 1528, as on
the DE10) plays 11 minutes of random moves with fire, a frame a minute. Then
Stop, relaunch and fire.

- **`C1`, 01:15–01:27 EET.** The ship moved and fired, the stage scrolled
  through its gun emplacements and the score rose 0 → 250 → 500. Stop showed
  tenfoot's home screen. The relaunch reached "GAME OVER PRESS FIRE TO START"
  and fire started a new game.
- **`C2`, 03:36–03:54 EET.** 17.7 minutes of play (the loop overran its 11
  minutes): the score rose 250 → 1,850 and lives fell 2 → 1. The recording
  had a fixed 18-minute cap and ended before the Stop, so the Stop, relaunch
  and fire that followed ran (the driver logged the session idle, then
  active) but have no picture. Run 1 shows them.

## Case 2b: Gomoku and Renju

[`kit/case-gomoku.sh`](kit/case-gomoku.sh) plays each game from a Stop and
library relaunch: the mouse selects `GOMOKU.PRG` on the disk's desktop and
File > Open starts it ([`kit/gnew.sh`](kit/gnew.sh)), then
[`kit/gomoku.py`](kit/gomoku.py), the DE10 player, reads the board from the
capture and plays White with relative mouse packets. Board play is counted
from White's first move to the result, summed over games; the DE10 record
counted from the first board frame, a few seconds earlier per game.

- **`C1`, 01:40–02:08 EET.** Eight complete games. Seven ended in "Game won
  by White" and game 4 in "Game won by Black". Board play 60, 92, 103, 123,
  101, 62, 83 and 161 s: 13 min 5 s. The first board frame of all eight
  launches is byte-identical (`8461d99f…`). Games 3 and 5 played the same
  moves to the same final board: the program and the player are both
  deterministic from that frame.
- **`C2`, 03:55–04:27 EET.** Eight complete games: seven won by White, game 7
  by Black. Board play 171, 379, 115, 94, 172, 62, 123 and 39 s: 19 min
  15 s. Every first board frame is again `8461d99f…`, the same as run 1's.

## Case 3: The Lurking Horror

[`kit/case-lh.sh`](kit/case-lh.sh) runs [`kit/lhrun.py`](kit/lhrun.py), the
DE10 record's checked player: session 1 types
[`kit/lh-script.txt`](kit/lh-script.txt) to SAVE `FES1528.SAV`; sessions 2 and
3 each Stop, relaunch, open the drive window, RESTORE and type
[`kit/lh-play2.txt`](kit/lh-play2.txt) and the identical [`kit/lh-play3.txt`](kit/lh-play3.txt) (18 commands ending in `score`).

- **`C1`, 02:11–02:40 EET.**
  1. Session 1 (02:12:23–02:16:31): every command passed its typed-row check
     first time; SAVE gave "Okay." at score 5, 22 moves.
  2. After Stop and relaunch the drive window holds `FES1528.SAV`,
     `LURKING.PRG` and `STORY.DAT`: the save survived Stop.
  3. Sessions 2 (02:28:19–02:32:23) and 3 (02:36:11–02:40:05) restored it
     and ended identically: "Your score is 5 of a possible 100, in 42 moves."
  4. About 12 minutes of play over the three sessions. An earlier pair of
     restore sessions with a 10-command script (5/39 each) is kept as
     `-short`, as is a session 3 that stopped on a half-written frame.
  5. The kit's disk record (`core-data/media/<id>/record.bin`, the `.st`
     payload at byte 141 of 368,813) did not change across either restore
     session.
- **`C2`, 04:57–05:14 EET.**
  1. A first attempt at 04:27 saw only black: its recorder started while
     Gomoku's still held the capture node. It typed nothing the game
     accepted, its entry's disk record still equals the base disk, and the
     case reran on a fresh library entry after Terramex.
  2. Session 1 (04:58:41–05:02:54) saved at 5/22. Sessions 2
     (05:04:25–05:08:24) and 3 (05:09:51–05:13:45) restored it and ended at
     5/42, as in run 1: about 12 minutes of play.
  3. The disk record read after session 3 holds the save, so it did not
     change across the restores.

### The save against Hatari

The kit's `FES1528.SAV` is not the published reference save (`56ffdcd3…`):
9 bytes differ in it, and the move counter is 22 where the reference has 19.
This is a difference in the keystrokes, not in the core:

- In the Hatari reference run, the third `click on more` reached the game
  while a `[MORE]` prompt was still up. The prompt took the `c`, and the
  game answered "I don't know the word "lick."". Hatari screenshots after
  every command show it.
- `lhrun.py` pages any `[MORE]` with a space before it types a command, so on
  the kit the third `click on more` arrived whole. The dream then runs on a
  different turn, which moves the counter, the queued events and where the
  wandering urchin (object 100) is.
- [`kit/lh-sweep.sh`](kit/lh-sweep.sh) reruns Hatari 2.4.1 with the game's seed
  fixed: a breakpoint on TOS's XBIOS `Random()` sets `_hz_200` before the
  game's single call. With the original script it reproduces both earlier
  outcomes exactly (`0x0f2e`: the reference save; `0x0f30`: the `x4` urchin
  position). Over 16 more values from `0x1c00` to `0x2b00` it always gives 19
  moves, so no seed explains 22.
- [`kit/lh-sweep3.sh`](kit/lh-sweep3.sh) types
  [`kit/lh-script-paged.txt`](kit/lh-script-paged.txt), the same script with
  the one page that `lhrun.py` sent, over 32 seeds. Every one gives 22 moves.
  Seven of them (`0x0f2e`, `0x1e00`, `0x1f00`, `0x2200`, `0x2300`, `0x2600`,
  `0x2700`) give a save **byte-identical to run 1's**, and two (`0x2770`,
  `0x27e0`) one **byte-identical to run 2's**. In both cases the whole disk
  differs from the kit's only in the `FES1528.SAV` directory time byte, the
  byte every DE10 run differed in too. The two runs differ from each other
  only where the seed decides: where the urchin is, and a 4-byte table
  beside it.
- [`kit/stcmp.py`](kit/stcmp.py) and [`kit/zsave.py`](kit/zsave.py) did the
  comparisons; they print counts, offsets and Z-machine values only.

So on the same keystrokes, the DE25 core saves what Hatari saves.

## Case 4: Terramex disk swap

[`kit/case-tm.sh`](kit/case-tm.sh), two launches. Library Play boots
Terramex disk 1. At the game's prompt the host's library disk insert
(`insert-library-disk`, the same call as on the DE10) puts the disk 2 entry
into unit 0 of the running session, and a key continues. Then 11 minutes of
joystick play through [`kit/tmplay4.sh`](kit/tmplay4.sh), which picks
Fortisque-Smithe from the character screen whenever it shows.

- **`C1`, 02:55–03:22 EET.**
  - Launch 1: "Please Insert Disk 2" at 60 s; the insert was accepted in
    16.3 s in the same session; the character screen followed. The explorer
    walked right, picked up the banana (score 50) and stayed at the screen's
    right edge for the rest of the 11 minutes, with the enemies moving.
  - Launch 2, after Stop and relaunch: disk 1 again, the prompt frame
    byte-identical to launch 1's (`e3a9a787…`), the insert accepted in
    10.6 s, then the same play.
  - The scripted bursts never left the first screen, so this play is
    thinner than the DE10's (which reached a second screen); the swap, the
    input and the running game are what this case shows.
- **`C2`, 04:30–04:57 EET.** The same two launches: both prompt frames are
  `e3a9a787…` again, both inserts were accepted in 10.5 s in the same session,
  and play ran as in run 1.

## Conformance

`scripts/de25_conformance.py` ran from the exact head in each claim, inside the
runner's smoke, with every declared media, mouse and audio interface covered
and nothing pending: mouse moves the pointer, a blank floppy mounts, key
clicks sound, a shelf floppy is made and mounted in a running session, the
mouse opens Options and Save Desktop, the desktop saves to the floppy and the
shelf keeps it. The corpus exercises nothing those steps miss that the
conformance format can check: joystick input has no conformance interface,
and a library disk swap is the `shelf_disk_mounts` step.

## Persistence

The ST declares `fes.media.atari-st-floppy-write`. Conformance saves the GEM
desktop to a shelf floppy and checks the kept revision; the Lurking Horror
case saves to the library disk, finds the file after Stop and relaunch,
restores it twice, and the record holds Hatari's bytes. Both pass.

## Receipts

- [`smoke-receipt.json`](smoke-receipt.json): the package smoke on Kit D25.
- [`acceptance-receipt.json`](acceptance-receipt.json): conformance, corpus and
  persistence for that package. They move `fes.atari-st` to `kit-accepted`
  in `docs/support-matrix.json`.

## Not covered

- **Cycle timing.** The DE25 core reads TOS from SDRAM, one bus slot slower
  per ROM access than the DE10; measured in
  [#2438](https://github.com/DeanoC/fes/pull/2438) and tracked as
  [#2437](https://github.com/DeanoC/fes/issues/2437). Every case here passed
  with it.
- **The long board-SDRAM run.** It waits on F6, board SDRAM qualification:
  the board's mobile SDRAM is not yet qualified under a long load, and the
  ST's controller does not program its extended mode register (board
  README). It needs F6's qualification and then a multi-hour ST soak on Kit
  D25.
- **The audio-clock review** (F5, Deano). YM audio was captured in every
  case; its clocking is not reviewed here.
- As on the DE10: a swap from tenfoot, protected IPF originals, ejecting a
  disk, and the STE.
