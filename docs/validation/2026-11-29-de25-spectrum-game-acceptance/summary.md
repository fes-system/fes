# Spectrum game acceptance on Kit D25, 29 November 2026

Part of [#2329](https://github.com/DeanoC/fes/issues/2329): the Spectrum family's tier-1 item, "matches the DE10 game corpus against the reference emulator". This repeats the #1530 corpus from [2026-11-08-spectrum-game-acceptance](../2026-11-08-spectrum-game-acceptance/summary.md) on Kit D25 (`de25-j8g`, serial TRWU8J8G), for all four models. The reference is again Fuse 1.6.0. Cases C1, C2, C4 and C5 use the DE10 titles, media and control paths. C3 has a new title (see [C3 amendment](#c3-amendment)).

**Result.** C2, C3, C4 and C5 meet their declared objectives in two independent runs each. C1 stays **inconclusive**, as on DE10: one of its two runs shows a key pickup and the other doesn't. With Deano's agreement it is recorded as it stands, with no extra run. One C3 run lost the picture on about half its grabs to the kit's HDMI fault [#2453](https://github.com/DeanoC/fes/issues/2453). The game kept running and playing sound, and the other C3 run was clean.

| Case | Model, package | Title and media | Controls | Result | Runs |
| --- | --- | --- | --- | --- | --- |
| C1 | 48K, `fes.spectrum` | Manic Miner, `.tzx` | keyboard | **inconclusive** (key pickup in one run of two) | `c1r1` (key), `c1r2` (no key) |
| C2 | 48K, `fes.spectrum` | Bubble Bobble, `.tzx` (Firebird turbo) | Kempston, Sinclair | **pass**: round 1 cleared in both | `c2r1`, `c2r2` |
| C3 | 128K/+2, `fes.spectrum128` | Arkanoid II: Revenge of Doh, 128K `.tzx` | keyboard, two key sets | **pass** | `c3r1` (#2453 black frames), `c3r2` |
| C4 | +2A/+3, `fes.spectrum-plus3` | Renegade, `.dsk` | Kempston, keyboard | **pass**: first stage fought in both | `c4r1`, `c4r2` |
| C5 | Pentagon, `fes.pentagon` | Bomb Jack 2 (TR-DOS), `.scl` | keyboard, Kempston | **pass**: scores 700 and 900, above the movement-only 400 | `c5r1`, `c5r2` |

Each run's step scripts, timings, counts, audio and Fuse comparisons are in [`kit-runs.json`](kit-runs.json).

## What ran

- **Packages.** The four DE25 Spectrum packages from PR #2434. They were sealed with the Quartus Pro producer (`boards/de25nano/producers/build_spectrum_package.py`) from `ab89ac81` and used at that PR's head `b2ee2df1`. That head changes only the runtime, so the seal plan kept these packages. They are the same bytes as #2434's Kit D25 conformance runs K1 and K2.

  | Package | Package ID | `.fcore` SHA-256 |
  | --- | --- | --- |
  | `fes.spectrum-48` | `f7071807…` | `313b32c3…` |
  | `fes.spectrum-128` | `6db9a063…` | `8ce715b2…` |
  | `fes.spectrum-plus3` | `04215297…` | `83fa7796…` |
  | `fes.spectrum-pentagon` | `ae26c287…` | `4767b81e…` |

- **Kit path.** Each package ran in its own exact-head runner session, which claimed J8G in its status file. The session:
  - installed and activated the PR-head software bundle `bbe418fa…` (`de25-hilq-b2ee2df14272`) on the unchanged image `a1c51ac3…`;
  - ran the package smoke;
  - ran the corpus driver in place of the conformance tool;
  - reactivated the baseline bundle `cbf46803…`, verified it, and released the kit FREE.

  Every session's restore passed. The image and boot config were not touched.
- **Per run.** Launch the library game, load the media through FogCast (`change-cassette` or `change-disk`), and run the scripted load and menu path. Then take a 20 s 60 fps cadence capture and play a looped step pattern, grabbing a frame every 15 s. Finally Stop, relaunch the same library game and grab its cold boot. Keyboard and pad input go through `/api/v1/session/input/event`. Controller 0 is the core's Kempston port and controller 1 is Sinclair joystick 1, as on DE10.
- **Play time.** At least 10 minutes of looped play per run: 600 s for C1, C2 and C5, 630 s for C3 (after the story screen) and 690 s for C4.
- **Capture.** Frames come from the 1920×1080 HDMI capture (`fes-ms2109-hil`), and the cadence captures are stored as 480×270 grey. Audio is HDMI audio, recorded in chunks and reduced to per-second RMS (the floor is about 100).
- **Reference.** Fuse 1.6.0 (fuse-libretro `e997e2bc`) ran headless at 50 Hz under a private harness, with the same media and the same step scripts. Frames are compared by 8×8 cells of the 256×192 paper area, and a cell matches when 90% of its pixels agree.

The ROMs, firmware and game media are not in the repo, and their hashes aren't recorded here.

## Per case

**C1 Manic Miner.** Both runs loaded the tape, reached the title and Central Cavern, moved Willy, and died and continued.
- In `c1r1` the score went from 0 to 100 mid-play. That is a key pickup, the only thing that scores in Central Cavern.
- In `c1r2` the score stayed at 0.
- The published objective asks for key collection, so C1 is inconclusive again, not failed.
- The kit's turbo load finishes earlier than Fuse's, so at the same grab time the kit is one screen out of step. The kit's `10-title` grab shows the attract-mode Central Cavern, and in `c1r1` its `11-cavern` grab shows the title. Matched by the screen shown, the title matches 733 of 768 cells (`c1r1` kit `11-cavern` against Fuse `10-title`) and Central Cavern 639 (kit `10-title` against Fuse `11-cavern`, both runs). The difference is sprite positions and the title's animated piano keys.

**C2 Bubble Bobble.** Both control menus match Fuse (749–759 of 768). In both runs round 1 was cleared into round 2, with deaths, game over and in-game restarts, by Kempston in `c2r1` and Sinclair joystick 1 in `c2r2`.
- The one black grab in each run (`12-title`) is black in Fuse as well (768 of 768), so it is part of the game.

**C3 Arkanoid II.** The 128K tape loads through the 128 menu's Tape Loader. Its high-score, story and round 1 screens match Fuse (768 of 768 in `c3r2`). In both runs:
- the bat moves both ways;
- the ball breaks bricks (score 110);
- lives are lost, and after game over "1" starts a new game.

`c3r2` used a second key set (X/C left, N/B right, L fire). In Fuse it gives the same frames as `c3r1`'s Z/M/Enter, as the game's key layout says it should.

**C4 Renegade.** Both runs booted the disk through the +3 menu's Loader and fought the first stage: enemies were knocked down, lives lost and play continued.
- `c4r1` (Kempston) scored up to about 2,000.
- `c4r2` set its keys through the game's own Define Keys first, then scored up to about 1,600.
- The menu and Define Keys screens match Fuse (768 of 768).

**C5 Bomb Jack 2.** Both runs booted the TR-DOS disk, answered N to infinite lives, chose the control and played (`c5r1` keyboard with K, `c5r2` Kempston with J), with lives lost, game over and restart. The objective is to move, jump and fight, and the evidence for the fight is the one the DE10 record used: the 15 s grabs don't catch a punch, so a game must score above what movement alone earns. In Fuse, the keyboard pattern with its fire presses replaced by pauses scored at most 400.
- `c5r1` scored 300–700 per game, peaking at 700.
- `c5r2` scored 200–900 per game, peaking at 900.
- The lives screen matches Fuse (768 of 768).
- The menu matches 509 of 768: its pillars cycle colour while the text is identical.

## Cadence and audio

| Run | Black grabs | Cadence: screen updates/s, black frames of 1,200 | Play audio above floor |
| --- | --- | --- | --- |
| `c1r1` | 0 of 46 | 6.6, 0 | 556 of 601 s |
| `c1r2` | 0 of 46 | 5.7, 0 | 556 of 599 s |
| `c2r1` | 1 of 47 (as Fuse) | 26.2, 0 | 328 of 600 s |
| `c2r2` | 1 of 47 (as Fuse) | 25.9, 0 | 335 of 598 s |
| `c3r1` | **23 of 48** | 10.8, **639** | 505 of 613 s |
| `c3r2` | 0 of 48 | 4.5, 8 | 547 of 630 s |
| `c4r1` | 0 of 51 | 11.6, 0 | 391 of 690 s |
| `c4r2` | 0 of 53 | 15.2, 0 | 394 of 689 s |
| `c5r1` | 0 of 46 | 21.6, 0 | 360 of 599 s |
| `c5r2` | 0 of 46 | 20.8, 0 | 403 of 599 s |

Audio was present through the whole play window in every run, including the black stretches of `c3r1`.

## Kit display fault (#2453)

`c3r1` is the only run with a fault:
- 23 of its 48 grabs are fully black, scattered across the whole 16 minutes, and 639 of its 1,200 cadence frames;
- its frames that aren't black show the game in the state Fuse shows;
- its sound kept playing;
- the 128K session's second smoke frame was also black, so the runner failed its boot-screen check.

The next session, on the same package and media (`c3r2`), was clean. The same fault blacked out the Pentagon in #2434's conformance runs, but in this corpus the Pentagon played 25 minutes with no black frames. It is tracked in [#2453](https://github.com/DeanoC/fes/issues/2453#issuecomment-7260295283). It isn't specific to one core, and no RTL change, reseal or relaxed check was made for it.

## C3 amendment

The #1530 matrix had C3 as Bubble Dizzy, a 128K `.z80` snapshot, played with the Sinclair and then the Kempston joystick. On 29 November Deano asked for Bubble Dizzy to come out of the corpus and approved Arkanoid II: Revenge of Doh, 128K tape, in its place. The first Bubble Dizzy DE25 session was stopped partway through its first run, and the kit was restored (0 of 63 grabs black).

Arkanoid II reads the keyboard and Sinclair joystick port 2 (keys 1–5). It doesn't read Kempston or Sinclair joystick 1 (keys 6–0), which is the only Sinclair port an FES controller drives. So with Deano's agreement C3 is keyboard only. The 128K therefore has no joystick case in this record. Joysticks are covered by C2 (48K, Kempston and Sinclair), C4 (+3, Kempston) and C5 (Pentagon, Kempston).

C3 still covers a 128K-only tape release loaded through the 128 menu, with sound through play. Snapshot launch on the 128K, which Bubble Dizzy used to cover, is covered by #2434's Kit D25 conformance (`snapshot_128_restores`).

C3's objective is: load from the 128 menu, start with "1", move the bat both ways and hit the ball to break bricks, lose a life, and play on through game over and restart.

## Harness note

Every runner session reported FAIL, and none of these FAILs is a game or core failure:
- In the 48K, +3 and Pentagon sessions the driver reported one error per run: its last, empty audio chunk was too short for the recorder. Every load and play chunk is valid. The driver was fixed before the C3 session, whose driver passed both runs.
- The 128K session's FAIL is the black boot frame described under [Kit display fault (#2453)](#kit-display-fault-2453).
