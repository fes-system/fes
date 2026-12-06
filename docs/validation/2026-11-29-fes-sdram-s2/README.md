# fes_sdram slice S2: the DE10 RAM tester on the shared controller, 29 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451), slice S2. Base
`b2ba29ab6`; RTL at `b08bdc123`, Quartus sweep at `53a39cadc`.

**Status: ready for review.** On the pipelined controller (#2503) and the
timing playbook's recipe (weight 300, critexp 5), the registered producer
sealed package `704cad05…` at 100 MHz, and it passes the full scan on Kits A
and B. That run, the read-capture fix it needed and the kit evidence are in
[the playbook record](../2026-11-30-fes-ramtest-timing-playbook/README.md).
The runs below are the earlier ones, on the controller before #2503.

## What changed

- **Controller.** `fes.ramtest` moved its SDRAM channel from
  `sdram_addon_port` to `fes_sdram`, through the new DE10 PHY
  `cores/fes-common/rtl/sdram/fes_sdram_de10.v`. The PHY has:
  - DDR clock forwarding from the falling edge;
  - pad output registers;
  - a pad input register on a half-period-shifted capture clock, plus one
    fabric register on that clock.
- **Rates.** Each build has one rate (`RAM_MHZ`: 50, 100, 120, 133, 143 or
  167). Deano approved deleting, on 29 November 2026:
  - the 130 MHz paths;
  - the run-time clock switch;
  - the non-OSS DDR input path;
  - the CAS-3 capture diagnostic.
- **Row policy.** The tester runs the controller close-page (`OPEN_ROW=0`).
  See "Open-row" below.

## Simulation

`make -C sources/misteross sim-fes-ramtest` passes, and so does
`make -C sources/misteross sim-fes-sdram` (65 cases). The RAM tester bench
now uses the shared timing-checking chip model, which fails a run on any
datasheet interval, refresh or command violation. It covers:

- the byte preflight at all six rates;
- the integrated core at 100 MHz (CAS 2) and 143 MHz (CAS 3);
- five physical-mask faults;
- two PHY-depth controls, which must fail.

The bench's clocks are ideal. Its read data comes back through a board
model (`sdram_board_return.v`): the chip's word is delayed by the board read
return to the nearest half clock, and an undriven bus holds the last word
written. A core built for the wrong round trip fails as Kit A did (two
controls per bench: 0.75 ns and 20.75 ns).

## Area

The ceilings are from the S1 record. The locked Yosys `d273c1cb` (both cached
builds give the same counts) measures the committed controller inside every
ceiling. Comment-only edits (the in-file lint waivers) moved the counts by up
to 15 LUTs, from Yosys's netlist path dependence.

| Configuration | LUTs | FFs | Ceiling (LUTs / FFs) |
| --- | ---: | ---: | ---: |
| DE10, two chips, open-row, BL1 | 693 | 383 | 716 / 398 |
| DE10, two chips, open-row, BL4 | 801 | 637 | 837 / 665 |
| DE10, two chips, close-page, BL1 | 552 | 279 | 570 / 289 |
| DE25, two chips, open-row, BL1 | 645 | 375 | 687 / 390 |
| One chip, close-page, BL1 | 385 | 241 | 398 / 249 |

## Internal timing

[`runs.jsonl`](runs.jsonl) has every run. Every timing check is unchanged:
`boards/de10nano/clocks.sdc`, the producer's seeds, weight, critexp and
timeout, and the Quartus gate (non-negative setup and hold at all four
corners).

### Open-row

At 100 MHz on Quartus 17.0.2, the tester with the open-row policy failed
setup by 2.04 ns (Fmax 84 MHz). The path is `fes_sdram`'s one-clock row
lookup: the queue head's bank selects its stored row, which is compared and
the table updated, about 12 ns. Close-page passes every corner. Deano chose
close-page for S2 and a separate PR to pipeline the row compare.

### Read capture

A single pad-to-controller capture missed the half-clock transfer by
1.9 ns, so the PHY uses two capture-clock registers. The read depth and
capture phase are now derived from the board read return
(`BOARD_RETURN_PS`, the part's tAC and tOH); see the playbook record.

### Quartus Lite 17.0.2, close-page (tree `53a39cadc`)

For comparison, main's tester (`b2ba29ab6`, the old controller) at 100 MHz
on the same Quartus: memory-clock Fmax 111.77 MHz, worst setup +1.053 ns.
The new tester reaches 117.92 MHz on Quartus. Main's own diagnostic script
then rejects its 100 MHz report ("lacks required memory endpoint clocks"),
because it requires `general[0]`, the unused 75 MHz clock; this PR's gate
replaces that check.

| Rate | Memory setup | Capture setup | Worst hold | Result |
| --- | ---: | ---: | ---: | --- |
| 50 MHz | +3.141 ns | +12.391 ns | +0.119 ns | pass |
| 100 MHz | +0.794 ns | +1.974 ns | +0.125 ns | pass |
| 120 MHz | +0.683 ns | +0.803 ns | +0.124 ns | pass |
| 133 MHz | +0.150 ns | −0.118 ns | +0.109 ns | fail |
| 143 MHz | −0.677 ns | −0.921 ns | +0.092 ns | fail |
| 167 MHz | −1.276 ns | −1.335 ns | +0.092 ns | fail |

At 100 MHz the controller does not set the speed: the worst 300 memory-clock
paths are mostly the existing latency statistics (208), with 58 in
`fes_sdram`. Above 120 MHz the capture clock's hop from the pad register to
the fabric register (up to 7.3 ns for some bits) fails first.

### nextpnr at 100 MHz, the producer (memory clock Fmax, MHz)

`make build-fes-ramtest-100` at `94f793f42`, with its own stamped `BUILD_ID`,
the locked toolchain and the production recipe:

| Seed | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Memory clock | 91.47 | 94.35 | 89.03 | 85.64 | 89.07 | 88.67 | 86.49 | 59.04 |

Every seed fails, so the seal fails and no package exists.

### nextpnr at 100 MHz on a zero-ID netlist (memory clock Fmax, MHz)

These routes used a frozen `synth.json` with `BUILD_ID` all zeros (the sweep
harness default), not the producer's stamped identity. On main's controller,
four identities with nothing functional changed gave best-seed memory clocks
of 100.02 to 102.38 MHz, a 2.36 MHz spread
([#1926](https://github.com/DeanoC/fes/issues/1926)). These routes are
therefore a proxy for the seal, not the seal.

| Seed | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Locked `bec82e36`, producer search | 92.55 | 94.46 | 91.79 | 95.63 | 97.73 | 89.37 | 90.38 | 66.82 |
| `91b12cde` (nextpnr main), direct | 95.42 | 90.65 | 92.56 | 97.29 | 98.57 | 88.10 | 93.96 | 97.52 |
| Locked, with the queue-advance experiment | 91.31 | 90.14 | 75.88 | 78.49 | 97.12 | 94.71 | 88.63 | 98.28 |

Every seed fails 100 MHz; the pixel clock passes on all of them. Seeds on
one netlist span 66.8 to 98.6 MHz, so eight seeds cannot resolve a change of
a few percent. No control of main's RTL on the same tools and identity has
been run yet, so these rows do not measure what the new controller costs.

- **Where the paths are.** On the locked nextpnr the worst path moves
  between `fes_sdram` (refresh accounting and the queue head), the HPS DDR
  channels and the f2sdram command port. On nextpnr main all eight run
  through `fes_sdram`. The paths are mostly routing (63–75%).
- **nextpnr main.** It cannot run through the producer: `pnr_recipe.py` has
  no classified CLI schema for its option set. Those runs are experiments,
  not evidence.
- **Queue-advance experiment.** It moved the queue's advance one clock after
  the column command ([patch](queue-advance-variant.patch)). It did not close
  timing and was reverted. Given the seed spread, the result says nothing
  either way about whether it helps.

## Not established

- **The external IO window.** The nextpnr fork's SDRAM model does not cover
  the PHY's fabric DQ registers (the packer cannot place them in a
  bidirectional pad), and no SDC input or output delays constrain it. The
  board read return is bounded only by kit results (7.5 to 14 ns).
- **Rates other than 100 MHz on kits.** Only 50 MHz (Quartus) and 100 MHz
  have run on a kit.
