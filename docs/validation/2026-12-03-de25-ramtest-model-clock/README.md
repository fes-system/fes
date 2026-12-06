# DE25 RAM tester: a machine clock per model

Tracker [#2451](https://github.com/DeanoC/fes/issues/2451), slice S3, before
the Stage B rate sweep (`deano/fes-sdram-s3b`). Stage B builds the managed
DE25 RAM tester at other machine clocks, one model per rate, so the tester
needs its own PLL per model. The DE25 audio-clock review
(`boards/de25nano/scanout/audio_reference.py`) pins `fes.ramtest` to the
board's shared machine PLL, and that file is a review input of every DE25
machine producer. Deano chose (3 December 2026) to make that change in its
own PR, carrying the D12 evidence for every DE25 core it moves, before
Stage B.

These gates were written and committed before any Quartus run for this PR.

## The change

- `audio_reference.py`: `fes.ramtest` moves from the fixed-PLL table to the
  per-model one, as pc386 has it, and a per-model machine's model names the
  PLL outputs its board top wires beside the audio (`pll_outputs`, empty when
  it names none; pc386's models name none).
- `ramtest_managed/model_clocks.py`: the tester's one model, `sdram`, at the
  shared machine clock. Its PLL IP, `ramtest_managed/machine_pll_sdram.ip`, is
  `machine/machine_pll.ip` byte for byte; its PLL comment, parameters and
  reviewed parent digest are the shared PLL's.
- `ramtest_managed/build.py` gives the board `model_clock(model)` in place of
  its machine-wide parent digest.

No RTL, constraint, PLL byte or board-shell file changes.

## Gates

- **M1. The tester does not move.** For `sdram`, the generated board top,
  the clock spec, the compiled PLL IP's bytes, every component file and the
  record parameters equal main's (`ramtest_ident.py` here, run on both
  checkouts).
- **M2. Tests.** `tests/test_de25_audio_reference.py` (with a test that
  `fes.ramtest`'s pins come from its model and that a model naming outputs is
  reviewed against them), every `boards/de25nano/*/test_build.py`, and the
  rest of the DE25 producer tests pass.
- **M3. D12 for every DE25 core whose source closure reads
  `audio_reference.py`.** One package per core, as #2228 did, plus Spectrum
  128 beside 48: ZX81, Spectrum 48, Spectrum 128, Atari ST `520st`, C64
  `pal`, PC/XT `xt`, pc386 `486sx` and the RAM tester `sdram`. MENU's closure
  does not read the file. For each package, from clean checkouts of pushed
  commits under the Quartus Pro lease:
  - **A:** main at this PR's merge base, `--compile-only`.
  - **B:** this PR's head, the full producer and its gates.
  - **C:** this PR's tooling with A's `BUILD_ID` forced (`d12_repro.py`
    here, #2036's).

  Each package must show all of:
  - its Quartus project inputs, A against B, identical apart from root
    paths and `BUILD_ID` (`d12_cmp.py` here, #2036's file set);
  - C's `core.rbf` byte-identical to A's;
  - B's producer admitting its package on its own timing and signoff gates.

  PC/XT's RBF comparison is "not measurable" if main's own PC/XT build does
  not reproduce (#2182), and is recorded so. If a package's project inputs
  differ beyond paths and `BUILD_ID`, that core counts as touched: the work
  stops and it is reported, with no rule changed.
- **M4. Kit D25.** None owed if M3 passes for every package: the RAM tester's
  own design is unchanged (M1), and D12 admits a closure-only move without a
  reseal or HIL.

## Scope found

[closure_ids.py](closure_ids.py) (#2177's, now flagging
`audio_reference.py` and taking pc386 in) at `f045bbdc1` against `729f95da9`
([closure-ids-f045bbdc1.json](closure-ids-f045bbdc1.json)) finds the file in
13 package closures, and every one's `BUILD_ID` moves. MENU's does not hold
it and does not move. For 12 of them `audio_reference.py` is the only closure
file that differs; the RAM tester also lists its three own files.

| Package | M3 |
| --- | --- |
| ZX81, Spectrum 48, Spectrum 128, ST `520st`, C64 `pal`, PC/XT `xt`, pc386 `486sx`, RAM tester `sdram` | run |
| C64 `nativepal`, pc386 `486dx`, Spectrum `plus3`, `pentagon`, `native48` | run: added by Deano (3 December 2026) |

The M3 list above was written before this scan. The scan found five more
packages, each holding the same one-file change as its siblings, and Deano
chose to add all five to M3, under the same three conditions. No condition
changed. They run in a second scratch directory at the same base and arm
commits.

## Method

[d12-ramtest.sh](d12-ramtest.sh) runs A, B and C per package on Powerboat
under Pro slots of the Quartus lease, two packages at a time, from clean
detached worktrees of the base and arm commits.
[d12_cmp_id.py](d12_cmp_id.py) (#2177's) compares A's and B's project inputs.
[d12_repro.py](d12_repro.py) is #2036's C step, archived from the tree by
#2554.

## Results

M1: [ident-main-729f95da.json](ident-main-729f95da.json) and
[ident-branch.json](ident-branch.json) are byte-identical.

M2: passes ([m2-tests.txt](m2-tests.txt)). All 48 DE25 test modules exit 0
(skips are environment ones, such as a missing Verilator feature), and every
`boards/de25nano/*/test_build.py` passes.

M3: **stopped, reported to Deano** (4 December 2026). Three packages' project
inputs differ beyond paths and `BUILD_ID`, so by M3 as written those cores
count as touched. No rule was changed.

**Deano's decision (4 December 2026):** the C64 `nativepal` and pc386
differences below count as tool noise, not as touched cores. This decides
these three packages on this evidence. M3's wording is unchanged.

**M3 result:** pass on that decision for all 13 packages. Each package's
inputs are identical apart from paths, `BUILD_ID` and the tool noise below.
Each C `core.rbf` equals its A's, except PC/XT's, which is not measurable
under #2182's rule. Every B admitted its package with no unreviewed failed
rule. M4: no Kit D25 run is owed. Base `729f95da9`, arm `92825f488`.
Figures: [d12-results.json](d12-results.json), by
[d12_collect.py](d12_collect.py).

| Package | Inputs A vs B | C `core.rbf` = A | B gates (timing, admission, unreviewed failed rules) |
| --- | --- | --- | --- |
| ZX81 | identical | yes | pass, True, 0 |
| Spectrum 48 | identical | yes | pass, True, 0 |
| Spectrum 128 | identical | yes | pass, True, 0 |
| Spectrum `plus3` | identical | yes | pass, True, 0 |
| Spectrum `pentagon` | identical | yes | pass, True, 0 |
| Spectrum `native48` | identical | yes | pass, True, 0 |
| ST `520st` | identical | yes | pass, True, 0 |
| C64 `pal` | identical | yes | pass, True, 0 |
| C64 `nativepal` | **1 file differs** | yes | pass, True, 0 |
| PC/XT `xt` | identical | not measurable: A2 ≠ A (#2182) | pass, True, 0 |
| pc386 `486sx` | **2 files differ** | yes | pass, True, 0 |
| pc386 `486dx` | **2 files differ** | yes (rerun) | pass, True, 0 |
| RAM tester `sdram` | identical | yes (rerun) | pass, True, 0 |

What differs:

- **C64 `nativepal`:** one line of `peripheral_subsys.qsys`, an address
  map in which Platform Designer names the HPS slave
  `f2sdram_adapter.axi4_sub` (A) or `f2sdram_adapter_axi4_sub` (B). Across
  all 41 builds the form does not follow the checkout. Spectrum `native48`'s
  A and B both have `.`, while its C, from the same arm checkout as B, has
  `_`. Both C64 `nativepal`'s and Spectrum `native48`'s C `core.rbf`s
  equal their A's. `d12-results.json` lists the form per build.
- **pc386 `486sx` and `486dx`:** `pc386_system.v` (the Yosys netlist and
  its copy under the scanout IP), where Yosys's autonumbered wire names
  differ (`…_sv_3444_89555__result` in A, `…_88335__result` in B). This is
  the path dependence of DeanoC/yosys#80. A elaborated under `wt-base`, B
  under `wt-arm`, and the netlist's numbers depend on its paths. `486sx`'s
  C, elaborated under `wt-arm`, reproduces A's `core.rbf`.

Two C steps ended without an RBF and were rerun once each by
[d12-rerun-c.sh](d12-rerun-c.sh) (4 December 2026, both exit 0). Each rerun's
`core.rbf` equals its A's. These were not retries of a failed condition,
since neither first run produced the RBF the condition compares:

- **RAM tester:** `quartus_syn` crashed with a segment violation
  (`CDB_SGATE_OTERM`) a minute into synthesis. Its A and B builds of the
  same design compiled.
- **pc386 `486dx`:** the async-input review recomputes the `BUILD_ID` for a
  standard-shell package, and #2036's `d12_repro.py` did not force it there.
  The repro now forces it in `scanout/async_inputs.py` too
  ([d12-rerun-c.sh](d12-rerun-c.sh)). `486sx` takes the other profile.
