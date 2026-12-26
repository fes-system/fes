# fes_sdram

A small, fast, vendor-neutral controller for 16-bit SDR SDRAM, shared by the
boards: slice S1 of the shared memory controller plan,
archive DeanoC/fes#2451. The DE10 RAM tester
(`fes.ramtest`) uses it through the DE10 PHY since S2, and the managed DE25 RAM
tester through the DE25 PHY since S3.

[`fes_sdram.v`](fes_sdram.v) is only the command scheduler. It contains no FPGA
primitive. Each board supplies a PHY wrapper in its shell, which:

- forwards the SDRAM clock;
- registers or packs the pins;
- captures read data and drives DQ.

The wrapper tells the controller how many register stages it adds between the
controller's command registers and `sd_dq_in` (output plus input stages)
through `PHY_READ_EXTRA`.

## DE10 PHY: `fes_sdram_de10`

[`fes_sdram_de10.v`](fes_sdram_de10.v) is the MiSTer SDRAM addon's PHY around
the controller:

- **Pins.** Two chips on one chip-select pin (the second chip's select is
  inverted on the module), DQM on A11/A12.
- **Clock and commands.** `SDRAM_CLK` is forwarded from the falling edge of
  `clk`. Command, address and DQM pins each have a pad output register; DQ
  has its output and output-enable registers in the pad too.
- **Read capture.** The pad input register samples on `cap_clk`.
  `READ_SAMPLE_PS` sets when, after the chip edge that launches the word;
  the board sets it from timing analysis of its pins (the RAM tester's
  `top.v`, at 100 MHz 14.167 ns). `CAPTURE_PS`, the board PLL's `cap_clk`
  phase after `clk`, must equal that time modulo a clock, or elaboration
  fails. A second `cap_clk` register takes the word into the fabric. If
  the phase leaves less than `HOP_PS` before the next `clk` edge, a third
  register on `clk`'s falling edge hands it over. `PHY_READ_EXTRA` follows
  from the capture edge and that stage (the PHY's header comment has the
  arithmetic); the tester's 100 MHz build takes the word three clocks after
  the capture edge.
- **Timing defaults.** The `de10-addon` composite in [`parts.toml`](parts.toml);
  `tests/test_fes_sdram_de10.py` keeps them equal.

On Cyclone V the open-row policy's one-clock row lookup does not meet 100 MHz
(Quartus 17.0.2: Fmax 84 MHz in `fes.ramtest`). With `OPEN_ROW=0` the same
build passes every corner. `fes.ramtest` therefore runs close-page until the
lookup is pipelined.

## DE25 PHY: `fes_sdram_de25`

[`fes_sdram_de25.v`](fes_sdram_de25.v) is the DE25-Nano board SDRAM's PHY:

- **Pins.** Two ISSI IS42VM16320G-6BLI chips on separate chip selects
  (`CS_BROADCAST=1`), with their own DQML/DQMH pins. CKE stays high through
  the power-up wait, and the extended mode register is programmed after the
  mode register (full drive strength, all-bank PASR), as the parts require.
- **Clock and capture.** The SDRAM clock pin is the inverted controller
  clock, so the chips sample each command half a clock after the
  controller's command registers launch it. Read data is captured on the
  controller clock's falling edge, at the chip edge that ends the word, and
  the controller takes it on the next rising edge (`PHY_READ_EXTRA=0`). The
  shell owns the DQ tristate. This is the scheme the old `fes_de25_sdram`
  used at the managed tester's 52.222 MHz machine clock; faster rates are
  the S3 sweep's.
- **Timing defaults.** The `de25-board` entry in [`parts.toml`](parts.toml),
  the fitted -6 grade ([DE25 board SDRAM](../../../../../../docs/de25-sdram.md));
  `tests/test_fes_sdram_de25.py` keeps them equal.

[`fes_sdram_de25_avalon.v`](fes_sdram_de25_avalon.v) puts the PHY behind
`fes_de25_sdram`'s Avalon-MM port, so that controller's clients move without
changing their side: byte addresses (bit 26 picks the chip), read bursts
requested beat by beat, write bursts whose later beats carry only data, one
write response per burst a clock after its last column command, and reads
held off while a write burst is open. The managed DE25 RAM tester uses it.

## Interface

| Port | Meaning |
| --- | --- |
| `req_valid`/`req_ready` | One request per handshake. `ready` is a register plus `stop`, never a combinational function of `req_valid`. |
| `req_write`, `req_addr`, `req_wdata`, `req_be` | A request moves `BURST` consecutive halfwords. Beat 0 is `[15:0]`; `req_be` has two bits per beat. |
| `rd_valid`, `rd_data` | Read data, in request order. |
| `wr_ack` | A write's column command has issued; its data is committed to the pins. |
| `stop`, `busy` | `stop` refuses new requests and everything already accepted completes. `busy` is high while any accepted request or its data is in flight. |
| `refresh_allow` | With `REFRESH_WINDOW=1`, an owed refresh is decided only on a clock with `refresh_allow` high and no request waiting. Otherwise not looked at: tie it high, or leave it open as the Dreamcast does. |
| `refresh_owed` | Refreshes owed now, for a client that must make room for them before `REFRESH_POSTPONE`. Leave it open otherwise. |
| `ready` | Initialization is complete. |

The address is in `BURST`-halfword units. It is `{chip, row, bank, column}` by
default, so a linear stream fills a row in each bank in turn. With
`BANK_LOW=1` it is `{chip, row, column, bank}`, so consecutive requests rotate
through the banks.

## Parameters

Timing comes from the datasheet, in picoseconds. The controller turns it into
clock counts at elaboration, rounding up, so a rate change is a parameter
change. `CLK_PS` is the clock period rounded down. [`parts.toml`](parts.toml)
holds the part tables. Each entry cites its datasheet by SHA-256 and table:
the ISSI IS42/45VM16320G on the DE25 (the -6 grade is fitted), and the Etron EM63B165TS and Alliance
AS4C32M16SB on DE10 addons. A composite entry takes the most demanding value
of its members: `de10-addon` for any reviewed addon part, and `de25-board`,
which names only the DE25's fitted IS42VM16320G-6.
Each ISSI grade also holds its read window (`t_ac_ps` per CAS latency,
`t_oh_ps`), which the DE25 RAM tester and the MiSTer shell constrain the
read to.

| Parameter | Use |
| --- | --- |
| `CAS` | CAS latency 2 or 3. The part's `tck_min_ps` gives the shortest period for each. |
| `BURST` | 1, 2, 4 or 8 halfwords per request. |
| `OPEN_ROW` | 1 keeps one row open per bank per chip: a row hit costs only the column command, and other banks' commands overlap. 0 closes each access with auto-precharge. |
| `CS_COUNT`, `CS_BROADCAST` | One or two chips. `CS_BROADCAST=1` precharges and refreshes both chips with one command (separate chip-select pins, DE25). 0 refreshes one chip at a time (one encoded pin, MiSTer addon). |
| `INIT_CKE_LOW`, `INIT_REFRESH_BEFORE`/`AFTER`, `EMRS*` | Power-up sequence. The defaults refresh both before and after the mode register, so either datasheet order is met. |
| `DQM_ON_ADDR` | For the MiSTer addon, whose chip DQML/DQMH pins are A11/A12. The controller drives the mask on A11/A12 on every clock except ACT and MRS, and holds ACT off while the mask matters: during the read data's two-clock DQM latency and the later beats of a write burst. `sd_dqm` carries the same mask for separate pins. |
| `REFRESH_POSTPONE` | Refreshes owed before refresh takes priority over requests. Owed refreshes otherwise run when no request waits. |
| `REFRESH_WINDOW` | 1 for a client whose requests must not meet a refresh at some moments: owed refreshes also wait for `refresh_allow`, until `REFRESH_POSTPONE` are owed. A started refresh, and the precharge before it, runs to the end, so the client keeps `refresh_allow` low from tRP + tRFC before it needs the memory. 0 (the default) ignores `refresh_allow`. |

### Timing rules the controller keeps

- **Shared column and precharge counters.** Requests run in order from one
  queue head, so a column command or a precharge waits on the newest ACT,
  write or read to *any* bank. That is never earlier than the per-bank rule
  allows, and it saves a counter set per bank.
- **Per-bank activate counter.** Activates keep their own counter per bank
  (tRP, tRC, tRFC, auto-precharge), so commands to other banks still overlap.
- **Read to write.** A write after a read waits CAS + BURST + 1 clocks: the
  chip's output, plus one release clock.
- **Reads across chips.** A read from the other chip waits one more clock, so
  one chip's output release never meets the other's first beat.
- **Auto-precharge and tRAS.** Close-page accesses never start an
  auto-precharge before tRAS; the controller does not rely on the part to
  delay it.

## Tests

`make sim-fes-sdram` (full tier) and `make sim-fes-sdram-smoke` (the CI
pull-request tier) run
[`scripts/sim_fes_sdram.py`](../../../../scripts/sim_fes_sdram.py). It builds
[`fes_sdram_bench.v`](../../sim/sdram/fes_sdram_bench.v) once per case, with:

- the controller;
- one or two [timing-checking chip models](../../sim/sdram/fes_sdram_chip.v);
- PHY output and input register stages;
- for DE10, the addon's single chip-select pin, with chip 1's select inverted,
  and the chips' DQM pins wired to A11/A12;
- for the DE25 PHY cases, the real `fes_sdram_de25` in place of the modelled
  stages, with the chips clocked by its inverted forwarded clock.

The [C++ driver](../../sim/sdram/fes_sdram_tb.cpp) checks every read against a
scoreboard. It runs, in order:

1. an address-bit walk;
2. random mixed traffic with partial byte enables;
3. timed sequential and random streams;
4. idle refresh (with `+window_period`/`+window_len`, a refresh window);
5. stop under load;
6. a final read-back.

There are three kinds of case:

- **Pass cases** cover every board rate the part tables allow, both row
  policies, BL1 and BL4, BL2/BL8 PHY corners, and the refresh window open a
  quarter of the time and never open. Each must finish with no
  timing violation, no data mismatch, no lost request and no refresh
  started outside the window.
- **Checker cases** give the controller wrong numbers: short tRCD, tRP, tRAS,
  tRFC or tWR, a long refresh interval, broadcast commands on an encoded
  chip-select pin, separate-DQM scheduling on the addon's shared pins, or a
  wrong PHY depth. The model or the scoreboard must catch
  each one. One more takes the refresh window's gate out of the controller:
  refreshes must then start outside the window.
- **Fault cases** damage the chip model: a stuck data bit, an ignored row bit,
  ignored DQM, an ignored column bit, lost writes, swapped DQML/DQMH, or a
  byte lane that is never written (lower, upper or both). Each must show up as
  data mismatches.

The DE25 PHY's own depth is checked the same way: the PHY told it takes read
data a clock late must mismatch. `boards/de25nano/ramtest/sim.py` also runs
the old controller's pin-model bench against `fes_sdram_de25_avalon`.

The results are in the
[S1 validation record](../../../../../../docs/validation/2026-11-29-fes-sdram-s1/README.md).
`make sim-fes-ramtest` also runs the DE10 PHY and the controller inside
`fes.ramtest` against the same chip model, at every rate the tester builds.
These are digital simulations. They do not establish fitting, FPGA timing, the
external IO window or board operation: S2 and S3 supply those per board and
backend.
