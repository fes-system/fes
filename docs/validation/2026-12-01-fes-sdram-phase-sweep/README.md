# fes_sdram: DE10 read-capture phase sweep on Kits A and B, 1 December 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). Slice 3 of
[the capture plan](../2026-11-30-fes-sdram-io-window/capture-plan.md);
Deano started it on 1 December 2026, after slice 1 (#2533) set the 100 MHz
read sample from timing: S = 14.167 ns after the chip edge that launches the
word, a 9.167 ns capture phase.

Diagnostic only. Nothing here changes the sealed tester: its RTL, QSFs and
producer are untouched, and its source closure must stay equal to main's.

## What it measures

The sample time S that reads correctly on each kit, at 100 MHz, at room
temperature, on Quartus builds. It answers whether the rule's S sits inside
what this silicon reads, and how wide that range is beside the rule's
all-corner window (S from 12.74 to 14.02 ns at zero flight; slice 1
declared 0.2 to 1.4 ns of round trip on top). It does not measure board
flight, corners other than this room, or the nextpnr seal.

The 120 to 167 MHz rates, which have no datasheet window under the rule, run
once each at the rule's S as diagnostics (Deano: "do they work though? is it
too conservative compared to what it actually achieves?"). 50 MHz runs once
too. None of these is gated.

## Method

- **Sweep points.** `build_fes_ramtest_quartus.py` with
  `RAMTEST_READ_SAMPLE_PS` set builds the 100 MHz tester at that S. It
  writes patched copies of `top.v` (the 100 MHz `RAM_READ_SAMPLE_PS` entry)
  and `ram_pll.v` (the 100 MHz capture phase, (2.5 clocks + S) modulo a
  clock) into the build's project directory; each anchor must match exactly
  once. S joins the build's BUILD_ID and output directory. The PHY derives
  the capture edge, the falling-edge stage and the read latency from S, so
  every point is a consistent design.
- **Grid.** S_k = 14167 + round(k × 10000 / 24) ps for k = −12 to +12: one
  PLL phase step (0.417 ns at the 300 MHz VCO) apart, a full clock in all.
  All 25 points are built first.
- **Kit order.** On each kit: k = 0, then outward one step at a time on
  each side until the first failing point on that side, at most |k| = 12;
  then k = 0 again. A side that reaches |k| = 12 without a failure is
  reported as having no edge inside the grid, and the grid is not extended.
- **Pass at a point.** Byte preflight PASS (0x80/0x80 cases) and the full
  scan of six patterns with `ERR 00000000`. HPS DDR ports are recorded, not
  part of the verdict.
- **Kit runs.** `ramtest_s2_trial.py` as in slice 1: core-only development
  load, kit claimed in its status file, baseline image and bundle verified
  after, kit released idle and lease-free.

## Gates (written before any build or kit run)

P1. **Sealed tester unchanged.** fes.ramtest's source-input closure and its
    P&R recipe digest are equal on `origin/main` and on this branch.
P2. **The patch is exact.** With S = 14167 the patched `top.v` and
    `ram_pll.v` equal the originals byte for byte (unit test), and a value
    whose anchor is missing or repeated is refused.
P3. **Each point is the design it claims.** A point is measurable only if
    its Quartus build passes the check build's own timing gate, its STA
    clock table shows the capture clock at the expected phase (to the
    nearest 0.417 ns step), and the kit's displayed SDRAM first-word latency
    equals 9 + PHY_READ_EXTRA clocks at that S (12 at k = 0). Otherwise the
    point is "not measurable", never a window edge, and the outward walk
    stops on that side with that reason.
P4. **No drift.** k = 0 passes first and last on each kit.
P5. **Margin at the rule's S.** k = −1 and k = +1 both pass on both kits:
    the chosen S is at least one step inside each kit's passing range.

P5 is about Quartus builds. The nextpnr seal shares the pads and the PLL
but not the clock routes to them, so its own margin is not established
here. Only the early edge is a chip edge: past the late edge the bus can
still hold the word (the tester's single-word reads leave it undriven), so
a late passing point does not establish tOH.

## Results

| Gate | Verdict |
|---|---|
| P1. Sealed tester unchanged | **pass**. The branch changes only `build_fes_ramtest_quartus.py`, its test and this record. None is in `build_fes_ramtest`'s source closure (`scripts/source_closures.json`), and `config/core-recipes.toml` is unchanged from `origin/main`. |
| P2. The patch is exact | **pass**. `tests/test_ramtest_phase_sweep.py`: S = 14167 reproduces both files byte for byte. 13750 changes exactly the 100 MHz sample and the two phase lines. Missing, repeated or disagreeing anchors are refused. |
| P3. Each point is the design it claims | **pass at all 25 points** (`p3-builds.json`). Every build passes the check build's timing gate. Worst memory slacks: setup +0.364 ns, hold +0.109 ns. Every build realises its expected phase. At k = +2 (S = 15.000 ns, phase 0) Quartus drives the capture registers from the memory clock's own counter and lists no capture clock, which is that phase. Kit first-word latency is 12 for k ≥ −5 and 11 for k ≤ −6, as 9 + PHY_READ_EXTRA predicts. 11 was read from the k = −6 sheet, and every lower point that ran matches it: Kit A to k = −10, where its walk stopped, and Kit B to k = −12. Kit A was not run at k = −11 or −12. |
| P4. No drift | **pass**. k = 0 passed on both kits first (`ramtest-kit{A,B}-20261201T110354Z`) and last ([sheet](sheet-k+0-last.png)). |
| P5. Margin at the rule's S | **pass**. k = −1 and k = +1 pass on both kits. |

**Passing range at 100 MHz, room temperature** (`walk.jsonl`; each frame's verdict and latency rows were compared with the k = 0 frame of the same kit, with crops kept for the points named here):

| Kit | Early side | Late side |
|---|---|---|
| A | passes down to S = 10.417 ns (k = −9); **fails at 10.000 ns (k = −10)** with `ERR 00000001` at `00008000` ([sheet](sheet-k-10.png), top half) | passes to 19.167 ns (k = +12); no edge in the grid |
| B | passes to 9.167 ns (k = −12); no edge in the grid ([sheet](sheet-k-12.png)) | passes to 19.167 ns (k = +12); no edge in the grid ([sheet](sheet-k+12.png)) |

Kit A's early edge lies between 10.000 and 10.417 ns. That is 3.75 to 4.17 ns before the rule's S = 14.167 ns, and about 2.3 ns before the all-corner window opens (12.74 ns at zero flight). Kit B reads correctly earlier than the grid reaches. Neither kit has a late edge in the grid: S = 19.167 ns is one full clock past S = 9.167 ns. As the method says, a late pass is not a tOH measurement, because the tester's single-word reads leave the bus undriven after the word and the bus keeps it. On this silicon at room temperature the rule's S sits well inside the passing range. This does not say anything about other corners, board flights, or the nextpnr seal's own clock routes.

**Rate diagnostics.** The first rate builds, at main's phases, did not fit at 50, 120, 133 or 143 MHz, because Quartus refused the off-grid capture phases. 167 MHz fitted but missed memory setup by 1.460 ns (`rate-builds-before-2551.json`). #2542 / PR #2551 puts every rate on the PLL grid. Its Quartus check builds at `d7c9b1207` ran once on each kit ([sheet](sheet-rates.png): for each rate, Kit A then Kit B, top rows and latency row):

| Rate | Sample (#2551) | Kit A | Kit B | First-word latency |
|---|---|---|---|---|
| 50 MHz | 19.167 ns | pass | pass | 9 |
| 120 MHz | 13.194 ns | pass | pass | 14 |
| 133 MHz | 12.812 ns | pass | pass | 14 |
| 143 MHz | 12.542 ns | not measurable | not measurable | — |
| 167 MHz | 12.000 ns | not measurable | not measurable | — |

At 143 and 167 MHz the build itself misses memory setup (−0.613 and −1.589 ns), with a memory-clock Fmax near 132 MHz on Quartus. That is the controller fabric's limit, so no kit run was made.

So, on Deano's question "is it too conservative compared to what it actually achieves?": both kits run the full scan cleanly at 120 and 133 MHz, at the rule's centred sample. Those rates have no all-corner datasheet window, so a pass here is one room-temperature run, not margin. Above 133 MHz the limit is the controller's own logic, not the read capture. Every pass in the rate table is "pass" in the sense of the method: byte preflight 0x80/0x80 and the six-pattern scan with `ERR 00000000`.

**Scripts.** `build_points.py` built the 25 points and the rates. The kit-side scripts are copied here as they ran: `sweep_point_2451.sh` (one point on one kit, waits for a FREE status line), `sweep_round_2451.sh` (copies the package once, runs both kits), `sweep_walk_2451.py` (the outward walk and the frame comparison) and `rate_diag_2451.sh`. Receipts are in `~/fes-hil/fes-sdram-s2-hil/ramtest-kit*-20261201T*/`. Every run restored the baseline image `179affbb` and bundles `b21b5e1f` (A) and `81dbb68f` (B), and left the lease free.

**After #2551.** The points were built before #2551 added the check build's own capture-phase check; P3's phase column came from each build's STA clock table (`p3-builds.json`). With main merged, that check reads a sweep point's patched phase, (2.5 clocks + S) modulo a clock, not the source's 9167 ps (`sweep_capture_ps`, tested in `test_ramtest_phase_sweep.py`), so rebuilding a point checks the phase it claims.
