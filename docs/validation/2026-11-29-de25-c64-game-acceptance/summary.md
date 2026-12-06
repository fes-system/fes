# C64 PAL game acceptance on Kit D25, 29–30 November 2026

Part of [#2329](https://github.com/DeanoC/fes/issues/2329): the C64 (PAL)
tier-1 item, "matches the DE10 game corpus against the reference emulator".
This repeats the DE10 corpus in
[2026-11-07-c64-game-acceptance](../2026-11-07-c64-game-acceptance/summary.md)
on Kit D25 (`de25-j8g`, serial TRWU8J8G). It uses the same three titles, the
same input scripts (`inputs/kit-kik4.jsonl`, `kit-lode1.jsonl` and
`kit-mw3.jsonl`, byte-identical) and the same disks and firmware. The VICE 3.9
`x64sc` reference outcomes come from that record. NTSC and the C64C are out of
scope.

The record cites one package. The first corpus (29 November) ran on a package
sealed before [#2481](https://github.com/DeanoC/fes/pull/2481), which changed
the HDMI clock phase and the ADV7513 hold constraint in every DE25 package
([#2453](https://github.com/DeanoC/fes/issues/2453), intermittent black HDMI).
The whole corpus was rerun on a reseal after #2481. The earlier runs are kept
in [Superseded runs](#superseded-runs-package-501f2339).

**What ran.**

- The sealed DE25 `fes.c64-pal` package
  `a8fafbfc90c6fdbbca7f63624729830ebf9b63bbe799c5687d56f7e9fcc5b595`
  (`.fcore` sha256 `0dc631871c8ff6578cada732d0fa6a309d03489afce8b956cc5ce570b3e2eaf2`),
  sealed with Quartus Pro 26.3 from main `3f0965af` (#2481's merge). The
  producer ran under a byte-identical copy of main's
  `scripts/powerboat/de25-seal-auto.sh`, holding the Quartus Pro lease.
  - Admission: `package_timing_admission` true, `all_reported_timing_pass`
    true, no negative slack.
  - HDMI_TX_CLK under the ADV7513 Rev. B constraint: setup +0.409 ns, hold
    +6.128 ns, minimum pulse width +5.836 ns.
- A private FogCast host built from main `3f0965af`.
- The kit software bundle built from main `3f0965af`,
  `cee4ece3c3bd419998c3d3ff87abfd5ea2f17fcb61a1be437aa02c446177d729`. J8G's
  baseline bundle rejects this package at admission, so every run installed and
  activated this bundle first. The running `mister-runtime`
  (`8d58a6b9…`) was checked against the bundle's manifest before any launch.
  Cleanup reactivated the baseline bundle `cbf46803…`.

The image and boot config were not touched.

**Conformance on this package.** The exact-head runner
(`scripts/powerboat/hil-de25-core.sh` at `3f0965af`, run `S1`) passed
28/28. It covers the boot screen, typed input, the D64 directory, the
initialise after a disk swap, `LOAD"FES"` and `RUN` printing `FES DISK OK`, the
SID tone, and Stop with a relaunch and typing after it (#2431, #2432). Restore
was verified. None of its 87 frames is black.

Each case is two fresh library launches with a Stop between them, as on DE10.
Outcomes are semantic: screens reached, on-screen counters and course times,
and progress under input. The ROM, firmware and game disks are not in the repo
and their hashes are not recorded here. Each plan points at the same files as
the DE10 plan, and the driver checked each file's digest when it uploaded it.

## Result

| Case | Result | Notes |
| --- | --- | --- |
| 1 Kikstart: KERNAL load, both ports, split-screen, collisions, SID | **PASS** | Run `H-kik4`, both launches. Course 1 times are P1 72.54 and P2 59.64, the same as both DE10 launches and VICE. Each held port moves only its own rider. The race completes back to the title. |
| 2 Lode Runner: Brøderbund loader, raw-sector level reads, joystick and keyboard | **PASS** | Run `H-lode1`, both launches. Loader to the attract demo; fire starts LEVEL 001 with MEN 005; Ctrl+A gives MEN 004; Ctrl+U shows the level-end wipe, and the next grab shows LEVEL 002 with SCORE 0 and MEN 004; then sustained play, game over and restart. |
| 3 Metal Warrior 4: own drive code fastloader, live side-2 replacement, live eject | **PASS** | Run `H-mw3`, both launches. Every scripted screen matches DE10 and VICE. The live replacement returned 200 with the same session and generation and the unit ready. The live eject returned 200 with the same session and generation and the unit empty. All play grabs are in the game. |

**Black frames.** One captured frame, in Lode Runner's second launch. Details
are in [Black frames](#black-frames).

| | Grabs | 20 s videos (captured frames, about 600 each) | 240 s cadence captures |
| --- | --- | --- | --- |
| Conformance `S1` | 0 / 87 | — | — |
| Kikstart | 0 / 58 | 0, 0 | — |
| Lode Runner | 0 / 67 | 0, **1** | — |
| Metal Warrior 4 | 0 / 44 | — | 0 / 7200, 0 / 7200 |

**Audio.**

- The audible content matches VICE in every case. Counting 1 s windows where
  the sound moves, Metal Warrior 4 is at 81.3 % and 81.4 %, inside the
  5-point tolerance the DE10 record declared against VICE's 82.2 %.
- Every recording is within 0.035 % of its wall time. That bounds the net
  drift; it doesn't by itself rule out single lost or repeated samples.
- The DE10 dropout rule does not transfer to this capture. It flags thousands
  of events in Metal Warrior 4 where DE10 had 0. They are the core's own output
  (pulse-wave plateaus and held waveforms), not transport loss. See
  [Audio](#audio), which also covers a core finding.

**Video cadence** can't be measured against 50 Hz on Kit D25: its MS2109
capture delivers 30 frames per second.

**Kit.** J8G was claimed through its status file and both D25 locks for each
case. Each restore was checked by `scripts/de25_restore.py` (passed) and by
the conformance runner's menu OCR test (passed), then logged
`KIT D25 FREE (baseline verified)`. Claim and release times (EET, 30
November):

- Kikstart: claimed 02:37:49, released 03:14:15.
- Lode Runner: claimed 03:14:15, released 03:45:03.
- Metal Warrior 4: claimed 03:45:03, released 04:17:18.

In every case the FogCast data paths and the SMMU fault counts on the kit were
unchanged.

## Case 1: Kikstart (run `H-kik4`)

The path follows DE10 case 1:

1. `LOAD"*",8,1` through the native 1541.
2. `RUN`, then Space past the trainer.
3. `L` reads the high-score file, then `N`, `N`.
4. F1 F1 selects "two players, two joysticks", and F7 starts.

| | D25 r1 | D25 r2 | DE10 and VICE |
| --- | --- | --- | --- |
| Port 2 held 14 s | Player 2 at the Mr. Chip lorry; Player 1 still back at the brick wall | Same | Player 2 at the lorry; Player 1 coasts |
| Then port 1 held 8 s | Player 1 at the lorry; Player 2 ahead at the fence | Same | Same |
| Course 1: Player 1 / Player 2 | 72.54 / 59.64 | 72.54 / 59.64 | 72.54 / 59.64 |
| Race completes, back to the title | Yes | Yes | Yes |

The four 150 s blocks of seeded play follow. Each launch recorded about 1017 s
of audio.

## Case 2: Lode Runner (run `H-lode1`)

As on DE10, the run's first launch is the superseded Kikstart port-isolation
script (the `iso-*` grabs). The two Lode Runner launches follow it.

| Check | D25 r1 | D25 r2 | DE10 and VICE |
| --- | --- | --- | --- |
| Load and attract demo | Attract running, SCORE 1875, LEVEL 001 | Same | Attract running, SCORE 2125 at their grab |
| Fire on port 2 starts level 1 | MEN 005, LEVEL 001 | Same | Same |
| Ctrl+A (abort) | MEN 004 | Same | Same |
| Ctrl+U (level advance) | Level-end wipe with MEN 004, LEVEL 001; first play grab LEVEL 002, SCORE 0, MEN 004 | Same | Same |
| Sustained play (600 s seeded) | Scores up to 250, men lost, game overs, restarts by fire | Scores up to 475, game overs, high-score entries, restarts | Same pattern |

- **Attract score.** The attract demo runs in real time from the end of the
  load. Both D25 launches show SCORE 1875 at the scripted grab. DE10 and VICE
  showed 2125 at theirs, one more 250-point gold, so their grab came a few
  seconds later in the same demo. The demo itself, and every later check, is
  the same.
- **Play grabs.** All 19 in each launch show the game: the play field, a level
  being drawn or wiped, or (twice in r2) the high-score table between a game
  over and the restart.

## Case 3: Metal Warrior 4 (run `H-mw3`)

| Check | D25 r1 | D25 r2 | DE10 and VICE |
| --- | --- | --- | --- |
| Config menu, then fastloader ON | Yes | Yes | Yes |
| Loading picture, then "PLEASE INSERT DISK SIDE 2 AND PRESS FIRE" | Yes | Yes | Yes |
| Live replacement (`session/live-media`) | 200, same session, generation 1 before and after, unit `ready` | 200, same session, generation 2 before and after, unit `ready` | DE10: same; VICE: monitor `attach` |
| Fire: side 2 loads through the game's drive code, then credits and the difficulty menu | Yes | Yes | Yes |
| EASY: "WHAT'S THIS ALL ABOUT?" | Yes | Yes | Yes |
| 240 s cadence capture, then 360 s of play under port 2 | The player walks and the screen scrolls through the yard and the building, with dialogue | Same | Same |
| Live eject (`live-media/clear`) | 200, same session and generation, unit `empty` | Same | DE10: same |
| Stop | Idle | Idle | Idle |

All 11 play grabs in each launch are in the game.

## Black frames

A frame counts as black when its peak luma is 7 or less, the rule #2453 and
#2481 used. [tools/blackcount.py](tools/blackcount.py) applies it to every grab
and to every frame of the 20 s videos. `cadence.py` applies the DE10 record's
own black rule to the 240 s captures.

**What was found.** In Lode Runner's second launch, one captured frame of the
20 s video is black. Because the video is a 60 fps encode, that frame shows up
as encoded frames 331–332.

- It falls about 5.5 s into the video, after the scripted input has ended.
- The game is on its high-score entry screen. The frames either side of it are
  that same screen: between encoded frames 326 and 336 no pixel differs by more
  than 40 levels.
- So it is a single black frame on an unchanging screen, not a screen change.
  This record can't say whether it came from the HDMI link or from the core.

**The earlier package.** It also showed exactly one black captured frame in
Lode Runner's videos (G3 r1). That one fell at the cut from the play field to
the high-score screen, where the game redraws. It also had one black grab
(`r1-p-011`, between a game over and the next game).

**Everything else** in both corpora is free of black frames: Kikstart, Metal
Warrior 4's two 240 s captures (14400 frames per package), and the
conformance frames.

## Audio

All six recordings are HDMI audio from the MS2109 capture, 48 kHz.
[tools/moving.py](tools/moving.py) and [tools/gapdetail.py](tools/gapdetail.py)
are new here. `aud.py`, `audiogap.py` and `cadence.py` are the DE10 record's
tools, unchanged.

| | Kikstart r1 / r2 | Lode Runner r1 / r2 | Metal Warrior 4 r1 / r2 |
| --- | --- | --- | --- |
| Recording, s | 1017.7 / 1017.2 | 758.7 / 758.2 | 910.7 / 910.8 |
| Samples against recorder wall time | −0.028 % / −0.025 % | −0.029 % / −0.028 % | −0.027 % / −0.032 % |
| Seconds where the sound moves (`moving.py`) | 899 / 897 | 99 / 101 | 740 / 741 |
| VICE, same metric as DE10 | 899/1015 | 124/756 | 751/914 (82.2 %) |
| `aud.py` active seconds (DE10 metric) | 899 / 897 | 753 / 741 | 910 / 910 |
| DE10 rule dropouts (`audiogap.py`) | 17 / 17 | 154 / 157 | 21575 / 21716 |

**Moving seconds.** `aud.py` removes one DC level for the whole file. On D25,
Lode Runner's output parks at constant levels between sounds: 534 s over 59
levels in r1 and 532 s over 56 levels in r2. `aud.py` counts every parked
second as active. `moving.py` removes each second's own mean instead.

- Kikstart is within 2 windows of VICE.
- Metal Warrior 4 is at 81.3 % and 81.4 % against VICE's 82.2 %, inside the
  5-point tolerance declared in the DE10 record.
- Lode Runner's sound comes mostly from the seeded random play, which differs
  between launches and from VICE's run: deaths, level draws and game overs
  fall at different times. Its counts aren't a like-for-like comparison.
  This package measured 99 and 101 seconds, the earlier one 115 and 111, and
  VICE 124.

**The DE10 dropout rule.** The rule flags a run of at least 1 ms of identical
samples that cuts into a fast-moving signal. On DE10 it found 0 in Metal
Warrior 4. Here it finds thousands, so it doesn't measure transport loss on
this capture. The analysis of the earlier package's runs found three sources:

- **Pulse plateaus.** In Metal Warrior 4, about 95 % of the flagged runs start
  on a pulse-wave edge (a step of 1000 LSB or more) and sit exactly flat on
  the plateau. The core's digital SID gives an exactly flat pulse top while
  the envelope holds. The MS2109 passes PCM bit-exact (left equals right in
  every sample), so nothing smooths it. The DE10 record already noted this
  kind of exact hold in silence.
- **Held waveforms.** Kikstart's title-music holds (about 32 ms each, one per
  bar) fall at the same game time in both launches, within 50 ms. That means
  the game produces them, not the capture. The same holds for Lode Runner's
  two holds in the scripted part. The rest of Lode Runner's (mostly 16.7 ms, a
  tone frozen at one level and then a new note) happen during seeded random
  play, which differs between launches, so they can't be aligned.
- **No transport freezes.** The conformance `sid_tone` steps hold a 440 Hz
  triangle for about 4 s each, and their captures have no flagged run. At
  Metal Warrior 4's rate of non-edge events (about 1.3 per second), a
  transport fault would have shown about 10 there.

This package's counts are of the same order. #2481 changed only the scanout,
not the SID or the audio path.

So nothing here shows audio loss on the D25 path, but this record doesn't
prove sample-level continuity against VICE either. It would need the core's PCM
compared with VICE's for the same input, not an HDMI capture.

**Core finding: DC is not removed.** The package's SID output has no output
high-pass, so DC is never removed. The reSID external filter that would do
that (`c64_sid_output_filter`) is only in the opt-in `RESID_FILTER` chain,
which the package leaves off. With a voice's envelope held and its waveform
gone, the output parks at a level that depends on the envelope and stays there
indefinitely.

A real C64 is AC-coupled, and VICE applies the external filter, so in both the
level decays. The parking is new since the DE10 record: DE10 Lode Runner
measured 120/764 active seconds with `aud.py`, where D25 measures 753/758 and
741/758. Between the two seals, #2128 changed the 6581 oscillator path. The
parked DC is inaudible, but a jump between parked levels is a click, and the
offset uses headroom. This record doesn't fix it; it needs core work and a
reseal.

## Superseded runs (package `501f2339`)

These ran on 29 November on `fes.c64-pal` package
`501f2339602b6cade903bd081c8d4ebd8fe64ec6b7684a3bf163cd250a920b39`
(`.fcore` sha256 `d3349d8a…`), sealed from main `e40c4173` before #2481. The
kit software and host were also built from `e40c4173` (bundle `d666ac09…`,
runtime `06bdd377…`). The record now cites the reseal instead. Their results
match the new package's:

- **Outcomes.** Runs `G3-kik4`, `G3-lode1` and `G3-mw3` passed every case
  with the same outcomes as above. Kikstart read 72.54 / 59.64 in both
  launches. In Lode Runner r1 one play grab (`r1-p-011`) was black, between a
  game over and the next game, and in r2 one grab was the high-score table.
- **Audio.**
  - Moving seconds: Kikstart 900 / 901, Lode Runner 115 / 111, Metal Warrior
    4 740 / 741 (81.2 %).
  - Recordings were within 0.03 % of wall time.
  - DE10 rule dropouts: 31 / 24, 246 / 281 and 23002 / 21018.
  - Lode Runner parked about 520 s per launch over about 50 levels.
- **Restore.** Each restore passed `de25_restore.py`. The menu OCR used a
  looser test than the conformance runner's. Each run's saved OCR
  (`restore-menu.txt`) shows the FES Home page with no error overlay.
- **Claim and release (EET).**
  - Kikstart: 06:56:39 to 07:32:59.
  - Lode Runner: 07:32:59 to 08:03:41.
  - Metal Warrior 4: 08:03:41 to 08:35:56.

Their full values are in `kit-runs.json` under
`superseded_package_501f2339`, and the evidence is on Powerboat under
`/data/de25-c64-t1/corpus/runs/G3-*`.

## Harness notes

- **Bundle install.** The first six corpus attempts (`G-*` and `G2-*`, 29
  November) failed at admission before any game started, and each restored
  the kit:
  - the driver's ROM-less `/compatibility` probe, then the library entry, got
    `INVALID_ARCHIVE` from J8G's baseline kit software;
  - the conformance runner works because it installs the exact-head kit
    software first.

  The wrapper now does the same: install, activate, verify the runtime, and
  reactivate the baseline in cleanup. The driver no longer sends the probe;
  the launch is the admission, as in the D25 smoke.
- **Live media.** `live-media` is the same call the conformance `change-disk`
  uses. With side 2 of Metal Warrior 4 it continues the load. #2432 found that
  a swap to a disk with a different ID is not seen by the drive's DOS. The
  core holds the 1541 write-protect sense static (#775). The Metal Warrior 4
  sides didn't hit this.
- **Capture rate.** The 20 s videos were 30 fps encodes on 29 November and
  60 fps encodes on 30 November. The cadence captures, which pass frames
  through unchanged, show 30 frames per second on both days.

## Files

- [kit-runs.json](kit-runs.json): the runs, the kit bindings, the restore
  evidence and the measured values, with the superseded runs.
- [tools/run-c64-de25.sh](tools/run-c64-de25.sh): the per-case claim, bundle,
  restore and release wrapper (Powerboat paths; a receipt, not a portable tool).
- [tools/c64run_de25.py](tools/c64run_de25.py): the driver.
- [tools/snapshot.py](tools/snapshot.py): the before/after kit snapshot for
  `scripts/de25_restore.py`.
- [tools/moving.py](tools/moving.py) and [tools/gapdetail.py](tools/gapdetail.py):
  the audio analysis above.
- [tools/blackcount.py](tools/blackcount.py): the black-frame count.

The evidence is on Powerboat under `/data/de25-c64-t1/corpus2/runs/H-*` and,
for the conformance run, `/data/de25-c64-t1/S1`.
