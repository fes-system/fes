# fes.ramtest

Utility core for the MiSTer GPIO SDRAM addon and the HPS DDR3 on the SoC.
The host mailbox is `fes.application` 1.0, with the fixed 720p picture, the
gamepad and `fes.memory.hps-ddr` 1.0. There is no memory opcode. After
execution release both memories are tested at the 100 MHz memory clock.
A `fes.gamepad` button stops every scan and the status says `STOP`.
The host maps a keyboard onto those buttons (arrows, Enter, Space, and the
letter keys it already forwards). Escape and Backspace leave the session in
the host and are not delivered to the core.

## SDRAM addon

The SDRAM goes through the shared controller
[`fes_sdram`](../fes-common/rtl/sdram/README.md) and its DE10 PHY,
`fes_sdram_de10`. Each build has one memory rate, because the controller's
timing is fixed at elaboration. The rates are 50, 100, 120, 133, 143 and
167 MHz. The production package is 100 MHz with CAS latency 2; the others are
sweep diagnostics. CAS latency is 3 above 100 MHz. 167 MHz uses the Etron
EM63B165TS-6 timing, the only reviewed part that allows it; the other rates
use the `de10-addon` composite of the reviewed parts.

The controller runs close-page: every access activates its row, then reads or
writes with auto-precharge. Its open-row lookup does not meet 100 MHz on
Cyclone V (Quartus 17.0.2: Fmax 84 MHz).

The PHY:

- **Clock.** SDRAM_CLK is a DDR output that rises on the memory clock's
  falling edge.
- **Command and address.** Every command and address pin has one register
  packed into its output cell.
- **Read data.** Each DQ pad is captured in its input register on a clock the
  PLL shifts so the sample sits in the chip's read window, as timing analysis
  of the pins places it: at 100 MHz, 14.167 ns after the chip edge that
  launches the word (a 9167 ps phase). A second register, a full capture
  clock later, takes the word into the fabric. When the phase leaves too
  little time before the next memory clock edge, as at 100 MHz, a third
  register on the memory clock's falling edge hands it to the controller,
  three clocks after the capture edge. Each rate's sample time follows one rule, recorded in
  `docs/validation/2026-11-30-fes-sdram-pad-capture`; only 50 and 100 MHz
  meet the datasheet window at all four corners.
- **Write data.** Each DQ pad's output and output-enable registers are packed
  into its IO cell, as are the DQML/DQMH output registers.
- **DQM.** The addon wires the chips' DQML/DQMH to A11/A12. The controller
  drives the masks there on every command except ACTIVATE and MODE REGISTER,
  and holds ACTIVATE off while a mask matters. The separate SDRAM_DQML/DQMH
  pins carry the same masks, as logical mirrors that do not reach the chips.

Before the full-span scan, an independent bounded byte lane tests preservation
at 64 distinct addresses: all four banks, rows 0/1/0800/1000, and columns 0–7.
Low rows use columns 0–3 and high rows use columns 4–7. Every
address runs both byte orders. Each case writes and reads `A55A` with BE11,
then writes `3CC7` with BE10 and `E169` with BE01. Upper-first reads must be
`3C5A`, then `3C69`; lower-first reads must be `A569`, then `3C69`. A final
`F00F` write with BE00 must leave `3C69`. The inactive payload byte deliberately
differs from stored memory. Each write has its own full-word readback.

The 128 cases contain 512 read checks. Request gaps are 0, 32, 1024 or 2048
memory clocks, so refresh falls between requests at every rate. The preflight
issues nothing until the controller has finished the chips' 200 µs power-up
sequence. A gamepad stop is taken at once, including during power-up.
See the
[addon schematic](https://github.com/MiSTer-devel/Hardware_MiSTer/blob/master/releases/sdram_xsds_3.0.pdf).

The `BYTE` row has its own RUN/PASS/FAIL/STOP/NACK status and completed case/read
counts. Two receipt rows retain the first failure's halfword address, readback
step (1/3/5/7), requested BE, original write payload, expected word and actual
word. A missing acknowledgement records the outstanding step as NACK. Failure
stops the preflight and prevents the full-span scan and overall SDRAM PASS.
The gamepad stop and execution hold also stop/reset the preflight. A registered
phase boundary releases the full-span scan one cycle after the preflight passes.

The SDRAM scan writes the whole addon and reads it back for six patterns:
`0000`, `FFFF`, `5555`, `AAAA`, the address mixed with its high half, and
the inverse. The HDMI text shows the pattern, the live address, and the live
expect/got values. The full error count stays on screen, with the first
mismatch address and the data that was read there, and the most recent
mismatch address. The table below it keeps the six pattern counts under the
build's memory rate. Their sum matches the scan's error count, including a
mismatch on the last word.

The reusable SDRAM timing model, GPIO characterization and external
board-budget generator are maintained in the nextpnr fork. See the
[SDRAM external timing model](../../docs/architecture/identity-and-lanes.md#sdram-external-timing-model)
for their locations, supported pad configurations and remaining board
qualification boundaries. The digital controller simulation and a passing
internal-clock timing report do not cover those external requirements.

## HPS DDR

The three `fes.memory.hps-ddr` ports scan the core DDR window
`0x30000000-0x3fffffff` at the same time, on the memory clock:

| Port | Width | Span |
| --- | --- | --- |
| 0 | 128-bit | `0x30000000-0x37ffffff` |
| 1 | 64-bit | `0x38000000-0x3bffffff` |
| 2 | 64-bit | `0x3c000000-0x3fffffff` |

The DDR below `0x30000000` is kept from Linux too, but the kernel's
`MiSTer_fb` console framebuffer sits at `0x22000000`; its cursor overwrote
test data there on the kit. The tester stays inside the interface window.

Each port writes its span and reads it back for seven patterns. Every
64-bit lane at byte address `a` holds a value of `a` alone:

| Pattern | Lane value | Burst |
| --- | --- | --- |
| `ZERO` | all zeros | 128 |
| `ONES` | all ones | 64 |
| `CHCK` | `5555...` or `AAAA...` by lane | 1 |
| `WALK` | one bit, selected by `a[8:3]` | 16 |
| `INVR` | `{a, ~a}` | 64 |
| `BYTE` | one byte of `{~a, a}` written into `INVR`, byte `a[5:3]` | 32 |
| `ADDR` | `{~a, a}` | 128 |

A mismatch is counted and the scan continues. Each port row shows the
pattern, the current address, its error count and `RUN`, `PASS`, `FAIL`,
`STOP` or `NACK`. The rows below show the first and last failing address
with the first failing pattern, and every data bit that has failed. The
`MB/S` row is each port's throughput for its last write and read pass. No
progress for 1,000,000 cycles is `NACK`, which ends that port's scan: the
controller is not accepting commands.

The ports go through `cores/fes-common/rtl/fes_hps_ddr.v`, which drives the
shared layout and registers the HPS boundary. An execution hold finishes any
write burst already started, with byte enables cleared, and drains read data
before the scan restarts. The controller cannot recover a burst stopped
midway.

The controller only accepts these commands when the boot splash carries the
same port layout; see [the splash](../fes-splash/README.md). The runtime
releases the FPGA ports only after identity and the SDR mirror registers
prove the layout. A development RBF load leaves them in reset.

A finished scan leaves `ADDR` in the whole window, so Linux can check the
address mapping. Each 32-bit word at byte `a` reads `a` and the word at
`a + 4` reads `~a`:

```sh
busybox devmem 0x30000000 32   # 0x30000000
busybox devmem 0x30000004 32   # 0xCFFFFFFF
busybox devmem 0x3FFFFFF8 32   # 0x3FFFFFF8
busybox devmem 0x3FFFFFFC 32   # 0xC0000007
```

## Latency

When every scan has ended, the tester measures read latency on DDR ports
0, 1 and 2 and on the SDRAM addon, one memory at a time. Each window is
32768 single reads of one 32-byte line at pseudo-random line addresses in
that memory's span. The tester has only one read in flight and makes no other
DDR-port requests during a window; HPS masters can still contend for DDR.

| Memory | One line read |
| --- | --- |
| DDR port 0 | burst of 2 128-bit beats |
| DDR ports 1 and 2 | burst of 4 64-bit beats |
| SDRAM addon | 16 back-to-back single-halfword reads |

Each read gives two counts, in memory-clock cycles:

- **First data:** from the edge the read is taken to the edge its first
  data arrives.
- **Last data:** from the same edge to the edge its last data arrives.

How the counts are taken:

- **DDR.** The counts are taken at the core side of `fes_hps_ddr`. They
  include the guard's command register and its two read-data registers,
  which a core using the port also sees.
- **SDRAM.** The read starts on the first edge the controller samples the
  request. Data counts at each `done`, the controller's read-data valid. The
  tester issues single-word close-page reads, so a line is 16 complete
  accesses, not one burst.
- **Data check.** Every read checks its data against the last scan pattern
  still in memory (`ADDR` on DDR, `INVR` on SDRAM). A mismatch or a missing
  reply fails that memory, as in a scan.

The `LAT` rows sit under the `MB/S` row:

- Each row shows one memory. `F` is followed by first-data minimum, median,
  99th percentile and maximum. `L` is followed by the same four for the last
  data.
- The minimum and maximum are exact.
- The percentiles come from a histogram of cycles above a base. The base is
  that memory's minimum from its previous window.
  - Bins are one cycle wide up to base+31, then eight per doubling up to
    base+1023, then one more bin above that.
  - A percentile shows the top of its bin, capped at the maximum. It is
    exact within 31 cycles of the base and never low.
  - The first window of each memory has a base of zero.
- The minimum, median and p99 saturate at 999; the maximum at 9999.
- Windows repeat, so the rows show each memory's latest successful window.
- A button stop ends the windows and leaves the last results on screen.
- A memory whose scan failed is not measured, and its row stays blank.
- A latency read that fails its data check abandons that window; the prior
  successful row, if any, remains while the memory's status shows FAIL.

`make sim-fes-ramtest` checks the statistics against a reference model of
the bins. Beside the core, the bench recounts every latency read from the
memory handshakes and compares that count with what the core reports. It also
injects scan and last-beat latency faults on each DDR port, checking that
healthy ports continue and faulty windows are not published. It also stops
each port during its last read, checking both clean and faulty completions.

The [2026-10-25 latency record](../../../../docs/validation/2026-10-25-hps-ddr-latency.md)
has the measured latencies at 100 MHz on Kits A and B, with Linux idle and
under HPS CPU and memory load.

## Builds

The [2026-09-27 timing investigation](../../docs/validation/2026-09-27-ramtest-timing.md)
compares Quartus and OSS on matched source inputs, including FSM encoding and
routing controls. It explains the observed gap without changing this core's RTL.
The [initialized-FSM follow-up](../../docs/validation/2026-09-27-ramtest-fsm-init.md)
records the Yosys candidate, equivalence checks and unchanged-source experiment.
The [FSM isolation and routing follow-up](../../docs/validation/2026-09-27-ramtest-fsm-routing.md)
records the GPU convergence fix and the remaining timeout/control-path limit.
The [placement-option follow-up](../../docs/validation/2026-09-27-ramtest-placer-options.md)
corrects the earlier effective exponent, verifies preserved defaults, and measures
the combined FSM/placement improvement; the 130 MHz target remains unresolved.
The [corrected routed comparison](../../docs/validation/2026-09-28-ramtest-observation-validity.md)
retains 116.918 MHz memory and 76.959 MHz pixel as the strongest retained
experimental stack. The later [fixed-placement state-copy trial](../../docs/validation/2026-09-28-ramtest-feedback-local-copy.md)
does not improve it. These are host-only compiler probes; neither selects a
production toolchain or qualifies a 130 MHz RBF. The [validation index](../../docs/README.md#dated-records)
lists the full investigation.

```sh
make toolchain-fes-ramtest
make build-fes-ramtest-100
```

The OSS build uses `cores/fes-ramtest/toolchain.lock` and its HIP compiler slot. Its Yosys declares every
fpga2sdram port, so all three ports reach the netlist; the pinned blackbox
before it listed only command port 2 and data port 3. The OSS recipe checks
that the synthesized fpga2sdram cell carries the generated layout constants.
It seals one package into `build/fes-ramtest-100/`; its timing report covers
the memory, capture and 74.25 MHz video domains. FES registers and ships that
package as a standard catalog utility. The producer takes no rate argument:
100 MHz is the only OSS rate it builds. The 130 MHz builds were removed, so
the records above and the OSS-versus-Quartus gap in #264 are history rather
than open work. Those records also predate the move to `fes_sdram`.

The build ID hashes the source revision, so each commit synthesises a slightly
different netlist. The seal therefore routes `PLACER_SEEDS` in turn and keeps
the first seed that meets every clock at analogue signoff.
`qor-ranking.json` lists the seeds it tried, and `build-summary.json`
records the winning seed.

The historical 116.918 MHz route also used two opt-in, cell-name-specific
probes. Those probes no longer match the current RTL and are not selected by
this recipe; 116.918 MHz is not a result for the current source.

The [merged-compiler measurement](../../docs/validation/2026-09-29-ramtest-merged-compilers.md)
reaches 109.951 MHz memory with generic remapping, from a 106.157 MHz baseline.
Pixel changes from 94.500 to 94.357 MHz; both exceed 74.25 MHz, but the conservative
selector retains the baseline because pixel Fmax decreased. This is a measured
tradeoff, not recovered 130 MHz closure or hardware acceptance.

The [fixed-input controls](../../docs/validation/2026-09-29-ramtest-fixed-input.md)
isolate the lower baseline to the changed embedded BUILD_ID: holding the synthesized
design fixed reproduces the same timing with old and merged nextpnr. Compiler
comparisons therefore need fixed synthesis inputs as well as a fixed seed. The
DDR0 first-error enable exposed by remapping has a verified Boolean opportunity
for a shallower reduction, but no further routed gain has been demonstrated.

The Quartus 17.0.2 diagnostic compiles the same RTL at any of the rates:

```sh
QUARTUS_ROOTDIR=/home/deano/intelFPGA_lite/17.0/quartus make build-fes-ramtest-quartus
RAMTEST_MHZ=143 QUARTUS_ROOTDIR=/home/deano/intelFPGA_lite/17.0/quartus make build-fes-ramtest-quartus
```

The first builds 100 MHz into `build/fes-ramtest-quartus-100/`; the second
builds 142.9 MHz into `build/fes-ramtest-quartus-143/`. Each directory
contains an RBF, timing report and loadable `comparison.fcore`, whose build
identity covers every compiled input and the rate. The timing gate requires
non-negative setup and hold slack at all four corners for the memory and
pixel clocks. The memory and capture clocks are one related group, so the
captured word's transfer to the controller is timed. The report does not
constrain external SDRAM I/O timing; `scripts/ramtest_board_timing.py` checks
the pins against the datasheet window on the retained 100 MHz fit.

`make sim-fes-ramtest` runs, in order:

1. The pattern-table bench: the table matches the total, including a mismatch
   on the final word.
2. The latency-statistics bench.
3. The byte preflight through `fes_sdram_de10` against the timing-checking
   chip model (`cores/fes-common/sim/sdram/fes_sdram_chip.v`), once per
   rate, with a missing acknowledgement and stops at three points.
4. The integrated core at 100 MHz (CAS 2) and 143 MHz (CAS 3). It runs short
   spans of the patterns against the chip model and an fpga2sdram model. The
   chip model fails the run on any datasheet interval, refresh or command
   violation. The DDR model refuses commands at random and while 14 reads are
   pending, returns read data late, and flags a command outside the window or
   a burst left incomplete. The test checks:
   - identity and the video, gamepad and HPS DDR capability bits;
   - execution release and a green status glyph;
   - the `ADDR` signature at three addresses per port;
   - holds that land inside a write burst and during reads;
   - a button stop.
5. Five physical-mask faults on the chip model: ignored, swapped, lower
   inhibited, upper inhibited and both inhibited. Each must keep its exact
   readback and show a red failure.
6. The 100 MHz core with the controller told one PHY register stage too few
   and one too many. Both must fail the byte preflight.

The bench's clocks are ideal and its delays zero, so the chip's word is
valid for a whole clock. It checks the read depth in clocks, edge order and
datasheet intervals, not the capture phase or board timing. Set
`RAMTEST_CAPTURE_DIR` to an existing directory to keep settled correct-mask
and ignored-mask HDMI frames as PPM files. The OSS 100 MHz package is
registered in FES and included in the factory image and standard catalog.

The RTL is GPL-2.0-or-later. The license text and corresponding-source notice
are in [the FES release notices](../../../../image/licenses/fes.ramtest/SOURCE.md).
Image assembly installs COPYING and a notice generated from the sealed RBF’s
exact source revision in the adjacent `core-notices/fes.ramtest/<package-id>/`
directory, outside the closed package.

Packages before `fes.memory.hps-ddr` tested the SDRAM addon only. Their HPS
scan addressed DDR inside Linux memory and failed on the first write under a
boot bitstream without the layout. They do not declare the interface, so the
runtime keeps their FPGA ports in reset.
