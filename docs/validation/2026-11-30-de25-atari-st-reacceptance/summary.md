# Atari ST re-acceptance on Kit D25 at main 3f0965af, 30 November 2026

Kit acceptance follows the exact package bytes. [#2481](https://github.com/DeanoC/fes/pull/2481)
moved the DE25 HDMI clock to the centre of the data eye and enforces the
ADV7513's input timing, and [#2444](https://github.com/DeanoC/fes/pull/2444)
launched ST ROM reads in the CPU's phase slot (#2437). Both changed the ST
package after the [game acceptance record](../2026-11-29-de25-atari-st-game-acceptance/summary.md).
This record reseals the 520ST at main `3f0965af`, reruns the smoke,
conformance and the DE10 Hatari corpus on that package on Kit D25
(`de25-j8g`, serial `TRWU8J8G`), and counts black frames against #2453.

**Result.** The new package passes:
- the smoke and conformance, in two claims;
- all four corpus cases: Xenon, Gomoku, The Lurking Horror save and the
  Terramex disk swap.

Both claims restored the kit's baseline. No captured still is black
(0 of 323). In about 2 hours of recordings (30 frames a second), every black run falls either at a
launch or Stop, or on Terramex's screen after the disk 2 swap, and every
earlier run shows that screen too. None falls during play.

## Package

Sealed from main `3f0965afa5a8b4b8900fcee31f2432c316982d00` with main's
`scripts/powerboat/de25-seal-auto.sh` (a byte-identical copy;
[`kit/st2481-seal.sh`](kit/st2481-seal.sh)). The selection was
`de25:fes.atari-st@520st` and the producer took the Quartus Pro lease.

- package `f3f45ca29bc1bf17c592ccb788f7357e4b3c6a65ce47c05eec85f95f13bf3d88`
- `.fcore` SHA-256 `f276c797c1d4d84961459fc287a7920113d1620e1be1a920378d68c01af27ea8`
- `core.rbf` SHA-256 `c340c91ae5ea5727a8419e8b46f528cc921991eda72c42aeb7e47aff88f1e2df`
- BUILD_ID `2f2b3030795dc8e47565084995b587ca`, classification
  `de25-atari-st-package-candidate`, timing admitted

**Timing.** Every reported timing check passes. Of the 85 signoff rules,
3 fail, and all 3 are reviewed findings, with none unreviewed. Slack at the worst corner of each
clock:

| Clock | Setup | Hold |
| --- | --- | --- |
| `HDMI_TX_CLK` (data outputs) | 0.911 ns | 6.129 ns |
| machine clock | 2.055 ns | 0.000 ns, TNS 0 |
| video pixel clock | 2.110 ns | |
| `adv7513_config` | 16.312 ns | 0.000 ns, TNS 0 |

## Claims

Both claims use main's `scripts/powerboat/hil-de25-core.sh` with the
operator hold of the game acceptance record
([`kit/hil-st-corpus.diff`](kit/hil-st-corpus.diff), against main
`3f0965af`; only the line numbers differ). Each claim built and activated the
exact-head kit software bundle `d771dffe…`, then reactivated the baseline
bundle `cbf46803…`. Neither claim changed the image or rebooted the kit: the
boot ID `7fe4f294…` is unchanged.

| Claim | Kit D25 IN USE | FREE (baseline verified) | Smoke | Hold |
| --- | --- | --- | --- | --- |
| `R1` | 00:57:38 EET | 02:37:03 | PASS, 22 checks | timing disk and every corpus case ([`runall.sh`](../2026-11-29-de25-atari-st-game-acceptance/kit/runall.sh), run `n1`) |
| `R2` | 04:18:27 | 05:17:07 | PASS, 22 checks | Xenon and Terramex again ([`kit/runall-tm.sh`](kit/runall-tm.sh), run `n2`) |

Conformance passed in both smokes with nothing pending. Each restore passed
`de25_restore.py` and showed the MENU on HDMI.

**Why `R2`.** In `R1`, the Terramex recorder (ffmpeg) segfaulted at 02:14:28.
That froze `live.png`. The last 8 minutes of launch 1 and all of launch 2
were played against a stale frame, so they do not count. `R2` reran
Terramex. It also reran Xenon with a 1500 s recording cap, because Xenon's
Stop and relaunch had fallen after the 1080 s cap in `R1`.
[`kit/case-xenon.sh`](kit/case-xenon.sh) now takes the cap as a parameter,
with 1080 s as the default.

## Cases

The players, scripts and disks are those of the
[game acceptance record](../2026-11-29-de25-atari-st-game-acceptance/summary.md#how-the-cases-ran).

- **Xenon (joystick).**
  - `R1`: 17.7 minutes of play over several games. The score reached 500,
    and lives ran down and games restarted.
  - `R2`: 24.8 minutes of play.
  - In both claims `xplay.py` played on until its recording ended, so the
    Stop and relaunch that followed have no picture. The driver logged the
    session idle, then active on the Xenon entry, then fire. Stop and
    library relaunch are shown with a picture by the smoke
    (`home_after_stop`, `launch_active`), Gomoku's eight launches and
    Terramex's second launch.
- **Gomoku and Renju (mouse), `R1`.**
  - Eight complete games, each from a Stop and library relaunch. White won
    six and Black won games 4 and 5.
  - Board play: 75, 136, 112, 217, 213, 61, 126 and 136 s, which is
    17 min 56 s in all.
- **The Lurking Horror (keyboard, disk save), `R1`.**
  - Session 1 saved `FES1528.SAV` at score 5 in 22 moves.
  - After Stop and relaunch, the drive window lists it.
  - Sessions 2 and 3 restored it and both ended at "Your score is 5 of a
    possible 100, in 42 moves."
  - The kit's disk record differs from Hatari 2.4.1's disk only in the
    `FES1528.SAV` directory time byte, given the same keystrokes
    ([`lh-sweep3.sh`](../2026-11-29-de25-atari-st-game-acceptance/kit/lh-sweep3.sh)).
    Seeds `0x1c00`, `0x1d00`, `0x2000`, `0x2100`, `0x2400`, `0x2500` and
    `0x27c0` give a byte-identical save.
- **Terramex (disk swap, joystick).**
  - `R2`, two launches. Each "Please Insert Disk 2" frame is byte-identical
    to the earlier records' (`e3a9a787…`). The insert was accepted in the
    same session in 14.7 s and 16.1 s. Each launch then had 11 minutes of
    play with the enemies moving, and the score went to 50.
  - `R1` launch 1 shows the same prompt, an insert accepted in 15.0 s, and
    3.5 minutes of play before the recorder failed. The receipt records `R1` as partial for this
    case; `R2` carries it.

## Black frames (#2453)

A frame counts as black when its peak luma is 7 or below, the rule on
[#2453](https://github.com/DeanoC/fes/issues/2453).
[`kit/blackcount.sh`](kit/blackcount.sh) counts every still: the smoke,
conformance and hold grabs. It also counts every frame of every hold
recording. Any ffmpeg decode error in a capture fails the count; all 323 stills and
every recording here were read. [`kit/blackclass.py`](kit/blackclass.py) splits the black runs in
each recording two ways:
- runs within 600 frames of a run of 60 or more frames, which is a launch or
  Stop;
- isolated runs.

| Recording | Frames | Black | Runs at launch or Stop | Isolated |
| --- | --- | --- | --- | --- |
| `R1` Xenon | 32,400 | 384 | 5 | 0 |
| `R1` Gomoku (8 launches) | 51,632 | 2,778 | 41 | 0 |
| `R1` Lurking Horror (3 sessions) | 29,785 | 1,064 | 10 | 0 |
| `R1` Terramex (to the crash) | 10,412 | 336 | 39 | 1 (55 frames) |
| `R2` Xenon | 45,000 | 232 | 3 | 0 |
| `R2` Terramex | 49,532 | 957 | 10 | 2 (55, 56 frames) |
| Stills, `R1` and `R2` | 323 | 0 | | |

The isolated Terramex runs come right after each disk 2 swap. The
pre-#2481 claims `C1` and `C2` have the same 55–57-frame run at the same
point, so it is the game's own screen.

The same classifier on those claims' recordings found this:
- `C2`'s Gomoku had 17 isolated 7-frame black runs during board play;
- `C1`'s Gomoku had none.

So the dropout was intermittent before #2481. Neither claim here has a
dropout during play, but that is about 2 hours of recordings, not proof by itself.
#2453 stays closed.

## Persistence

Conformance saved the GEM desktop to a shelf floppy and kept it in both
claims. The Lurking Horror save survived Stop and was restored twice. Both
checks pass for `fes.media.atari-st-floppy-write`.

## Receipts

- [`smoke-receipt.json`](smoke-receipt.json): the package smoke on Kit D25.
- [`acceptance-receipt.json`](acceptance-receipt.json): conformance, the
  corpus and persistence for this package. `docs/support-matrix.json` now
  points `fes.atari-st` here.

The kit scripts that ran the claims are in [`kit/`](kit/):
- [`wait-run.sh`](kit/wait-run.sh) and [`wait-run2.sh`](kit/wait-run2.sh)
  wait for the kit to be FREE;
- [`hold-corpus.sh`](kit/hold-corpus.sh) and [`hold-tm.sh`](kit/hold-tm.sh)
  start the cases in the hold.

No ROM, disk or game frame bytes are committed. Frames and recordings stay
in the Powerboat evidence.

## Not covered

These are unchanged from the game acceptance record:
- **The long board-SDRAM run.** It waits on F6.
- **The audio-clock review** (F5).
