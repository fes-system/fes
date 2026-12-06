# Plan: set the DE10 read capture from timing, on both flows

Deano asked for this plan on 30 November 2026, after the pin-window record
([README](README.md)). Nothing here is measured yet; each slice writes its
gates before measuring, as usual.

## Where it stands

- The PHY places the read capture from `BOARD_RETURN_PS` = 10.75 ns, which
  came from kit results on nextpnr packages. On those packages the DQ
  capture registers are in the fabric, so the value covers their routes as
  well as the board. On Quartus the same RTL captures in the pad and samples
  4.0 ns past the chip's guaranteed hold (slow 100C, zero flight).
- The fork's packer does register DQ in the pad when asked. A pack-only run
  of the sealed `f85abf29` netlist (`synth.json`), with the tester's QSF plus
  `FAST_INPUT_REGISTER`, `FAST_OUTPUT_REGISTER` and
  `FAST_OUTPUT_ENABLE_REGISTER` on `SDRAM_DQ[*]`, gives 16 `MISTRAL_SDRIO`
  with `IOREG_IN`, `IOREG_OUT` and `IOREG_OE` all set and no `dq_capture`
  left in the fabric. The S2 record's "the packer cannot place them in a
  bidirectional pad" no longer holds for the locked fork; the tester never
  asked for it.
- With the capture in the pad on both flows, the read window belongs to the
  pins and the PLL phase rather than to a route, so one capture phase can
  serve both flows.
- The nextpnr model cannot check read hold yet. Its `SDRAM_CLK` forwarder
  envelope at AD20 has a zero early bound on a 5.38 ns mux-to-pad arc, which
  alone puts read hold at −5.3 ns on the sealed package. The fork's Quartus
  reference (`mistral/tests/gpio-timing`, `clock-forward-reference30.json`)
  has four-corner early observations for that arc.

## What the Quartus fit says about the phase

Tolerated round trip C + R with zero declared flight, Quartus fit with pad
capture, at the current capture (4.5 clocks after the READ):

| Corner | C + R |
| --- | --- |
| slow 100C | 4.034 to 7.260 |
| slow −40C | 4.288 to 7.691 |
| fast 100C | 5.557 to 9.771 |
| fast −40C | 5.982 to 10.179 |
| all four | **5.982 to 7.260** (1.278 ns wide) |

Moving the capture earlier by Δ moves that interval down by Δ. The PLL's
phase step is a VCO period over 8: 0.417 ns at the 300 MHz VCO.

| Δ (steps) | Capture after READ | C + R it tolerates, all corners |
| --- | --- | --- |
| 5.833 ns (14) | 39.17 ns | 0.149 to 1.427 |
| 6.250 ns (15) | 38.75 ns | −0.268 to 1.010 |
| 6.667 ns (16) | 38.33 ns | −0.685 to 0.593 |

Across all four corners the datasheet window leaves 1.28 ns for the board
round trip and its uncertainty. No phase covers a declared round trip wider
than that. The board flight is not measured; the choice of step is a bet on
it until slice 3. These numbers are from one Quartus fit; slice 1 re-measures
them on the build that has DQ in the pad on both sides, so they will move.

## Slices

**1. DQ in the pad, capture from timing (RTL and constraints; reseal and
Kits A/B).**
- `cores/fes-ramtest/constraints.qsf`: `FAST_INPUT_REGISTER`,
  `FAST_OUTPUT_REGISTER`, `FAST_OUTPUT_ENABLE_REGISTER` on `SDRAM_DQ[*]`,
  and `FAST_OUTPUT_REGISTER` on `SDRAM_DQML`/`DQMH` (today they are fabric
  registers and are the worst command rows). The Quartus check builder gets
  the same assignments.
- The fork's pad profile (`NEXTPNR_GPIO_TIMING_PROFILE
  QUARTUS_17_0_2_RAMTEST`, `BOARD_MODEL_FAR_C 30P`) on the SDRAM pins, after
  checking the pins meet its electrical conditions (3.3-V LVTTL is set; 16 mA
  and fast slew need checking) and that it leaves the bitstream unchanged.
- `fes_sdram_de10.v`: delete `BOARD_RETURN_PS` and `READ_RETURN_PS`. The
  capture phase and the capture edge become parameters set from the STA
  window, with the arithmetic in the PHY comment. A phase later than
  `CLK_PS - HOP_PS` (38.75 ns after the READ is 8.75 ns into the clock) takes
  one more clock of read latency instead of being moved back.
- The producer's packing check grows from 20 `MISTRAL_SDROUT` to all SDRAM
  pins: 16 `MISTRAL_SDRIO` with all three registers, 22 `MISTRAL_SDROUT`.
- `ramtest_board_timing.py` reads the binding from the new parameters, and
  its constraints go into the Quartus check build's own SDC, so that build
  fails when the window fails at the declared flights.
- Sims: `sdram_board_return.v` keeps its return model; the negative controls
  move to the new window's edges.
- Gates, written first: Quartus window at all four corners for the declared
  flight; producer seal over its 8 seeds; packing check; `sim-fes-sdram`
  and `sim-fes-ramtest`; Kits A/B byte preflight, full scan with zero errors
  and HPS DDR ports 0-2.

**2. Fork: an early bound for the AD20 clock forwarder (DeanoC/nextpnr).**
Issue and fix in the fork, from its own Quartus reference, so nextpnr can
check read hold. Independent of slice 1. Until it lands, the read window is
gated on the Quartus check build only.

**3. Kit phase sweep (diagnostic).** Development builds of the slice-1 RTL
at capture phases one step apart around the chosen one, each run on Kits A
and B. It records the passing range per kit, and the chosen phase must sit at
least one step inside both. It measures this silicon at room temperature, not
board flight; the late edge can read wide, because the tester's single-word
reads leave an undriven bus behind the word.

**4. nextpnr read-window gate in the seal.** After slice 2, the producer
applies the same input and output delays and fails a seed that misses them.
A recipe change that moves the tester's BUILD_ID: reseal and Kits A/B.

## Decisions for Deano

- The declared board round trip slice 1 gates on. The table shows how little
  room there is: 0 to 1 ns closes at Δ = 6.25 ns with 0.01 ns to spare on
  this fit.
- If slice 1's re-measured window cannot hold the declared flight at all four
  corners, whether to gate on fewer corners, accept a narrower flight, or
  change rate or CAS latency.
