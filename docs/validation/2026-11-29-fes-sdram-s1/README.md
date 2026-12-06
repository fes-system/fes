# fes_sdram slice S1: simulation and area, 29 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451), slice S1. Base
`539b2fd6d`. The shared controller is
[`sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v`](../../../sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v).

## No consumer yet

No core instantiates the controller, so no `BUILD_ID`, seal or kit artifact
changes, and HIL is N/A. Two tests in `tests/test_affected.py` check this
mechanically:

- No entry in `source_closures.json` covers the new files.
- No tracked build file under `sources/misteross` names `fes_sdram` or its
  directory.

The DE25 and Quartus producers bind their literal roots plus the files their
board builders name, so a consumer would have to name the controller.

## What this record establishes

**Established:** the controller's command sequences meet the datasheet
intervals of the part tables, at every listed rate. This is checked in digital
simulation, against a cycle-level model that flags any violation. The checker
and fault cases show what the model and the scoreboard catch.

**Not established:**

- FPGA timing closure at any rate;
- the external IO window (clock forwarding, flight time, capture phase);
- area after place and route;
- behaviour on a kit.

Slices S2 (DE10, nextpnr and Quartus Lite) and S3 (DE25, Quartus Pro) owe
those three kinds of evidence per rate.

## Datasheets

[`parts.toml`](../../../sources/misteross/cores/fes-common/rtl/sdram/parts.toml)
cites each document by SHA-256 and table, and these hashes were checked:

| Document | SHA-256 | Source |
| --- | --- | --- |
| ISSI IS42/45VM16320G Rev. 0A | `ca58df0e…cbddf1` | Terasic DE25-Nano rev. B v1.0.0 package (the locked copy) |
| Etron EM63B165TS Rev. 2.4 | `1a913962…dbc7d2` | Manufacturer URL; matches the [PC/XT SDRAM envelope](../2026-11-18-pcxt-sdram-envelope/devices.json) |
| Alliance AS4C32M16SB Rev. 1.4 | `2cdfcb4b…6954f6` | Manufacturer URL; matches the same envelope record |

The `de10-addon` composite covers only the Etron and Alliance -6/-7 grades.
The PC/XT envelope also lists Winbond W9825G6KH, whose CL3 minimum period is
7.5 ns. A board fitted with that part needs a table of its own, and 142.9 MHz
is not a rate for it.

## Simulation

Command: `make -C sources/misteross sim-fes-sdram`. All 61 cases passed on the
committed sources with Verilator 5.032 (system) and 5.054 (toolchain cache).
The two runs agree on every case's result, MB/s, refresh and request counts.
[`summary-full.json`](summary-full.json) records every case, its parameters
and its results. The smoke tier (`sim-fes-sdram-smoke`, 14 cases) is the CI
pull-request target.

The MB/s figures are interface throughput in simulation, over 4096-request
streams. BL1 is one halfword per request; BL4 is four. The fastest listed rate
per part is CL3. The open-row policy uses the `{row, bank, column}` map;
close-page uses `{row, column, bank}`. The DE10 rows model the addon's DQM
pins wired to A11/A12.

| Board, part table | Rate | Open-row BL1 seq. read | Open-row BL1 random read | Open-row BL4 random read | Close-page BL4 seq. read | Close-page BL4 random read |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| DE10 addon (`de10-addon`: Etron/Alliance -6/-7) | 50 MHz CL2 | 97.3 | 19.8 | 49.8 | 56.4 | 55.2 |
|  | 100 MHz CL2 | 195.7 | 25.2 | 80.0 | 98.4 | 95.6 |
|  | 133.3 MHz CL3 | 261.0 | 29.8 | 105.9 | 116.9 | 115.5 |
|  | 142.9 MHz CL3 | 279.6 | 31.8 | 113.4 | 125.5 | 123.9 |
| DE10 addon (`etron-em63b165ts-6` only) | 166.7 MHz CL3 | 327.3 | 33.7 | 132.3 | 146.6 | 144.5 |
| DE25 board (`de25-board`: all ISSI grades) | 50 MHz CL2 | 97.6 | 20.3 | 52.3 | 98.0 | 78.5 |
|  | 100 MHz CL2 | 195.0 | 25.4 | 82.7 | 195.8 | 147.1 |
|  | 133.3 MHz CL3 | 261.1 | 30.2 | 108.8 | 261.5 | 196.3 |
| DE25 board (`issi-is42vm16320g-6` only) | 166.7 MHz CL3 | 327.0 | 33.9 | 135.3 | 327.1 | 245.4 |
| DE25 board (`issi-is42vm16320g-5` only) | 125 MHz CL2 | 245.1 | 28.4 | 102.5 | 245.2 | 184.0 |
|  | 200 MHz CL3 | 390.9 | 31.5 | 126.0 | 261.9 | 224.9 |

### Reading the table

- **Open-row streams.** Sequential reads reach 97.3–98.4% of the bus peak (two
  bytes per clock) on both boards.
- **Random reads.** These mostly miss rows, so each pays a precharge and an
  activate.
- **Close-page on the DE10 addon.** Close-page is slower here than on the
  DE25: while read data or later write beats are on the bus, A11/A12 carry
  DQM, so no ACT can overlap them. This costs nothing on open-row streams.
- **Close-page BL1** (in the summary) is bound by the in-order queue head.

Every pass case refreshed within the 64 ms / 8192 average, with at most 8
owed. That includes a 12-interval idle stretch and saturated traffic.

### Checker and fault cases

Each of these failed in the expected way:

| Case | Change | Caught as |
| --- | --- | --- |
| `checker-trcd`, `-trp`, `-tras`, `-trfc`, `-twr` | Controller given 1 ns for that interval | Timing violations |
| `checker-refi` | Controller refresh interval 40 µs | Refresh-rate violation |
| `checker-broadcast` | Broadcast refresh on the encoded chip-select pin | Chip 1 commands missing (violations) |
| `checker-shared-dqm` | DE10 at 142.9 MHz CL3, BL4, with `DQM_ON_ADDR=0` | 4388 data mismatches |
| `checker-phy-depth` | Controller told one PHY stage too few | Data mismatches |
| `fault-1` to `fault-5` | Chip 1: stuck bit 7, ignored top row bit, ignored DQM, ignored top column bit, lost bank-3 writes | Data mismatches |

## Bugs found during development

1. **Shared DQM on the MiSTer addon.** The chip's DQML/DQMH are A11/A12. An
   overlapping ACT with row bits 11 or 12 set masked read data two clocks
   later, or wrote over a later write beat's mask. The first bench gave the
   model separate DQM pins and could not see this; review caught it.
   `DQM_ON_ADDR=1` now drives the masks on A11/A12 and holds ACT off in those
   windows. The bench wires the chip's DQM to A11/A12, the model applies read
   DQM with its two-clock latency, and `checker-shared-dqm` keeps the case.
2. **Back-to-back reads across chips.** One chip's output-release cycle
   overlapped the other's first beat. The controller now adds one clock when a
   read changes chip.
3. **Rate rounding.** The bench names rates by period, because 166.667 MHz
   rounds to 5999 ps, below the 6 ns minimum.
4. **Model too strict on write auto-precharge.** The model's start time used
   unrounded tWR. The datasheets state the chip uses tWR rounded up to whole
   clocks, so the model now does the same. `checker-twr` still fails a short
   tWR.
5. **`busy` fell before the last write beat landed.** Codex review found that
   `busy` dropped on the edge that registered the final write beat. That was
   before the chip sampled it, and earlier still when a PHY adds output
   stages. A client draining on `busy` could therefore cut off an accepted
   write. `busy` now holds for `PHY_READ_EXTRA + 1` clocks after the last
   beat. Every bench case now also fails on write data at the chip pins while
   `busy` is low; with the old `busy`, the smoke tier fails that check.

## Area

[`area.json`](area.json) records Cyclone V cells from `synth_intel_alm`. The
module was mapped alone, out of context, with Yosys `e240a4653` from the
toolchain cache, not the locked `d273c1cb`. These are mapped cells before
placement, not a fit.

| Configuration | LUTs | FFs | Ceiling (LUTs / FFs) |
| --- | ---: | ---: | ---: |
| DE10, two chips, open-row, BL1, 142.9 MHz | 692 | 383 | 716 / 398 |
| DE10, two chips, open-row, BL4 | 813 | 637 | 837 / 665 |
| DE10, two chips, close-page, BL1 | 537 | 279 | 570 / 289 |
| DE25, two chips, open-row, BL1, 133.3 MHz | 657 | 375 | 687 / 390 |
| One chip, close-page, BL1, 100 MHz | 384 | 241 | 398 / 249 |
| Existing `sdram_addon_port` (byte masks), for comparison | 183 | 150 | — |

**This misses the plan's "small" goal, and Deano accepted it on 29 November
2026 (plan decision D5).** Like for like (one chip, close-page, BL1) the
controller is about 2.1 times the size of `sdram_addon_port`. With open-row
and two chips it is 3.8 times the size. The extra area buys:

- the open-row tables (one row register per bank per chip);
- the two-entry queue that allows one request per clock;
- per-bank activate timing;
- refresh postponement;
- parameterised timing.

A first version was larger still (874 LUTs, 431 FFs for the first row). It had
per-bank tRCD and precharge counters, which were replaced with conservative
shared ones.

The ceilings above are the first committed measurement (before the `busy`
fix) plus 5%, rounded up, and they stay fixed. The counts above are from the
current sources and sit inside them. They are committed here, before any
consumer fit. They are one-sided: growth above a
ceiling fails, shrinkage passes. CI installs Ubuntu's Yosys rather than the
fork, so these counts cannot gate CI as measured. S2 enforces the ceilings
with the producer's authenticated Yosys on the same parameters.
