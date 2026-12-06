# fes_sdram S3: the DE25 board SDRAM on the shared controller, 3 December 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451), slice S3 of
[the plan](../../plans/shared-memory-controllers.md): "DE25 PHY wrapper, plus
a drop-in wrapper with `fes_de25_sdram`'s Avalon port built on `fes_sdram`;
managed DE25 tester moves to it; DE25 SDRAM sweep on Quartus Pro."

## Approach

Stage A swaps the controller like for like: the managed DE25 RAM tester's
`fes_de25_sdram` becomes `fes_sdram` behind a DE25 PHY and an Avalon wrapper
with the same ports, on the same clock and pin scheme. The machine clock
stays 52.222 MHz; the SDRAM clock pin stays the inverted machine clock; read
data is still captured on the machine clock's falling edge, at the chip edge
CAS + 0.5 clocks after the controller registers the READ; CAS latency 2.
Stage B, the rate sweep, changes clocks and is written separately before it
starts.

What stays untouched: `fes_sdram.v`, `fes_sdram_de10.v` and `parts.toml`
(the DE10 tester's source closure, so its BUILD_ID does not move), and
`boards/de25nano/ramtest/sdram.v`, which the standalone diagnostic and the
DE25 Spectrum and C64 still build until S4 and S6 move them.

### Speed grade (open question 1)

The locked rev. B resource package names the IS42/45VM16320G family but no
grade: it has no schematic or BOM, and no text file in it gives a full part
number. Until the chips on Kit D25 are read, the `de25-board` composite
binds: CL2 at 100 MHz and CL3 at 133 MHz at most. Rates above that are not
measurable on this evidence, not failed.

## Stage A gates (written before any code)

A1. **Drop-in.** The existing pin-model benches pass against the new
    wrapper with no change to what they check: `ramtest/sdram_tb.cpp`
    (initialization, both chips, byte masks, burst across the chip
    boundary, refresh during a paused write burst, reset) and every case of
    `ramtest_managed/sim.py`, including the three-clock standard shell with
    corruption and hold/drain. The old controller's bench keeps passing.
A2. **Timing-checking chips around the real PHY.** `make sim-fes-sdram`
    gains DE25-PHY cases at 52.222 MHz, CL2, with the chip models clocked by
    the forwarded clock; they pass with no timing violation, mismatch or lost
    request. A wrong PHY depth in the same harness must fail (negative
    control). The full tier passes.
A3. **DE10 untouched.** No file in `build_fes_ramtest`'s source closure
    changes.
A4. **Quartus Pro 26.3.** The managed tester's registered producer builds
    from clean committed source under the Quartus lease and passes its
    existing timing, source-identity and package gates, with
    `ramtest-clocks.sdc` unchanged: the SDRAM window (output 2.0 / −1.0 ns,
    input 8.0 / 2.1 ns) and its endpoint-count guards.
A5. **Kit D25.** The package's bounded RAM-test capture (RUNNING, then two
    PASS frames for the 128 MiB board SDRAM) passes on J8G, and the kit is
    restored as `docs/de25-kit-hil.md` requires.

### Stage A results so far

| Gate | Verdict |
|---|---|
| A1. Drop-in | **pass.** `ramtest/sim.py --case sdram` runs the same `sdram_tb.cpp` checks against `fes_de25_sdram` and `fes_sdram_de25_avalon`; both pass. `ramtest_managed/sim.py` passes all six cases (scan, high-address, hold, hold-scan, video, and the standard shell with pin-model scan, corruption and hold/drain). Negative control, not committed: the wrapper with the PHY's read depth one clock late fails the same bench ("address/chip readback failed"). |
| A2. Chips around the real PHY | **pass.** `scripts/sim_fes_sdram.py` full tier: 72 cases pass, including `de25-phy-52.2mhz-{open,close}-bl{1,4}` with no violation or mismatch, and `checker-de25-phy-depth` (the PHY told it takes read data a clock late) failing with 14,075 mismatches as required. Smoke tier: 18 cases pass. |
| A3. DE10 untouched | **pass.** None of the 16 changed files is in `build_fes_ramtest`'s source closure; `fes_sdram.v`, `fes_sdram_de10.v` and `parts.toml` are unchanged. |
| A4. Quartus Pro 26.3 | **pass.** `build_ramtest_package.py` at `14ea9f56`, Quartus Pro 26.3 under the Pro lease on chip-30x0-ai-dev (`quartus_jobs.py remote`, clean checkout of the pushed commit), seed 1. Package timing admitted; every reported check passes; the three failed rules are the existing reviewed HDMI/audio findings (RDC-50003, TMC-20011, TMC-20012), none unreviewed. Machine clock setup +2.092 ns (slow 100C), hold +0.007 ns (fast 0C); SDRAM pins against `DRAM_CLK` setup +5.346 ns, hold +5.968 ns, with `ramtest-clocks.sdc` unchanged. BUILD_ID `dd3dd47f9525216bb33e00cf14e16392`, package `4086f72141777ea5d7d05835fe7948a1bb7980dfaa07447c86020f14b456448b`, `core.rbf` `2a24cef3db57c4ac6f295304c3d02adb52c0fbcfadea71e96934110d66429aa1` (`a4/`). Peak RSS 21.5 GiB. A first submission wrapped the producer in `bash -c` and the lease guard refused it before any Quartus program ran. |
| A5. Kit D25 | **pass.** The A4 package (ID `4086f721…`, file sha256 `5e53a6cabddccacb9942a21a75242ce728d042140c757b5bac91e04f60b65259`) on J8G, through main's `scripts/powerboat/hil-de25-core.sh` at `14ea9f56` (unchanged at the PR head), run by hand because HILQ skips `lane:deano` PRs; the ledger's "owner HILQ" is that script's fixed text. Install, launch and session checks pass; `ramtest_sdram` passes (bound session, RUNNING, then two PASS frames for the 128 MiB board SDRAM, 34 s after launch); stop returns to idle; restore verification and the visible MENU pass, and J8G was released FREE (baseline verified) at 2026-12-03T19:09:09+02:00 (`a5/`). The commits after `14ea9f56` change only this record, `scripts/affected.py` and `tests/test_affected.py`, none of them package inputs. A first attempt lost the claim to HILQ and stopped before touching the kit. |

### Reset at the SDRAM pins (4 December 2026)

An internal review of `0c62de0c` (r1, P2) asked for the SDRAM command pins
and DQ drive to go safe as soon as reset asserts. Its concern was a reset
arriving in the high half of the clock, which could leave a command at the
pins for another chip edge. Lander answered it at `38c6342b` by making
`fes_sdram.v`'s reset asynchronous and adding a reset synchroniser to
`fes_sdram_de25.v`. Three later commits fixed what followed from that change:
a Verilator SYNCASYNCNET in the DE10 bench, Quartus Error 19602, and finally
Design Assistant LNT-30010. LNT-30010 stopped package admission: the
controller's registers outside the async-reset branch took the reset as their
clock enable. That change also edited the DE10 RAM tester (`fes_sdram.v`,
`cores/fes-ramtest/rtl/top.v`), and A3 was rewritten to "affected".

Deano chose (4 December 2026) to restore A3 as written. `fes_sdram.v`,
`fes_sdram_de25.v`, `cores/fes-ramtest/rtl/top.v` and
`cores/fes-ramtest/sim/byte_bench.v` are back to their `0c62de0c` bytes.
Compared with `0c62de0c`, this head changes only simulation files and this
record, none of them package inputs.

The finding is answered by the synchronous contract, which every SDRAM path
in the repo shares, now checked in the bench:

- The chip samples only on `dram_clk`'s rising edge, which is `clk`'s
  falling edge.
- When reset asserts, the command on the pins was issued before it, so the
  chip samples it once, at its own edge, whichever half of the clock reset
  arrives in. No command is sampled twice.
- At the next rising `clk`, the synchronous reset deselects both chips,
  drives NOP, releases DQ and sets DQM to `11`, which masks any rest of a
  write burst.
- After release the controller runs its full power-up wait and init sequence
  (PRECHARGE ALL first), so a row left open meets tRAS, tWR and tRP.

The DE10 PHY gains nothing from an asynchronous controller reset, because its
pad registers have no reset (`fes_sdram_de10.v`). Pins that go safe within a
half clock would need a PHY pad stage of their own, which adds a clock of
read depth.

`fes_sdram_tb.cpp +reset_test={high,low}` (Lander's case, rewritten for
this contract) puts a WRITE on the pins and asserts reset in each half of the
clock. It checks that the WRITE is sampled exactly once, that the pins are
safe (deselect, NOP, no DQ drive, DQM `11`) at the first rising clock, that
no column command reaches the chip during 16 more clocks of reset, and that
the controller is ready again after release. `sim_fes_sdram.py` runs it in
both phases on every passing DE25 PHY case.

- Negative control, not committed: with `sd_dq_oe` and `sd_dqm` taken out of
  the controller's reset branch, `de25-phy-52.2mhz-open-bl4` fails ("pins not
  safe at the first rising clk after assertion").
- The full tier passes: 72 cases.

The registered producer reproduces A4 on `1ee25ed8`, the commit that merged main
`02761606` (Pro lease on chip-30x0-ai-dev, `quartus_jobs.py remote`, clean
checkout of the pushed commit):

- Its BUILD_ID is A4's `dd3dd47f9525216bb33e00cf14e16392`, and its `core.rbf`
  is byte-identical to A4's (`2a24cef3…`).
- Timing passes and package timing is admitted. The three failed rules are
  A4's reviewed set, and none is unreviewed.
- Its `signoff-timing.json` differs from A4's only in two receipt hashes and
  the hash of the Design Assistant report (`a4-head/`).

A4 and A5 therefore cover this head's package payload unchanged.

`000c3ffd` merges main after #2620, which gives `fes.ramtest` a machine clock
per model. The only conflict was the managed tester's source list, which now
holds both this PR's controller files and `model_clocks.py`. The merge moves
the tester's BUILD_ID through its closure alone. #2620's M1 script
(`ramtest_ident.py`) prints the same generated board top, clock spec, PLL IP
bytes, component files and record parameters at `7727e17d` and `000c3ffd`.
#2620's D12 showed that this move rebuilds main's RAM tester to a
byte-identical `core.rbf`.

Address order: the wrapper gives the controller `address[26:1]`, so bit 26
picks the chip and the controller's `{row, bank, column}` order follows (the
old controller used `{bank, row, column}`). The pin-model bench's address
walk covers both chips and the chip boundary.

The HIL planner now maps `fes_sdram_de25.v` and `fes_sdram_de25_avalon.v` to
`core:de25-ramtest`, and `fes_sdram.v` to both RAM testers. Before this, a
change to the DE25 PHY alone would have planned no kit run.
