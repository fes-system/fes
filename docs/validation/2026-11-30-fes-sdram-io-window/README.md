# fes_sdram: the DE10 SDRAM pin window on Quartus, 30 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). After S2
(#2504) the RAM tester's external SDRAM window was bounded only by kit
results: a capture 3.5 clocks after the READ failed on Kit A at 100 MHz and
4.5 clocks passed, which puts the board round trip between 7.5 and 14 ns
([S2 record](../2026-11-29-fes-sdram-s2/README.md#not-established)). Deano
chose this slice next (30 November 2026).

## What this can and cannot establish

- The read window at the chip is one clock minus tAC plus tOH: 10 − 6 + 2.5
  = 6.5 ns at 100 MHz. The kit bound on the round trip is also 6.5 ns wide,
  and it includes FPGA terms (the forwarded clock's path to its pad and the
  DQ input path) that STA models itself. Using it as an SDC board input
  would count those twice and leave no window, so it is not used.
- The registered producer is nextpnr. Its fork has IO-delay support and a
  fitted pad profile, but that profile covers registered pads, and on
  nextpnr this PHY's DQ capture registers stay in the fabric (S2 record).
  This slice therefore changes no producer input: the tester's BUILD_ID does
  not move, and nothing here is a statement about the sealed package's
  routes.
- What it does: a TimeQuest pass over the Quartus 17.0.2 check fit
  (`make build-fes-ramtest-quartus`, 100 MHz) with the chip's datasheet
  window as SDC constraints and the board flights as declared inputs. It
  reports, per corner, the flight each interface tolerates.

## Model

The SDRAM clock is an `altddio_out` that rises on the controller clock's
falling edge, declared as a generated clock on `SDRAM_CLK` inverted from the
memory PLL output, so its fitted path to the pad is clock latency and is not
added again. Chip numbers are the `de10-addon` composite (Etron EM63B165TS
and Alliance AS4C32M16SB, -6 and -7, Rev. 2.4 and Rev. 1.4 Table 16, the
locked PDFs in `parts.toml`): CL2 tAC 6 ns, tOH 2.5 ns, tIS 1.5 ns, tIH
0.8 ns. With clock flight C, outgoing flight D and returning flight R:

```
input  max = tAC + Cmax + Rmax      input  min = tOH + Cmin + Rmin
output max = tIS + Dmax - Cmin      output min = Dmin - Cmax - tIH
```

Read word binding: per Etron figure 20 a CL2 word is launched tAC after the
chip edge CAS − 1 after the one that samples the READ. The PHY's capture edge
comes from its own parameters (`fes_sdram_de10.v`: READ registered at edge
0, chip samples at 1.5, pad capture at `(CAS + 1 + READ_RETURN_PS / CLK_PS)`
clocks plus `CAPTURE_PS`), and the read paths get a setup multicycle equal
to the number of capture edges after the launch edge. For the tester at
100 MHz that is 2.

The second chip's select passes through an inverter on the module whose delay
is not known. nCS is timed as a direct pin and the inverter delay it leaves
room for is reported, not assumed.

## Gates (written before any measurement)

All on one Quartus 17.0.2 fit of `origin/main`, under the Quartus lease, at
all four corners.

1. **Coverage.** With the board constraints applied, no `SDRAM_*` port other
   than `SDRAM_CLK` is an unconstrained input or output, and every timed
   group has paths: read (16 DQ to the capture registers), write data, write
   enable, command/address (A, BA, CKE, nRAS, nCAS, nWE, DQML, DQMH) and nCS.
2. **The constraints bite.** Re-running with Rmax raised by the worst
   corner's zero-flight read setup slack plus 0.100 ns gives that corner's
   read setup slack −0.100 ns (±0.005). The same for Dmax on write-data
   setup.
3. **Word binding control.** Binding the read to one capture edge earlier,
   the 3.5-clock capture that failed on Kit A, gives at every corner a
   tolerated round trip (C + R) that excludes all of 0 to 2 ns.
4. **Window.** With flights declared as 0 to 1 ns each (an assumption for
   short addon traces, not a measurement), the kept binding meets read setup
   and hold, and write and command setup and hold, at all four corners. nCS
   is judged without the inverter, whose allowance is reported.

A gate that fails is reported as failed. No flight, margin or binding is
changed after the measurement to make one pass.

## Results

One Quartus 17.0.2 fit of `origin/main` at `af9d79f79` (the fit used the worktree's `origin/main` base; this branch changes no fit input) (`make
build-fes-ramtest-quartus`, 100 MHz, under the lease; RBF `0a4ffc5a…`, STA
report `b46baf81…`), then `scripts/ramtest_board_timing.py` under the lease.
Every number is in [result.json](result.json) and the four `groups-*.tsv`.

| Gate | Result |
| --- | --- |
| 1. Coverage | **pass**: no `SDRAM_*` port unconstrained in any run; every group has paths (16 read, 16 write data, 16 write enable, 21 command/address, 1 nCS) at every corner |
| 2. The constraints bite | **pass**: Rmax moved to 7.360 ns gives read setup −0.100 ns, and Dmax moved to −4.265 ns gives write-data setup −0.100 ns, both at slow 100C. The write base slack is negative, so its moved Dmax is a reversed, non-physical interval; the one-for-one response is what the gate checks |
| 3. Word binding control | **fail**: the one-edge-early binding excludes 0 to 2 ns at three corners, but at fast −40C it tolerates C + R from −4.018 to +0.179 ns |
| 4. Window, flights 0 to 1 ns | **fail**: read hold, write data, write enable and command setup fail at every corner |

The first run's port count was wrong (22 command/address ports expected;
there are 21) and its unconstrained-port parse matched nothing. Both were
fixed before the run recorded here; the parse now requires the HDMI outputs,
which carry no output delay, to appear in each report.

### Tolerated flight with zero declared flight

Interval of flight the interface tolerates at each corner: C + R for the
read, D − C for the outputs.

| Corner | Read | Write data | Write enable | Command | nCS |
| --- | --- | --- | --- | --- | --- |
| slow 100C | 4.034 to 7.260 | −4.318 to −4.365 | −7.558 to −6.121 | −3.132 to −2.111 | −3.418 to 3.296 |
| slow −40C | 4.288 to 7.691 | −4.206 to −3.969 | −7.215 to −5.561 | −3.194 to −1.803 | −3.495 to 3.284 |
| fast 100C | 5.557 to 9.771 | −4.341 to −1.505 | −6.055 to −2.305 | −3.612 to 0.125 | −3.781 to 3.284 |
| fast −40C | 5.982 to 10.179 | −4.226 to −0.640 | −5.683 to −1.385 | −3.652 to 0.639 | −3.800 to 3.267 |

With flights of 0 to 1 ns, nCS leaves 2.267 to 2.296 ns for the second chip's
inverter.

### What the failures say

**Read, on this fit.** The DQ capture registers are packed into the DDIO
input cells (`detail-read-*.rpt`), so among Quartus fits with pad capture
this result does not depend on placement. At slow 100C the chip's rising
edge reaches its pin 5.469 ns after the launch edge; the word is guaranteed
from tAC (6 ns) after one edge to tOH (2.5 ns) after the next. With zero
flight the pad register samples 4.034 ns after that guarantee ends. The read
meets the datasheet window only for a round-trip flight of 4.0 to 7.3 ns at
slow 100C, and 6.0 to 7.3 ns across all corners. So for a Quartus build with
pad capture, the PHY's `BOARD_RETURN_PS` of 10.75 ns samples about 4 ns past
the guaranteed hold.

That does not carry over to the packages that pass on Kits A and B. Those
are nextpnr packages (`704cad05`, `6790fed5`, `f85abf29`), whose capture
registers are in the fabric behind a routed pad-to-register path that this
fit does not have. A route a few ns longer than this fit's 1.8 to 2.3 ns
would by itself put their capture inside the window. Their read window is
not measured here (below). `BOARD_RETURN_PS` was set from those packages'
kit results, so it may describe their routes as much as the board, and one
value may not suit both flows.

For the gate 3 control the same applies: on this fit the one-edge-early
binding needs C + R of −6.0 to −2.3 ns at the slow corners, and fails the
gate only at fast −40C, where it tolerates up to +0.179 ns.

**Write data, write enable and DQML/DQMH (this fit's placement).** These are
fabric registers, and the fit had no IO constraints to pull them toward their
pins: `dq_out_p[11]` sits at X55_Y29 with a 7.681 ns route to its pad
(`detail-write-setup.rpt`). The worst command rows are all `dqml_p`, also a
fabric register (the addon wires the chips' masks to A11/A12; DQML/DQMH are
mirrors). The pad-register commands meet tIS with room: nRAS setup +2.416 ns
at slow 100C with zero flight (`detail-nras.rpt`). These failures are a
property of this fit, and the shipped nextpnr package places these registers
differently; they do not show a write fault on the kits.

## Not established

- **The nextpnr package's window.** Its read capture registers are in the
  fabric and its write paths are routed differently; none of these slacks
  carry over. Measuring it needs a replay of the sealed checkpoint with the
  forwarded-clock and pad delays included (the fork's `ramtest-io/budget.py`
  method), which this slice did not run.
- **Board flights.** No flight is measured. The 0 to 1 ns interval in gate 4
  is a declared assumption.
- **Clock pulse width at the chip, loading, slew and turnaround (tHZ against
  the next write).** Not checked.

## The sealed package: checkpoint replay (gates written before the replay)

Deano chose this next (30 November 2026). The package that passes on Kits A
and B with the row-compare change (#2512) is `f85abf29` (BUILD_ID `98a3cdb2…`, `core.rbf`
`fe61aa92…`, #2512). Its routed checkpoint is retained, so its read window
can be measured without a kit or a new build.

Method, following the fork's `mistral/tests/ramtest-io` replays:

- The locked nextpnr binary the seal recorded (`176964ee…`, bec82e36)
  reloads the checkpoint with no pack, place or route, and must emit the
  same `core.rbf`, so every delay is the shipped route.
- A probe run sets the fork's `QUARTUS_17_0_2_RAMTEST` pad profile on the
  `SDRAM_CLK` DDR output only (AD20, 30 pF declared) and a zero output delay
  on it, to read the forwarded clock's arrival at its pad (C) for the chip's
  rising edge.
- The read run puts input delays on the 16 DQ ports against the memory
  clock's falling edge: `max = Cmax + tAC + IBmax − T`, `min = Cmin + tOH +
  IBmin − T`. IB is the DQ input buffer, which the fork's fabric-IO boundary
  leaves out, taken from the Quartus fit's slow corners (0.549 to 1.117 ns,
  all 16 pins, same pins and IO standard). Subtracting one period T makes
  nextpnr's default edge pairing check the PHY's capture two edges after the
  launch, as `set_multicycle_path -setup 2` does on Quartus.
- nextpnr has one, slow-corner analogue model, and the fork's forwarded-clock
  envelope has a zero early bound (its README: conservative). A hold result
  is therefore pessimistic; the record also gives the hold slack with C's
  early bound set to its late bound, labelled as outside the model.

R1. **Replay integrity.** Every run emits a `core.rbf` byte-identical to
    `fe61aa92…`, with final analogue timing.
R2. **Coverage.** All 16 DQ read paths have a setup and a hold check.
R3. **The constraint bites.** Raising the input max by the worst read setup
    slack plus 0.100 ns gives −0.100 ns (±0.005).
R4. **Window.** With zero board flight, under the model as stated, read
    setup and hold are both ≥ 0 for the kept binding. The tolerated C + R
    interval is reported either way.

### Replay results

`replay_sealed.py` ran every run below in one pass; its receipt, constraints
and logs are in [replay/](replay/). It exits 1 because R4 fails. The Quartus input-buffer figures are in
`ibuf.json` (`ibuf.tcl`).

| Gate | Result |
| --- | --- |
| R1. Replay integrity | **pass**: all five runs emit `fe61aa92…` with final analogue timing. The baseline, with the recipe's SDC and no IO delays, gives the seal's 102.16 / 267.09 / 81.20 MHz |
| R2. Coverage | **pass**: 16 of 16 DQ read paths have setup and hold checks |
| R3. The constraint bites | **pass**: input max 3.904 to 7.143 ns moves the worst read setup from +3.139 to −0.100 ns |
| R4. Window, under the model | **fail**: worst read setup +3.139 ns, worst read hold −5.281 ns, so no round trip satisfies both |

The forwarded clock reaches `SDRAM_CLK` 1.245 to 6.787 ns after the memory
clock's falling edge. The early bound is the profile's zero early bound on
the 5.38 ns mux-to-pad arc; the late bound is that arc plus the routed clock.
That 5.542 ns spread falls entirely on read hold.

**Outside the model**, with the clock's early bound set to its late bound
(input min −0.164 ns instead of −5.706 ns), the worst read hold is +0.261 ns
and setup +3.139 ns. The shipped package's read then tolerates a round-trip
flight of −0.261 to +3.139 ns, which contains 0 to 2 ns. This is not a model
result: the fork gives no correlated early bound for the clock pad, and its
analogue model is slow-corner only. On the Quartus fit, read hold needs 1.27
to 1.95 ns more round trip at the fast corners than at the slow ones (4.034
and 4.288 against 5.557 and 5.982 ns). A shift like that would turn +0.261 ns
of hold into a failure at a fast corner, so the shipped package's fast-corner
hold is not established.

Side effect: switching IO delays on changes internal timing in the same
checkpoint (memory clock 102.16 to 99.44 MHz, pixel 81.20 to 79.63 MHz, with
the RBF byte-identical). The fork takes routed rather than predicted delays
for some arcs when `timing/io_delays` is set (`common/kernel/timing.cc`
line 425, `mistral/critical_cohort_model.cc` line 175). Only the read endpoints
above are used from those runs.

### What the two flows say together

- On the shipped nextpnr package, the DQ capture registers are in the fabric
  behind a routed path, and under a correlated clock the slow-corner read
  window contains the PHY's sample with about 0.26 ns of hold margin at zero
  flight. On the Quartus fit, with pad capture, the same RTL samples 4.0 ns
  past the hold. So `BOARD_RETURN_PS` = 10.75 ns, set from kit results on
  nextpnr packages, describes those packages' routes as well as the board.
  One value does not fit both flows, and a reroute can move it.
- Neither flow establishes the read window at all corners. The nextpnr
  result rests on an assumption outside the model, and its hold margin is
  thin.

## Next

The plan for setting the read capture from timing on both flows is in
[capture-plan.md](capture-plan.md).
