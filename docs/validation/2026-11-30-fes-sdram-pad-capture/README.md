# fes_sdram: DE10 SDRAM registers in the pads, capture from timing, 30 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). Slice 1 of
[the capture plan](../2026-11-30-fes-sdram-io-window/capture-plan.md);
Deano started it on 30 November 2026. Builds on #2515 (the pin-window
script and record, merged).

## Stage A: every SDRAM register in its pad

The RTL already has one plain register per DQ input, DQ output, DQ output
enable and DQM pin. Stage A only asks both flows to put them in the IO cells:
`FAST_INPUT_REGISTER`, `FAST_OUTPUT_REGISTER` and
`FAST_OUTPUT_ENABLE_REGISTER` on `SDRAM_DQ[*]`, and `FAST_OUTPUT_REGISTER`
on `SDRAM_DQML`/`DQMH`, first in `cores/fes-ramtest/constraints.qsf`
(nextpnr) and `build_fes_ramtest_quartus.py` (Quartus), and in the end in
the tester's own `cores/fes-ramtest/sdram-pads.qsf`, which both flows read
after the shared pin file (see "Moved off the shared pin file"). The fork's GPIO timing profile is
left for slice 4, where nextpnr first applies IO delays; it changes no
packing.

### Gates (written before any measurement)

A1. **nextpnr packing.** The producer's pad check covers all 38 SDRAM data
    and command pins: each DQ pin is one `MISTRAL_SDRIO` with `IOREG_IN`,
    `IOREG_OUT` and `IOREG_OE` set, its input register on the capture clock
    and its output and enable registers on the memory clock, and each of the
    22 command, address and mask pins is driven directly by a
    `MISTRAL_SDROUT`. A pack-only run of the producer's synthesis passes the
    check.
A2. **Quartus packing.** The check fit's report lists all 16 DQ pins with an
    input, output and output-enable register in the IO cell, and DQML/DQMH
    with an output register.
A3. **Sims.** `make sim-fes-sdram` and `make sim-fes-ramtest` pass.
A4. **Window, re-measured.** `ramtest_board_timing.py` on the stage A
    Quartus fit, reported per corner. This is the input to choosing the
    capture phase, not a pass/fail gate.

The capture-phase stage writes its own gates after Deano sets the declared
board round trip, before that build is measured.

### Stage A results

| Gate | Result |
| --- | --- |
| A1. nextpnr packing | **pass**: a pack-only run of the sealed `f85abf29` synthesis (`synth.json`, the netlist is unchanged by QSF) with this branch's QSF gives 16 `MISTRAL_SDRIO` with `IOREG_IN`, `IOREG_OUT` and `IOREG_OE` and 22 `MISTRAL_SDROUT`; `sdram_pad_register_evidence` accepts it (38 pads). Its unit tests cover each missing register, a shared or equal capture clock and a missing pad. |
| A2. Quartus packing | **pass**: the check fit's Bidir Pins table gives input, output and output-enable registers for all 16 DQ pins; DQML and DQMH have output registers. The fit meets its own timing gate (worst memory hold +0.118 ns). |
| A3. Sims | **pass**: `sim-fes-sdram` 67 cases; `sim-fes-ramtest` with both board-return negative controls. |
| A4. Window, re-measured | see below (`stage-a/window.json`) |

Tolerated flight with zero declared flight (C + R for the read, D − C for
the outputs), ns:

| Corner | Read | Write data | Write enable | Command | nCS |
| --- | --- | --- | --- | --- | --- |
| slow 100C | 4.034 to 7.260 | −3.569 to 2.091 | −3.691 to 1.995 | −3.132 to 2.214 | −3.418 to 3.296 |
| slow −40C | 4.288 to 7.691 | −3.611 to 2.044 | −3.755 to 1.969 | −3.194 to 2.185 | −3.495 to 3.284 |
| fast 100C | 5.557 to 9.771 | −3.851 to 2.717 | −3.895 to 2.671 | −3.612 to 2.767 | −3.781 to 3.284 |
| fast −40C | 5.982 to 10.179 | −3.848 to 2.717 | −3.899 to 2.697 | −3.652 to 2.773 | −3.800 to 3.267 |

With the write and mask registers in their pads, every output interface now
holds a D − C of −1 to +1 ns at every corner. The read is unchanged from the
pin-window record (its capture was already in the pad on Quartus): across all
four corners it tolerates a round trip of 5.982 to 7.260 ns at the current
capture, so the capture has to move about 6 ns earlier.

## Stage B: the read capture from timing (gates written before the change)

Deano declared the board round trip C + R as 0.2 to 1.4 ns (30 November
2026), and chose to keep the 120 to 167 MHz sweep rates as diagnostics with
captures from the same rule, to be measured on kits (slice 3).

### The rule

From the stage A fit, a zero-flight sample S ns after the chip edge that
launches the word (the memory clock's falling edge, CAS + 0.5 clocks after
the READ edge) is inside the datasheet window at all four corners when

    6.740 + tAC  <=  S  <=  CLK + 1.518 + tOH

(at the current S = 20 ns this is the tolerated 5.982 to 7.260 ns round trip
read the other way). The 143 MHz stage A fit predicts and measures the same
constants: its read tolerates 7.482 (hold) and 5.760 ns (setup) at S = 18.5
ns, a window 1.722 ns negative (`stage-b/w143-groups.tsv`). Each rate's S is
the window's centre plus the declared round trip's centre (0.8 ns); at 100
MHz it is snapped to the PLL's 0.417 ns phase step (22 steps, 9167 ps phase,
S = 14.167 ns). The other rates take the exact value and Quartus rounds the
phase. (Wrong: Quartus refuses an off-grid phase, so 50, 120, 133 and 143
MHz did not fit. #2542 snaps every rate; see
[2026-12-01-fes-ramtest-pll-grid](../2026-12-01-fes-ramtest-pll-grid/README.md).)
Only 50 and 100 MHz have a window: 120 to 167 MHz are diagnostics
that do not meet the datasheet window at all four corners.

`BOARD_RETURN_PS` and its derived read return are deleted. The PHY takes S
(`READ_SAMPLE_PS`). A capture phase later than `CLK_PS - HOP_PS` passes the
word through a register on the memory clock's falling edge instead of the
capture clock, so both hops stay at least `HOP_PS`; in both cases the
controller takes the word two clocks after the capture edge.

### Gates

B1. **Sims.** `make sim-fes-sdram` and `make sim-fes-ramtest` pass at every
    rate. The benches' board model places the word one clock wide, centred on
    the rule's S, so they check the capture edge and read depth, not the
    window. At 100 MHz a core built one clock early (S − 10 ns) must fail the
    byte preflight with a read mismatch. A core built one clock late (S + 10
    ns) is expected to fail as well; if the bus model's held value lets it
    pass, that is reported, not tuned away.
B2. **Unit tests.** The per-rate S and PLL phases in `top.v`, `ram_pll.v`
    and both benches equal the rule.
B3. **Quartus window, 100 MHz.** `ramtest_board_timing.py` on the stage B
    check fit, with C, R and D each declared 0.1 to 0.7 ns (C + R from 0.2 to
    1.4 ns): every read, write and command group meets setup and hold at all
    four corners. This covers the Quartus fit only.
B4. **Quartus internal timing.** The check fit passes its own timing gate,
    including the new capture-to-memory-clock hops.
B5. **Same phase on both flows.** The Quartus fit and the producer's PLL
    both realise a 9167 ps capture phase (22 steps of the 300 MHz VCO).
B6. **Seal.** `make build-fes-ramtest-100` over its 8 seeds, first pass,
    with the pad check from stage A. All 8 missing is a fail and is
    reported.
B7. **Kits A and B.** The sealed package passes the byte preflight, the
    full scan with zero errors and HPS DDR ports 0-2.
B8. **Replay of the new seal** (reported, not a gate). `replay_sealed.py`'s
    method with the fork's pad profile on DQ as well as `SDRAM_CLK`, for the
    nextpnr view of the same window.

### Design iterations

1. **Falling-edge register straight from the pad.** B1 passed (all rates;
   both negative controls fail with read mismatches). The Quartus fit
   realised the 9.167 ns phase (330°) but failed B4: memory setup −1.763 ns,
   on the pad-capture to falling-edge hop (5.833 ns relationship), three DQ
   bits under zero (`stage-b/design1-worst-setup.rpt`). The phase stays.
2. **A full capture clock out of the pad, then the falling edge.** The pad
   register feeds a fabric register on the capture clock, and the falling-edge
   register takes it from there; the controller takes the word three clocks
   after the capture edge, the read latency the tester had before this slice.
   The gates above are unchanged.

### Results before the seal (design 2)

| Gate | Result |
| --- | --- |
| B1. Sims | **pass**: `sim-fes-sdram` 67 cases; `sim-fes-ramtest` at all six rates; a core built to sample a clock early (4.167 ns) or late (24.167 ns) fails the byte preflight in both benches (`step=3 expected=3c5a got=3cc7` and `step=1 expected=a55a got=90da` in the byte bench). |
| B2. Unit tests | **pass**: `test_fes_sdram_de10` recomputes every rate's sample time and PLL phase and finds only 50 and 100 MHz with a window. |
| B3. Quartus window, 100 MHz | **pass**: C, R and D each 0.1 to 0.7 ns; every group meets setup and hold at all four corners (`stage-b/window.json`). Worst read setup +0.027 ns (slow 100C, DQ12), worst read hold +0.051 ns (fast −40C, DQ2). The one-clock-early binding is also excluded at every corner now. Quartus fit only. |
| B4. Quartus internal timing | **pass**: worst memory setup +0.983 ns, hold +0.100 ns; pixel passes. |
| B5. Same phase | Quartus: 9.167 ns, 330° (`top.sta.rpt` clock table). The producer's PLL parameters ask for 9167 ps; its realised phase is read from the seal. |

Tolerated round trip C + R at each corner, zero declared flight: slow 100C
−1.799 to 1.427, slow −40C −1.545 to 1.858, fast 100C −0.276 to 3.938, fast
−40C 0.149 to 4.346 ns; together 0.149 to 1.427 ns, as the rule predicted.

### Seal, kits and the nextpnr replay

#### Moved off the shared pin file

The first seal of this slice, `4696b58a` (seed 6, memory 100.84 MHz; it
passed Kits A and B on 30 November), put the DQ and DQM assignments in
`cores/fes-ramtest/constraints.qsf`. CI on #2533 then failed PC/XT's
`test_package_packs_all_cas3_capture_inputs` (17 `FAST_INPUT_REGISTER`
lines on `SDRAM_DQ`, not 16). PC/XT's Quartus package profile and its
advisory nextpnr build read that file too, and it is in `fes.pcxt-dos`'s
source closure, so the change would have moved a kit-accepted PC/XT
identity and its fit.

`constraints.qsf` is back to main's bytes. The tester's assignments are in
`cores/fes-ramtest/sdram-pads.qsf`, which overrides the shared file's
`FAST_OUTPUT_REGISTER OFF` on DQML/DQMH. The producer writes the two as
one QSF to `build/fes-ramtest-100/constraints.qsf` (registered in
`config/core-recipes.toml`, as other cores register a generated
`socket.qsf`), and the Quartus check build appends the overlay after the
pin file.

- A pack-only nextpnr run of the `4696b58a` synthesis with main's pin file
  plus the overlay gives packed JSON byte-identical to the run with the
  slice's earlier QSF, and the pad check accepts it (38 pads). Main's pin
  file alone is refused (`SDRAM_DQML is not driven directly by a
  MISTRAL_SDROUT PAD`).
- PC/XT's `quartus_qsf_sha256` (`88bd15a4…`), source roots and 201-file
  source-input closure are identical on `origin/main` and on this branch.
  No other producer in `scripts/source_closures.json` has a changed file in
  its closure.

The tester's inputs moved, so `4696b58a` is superseded: its seal log,
summary, replay and kit frames stay here under `superseded-4696b58a-*` and
`kit*-4696b58a-pass.png`. Every gate from A1 on was rerun on the new builds.

#### Results on the new builds

| Gate | Result |
| --- | --- |
| A1. nextpnr packing | **pass**: the seal's pad evidence, 38 pads (22 `MISTRAL_SDROUT`, 16 `MISTRAL_SDRIO` with `IOREG_IN`, `IOREG_OUT`, `IOREG_OE`) (`seal-build-summary.json`). |
| A2. Quartus packing | **pass**: the refit (`top.rbf` `258e499f…`) Bidir Pins table has input, output and output-enable registers on all 16 DQ pins; DQML and DQMH have output registers. |
| B3. Quartus window, C/R/D each 0.1 to 0.7 ns | **pass**: every group meets setup and hold at all four corners (`stage-b/window-overlay.json`, run with the script's defaults). Read setup +0.027 ns (slow 100C), read hold +0.051 ns (fast −40C), unchanged from the earlier fit. |
| B4. Quartus internal timing | **pass**: worst memory setup +1.177 ns, hold +0.119 ns; pixel passes. |
| B5. Same phase | **pass**: Quartus 9.167 ns, 330°; the seal's `ram_clock.pll` `phase_shift1` is `9167 ps`. |
| B6. Seal | **pass**: `make build-fes-ramtest-100` at `a17a10744`, first pass, seed 2 sealed: memory **103.33**, pixel **79.10**, capture **200.92** MHz. BUILD_ID `fdb5dd851b47bec6b88668aae1fc1306`, package `4087a26fa49231673145e6838ba0e68226785dee266fd9b5f1d6cbd1fa6593f2`, `core.rbf` `4c9fae03…` (`seal.log`). |
| B7. Kits A and B | **pass** on both: byte preflight 0x80/0x80 cases and 0x200/0x200 reads, full scan of six patterns through `03ffffff` with `ERR 00000000`, HPS DDR ports 0-2 PASS, SDRAM latency 12 clocks first word and 222 for the line's last ([Kit A](kitA-4087a26f-pass.png), [Kit B](kitB-4087a26f-pass.png)). Both restored: same boot, baseline image 179affbb with bundles b21b5e1f (A) and 81dbb68f (B) verified unchanged, idle, lease free. Receipts: `~/fes-hil/fes-sdram-s2-hil/ramtest-kit{A,B}-20261201T092403Z/`. |

The first seal attempt at `f5e99c821` stopped before routing: the recipe
registry refused the generated QSF as an unrecorded input. Registering it
was the fix; no seed ran.

**B8. nextpnr replay of the seal (reported).** `replay_pad_seal.py`, the
`replay_sealed.py` method with the fork's registered-pad profile on all 16
DQ pads as well as `SDRAM_CLK`, so each read is timed at the pad with its
buffer. Byte-identical in every run; the baseline reproduces the seal's
Fmax (`replay/receipt.json`). The read figures are the same as on the
superseded seal.

| View | Read setup | Read hold | Round trip tolerated |
| --- | ---: | ---: | --- |
| Under the model (clock early bound zero) | +0.691 | −1.596 | none |
| Clock early bound = late bound (outside the model) | +0.691 | +3.950 | −3.950 to 0.691 |

The forwarded clock reaches its pad 1.244 to 6.790 ns after the falling edge
here, with the profile's declared 30 pF load; on the earlier Quartus check fit, with no
board load, the slow 100C arrival is 5.469 ns. That 1.3 ns is in the clock's
path to the chip, so the nextpnr view puts the read's setup limit about
0.74 ns tighter than Quartus (0.691 against 1.427 ns of round trip at the
slow corner). The addon's real clock load is not known, so neither view is
the board. With the declared 0.2 to 1.4 ns round trip, the Quartus view
closes at every corner and the nextpnr view, with its 30 pF clock load,
closes only up to 0.69 ns.
