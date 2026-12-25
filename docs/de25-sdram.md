# DE25-Nano board SDRAM

What every DE25 core that uses the board SDRAM needs to know: the fitted part,
its datasheet limits, how the board and the Agilex 5 pins narrow them, and
where the figures live in the tree. The HPS and FPGA LPDDR4 banks are
separate: see [HPS DDR](hps-ddr.md) and the
[DE25 RAM tester boundary](design/de25-ramtest.md).

## The part

The DE25-Nano carries two **ISSI IS42VM16320G-6BLI** chips (read from the
kits by Deano, 19 December 2026). This is not the Alliance AS4C32M16SB that
MiSTer's SDRAM modules carry: it is a 1.8 V mobile SDRAM, slower at CAS
latency 2.

| | |
| --- | --- |
| Organisation | 512 Mbit per chip: 4 banks × 8192 rows (A0–A12) × 1024 columns (A0–A9) × 16 bits = 64 MiB. Two chips, 128 MiB. |
| Speed grade | -6: 166 MHz at CAS 3, 100 MHz at CAS 2 |
| Supply and I/O | VDD = VDDQ = 1.7–1.95 V (1.8 V typ.), LVCMOS. The FPGA pins are 1.8 V too; there are no level translators. |
| Refresh | 8192 rows per 64 ms (industrial "I" grade): one AUTO REFRESH every 7.8 µs |
| Extended mode register (BA = 2) | Drive strength full, 3/4, 1/2, 1/4 or 1/8; partial-array self refresh. FES programs full strength, all banks. |
| Power-up | CKE high through a 100 µs wait, then precharge all, two auto refreshes, MRS, EMRS. `fes_sdram` also refreshes before the MRS, so either order is met. |

Datasheet: ISSI IS42/45VM16320G, Rev. 0A, May 2024, Table 11 (page 22), as
locked in [`parts.toml`](../sources/misteross/cores/fes-common/rtl/sdram/parts.toml)
(from Terasic's DE25-Nano rev. B resource package, sha256 `ca58df0e…`).

### -6 timing

| Parameter | CAS 3 | CAS 2 |
| --- | --- | --- |
| Clock period tCK (min) | 6.0 ns (166.7 MHz) | 10 ns (100 MHz) |
| Access time from clock tAC (max) | 5.5 ns | 8 ns |
| Output hold tOH (min, loaded) | 2.5 ns | 2.5 ns |
| Output hold, no load tOHN (min) | 1.8 ns | 1.8 ns |
| Output to high-Z tHZ (max) | 5.5 ns | 8 ns |

| Parameter | -6 |
| --- | --- |
| tRCD, tRP | 18 ns |
| tRAS | 42 ns (max 100 µs) |
| tRC | 60 ns |
| tRRD | 12 ns |
| tWR (tDPL) | 15 ns |
| tRFC, tXSR | 80 ns |
| tMRD | 2 clocks |
| Input setup / hold (commands, address, DQM, write data, CKE) | 1.5 ns / 1.0 ns |
| tCH, tCL (min) | 2.5 ns |

The CAS 2 access time is the catch. At 100 MHz a CAS 2 read word is valid at
the chip pins for only tCK + tOH − tAC = 4.5 ns. At 166 MHz CAS 3 it is
3.0 ns.

## Board wiring

- Each chip has its own chip select (`DRAM_CS_n[1:0]`) and its own byte
  masks (`DRAM_LDQM`, `DRAM_UDQM`, shared by both chips). DQ, address, BA,
  RAS/CAS/WE, CKE and the clock are shared.
- One forwarded clock pin, `DRAM_CLK`, for both chips.
- 13-bit row, 10-bit column, 4 banks, 16-bit data: the same shape as MiSTer's
  SDRAM module, so a MiSTer controller addresses one chip unchanged. MiSTer
  ports get the first chip only; `DRAM_CS_n[1]` holds the second deselected.

## What the FPGA pins cost

The SDRAM pins sit in 1.8 V HVIO banks. Quartus Pro 26.3 fits put the clock's
path out through its pad and the word's path back at several nanoseconds, and
that delay moves about 3 ns between the slow and fast corners. A read
captured on one fixed clock phase must fit the word's valid time inside that
spread. Measured spread, latest slow-corner arrival to earliest fast-corner
arrival, over all 16 DQ pins: 5.3 ns for the RAM tester's PHY at 52, 100 and
133 MHz, and 6.7 ns at 100 MHz CAS 2
([S3 Stage B](validation/2026-12-03-fes-sdram-s3b/README.md#check-fits-and-the-capture-phase-rule)).
Forwarding the clock with a DDIO output saves about 0.15 ns. Fast input
registers trade setup for hold.

Those fits used older, more cautious figures for the unknown grade (tAC 8 ns at
CAS 2 and 6 ns at CAS 3, tOH 2.1 ns). Rescaled to the -6 figures, which add
0.4 ns of hold and, at CAS 3, 0.5 ns of setup:

| Rate | Valid at the chip (-6) | Fixed-phase window | Status |
| --- | --- | --- | --- |
| 52.222 MHz CAS 2 | 13.6 ns | about +8.3 ns | shipped RAM tester, kit pass |
| 85.909 MHz CAS 2 | 6.1 ns | about +0.5 ns (MiSTer shell probe and NES) | closes |
| 100 MHz CAS 3 | 7.0 ns | about +1.7 ns | timing closes; the kit run was not captured in time |
| 100 MHz CAS 2 | 4.5 ns | about −2.2 ns | does not close |
| 133.333 MHz CAS 3 | 4.5 ns | about −0.8 ns | does not close |
| 150 MHz CAS 3 | 3.7 ns | about −1.6 ns by the same spread | not fitted; cannot close with a fixed phase |
| 166.667 MHz CAS 3 | 3.0 ns | about −2.3 ns by the same spread | not fitted; cannot close with a fixed phase |

The rescaled windows are arithmetic on measured fits, not new fits. They leave
out what the boards add
([One kit is not enough](#one-kit-is-not-enough)): with the 1.5 ns that the
MiSTer shell's check counts for it, 85.909 MHz CAS 2 does not close either.
CAS 3 at 150 MHz has CAS 2 at 100 MHz's 20 ns read latency, but a narrower
window, so it is no stand-in. A fixed
capture phase cannot cover a spread wider than the valid time, so the chip's
100 MHz CAS 2 and 166 MHz CAS 3 need a capture that follows the board: a
clock looped back from `DRAM_CLK`, or a capture phase trained per kit at run
time. The [RAM tester](../sources/misteross/boards/de25nano/ramtest_managed/README.md)'s
sweep models measure the window on each kit at 100 MHz (CAS 2 and 3) and
112 MHz (CAS 3). They move the capture clock, output 2 of the machine PLL, live
by whole VCO periods and show the eye. No core trains its capture yet.

## 126 MHz CAS 3

The fastest MiSTer SDRAM cores run 126 MHz at CAS 3 (Archie). On kit J8G it
works on a fixed capture phase. The RAM tester's `fixed126c3` model passed six
runs of four full 128 MiB scans in a row there (22 December 2026) with the
recipe below. The other two kits get the word later
([One kit is not enough](#one-kit-is-not-enough)) and have not been tried at
this rate.

- Capture the read on a second output of the machine clock's own PLL, set in
  the IP about 14.4 ns after the `DRAM_CLK` edge that launches the word
  (CAS − 0.5 machine clocks after the READ): at 126 MHz, VCO 3150 MHz, output 2
  2540 ps after the machine clock, sampled on the fourth capture edge after the
  READ. The 126 MHz sweeps put their windows' starts at about 12.5–14.1 ns
  and chose samples at 13.2, 14.4 and 15.1 ns, so the window is narrow.
  The capture register's handoff into the machine clock is then between half
  a clock and a whole clock after the capture edge.
- Drive `DRAM_CLK` from the pin's DDIO output on the machine clock (high data
  0, low data 1), not an inverter in the fabric, and constrain it as a
  generated clock on the DDIO's clock pin, inverted.
- Hold the SDRAM controller in reset until the PLL has been locked for about
  1 ms, so the power-up wait, PRECHARGE and MRS run on a locked clock.

What failed at 120 and 126 MHz, so that ports don't repeat it:

- Moving the capture clock live. The sweep models step output 2 by writing
  its counter over the PLL's HVIO reconfiguration bus. At 120 and 126 MHz
  every launch read correctly after init, before any step, but most broke at
  the first record after a step, three of four after a single step: from then
  on the read word arrived about five clocks late or as the neighbouring word.
  Resetting and re-initialising the SDRAM controller (power-up wait,
  PRECHARGE, refresh, MRS) did not bring them back, so the fault is on the
  FPGA's clock side, not in the chip. With the phase fixed in the IP and no
  writes on the bus, every launch passed.
- Registering the SDRAM outputs in the I/O cells. Packing the command,
  address and data outputs into output registers made the Quartus Pro 26.3
  fitter crash, so only `DRAM_CLK` uses the I/O cell's DDIO.

The model's constraints are the sweep models', which do not time the DQ pins
into the capture registers, so a port must still time its own read path.

### With the read timed

A capture register in the fabric cannot pass the real read check much above
90 MHz. The word is valid at the chip for tCK + tOH − tAC, which is 5.9 ns at
112.5 MHz and CAS 3, and the pins' spread between corners and the boards' own
delays take more than that. Registers in the DQ pins' own input cells can: their
path from the pad moves only about 3 ns between corners. The MiSTer shell offers
that capture to ports as
[`sys/fes_sdram_capture.v`](../sources/misteross/boards/de25nano/mister_shell/README.md)
(a `capture_clock` in the port's `fes/sdram.toml`).

With the board's 1.5 ns ([One kit is not enough](#one-kit-is-not-enough)) the
setup and hold checks at the capture registers share about tCK − 7.5 ns: 1.4 ns at
112.5 MHz, 1.1 ns at 116.7 MHz and 0.4 ns at 126 MHz. Fits of one design differ by
up to 0.5 ns there, so at 126 MHz a build passes or fails by luck, and 117 MHz is
about the most a port should plan with. The shell's fixture `mister.sdram-capture`
ran at 126 MHz until its build missed that check by 0.139 ns (25 December 2026).
It is the measured case at 112.5 MHz, faster than any port:

- The 16 capture registers run on a second output of the controller's PLL,
  the same 112.5 MHz set 7937 ps after the controller's clock in the IP. They
  sample 12.38 ns after the `DRAM_CLK` edge that launches the word.
- A register on the controller's clock takes the captured word 9.84 ns
  later (a setup multicycle of 2, hold multicycle 0). The word reaches the
  controller five clocks after the edge that puts READ on the pins, one
  clock later than a MiSTer controller's own register at CAS 3, so the
  controller's state machine waits one clock more.
- `DRAM_CLK` leaves through the pin's DDIO cell, as above.
- Quartus solved the IOPLL as N = 1, M = 63, VCO 3150 MHz, which gives the
  read paths 0.060 ns of clock uncertainty.
- The outputs have half a clock to reach the chips. At 126 MHz, 3.97 ns, they
  missed the 2.0 ns setup of the worst grade by up to 0.14 ns; against the
  fitted -6's 1.5 ns they passed, and the shell times a capture port's outputs
  with that figure. Every other port keeps 2.0 ns.

Worst slack over the four corners, Quartus Pro 26.3, with the board's 1.5 ns in
the read's setup (25 December 2026):

| Path | Setup | Hold |
| --- | --- | --- |
| `DRAM_DQ` to the capture registers (tAC 5.5 ns, tOH 2.5 ns) | +0.654 ns | +0.726 ns |
| Capture registers to the controller's register | +3.986 ns | +0.818 ns |
| Address and bank (1.5 ns / 1.0 ns) | +0.839 ns | +3.011 ns |
| Commands and masks | +0.880 ns | +3.053 ns |
| Write data | +0.931 ns | +1.119 ns |

At 126 MHz the fixture ran on kit J8G only (23 December 2026). It writes and
reads back the whole first chip for ever in bursts of four, a scan about every
two seconds, and stayed green (every scan matching) for 139 s or more, the whole
of each run, in each of four runs.

### On a PLL the core retunes

An output of a retuned PLL cannot be such a clock. The HVIO IOPLL recalibrates
when a retune changes N or M, and then all its outputs rise together, whatever
phases its IP set. The timing analysis does not know that: it signs off a phase
that is not there. This is rule 3 of the
[PLL rules](../sources/misteross/cores/fes-common/rtl/clock/README.md#pll-rules-for-de25-cores).

The Mega Drive showed it on kit J8G (24 December 2026). Its controller runs at
107.386 MHz (NTSC) or 106.407 MHz (PAL), and its capture clock was a fourth
output, 5.5 ns after the controller's in the IP. Timing closed, but every word
read was the word of the read before it, in every launch: what a simulation of
the core shows with the capture clock moved to 0 ns. Another PLL reset after the
recalibration changed nothing, nor did writing every C counter word back,
preset and VCO tap included, before that reset.

What survives is an output's high time, a count of VCO periods. The shell
therefore gives the capture clock no phase: it rises with the controller's
clock, stays high for the phase asked for, to the nearest whole VCO period, and
is inverted on its way to the capture registers. The Mega Drive asks for 7.2 ns:
17 of 22 periods (7.20 ns) in NTSC and 10 of 13 (7.23 ns) in PAL.

### One kit is not enough

The Mega Drive's first package read 5.99 ns after the controller's clock in NTSC
and 6.04 ns in PAL. On kit J8G every word was right in all 11 launches of seven
test cartridges, whose program compares the whole cartridge over and over. Kits
CBL and 461 failed with the same package. Builds that differ in nothing but
the read time, started more than 40 times on those two kits (24 December 2026),
show where the word arrives there. The probe compares every word the 68000 reads
with what the cartridge file holds:

| Read, after the `DRAM_CLK` edge that launches the word | On CBL and 461 |
| --- | --- |
| 10.48 ns | black picture, 6 words in 10 wrong |
| 10.58 ns | nothing readable, about 1 word in 120 wrong |
| 10.64 ns | a few errors, about 1 word in 20,000 wrong |
| 10.74 ns, 10.86 ns | right |
| 11.85 ns, 11.93 ns | right in 12 of 12 starts, soon after a package with the earlier read was wrong there |

A wrong word always had zeros where ones belong, never the other way round: the
rising edges come late. The same builds pass the timing analysis with 0.9 ns of
setup to spare. Its slowest corner has the word at the capture registers 9.69 ns
after that edge, about 1 ns before it is there on those two kits. The analysis
knows no delay for the board's traces and no load on the FPGA's pins (0 pF in the
fit report), and tAC is the data sheet's for a chip without load (note 2 to the
AC table; the test load of 30 pF is given beside it).

The chips' drive strength is not the reason. A MiSTer controller never loads the
extended mode register, and the data sheet gives no value for it after power-on.
A core that asks for full strength ran first on both kits (the RAM tester for
64 s on 461, the Amiga on CBL), and the package with the early read stayed just
as wrong right after it. Ports load the register all the same, as the data
sheet's power-up sequence does.

At 7.2 ns the word is taken 11.85 ns after that edge in NTSC and 11.93 ns in PAL.
That is 1.2 ns later than the latest read that still got a wrong word, and 1.1 ns
before the earliest time the next word can replace it.

So for a port that reads the board SDRAM:

- Test it on every DE25 kit, not on one.
- The MiSTer shell's setup check adds 1.5 ns to tAC (`SDRAM_BOARD_NS`): the 1 ns
  above and a reserve. A read as early as the Mega Drive's first one now fails
  its build. Hold is checked without it, because J8G's word is not late. The RAM
  tester and the native cores have constraints of their own and don't have it.

Worst slack over the four corners at 7.2 ns, Quartus Pro 26.3, a 9.311 ns clock,
before the check had the board's 1.5 ns:

| Path | Setup | Hold |
| --- | --- | --- |
| `DRAM_DQ` to the capture registers | +2.214 ns | +1.148 ns |
| Capture registers to the controller's falling edge, 6.77 ns later | +0.209 ns | +4.572 ns |

## Rows and refresh

A controller that is right on a MiSTer can still break these chips' rules. The
chips of MiSTer's larger boards (Alliance AS4C32M16SB) want 60 ns (-6) or 63 ns
(-7) from an AUTO REFRESH to the next command, the DE25's want 80 ns. Several
MiSTer controllers also close a row too early for tRAS, or open the next one too
soon for tRP, tRC or tRRD, and upstream's Neo Geo refreshes too seldom. No build check
sees this: the shell times the pins, not the order of the commands. No wrong
picture is known from it, so a kit test does not find it either.

Run the port's controller on the shared chip model before its pin goes in
([`fes_sdram_chip.v`](../sources/misteross/cores/fes-common/sim/sdram/fes_sdram_chip.v),
which counts `violations`):

- One model a chip, on the controller's command pins beside the bench's own
  memory. `CLK_PS` is the period of the fastest clock the port sets,
  `EXPECT_EMRS` 1, and `T_INIT_PS` 0: the chips have had their power long before
  a core is loaded.
- Drive it with the core's own mix: loads, reads of every channel, writes,
  read-change-writes and refreshes, with and without pauses. Zero violations is
  the pass, apart from "refresh rate" (next point).
- Count the refreshes in 64 ms: each chip wants 8192. A core that refreshes in
  the vertical blank only gets a "refresh rate" line every frame however many it
  sends, so count them over whole frames there.
- Run a changed controller beside the old one on the same requests: the same
  words, and none later than the core can wait. The same words alone say nothing
  about the data sheet.

What costs no time in most controllers: auto precharge on the last READ of a
burst only; a single read or write without it, and a PRECHARGE of its own once
tRAS is over; two more idle clocks after a refresh; a refresh that waits for an
access whose row closes by itself. Where a request often follows a write, let low
address bits pick the bank: the next row is then mostly in another bank, and it
opens while the first one closes.

Never make up for a later start by handing a word over sooner. The core may use
the rest of a burst earlier than the bench does. A PSX controller gave the CPU
the first word of a cache line two clocks before upstream does. The bench, which
read each line from front to back, found every word right, and the console stayed
black: the CPU also jumps from a line's first word to its last, which was not in
the cache yet
([record](validation/2026-12-25-de25-port-kit-tests/summary.md#psx-black-with-the-first-row-timing)).
So run a changed controller under the core's own CPU as well, with jumps inside a
line.

## Where the figures live

- [`parts.toml`](../sources/misteross/cores/fes-common/rtl/sdram/parts.toml):
  every IS42/45VM16320G grade, with `t_ac_ps` and `t_oh_ps`. The
  `de25-board` entry names only the fitted -6. Use this, not your own copy.
- [`fes_sdram`](../sources/misteross/cores/fes-common/rtl/sdram/README.md) and
  its DE25 PHY `fes_sdram_de25`: the native controller. Its timing defaults
  are the `de25-board` entry; `tests/test_fes_sdram_de25.py` keeps them equal.
- The managed DE25 RAM tester (`ramtest_managed/build.py`, `READ_WINDOW_PS`)
  and the MiSTer shell (`mister_shell/build.py`, `SDRAM_CAS` and
  `SDRAM_TOH_NS`) constrain `DRAM_DQ` with the -6 tAC and tOH. Their tests
  keep them equal to `parts.toml`. The shell adds the board's share
  (`SDRAM_BOARD_NS`) and refuses a port controller clock above 100 MHz at
  CAS 2 or 166.667 MHz at CAS 3. The outputs' setup is 1.5 ns in the RAM
  tester's SDC and, for a port read through the shell's capture, in
  `mister_shell/build.py` (`SDRAM_CAPTURE_SETUP_NS`); the shell's SDC keeps
  the worst grade's 2.0 ns for its other ports.
- MiSTer ports describe their controller's read in
  their fork's `fes/sdram.toml` ([MiSTer ports](mister-ports.md), the
  [shell README](../sources/misteross/boards/de25nano/mister_shell/README.md));
  the shell writes the read constraints from it.
