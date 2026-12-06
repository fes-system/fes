# fes_sdram: decide and apply on separate clocks, 29-30 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). It fixes the
timing miss the S2 RAM tester found. **Status: ready for review.**

## The change

The scheduler decides from registered state into the pin registers. The
next clock reads that command back from the pins and applies its effects:

- the bank counters;
- the open rows;
- the queue pop;
- refresh accounting.

Nothing issues on that apply clock, so commands are at least two clocks apart.
Every datasheet interval is kept, using spacing − 1. BL1 column commands drop
to one per two clocks (Deano, 29 November 2026). The write-data registers
follow the queue head on every idle clock, so only the output enable, the
masks and the beat count wait on the decision.

## Simulation

`make -C sources/misteross sim-fes-sdram` passes all 61 cases. `checker-twr`
now runs at BL4: at BL1 the two-clock spacing already puts a write's
precharge at the part's tWR, so a short tWR could not show. On the S2 branch
merged with this one, all 65 cases and `make sim-fes-ramtest` pass.

## Area

See [area-method.md](area-method.md). The method was committed before any
measurement. Four of the five configurations are inside the new band. DE25
open-row BL1 is over by 8 LUTs (686 against a ceiling of 678). The source
file's path moves Yosys's counts (DeanoC/yosys#80), which the committed
method does not capture.

**Accepted (Deano, 30 November 2026).** The DE25 open-row BL1 overage is
accepted as measured, not trimmed. The band stays as committed and records
this result as over it; the ceiling is not moved. The reasons:

- No consumer selects open-row yet: the S2 RAM tester runs close-page, and
  open-row still misses 100 MHz on Cyclone V until its row compare is
  pipelined.
- That follow-up changes the same open-row logic and is measured against
  this band, so the open-row area is judged again there.

## Timing: the S2 RAM tester on this controller (close-page, 100 MHz)

| Run | Result |
| --- | --- |
| Quartus Lite 17.0.2, check branch `cfb4e6347` | pass: worst memory setup +0.975 ns, hold +0.115 ns, Fmax 117.54 MHz |
| Producer, nextpnr `bec82e36`, check branch `cf15b5378` | seed 2 at 100.75 MHz (pass). The seal then stopped on the PLL path check, fixed in S2 `33c07d5d9`. |
| Producer, nextpnr `bec82e36`, check branch `cfb4e6347` | all eight seeds fail, 94.77 to 99.30 MHz (best seed 7, ratio 0.993) |

For comparison, the same producer before this change gave 59.04 to 94.35 MHz
(S2 record). The controller's worst internal Quartus path in the close-page
tester dropped from 8.2 to 7.5 ns.

The open-row tester still fails 100 MHz on Quartus (Fmax 82.9 to 86.7 MHz).
Its row compare is still inside the decision.

The remaining 1% on nextpnr was closed in S2 by the timing playbook (weight
300, critexp 5) together with a read-capture fix in the DE10 PHY. The sealed
S2 package on this controller passes the full scan on Kits A and B at
100 MHz. That evidence, and the recipe change, belong to the S2 PR.
