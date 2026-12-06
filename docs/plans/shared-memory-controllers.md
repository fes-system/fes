# Shared memory controllers and RAM testers

**Status:** proposed 29 November 2026 against `10e790ca8`; tracker [#2451](https://github.com/DeanoC/fes/issues/2451). Deano's decisions
of 29 November 2026 are recorded in [Decisions](#decisions). This is a plan,
not a record of shipped behaviour; each slice below lands as its own PR with
its own evidence.

## The short version

FES has one SDRAM controller per board, each written for one client, and no
reusable front-end for the DE25's FPGA LPDDR4. The two RAM testers grew apart:
the DE10 tester shows per-pattern results, live addresses, mismatch receipts,
a byte-lane preflight, a rate table and bandwidth, while the managed DE25
tester shows four lines of status for one bank.

The plan is:

1. **One small, fast SDRAM controller** in `fes-common`, vendor neutral, with
   timing derived from the clock rate and the part's datasheet. Each board
   supplies a thin PHY wrapper (clock forwarding, IO registers, capture) in its
   shell, as [Contract 2](forward-plan.md#contract-2-the-core-port-and-the-board-shell)
   of the forward plan requires.
2. **One thin LPDDR4 front-end** over the DE25 bank B hard EMIF AXI4 port:
   simple client ports, width adaptation, clock crossing and drain. The hard
   memory controller stays Intel's.
3. **One tester engine and one tester display**, shared by both boards, so
   the DE25 tester reaches parity with the DE10 tester and tests every bank it
   may own.
4. **A speed sweep per board and backend** that characterises each controller
   up to the highest rate that passes unmodified timing and kit checks. Only
   proven rates become selectable defaults.

Existing consumers keep their current controllers until they migrate, one core
per PR, each with its own reseal and HIL. Old controllers are deleted once
their last consumer moves.

## Where things stand

| Piece | Today | Users | Notes |
| --- | --- | --- | --- |
| DE10 addon SDRAM | `cores/fes-ramtest/rtl/sdram_addon_port.v`: BL1, auto-precharge, CAS 2/3, optional byte masks on A11/A12, optional IO output registers | DE10 `fes.ramtest`, `fes.pcxt-dos`, `fes.atari-st`; DE25 Atari ST and PC/XT through derived `sdram_addon_port_de25.v` copies (PC/XT also takes `sdram_cas3_capture.v`) | Lives in one core's tree but is shared. Memory clock passes 100 MHz by 0.02 MHz on nextpnr ([#1926](https://github.com/DeanoC/fes/issues/1926), [#529](https://github.com/DeanoC/fes/issues/529)). 100 MHz is the target; the remaining 130 MHz surface is [#1880](https://github.com/DeanoC/fes/issues/1880). |
| DE25 board SDRAM | `boards/de25nano/ramtest/sdram.v` (`fes_de25_sdram`): fixed 50 MHz, `~clk` forwarding, falling-edge capture, BL1, explicit precharge, Avalon-MM | Managed and standalone DE25 RAM testers; DE25 Spectrum and C64 tops, whose `fes_media_sdram` is a client of its port | 2 × 64 MiB chip selects, 16-bit. The slow path contributes to [#2437](https://github.com/DeanoC/fes/issues/2437) (ST ROM reads; [PR #2444](https://github.com/DeanoC/fes/pull/2444) fixes the launch slot, not the controller). |
| DE25 FPGA LPDDR4 B | Terasic RTL example's hard EMIF, `s0_axi4` user port driven from a 100 MHz fabric clock | Standalone JTAG diagnostic only | Memory 1066.667 MHz, PHY refclk 166.667 MHz, vendor parameters preserved ([diagnostic](../../sources/misteross/boards/de25nano/ramtest/README.md)). |
| DE25 HPS LPDDR4 A | Shared with Linux | None as a tester | No tester master. The [integration boundary](../design/de25-ramtest.md) forbids a destructive HPS scan without a kernel grant; that does not change here. |
| DE10 tester | `cores/fes-ramtest`: SDRAM + 3 HPS DDR ports, pattern table, receipts, byte lane, MB/s, latency | Catalog package | Quartus Lite and nextpnr builds. |
| DE25 tester | Standalone 3-bank JTAG diagnostic; managed `fes.ramtest` tests board SDRAM only, 4-line status | Dev producer | DE25 RAM tester core for HIL is [#2250](https://github.com/DeanoC/fes/issues/2250). |

Backends: DE10 builds on nextpnr (registered producer, HIP or CUDA through
`gpu-run`) and on Quartus Lite (comparison oracle and the ZX81 family's
producer). DE25 builds on Quartus Pro 26.3 only; nextpnr and Yosys are not DE25
production gates ([DE25 kit HIL](../de25-kit-hil.md)).

## Design

### SDRAM controller: `fes_sdram`

A vendor-neutral FSM in `sources/misteross/cores/fes-common/rtl/sdram/`. It
contains no `cyclonev_*`, `MISTRAL_*`, `altddio` or Agilex atoms.

- **Timing from parameters.** `CLK_KHZ`, CAS latency and the part's ns figures
  (tRCD, tRP, tRAS, tRC, tRFC, tRRD, tWR, tMRD, refresh period and count)
  become cycle counts by rounding up at elaboration. A rate change is a
  parameter change, not an edit. Each board's part table cites its locked
  datasheet: ISSI `42-45VM16320G` for DE25, and the addon chip(s) for DE10.
- **Geometry from parameters.** Row, column, bank and chip-select widths, so
  the DE10 addon (one or two chips) and the DE25's two chip selects use one
  source.
- **Fast paths.** It has an open-row policy that keeps one row open per bank
  per chip select. A row hit issues only the column command. Commands to other
  banks overlap the active row's latency. The policy is a parameter;
  auto-precharge stays available for clients that want fixed latency. Bursts of
  1, 2, 4 or 8 words are in a parameter too. Refresh is scheduled into idle
  cycles before it becomes urgent, and it postpones open-row hits only when the
  deadline forces it.
- **Small.** One client port by default. An optional N-port arbiter
  (fixed priority or round robin) is a separate module, so a single-client core
  does not pay for it. Slice 1 records the cell counts per configuration and
  commits ceilings before any consumer fit. They are a one-sided area band:
  growth fails, shrinkage passes. CI's Yosys is Ubuntu's, not the locked fork,
  so S2 enforces the ceilings with the producer's authenticated Yosys.
- **Client port.** Request valid/ready with address, write, byte enables and
  data; in-order read data valid. An Avalon-MM adapter is a separate wrapper
  for Platform Designer users. Optional deterministic-latency mode for cycle-
  exact machines (fixed request-to-data latency, no open-row reordering).
- **Stop and drain.** Accepted commands always complete; a stop input refuses
  new requests. A `busy` output says traffic is in flight, so the existing hold
  and drain guards keep working.

Each board wraps the FSM in a PHY module in its own shell or primitives
library:

- **DE10 (`boards/de10nano/` shell or the Cyclone V primitives library).** DDR
  output clock forwarding, packed command/address IO registers, DQ capture in
  the input cells on a phase-shifted clock, and the addon's DQML/DQMH sharing
  with A11/A12. These carry over what `sdram_addon_port` and
  `sdram_cas3_capture` already do, so the analysis behind them is reused.
- **DE25 (`boards/de25nano/` shell).** Separate DQM pins, two chip selects, an
  IOPLL-forwarded clock with a characterised phase, and registered capture. The
  fixed `~clk`/negedge scheme stays at 50 MHz only.

### LPDDR4 B front-end: `fes_emif_port`

The EMIF's hard controller stays in place. `fes_emif_port` is the small RTL
that cores and the tester use instead of raw AXI4. It lives in the DE25 board
tree because only that board has an EMIF.

- One AXI4 master to `s0_axi4` (256-bit) at the EMIF user clock. Single ID, in
  order, no reordering logic.
- One to N client ports, each 16, 32, 64, 128 or 256 bits wide. Each port has
  its own burst length and optional clock crossing, so a core can run in its
  own clock domain.
- Write-response accounting and the same stop/drain contract as `fes_sdram`.
  Calibration and controller ready gate admission.
- The EMIF user clock is a sweep parameter, from today's 100 MHz up to the
  EMIF's maximum for the retained memory and PHY configuration. The memory and
  PHY parameters do not change in this plan.

### Shared tester

The DE10 `mem_channel`/`ram_display` and the DE25 `scan`/`status_video` merge
into one engine and one display, each with its own testbench:

- **Engine.** Parameterised width, patterns (zero, ones, checker, walking bit,
  address, inverted address, byte-enable merge), the bounded byte-lane
  preflight, response checking, first/last mismatch receipts, accumulated bad
  bits, MB/s and latency statistics. Every memory goes through the same
  client-port contract, so the tester also exercises the shared controllers.
- **Display.** One row per bank, each showing pattern, live address,
  expect/got, error count and status. A per-rate table records each bank's
  pattern counts at each rate it finished. Large fixed capture markers stay, so
  HIL can still read the result from HDMI.
- **Rates at run time.** Each build carries a discrete list of rates per bank.
  DE10 selects them with the existing PLL output select. DE25 uses IOPLL
  outputs or dynamic reconfiguration, whichever slice 3 shows closes timing.
  The tester steps through the list as the DE10 one does today.
- **DE25 parity.** SDRAM and FPGA LPDDR4 B both show the full display. HPS
  LPDDR4 A stays `NOT TESTED` until a kernel grant exists. The managed tester
  becomes the sealed, HIL-readable DE25 RAM tester core that #2250 asks for.
  #2250 stays open for bank A, which this plan does not test.

### Tests

- A timing-checking SDRAM model that asserts every datasheet interval (tRCD,
  tRP, tRAS, tRC, tRFC, tRRD, tWR, tMRD), the refresh deadline, the CAS data
  window and DQM latency. It extends `cores/fes-ramtest/sim/sdram_model.v` and
  the DE25 pin model; it does not replace them in the same slice.
- A Verilator bench that drives randomised multi-port traffic against a
  scoreboard. It covers both board geometries, every rate in each board's
  list, open-row and auto-precharge policies, and stop under load. It also
  injects faults (stuck bits, swapped masks, dropped refresh) and requires each
  one to be detected.
- An AXI4 EMIF model bench for `fes_emif_port`, plus the existing generated-
  interconnect check against a real generated project.
- All benches are registered with the normal `make sim-*` targets and CI
  simulation tiers.

## Speed sweep and evidence

The sweep characterises the controllers. It does not change a constraint to
make a rate pass. Every rate keeps three kinds of evidence, recorded
separately:

1. **Internal timing.** The production timing report at that rate, with
   unchanged SDC/QSF and no `--timing-allow-fail` on signoff. A rate that
   misses is recorded as a fail.
2. **External IO window.** The IO constraints derived from the datasheet and
   board budget (the nextpnr fork's SDRAM external timing model on DE10,
   Quartus IO timing on DE25). Passing internal timing does not imply this.
3. **Kit.** The exact artifact on the designated kit runs the tester at that
   rate and passes. A diagnostic build is not acceptance.

| Board | Memory | Backends | Rates to characterise (MHz) |
| --- | --- | --- | --- |
| DE10 | Addon SDRAM | nextpnr (HIP/CUDA), Quartus Lite | 50, 100, 120, 133, 143, 167 |
| DE25 | Board SDRAM | Quartus Pro 26.3 | 50, 100, 133, 143, 167, as far as the part's speed grade allows |
| DE25 | FPGA LPDDR4 B user clock | Quartus Pro 26.3 | 100, 150, 200, 250, then the EMIF maximum |

Rules that bind the sweep:

- Every Quartus run holds the Quartus lease. Every GPU route goes through
  `gpu-run`, at most two GPUs per owner, and stays within the
  [timing playbook](../../AGENTS.md#timing-failure-playbook-pr-misses) budget.
- Runs are recorded in `docs/validation/<date>-memory-sweep/runs.jsonl` with
  the playbook's fields, plus a summary table per board, backend and rate.
- A rate becomes a selectable default only with all three kinds of evidence.
  The DE10 production target stays 100 MHz until then (#1880).
- Kit runs claim the kit in its Powerboat status file, install and restore
  bundles as CLAUDE.md requires, and use Kit A or B for DE10 and Kit D25 only
  for DE25.

## Slices

Each slice is one PR. A slice may not start until the slices it names are
merged.

| Slice | Scope | Depends on | Build/seal/HIL cost |
| --- | --- | --- | --- |
| S0 | This plan and the tracker issue | — | Docs only; HIL N/A |
| S1 | `fes_sdram` FSM, timing-checking model, Verilator bench, part tables for both boards. No consumer. | S0 | None if no core's source closure picks up the new files; S1 shows this with each core's closure or netlist comparison |
| S2 | DE10 PHY wrapper; `fes.ramtest` moves its SDRAM channel to `fes_sdram`; DE10 sweep on nextpnr and Quartus Lite | S1 | `fes.ramtest` reseal and Kit A/B HIL. Deletes the 130 MHz branches that #1880 item 1 covers, if Deano confirms |
| S3 | DE25 PHY wrapper, plus a drop-in wrapper with `fes_de25_sdram`'s Avalon port built on `fes_sdram`; managed DE25 tester moves to it; DE25 SDRAM sweep on Quartus Pro | S1 | DE25 tester build, Kit D25 HIL |
| S4 | `fes_emif_port` and its bench; standalone diagnostic moves bank B traffic onto it, and its board-SDRAM endpoint (`sdram_endpoint.v`) onto the S3 wrapper; LPDDR4 B user-clock sweep | S0, S3 | Standalone diagnostic build; Kit D25 run |
| S5 | Shared tester engine and display; DE25 managed tester tests SDRAM and LPDDR4 B with the full display; DE10 tester takes the shared display; the standalone DE25 diagnostic (`boards/de25nano/ramtest/build.py`, which instantiates `scan.v` through both endpoint types) moves to the shared engine in the same slice, so no legacy `scan` remains | S2, S3, S4 | Both managed testers rebuilt and resealed; standalone diagnostic Quartus Pro build, `make sim-interconnect` against the generated FPGA-B interconnect, and a Kit D25 run; HIL on both boards. Advances #2250, which stays open: HPS LPDDR4 A remains `NOT TESTED` until a kernel grant and tester master exist (the [integration boundary](../design/de25-ramtest.md)) |
| S6… | One PR per core whose source closure compiles an old controller: DE25 Spectrum and DE25 C64 (top swaps `fes_de25_sdram` for the S3 wrapper); DE25 Atari ST and DE25 PC/XT (drop the derived `sdram_addon_port_de25.v`, and for PC/XT `sdram_cas3_capture.v`, for `fes_sdram` with the S3 PHY); DE10 `fes.pcxt-dos` and DE10 `fes.atari-st` (S2 PHY) | S2 (DE10) or S3 (DE25) | Each core's reseal and HIL. The shared `fes_media_sdram` and `fes_st_rom_sdram` adapters are clients and do not change; if one must, that change is a shared-RTL PR covering every consumer under the D12 rules |
| Last | Delete `sdram_addon_port`, `sdram_cas3_capture` and `fes_de25_sdram` with their benches, once no tracked build or derivation names them | S2, S3, S4 and all S6 | Closure-only for any core still listing them, else none |

## Open questions

1. **DE25 SDRAM speed grade.** The locked ISSI datasheet covers several grades.
   S3 reads the marking on Kit D25's chips or the board BOM before choosing the
   top rate.
2. **DE10 addon variants.** The DE10 tester supports the 128 MiB dual-chip
   XSDS addon. S2 records which addons the kits carry, and the part table
   covers only those.
3. **LPDDR4 B in the managed shell.** The managed computer shell does not
   instantiate bank B's EMIF today. S4 or S5 must add it to the DE25 shell
   without changing the HPS bank A, display allocation or reset contract. If
   that turns out to need an image or boot-config change, it needs Deano's OK.
4. **Run-time DE25 clock changes.** Slice 3 decides between fixed IOPLL
   outputs with a clock select and IOPLL dynamic reconfiguration, using
   whichever closes timing at the most rates.

## Decisions

29 November 2026, Deano:

- **D1.** The LPDDR4 "controller" is a thin shared front-end over the hard
  EMIF AXI4 port, not a soft controller.
- **D2.** The sweep characterises every board, backend and rate. Only
  rates that pass unmodified timing and the kit become selectable defaults.
- **D3.** Plan and tracker first, then one slice per PR.
- **D4.** Existing consumers migrate in later slices, one core per PR, each
  with its own reseal. The old controllers are deleted after the last
  migration.
- **D5.** S1's measured `fes_sdram` area is accepted: about 2× `sdram_addon_port`
  like for like and 3.7× with two chips and open rows, in exchange for the
  open-row tables, the one-request-per-clock queue and parameterised timing.
  The committed ceilings still bind.
