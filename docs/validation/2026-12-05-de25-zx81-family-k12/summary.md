# ZX81-family game corpus on Kit D25, 4–5 December 2026 (K12)

This record covers Z1–Z6 of the [ZX81-family game corpus](../../plans/zx81-game-corpus.md) on Kit D25
(`de25-j8g`, serial `TRWU8J8G`) with the stock-RAM packages from
[#2610](https://github.com/DeanoC/fes/pull/2610) (closes
[#2527](https://github.com/DeanoC/fes/issues/2527)). The work is claim `K12`. Its first claim ran on
4 December. Deano asked for the kit to be shared, so the rest ran on 5 December in short slices, with the
kit released FREE between them.

**Result.**

- **Z1 (ZX81, 1K Tetris) passes in both runs.** Each run plays 335 s and restarts 16 times after a loss.
  Lines are cleared at 315 s in r1, and at 157 s and 301 s in r2.
- **Z2 (ZX81, Slicer) passes in both runs** under the amended DE25 objective. r1 makes 19 bar crossings
  and r2 makes 27, both reaching row 9, and each run dies on a bar.
- **Z3 (TS1000, 1K Tetris) is inconclusive.** r1 passes: 17 restarts, with lines cleared at 19 s and
  64 s. r2 restarts 16 times but clears no line. That is partial. The plan counts a partial run as
  inconclusive until two runs show the whole objective.
- **Z4 (TS1000, Slicer) is inconclusive.** Only r2 crosses bars: 8 crossings, reaching row 7. r1 and r3
  make no crossing. The TS1000 drops typed keys ([#2659](https://github.com/DeanoC/fes/issues/2659));
  see [TS1000 input](#ts1000-input-2659).
- **Z5 (TS1500, Quack!) passes in both runs.** Each run plays 805 s, about 745 s of it outside the game's
  front end: r1 has 61 games and r2 has 60. Each run scores a new hiscore, and games end in GAME OVER and
  return to the front end.
- **Z6 (ZX80, Complex Maths… WITH DRAGONS!) passes in both runs.** r1 plays 304 s and r2 plays 310 s.
  Each answers 17 sums, right and wrong in turn. Of the 16 sums whose screens were checked, the board
  judges every one correctly. The first two sums and responses match EightyOne's.
- **Smoke and conformance** pass on all four packages in every counted claim, with one exception: in
  `K12s7`, the TS1500 smoke failed `home_after_stop` once on a black frame (see
  [Findings](#findings)).
- **Audio** is silent in every counted run.
- **Restore** is verified after every claim.

**Support matrix.** Deano decided on 5 December 2026: "ZX81 now, hold TS1000". The DE25 ZX81 cell moves to
`kit-accepted` (Z1, Z2). ZX80 (Z6) and TS1500 (Z5) stay `kit-accepted`, rebound to these packages and
receipts. TS1000 stays `sealed` on its new package, with #2659 as the blocker.

The acceptance receipts record persistence from conformance in `K12s10-a1`: a BASIC program is SAVEd to the
shelf tape, listed in the library, kept over Stop, then loaded and listed after relaunch.

## Packages

These are the four packages sealed at `b041c4ad`, the merge of main into the #2610 branch. Each
package's RBF payload and BUILD_ID equal those of the earlier #2610 reseal, whose signoff timing admitted
them. Only the manifest's source revision differs. The claims ran at head `2a103339`, which on top of
`b041c4ad` changes only the combined-proof fixture.

| Model | Package | `.fcore` SHA-256 | RBF SHA-256 | BUILD_ID | Builtin RAM |
| --- | --- | --- | --- | --- | --- |
| `fes.zx81` | `d5136506…` | `496f2cde93edac478554bf38b1cd755a75bc2971145d69abbc7e7b51bb7bcdb8` | `91b207c1…` | `b8791f6bf709889d6f7cedf7da17e819` | 1 KiB |
| `fes.zx80` | `96c7a8e1…` | `f406b30391c764d1e446922822297591fdd261431c8a5ef2ae4e3c0fdbc34aa5` | `3e41f520…` | `98f0fc60315cf7a34eeeef3490936e12` | 1 KiB |
| `fes.ts1000` | `4d6a2029…` | `45c2bba0805a175452c9b47101fd0d3206aec8d374985df0b78b178076db0763` | `83c084f3…` | `75df1abdd87e5263738598b8ef618833` | 2 KiB |
| `fes.ts1500` | `c8e5ded8…` | `14b71d74af42368e2bf7a50dc20d9c9452c07e6a71211a4df19551716ccaca9d` | `b562c194…` | `92e62a11da82dc0191bf0af90ecd333e` | 16 KiB |

The [kit-runs file](kit-runs.json) and the receipts give full IDs.

- **ROMs.** The board runs the FES open ROMs linked in the packages. EightyOne runs the Sinclair and Timex
  ROMs, as the plan's reference amendment sets out. Those ROMs are not committed, and this record does not
  publish their hashes.
- **Media** come from Deano's library. This record publishes no media hashes or game content.

## Claims

Each claim ran main's `scripts/powerboat/hil-de25-core.sh` at `2a103339`, with the operator hold added
([diff](kit/hil-zx-corpus-k12.diff)). The script verifies the kit's identity and the baseline, installs
the four packages, and runs smoke and conformance. The hold then runs the slice's cases. On quit, the
script restores the baseline image and bundle, verifies MENU by OCR, and logs FREE.

From `K12s1` on, [`zx81-k12-slices6.sh`](kit/zx81-k12-slices6.sh) drives the slices. It claims only when the
ledger's last `##` line is `KIT D25 FREE (baseline verified)` and at least 10 minutes have passed since our
own last release. Each slice runs one or two cases. After a release, a plain note line goes under our own
FREE line, and only there.

Times are EET.

| Claim | Date | IN USE | Operator hold | FREE | Counted |
| --- | --- | --- | --- | --- | --- |
| `K12-a1` | 4 Dec | 20:50:41 | 21:07:06–21:25:37 | 21:26:05 | smoke, conformance, restore, Z1 r1 |
| `K12s1-a1` | 5 Dec | 12:12:55 | 12:29:31–12:55:09 | 12:55:41 | smoke, conformance, restore, Z6 r1, r2 |
| `K12s4-a1` | 5 Dec | 14:44:04 | 15:00:36–15:21:05 | 15:21:32 | smoke, conformance, restore, Z2 r1, r2 |
| `K12s6-a1` | 5 Dec | 16:40:01 | 16:56:32–17:16:48 | 17:17:15 | smoke, conformance, restore, Z3 r1, r2 |
| `K12s7-a1` | 5 Dec | 17:28:08 | 17:44:26–18:04:30 | 18:05:03 | conformance, restore, Z4 r1, r2 (TS1500 smoke failed) |
| `K12s8-a1` | 5 Dec | 18:16:14 | 18:32:46–18:53:25 | 18:53:53 | smoke, conformance, restore, Z5 r1 |
| `K12s9-a1` | 5 Dec | 19:04:51 | 19:21:25–19:41:50 | 19:42:17 | smoke, conformance, restore, Z5 r2 |
| `K12s10-a1` | 5 Dec | 20:00:37 | 20:17:15–20:37:22 | 20:37:51 | smoke, conformance, restore, Z1 r2, Z4 r3 |

Every claim booted the same image (`cacaa8da…`) and the boot ID did not change. Each claim tested bundle
`3124a86a…` and restored the baseline bundle `f33e0412…`.

The smoke and conformance receipts come from `K12s10-a1`, the last claim, which passed every package.

These claims are not counted:

- **`K11-a1` (4 Dec).** Not started. The exact-head FogCast at the earlier branch head could not open the
  host library, which main had moved to schema 28. The kit was not changed. It was released FREE after a
  read-only baseline check, and main was merged into the branch (`b041c4ad`).
- **`K12-a1`, Z2 r1.** Calibration dropped a key, so the crop was misaligned. Z2 was rerun in `K12s4`.
- **`K12s3-a1` (5 Dec).** Smoke, conformance and restore passed. Its Z2 r2 and Z3 r1 are not counted:
  calibration dropped keys (ZX81 x-scale 2.909; TS1000 y-scale 0), so the frame reads used a misaligned
  crop.
- **`K12s5-a1` (5 Dec).** Not started. Our ssh to the kit timed out in the banner exchange before the
  before-snapshot. The kit was not changed. It was released FREE after a read-only baseline check. The
  cause was on our side: too many concurrent ssh sessions. From `K12s6` on, the runner uses one
  ControlMaster connection ([`kssh-cm`](kit/kssh-cm)).
- There is no `K12s2`. The slice driver was restarted after slice 1 and numbered the next slice 3.

## Cases

The case driver is [`cases.py`](kit/cases.py), with the [Slicer controllers](kit/slicer4_ctl.py) and
[`kquack3.py`](kit/kquack3.py). Shared helpers (`zx_drv.py`, `cmd.py`, `audiocheck.py`, `livecheck.py`)
are unchanged from the [1 December record](../2026-12-01-de25-zx81-game-acceptance/summary.md#changes-to-the-kit-side-tools).
Every run cold-boots the model, loads the tape, and plays for the plan's minimum: 5 minutes for a 1K
title and 10 minutes for the TS1500. It then stops and relaunches, and checks that the core is idle after
each stop. Each run records a 20 s cadence video at 60 fps, a 20 s raw in-play window, and audio
throughout.

| Case | Model | r1 | r2 | r3 | Verdict |
| --- | --- | --- | --- | --- | --- |
| Z1 1K Tetris | ZX81 | 16 restarts; clear at 315 s | 16 restarts; clears at 157, 301 s | | PASS |
| Z2 Slicer | ZX81 | 19 crossings, row 9, bar death | 27 crossings, row 9, bar death | | PASS |
| Z3 1K Tetris | TS1000 | 17 restarts; clears at 19, 64 s | 16 restarts; no clear | | INCONCLUSIVE |
| Z4 Slicer | TS1000 | 0 crossings | 8 crossings, row 7, bar death | 0 crossings | INCONCLUSIVE |
| Z5 Quack! | TS1500 | 61 games, 60 GAME OVER, hiscore at 37.9 s, 749 s outside front end | 60 games, 59 GAME OVER, hiscore at 23.5 s, 741 s outside front end | | PASS |
| Z6 Complex Maths | ZX80 | 304 s, 17 sums, 16 screen-checked correct | 310 s, 17 sums, 16 screen-checked correct | | PASS |

### How the objectives were read

- **Tetris (Z1, Z3).** These are read from the run's own frames, with no reference image
  ([`tetobj.py`](kit/tetobj.py)). A restart after a loss is when the well's dark-pixel count falls by
  more than 1792 within 2 s. A line clear is when the score field (top 8 rows, x 0–39) moves more than
  4 pixels away from the run's first frame. The inputs are o/p to move and q/w to rotate, in a fixed
  pattern, 734 presses per run.
- **Slicer (Z2, Z4).** The closed-loop controller counts bar crossings and the deepest row reached, and
  dies on a bar on purpose. This is the amended DE25 objective: at least three crossings with one player
  and one death on a bar.
- **Quack! (Z5).** Games, GAME OVER screens, returns to the front end and the hiscore come from the run's
  stills, read by [`kquack3.py`](kit/kquack3.py). The front-end reference is the run's own first still,
  because the grey dither phase differs from claim to claim. The method reproduces 42 of the 44 front-end
  returns in the earlier `K4` run.
- **Complex Maths (Z6).** [`z6manual.py`](kit/z6manual.py) types each answer, then reads the board's
  response from the screen. Each response is judged against the expected and given answers. In both runs,
  the third sum's screen was overwritten while the cadence video was recorded, so 16 of the 17 sums are
  screen-checked.

### TS1000 input (#2659)

The 2 KiB TS1000 drops typed keys. In every K12 claim, the TS1000 calibration line lost keys at a 0.25 s
gap. Calibration retried three times, then fell back to the TS1500 crop, moved by the paper offset (it
records `calib_rejected`). Z4 r1 and r3 never moved off the first rows. That fits Slicer's keys being
lost, not a gameplay fault. Z3 r2 restarted normally, but cleared no line in 335 s.

This is tracked in [#2659](https://github.com/DeanoC/fes/issues/2659). Z3 and Z4 stay inconclusive under
the plan. To accept TS1000 needs either a fix for #2659 or another Z3 and Z4 run that reaches the whole
objective twice.

## Black frames and audio

Black frames use the [#2453](https://github.com/DeanoC/fes/issues/2453) rule: peak luma ≤ 7.

- **Stills.** 1 of 1144 smoke, conformance and hold stills is black. It is the `K12s7` TS1500 smoke
  `home_after_stop` still.
- **Cadence videos.** 0 of 16800 frames are black (14 videos of 20 s at 60 fps).
- **In-play windows.** 0 of 6600 raw frames are black (11 runs).

Audio is silent in every counted run (limits: peak 1000, RMS 300). The highest values are small blips
at the start of the first recording, with peaks of 180–415.

## Findings

- **TS1000 drops typed keys** ([#2659](https://github.com/DeanoC/fes/issues/2659)), as above.
- **TS1500 `home_after_stop` black frame, once.** In `K12s7`, the TS1500 smoke saw one black still after
  stop, before the menu came back. Conformance and restore passed in that claim. Smoke passed in every
  other claim (seven) on the same package bytes. This is recorded as open in the TS1500 receipts and is
  not counted against Z5.
- **Runner leaves IN USE on early exit.** When the runner stops before its before-snapshot (`K11`,
  `K12s5`), the ledger stays at IN USE. Each time, `zx81-release-verify.sh` released the kit after a
  read-only baseline check (restore verifier and MENU OCR). The fix belongs in main's runner.

## Files

- [kit-runs.json](kit-runs.json): packages, claims, every case run, and black-frame counts.
- Receipts, one smoke and one acceptance receipt per model:
  - ZX81: [smoke](smoke-receipt-zx81.json), [acceptance](acceptance-receipt-zx81.json)
  - ZX80: [smoke](smoke-receipt-zx80.json), [acceptance](acceptance-receipt-zx80.json)
  - TS1000: [smoke](smoke-receipt-ts1000.json), [acceptance](acceptance-receipt-ts1000.json)
    (inconclusive)
  - TS1500: [smoke](smoke-receipt-ts1500.json), [acceptance](acceptance-receipt-ts1500.json)
- [kit/](kit/): the runner diff, the slice driver, the case driver and controllers, the objective
  readers, `kssh-cm`, and the verified-release script.

Evidence stays on Powerboat under `/data/de25-zx81-corpus/K12*-a1`.
