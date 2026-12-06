# fes_sdram S3 Stage B: DE25 board-SDRAM rate sweep

Tracker [#2451](https://github.com/DeanoC/fes/issues/2451), slice S3, second
part. Stage A ([#2611](https://github.com/DeanoC/fes/pull/2611)) moved the
managed DE25 RAM tester onto `fes_sdram` through `fes_sdram_de25` at its
52.222 MHz machine clock, CAS 2. Stage B characterises that controller and PHY
at the plan's DE25 board-SDRAM rates on Quartus Pro 26.3
([plan](../../plans/shared-memory-controllers.md#speed-sweep-and-evidence)).

These gates were written and committed before any Stage B build or
measurement.

## Decisions (Deano, 3 December 2026)

- **Clock domain.** The whole tester runs at the SDRAM rate: each build sets
  the tester's machine clock to that rate, as DE25 PC/XT does at 100 MHz. No
  new clock crossing. A miss anywhere in the design is that rate's internal
  timing fail.
- **PLL scheme.** One build per rate with fixed IOPLL outputs. Run-time rate
  selection, and the choice between an IOPLL clock select and dynamic
  reconfiguration (plan open question 4), move to S5, where the tester steps
  through rates.

## Why the PHY changes

Stage A's PHY forwards the inverted machine clock and captures DQ on the
machine clock's falling edge. Its read path at 52.222 MHz, CAS 2, has
+2.092 ns of setup slack (A4 report, `DRAM_DQ[0]` to `phy|dq_sample[0]`, slow
100C) against a 19.148 ns period and the 8.0 ns CAS-2 access time: about
9.06 ns of the period goes to the clock's path out through its pad and the
word's path back in. That overhead does not shrink with the period, so the
falling-edge capture cannot pass much above 55 MHz at either CAS latency
(100 MHz CAS 3 projects to about −5 ns). Stage B gives `fes_sdram_de25` a
capture clock from the machine PLL at a phase chosen by the rule below, with
the read depth derived from that phase, as `fes_sdram_de10` does on the DE10
board and DE25 PC/XT does at 100 MHz. The SDRAM clock pin stays the inverted
machine clock. `fes_sdram.v` does not change.

Because the PHY changes, the shipped 52.222 MHz tester is rebuilt on it and is
one of the rows below.

## Speed grade

The fitted ISSI grade is still unknown (no BOM or marking in the locked
Terasic package; reading the chips needs a person). The `de25-board`
composite binds, the most demanding of the -5, -6 and -75 grades: CAS 2 needs
a clock of at least 10 ns, CAS 3 at least 7.5 ns.

## Datasheet read window

ISSI IS42/45VM16320G Rev. 0A, Table 11 (page 22), the document locked in
`parts.toml` (sha256 `ca58df0e…`):

| Grade | tAC CAS 3 | tAC CAS 2 | tOH |
| --- | --- | --- | --- |
| -5 | 4.5 ns | 6.5 ns | 2.1 ns |
| -6 | 5.5 ns | 8 ns | 2.5 ns |
| -75 | 6 ns | 8 ns | 2.5 ns |
| composite | 6 ns | 8 ns | 2.1 ns |

Each build's SDRAM input delays are the composite's for its CAS latency:
`-max` tAC, `-min` tOH. Output delays stay as Stage A has them (setup 2.0 ns,
hold 1.0 ns, the worst grade's). These figures are written here before any
Stage B timing result, and a build may not change them.

## Rows

| Row | Clock | CAS | Composite | Built |
| --- | --- | --- | --- | --- |
| R52 | 52.222 MHz | 2 | allowed | yes: the shipped tester, and the plan's "50" |
| R100c2 | 100 MHz | 2 | allowed (10 ns = tCK2 min) | yes |
| R100c3 | 100 MHz | 3 | allowed | yes |
| R133c3 | 133.333 MHz | 3 | allowed (7.5 ns = tCK3 min) | yes |
| R133c2 | 133.333 MHz | 2 | below tCK2 | no: not allowed by the part |
| R143, R167 | 143, 167 MHz | 3 | below the composite's tCK3 | no: not measurable until the fitted grade is known (-6 allows 166 MHz at CAS 3) |

A rate is not dropped, and a CAS latency is not swapped, after a row fails:
the failed row is recorded as it is.

## Capture phase rule

The capture clock's phase is chosen once per row by this rule, before that
row's production build:

1. One Quartus Pro check fit at the row's clock with the capture clock at a
   provisional phase reports, for every DQ pin, the word's latest arrival
   (slow corners, tAC) and earliest arrival (fast corners, tOH) at the capture
   register, relative to the machine clock.
2. The phase is the middle of the window those bound, snapped to the nearest
   phase on the IOPLL's grid. If the window is empty, the row fails the IO
   gate (B3) and no production build is made.
3. If the production build's setup or hold at the capture register is
   negative, the row fails B3. There is no second phase choice.

The provisional phase, the reported window, the chosen phase and the grid are
recorded per row in `rows.json`.

## Gates

Per built row:

- **B1. Simulation.** The pin-model bench (`boards/de25nano/ramtest/sim.py
  --case sdram`) and `scripts/sim_fes_sdram.py`'s DE25 PHY cases pass at the
  row's clock, CAS and derived read depth, and the PHY's checker case told it
  takes the word a clock late fails.
- **B2. Internal timing.** The production producer at the row's clock passes
  signoff with the existing rules and reviews, no `--timing-allow-fail`, and
  no unreviewed failed rule. A miss is recorded with its clock and path group,
  inside or outside the SDRAM logic.
- **B3. IO window.** In the same signoff, every SDRAM pin check passes
  against the composite figures above: outputs against `DRAM_CLK`, DQ inputs
  at the capture register.
- **B4. Kit D25.** A package the producer admits passes the bounded RAM-test
  capture on J8G (RUNNING, then two PASS frames for the 128 MiB board SDRAM),
  and the kit is restored as `docs/de25-kit-hil.md` requires. A row whose
  package the producer refuses is "kit: not run"; no allow-fail build goes on
  the kit.

For the change as a whole:

- **B5. Shipped tester.** R52 passes B1 to B4. The managed tester's default
  build stays R52 unless another row passes B1 to B4 and Deano chooses it.
- **B6. DE10 untouched.** `fes_sdram.v`, `fes_sdram_de10.v` and `parts.toml`'s
  existing fields do not change, and no changed file is in `build_fes_ramtest`'s
  source closure.

A rate becomes a selectable default only with B2, B3 and B4.

## Method

Written and committed before any check fit.

**Models.** Each row is a managed tester model in
`ramtest_managed/model_clocks.py`, the one source of each model's clock,
CAS latency, read sample and capture phase. `build.py` writes the
controller's parameters (`fes_de25_ramtest_sdram.vh`) and the read
constraints (`ramtest-sdram.sdc`) from it, and `sim_fes_sdram.py` takes its
DE25 PHY cases from it. Each model's power-up wait is R52's 10500 clocks of
19.148 ns, rounded up in its own clocks.

| Row | Model | Clock | CAS | Provisional read sample | Provisional capture phase |
| --- | --- | --- | --- | --- | --- |
| R52 | `sdram` | 19148 ps | 2 | 19148 ps | 9574 ps (Stage A's inverted clock) |
| R100c2 | `sdram100c2` | 10000 ps | 2 | 17500 ps | 2500 ps |
| R100c3 | `sdram100c3` | 10000 ps | 3 | 15500 ps | 500 ps |
| R133c3 | `sdram133c3` | 7500 ps | 3 | 15500 ps | 4250 ps |

The provisional samples are tAC plus the roughly 9 ns of pad overhead in
A4's report, plus about 0.5 ns. They only place the check fit, since the
rule below measures the window from its slacks.

**PLL IPs.** [make_plls.py](make_plls.py) writes each model's IP with
Quartus's `ip-deploy`, under the Pro lease. It keeps every `gui_*` parameter
of the shared machine PLL and sets three clocks: output 0 the machine clock,
output 1 the audio master, output 2 the capture clock at the model's phase.
Quartus chooses the counters.

**Bench (B1).** `fes_sdram_tb.cpp` runs a DE25 PHY case on a grid of 64
steps per clock. `cap_clk` rises at the step nearest the model's phase, and
the chip's word reaches the PHY delayed so that it holds one clock centred on
the model's read sample. The case therefore passes only if the PHY's capture
edge and derived read depth meet the word. Who drives DQ is checked at the
chip, undelayed. Each model's checker case tells the PHY it takes the word a
clock late, and must fail.

**Check fit (rule step 1).** Per row, at a pushed commit holding that row's
provisional phase: `build_ramtest_package --compile-only --model <model>`
under the Pro lease, then `quartus_sta -t` [read_window.tcl](read_window.tcl)
on that fit's project, under the same lease. For every DQ pin at every
operating condition, the script reports the worst setup and hold path from
`DRAM_CLK` to the capture registers.

**Phase (rule step 2).** [read_window.py](read_window.py) takes the least
setup slack S and hold slack H over all pins and conditions. Moving the
capture edge later by d changes every setup slack by +d and every hold slack
by -d, so the window is d in [-S, H], empty when S + H < 0. The chosen phase
is the provisional phase plus (H - S) / 2, snapped to the nearest multiple of
the IOPLL's phase step. That step is one eighth of the VCO period in the check
fit's PLL report. The provisional and chosen values, the window and the grid
go into `rows.json`, and the chosen values into `model_clocks.py`, before the
production build.

## Results

### Check fits and the capture phase rule

Every check fit compiled (`build_ramtest_package --compile-only`, exit 0). The
read-window report needed two script fixes before it produced a result, and
neither changes what it measures:

- `ef46d838`: Quartus Pro refuses a port as `-through`, so the first reports
  stopped at `DRAM_DQ[0]`. Each path now starts at its `DRAM_DQ` port, and the
  script refuses a path that `DRAM_CLK` does not launch.
- `c13c14b0`: a build host slims a finished run's directory, which deleted two
  reports before they could be fetched. `check_fit.py` now also prints the
  report into the job log.

R100c2, R100c3 and R52 were then fitted again at `c13c14b0`; that commit and
`351ef41f` differ only in these two scripts. R133c3's report is from its
`351ef41f` fit, analysed by `ef46d838`'s script.

Each IOPLL put the capture clock on the requested phase except R133c3's, whose
4250 ps is not on its grid; its fit implemented 95 steps, 4241.07 ps, and the
window is measured there. The grid is one eighth of the VCO period in each
fit's PLL report. [rows.json](rows.json) holds every value below, and
[check-fits/](check-fits/) the four reports.

| Row | VCO (M/N) | Grid | Least setup slack S | Least hold slack H | Window after the launching edge | Chosen |
| --- | --- | --- | --- | --- | --- | --- |
| R52 | 3133.333 MHz (188/3) | 39.894 ps | +1924 ps (DQ10, slow 100C) | +5958 ps (DQ8, fast 0C) | 17224 to 25106 ps | sample 21183 ps, capture 11609 ps |
| R100c2 | 3000 MHz (60/1) | 41.667 ps | −2492 ps (DQ2, slow 0C) | −89 ps (DQ9, fast 0C) | empty (−2581 ps) | **B3 fail** |
| R100c3 | 3000 MHz (60/1) | 41.667 ps | +341 ps (DQ1, slow 100C) | +500 ps (DQ8, fast 0C) | 15159 to 16000 ps | sample 15583 ps, capture 583 ps |
| R133c3 | 2800 MHz (56/1) | 44.643 ps | +342 ps (DQ6, slow 100C) | −2029 ps (DQ8, fast 0C) | empty (−1687 ps) | **B3 fail** |

R100c2 and R133c3 fail B3 by the rule and get no production build; their
models keep the provisional values their check fits used.

A read word is valid at the chip for one period plus tOH less tAC. The window
is that less the spread between the latest arrival (slow corners) and the
earliest (fast corner) over the clock's path out and the word's path back:

| Row | Valid at the chip | Window | Spread |
| --- | --- | --- | --- |
| R52 | 13.248 ns | 7.882 ns | 5.366 ns |
| R100c2 | 4.100 ns | −2.581 ns | 6.681 ns |
| R100c3 | 6.100 ns | 0.841 ns | 5.259 ns |
| R133c3 | 3.600 ns | −1.687 ns | 5.287 ns |

Either failed row's valid time is below every spread measured here. R100c3's window leaves about 420 ps each side of
the chosen phase for the production build.

### B1 at the chosen phases

`model_clocks.py` holds the chosen values for R52 and R100c3.

- `scripts/sim_fes_sdram.py --tier full`: 87 cases pass, including each
  model's four DE25 PHY cases, and each model's checker case
  (`checker-de25-phy-depth-<model>`), which takes the word a clock late, fails
  as required.
- `boards/de25nano/ramtest/sim.py --case sdram`: passes for the old controller
  and `fes_sdram_de25_avalon`. The bench had not driven the PHY's new
  `cap_clk`, so the new controller never captured a word; it now drives it as
  the inverted machine clock, the PHY's default phase and the falling edge this
  pin model answers on.
- `boards/de25nano/ramtest_managed/sim.py`: passes.

### B2 and B3: production builds

`prod_build.py <model>` at `4668cc6f`, Quartus Pro 26.3 under the Pro lease on
fes-gcp-burst (`quartus_jobs.py remote --host auto`, a clean checkout of the
pushed commit), seed 1. `4668cc6f` differs from `d3c34463`, which holds the
regenerated IPs, only in `prod_build.py`. The JSON records are in
`prod-<model>/`.

| Row | Admission | Failed rules | Capture clock setup / hold | `DRAM_CLK` setup / hold | Machine clock setup / hold | BUILD_ID | Package |
| --- | --- | --- | --- | --- | --- | --- | --- |
| R52 | admitted; every reported check passes | 3, all reviewed | +3.870 ns (slow 100C) / +3.949 ns (fast 0C) | +5.258 / +5.950 ns | +2.306 / +0.003 ns | `e6d0489959a3fcbf0d3aff1da2bf9e07` | `aa796dc2…`, file sha256 `bc02bbe2…` |
| R100c3 | admitted; every reported check passes | 3, all reviewed | +0.306 ns (slow 100C) / +0.450 ns (fast 0C) | +0.901 / +1.343 ns | +4.530 / +0.018 ns | `094bb9360ca646824f8fe94b9a981d0d` | `1f5ef1b7…`, file sha256 `c404f193…` |

The capture clock rows are the DQ inputs at the capture registers (B3); both
are positive, so neither row fails B3, and R100c3's margins match the ±420 ps
its window left. The three failed rules are Stage A's reviewed HDMI and audio
findings (RDC-50003, TMC-20011, TMC-20012); none is unreviewed. Peak RSS
24.4 GiB (R52) and 24.8 GiB (R100c3).

R52 passes B2 and B3. R100c3 passes B2 and B3, the first row above the
shipped rate to do so.

### B4: Kit D25

Both packages on J8G in one run of main's `scripts/powerboat/hil-de25-core.sh`
at `f38e6a01` (this branch's head then; the commits after `4668cc6f` change
only this record). It was run by hand, because HILQ skips `lane:deano` PRs; the
ledger's "owner HILQ" is that script's fixed text. Each package's install,
launch, session, video, stop and idle checks pass. J8G was restored and
released FREE (baseline verified) at 2026-12-05T11:42:59+02:00
([b4/ledger.txt](b4/ledger.txt), [b4/restore-verification.json](b4/restore-verification.json)).
Each package's first core frame and first RAM tester frame are archived on
Wizball ([b4/ARCHIVE.md](b4/ARCHIVE.md), manifest digest `7e101c06…`).
A first attempt stopped before claiming the kit, because the runner refuses a
package slug that does not start with `fes.`.

| Row | Package | `ramtest_sdram` |
| --- | --- | --- |
| R52 | `aa796dc2…` | **pass.** RUNNING in the first frames, then two PASS frames, bound to the launched session (`b4/ramtest-screen-sdram.json`). |
| R100c3 | `1f5ef1b7…` | **fail.** Every frame from the first, about 37 s after launch, shows "SDRAM 128 MiB pass", and no RUNNING frame was seen before the 15-minute deadline, so the check found no bound RUNNING to PASS transition (`b4/ramtest-screen-sdram100c3.json`). |

R100c3's pass screen appeared before the runner's first frame. R52's pass
takes about 34 s from launch, and R100c3 runs at almost twice its clock, so its
pass most likely ended before that frame. The capture cannot show it, though:
the screen is not tied to the launched session, so B4 as written fails for
R100c3. Deano chose (5 December 2026) to record it as a fail and not rerun it
with an earlier capture.

## Outcome

| Row | B1 | B2 | B3 | B4 |
| --- | --- | --- | --- | --- |
| R52 | pass | pass | pass | pass |
| R100c2 | pass | not built | **fail** (empty window) | not run |
| R100c3 | pass | pass | pass | **fail** (no RUNNING frame captured) |
| R133c3 | pass | not built | **fail** (empty window) | not run |

B5: R52 passes B1 to B4, and the managed tester's default build stays R52.
B6: `fes_sdram.v`, `fes_sdram_de10.v` and `parts.toml` are unchanged. None of
the 21 files this branch changes under `sources/misteross` is under one of
`build_fes_ramtest`'s 35 roots in `scripts/source_closures.json` (checked at
`f38e6a01` against `origin/main`).

### Main merged (5 December 2026)

`origin/main` merged into `34fec72d`. Among the shared DE25 and SDRAM sources
the merge changes `boards/de25nano/pc386/build.py`, `scripts/yosys_netlist.py`,
the pc386 producer and `build_machine_package.py`. The RAM tester producer
imports the last: main gave it a `gpu_router` setting whose default stays HIP.
The two packages are rebuilt at the merged head to show whether they move
(below). B6 is unchanged after the merge. At the merged head the unit tests (18), `sim_fes_sdram.py --tier full`
(87 cases), `ramtest/sim.py --case sdram` and `ramtest_managed/sim.py` pass.

### Merged-head rebuilds

`prod_build.py` at `a1c0547d` (the merged head), Quartus Pro 26.3 under the
Pro lease, seed 1: R52 on Powerboat, R100c3 on fes-gcp-burst. The JSON records
are in `head-<model>/`.

| Row | Admission | Capture clock setup / hold | `DRAM_CLK` setup / hold | BUILD_ID | `core.rbf` sha256 |
| --- | --- | --- | --- | --- | --- |
| R52 | admitted; every reported check passes; 3 failed rules, all reviewed | +3.876 / +3.984 ns | +5.402 / +5.913 ns | `2a702ad79863fc3d1fa674a5a8fc3bb3` | `660cadd7…` |
| R100c3 | admitted; every reported check passes; 3 failed rules, all reviewed | +0.328 / +0.376 ns | +0.931 / +1.306 ns | `35714bd2fac500445a2d79f562613974` | `203db8c7…` |

Both BUILD_IDs and bitstreams differ from the `4668cc6f` builds. Comparing the
R52 build-input records, the only source input that changed is
`boards/de25nano/producers/build_machine_package.py`, which the producer
imports. It is in the record's closure, so it moves the design identity. B2
and B3 hold at the merged head. B4's first R52 pass was for the `4668cc6f` package
(`aa796dc2…`).

### B4 at the exact head

No file under `sources/misteross` changes after `a1c0547d`, so the merged
head's R52 package (`27ee8a47…`, BUILD_ID `2a702ad7…`, the build above) is
the package this branch's head builds. It ran on J8G (Kit D25) through
`scripts/powerboat/hil-de25-core.sh` at head `1e0dd45b` on 5 December 2026,
started 17:18:00+02:00 (`b4-head/driver.sh`, `b4-head/driver.txt`). All nine
checks pass (`b4-head/result-sdram.json`), including `ramtest_sdram`: fresh
128 MiB SDRAM RUNNING in the first two frames, then two PASS frames, bound to
the launched session (`b4-head/ramtest-screen-sdram.json`). J8G was restored
and released FREE (baseline verified) at 2026-12-05T17:20:31+02:00
(`b4-head/ledger.txt`, `b4-head/restore-verification.json`). R100c3's B4
stays the recorded fail and was not rerun.
