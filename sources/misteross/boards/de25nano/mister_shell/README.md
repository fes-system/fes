# DE25 MiSTer shell (`fes.mister-shell` 1.12)

This shell runs an upstream-shaped MiSTer core on the DE25-Nano. The core
keeps its own `emu` module and its `hps_io`. The shell stands in for
upstream's `sys_top` and carries no `sys/` of its own beyond what is in
[`sys/`](sys). [ADR 0011](../../../../../docs/adr/0011-mister-ports-as-forks.md)
records why ports are forks behind one versioned shell. The contract is
`packages/abi/fes_mister_shell.yaml`, and its programming profile is
`de25-mister-shell-v1`. Nothing here programs a kit.

## What the shell provides

- **Upstream's core-side audio filter.** `IIR_filter` (`sys/iir_filter.v`),
  which cores instantiate inside `emu`, is compiled from Template_MiSTer
  d6324f2 (`build.SYS_HELPERS`), with its nets and variables declared before
  their first use: Quartus Pro otherwise keeps `tap0`-`tap2` as one-bit
  implicit nets (Warning 16746). Its negative coefficients become integers, not
  vectors: Quartus Pro rounds a negative real in a 32-bit vector to a multiple
  of 4096 without a message, and the Mega Drive's PSG filter ran away with that.
  `sim.py --audio` has its bench. It is built into the package, so
  it needs no runtime minor. Upstream's video helpers (`video_mixer`,
  `video_freak` and the scandoubler and effects under them) are not offered:
  FES scales and places the picture itself, so a port gives the shell its
  native picture.
- **Stand-ins for upstream's arcade video.** Most arcade cores hand their
  picture to `arcade_video` and `screen_rotate`.
  [`sys/arcade_video.v`](sys/arcade_video.v) has both modules with upstream's
  ports, so those cores need no edit. `arcade_video` passes the native
  picture on, without a scandoubler, effects or gamma. `screen_rotate` uses no
  DDRAM: it puts the rotation in `FB_BASE` and ASPECT reports it (1.9). The
  build defines `MISTER_FB` for a port whose project does and whose emu top
  has a `screen_rotate`, which gives `emu` its framebuffer ports.
- **HPS link.** `fes_mister_hps_link.v` drives the core's `HPS_BUS`.
  `fes_mister_gp_crossing.v` moves each 32-bit GP word whole, in both
  directions, between the board's 100 MHz peripheral clock and the core's
  `clk_sys`. The core sees Main's GP protocol unchanged: the magic
  `0x5CA623A4` while `gp_out[31]` is low, then the strobe and ack handshake.
- **Transport.** `fes_mister_transport.v` is the HPS's MMIO view at the
  board's computer offset (0x10300). It has ID, VERSION, CONTROL (RUN holds
  the core in reset), GPO, GPI, STATUS, the session-display DISPLAY and REPLY
  registers, FAULT, PICTURE, UART, and from 1.6 FILE_DATA and FILE_COMMIT.
  From 1.7 STATUS bit 7 says the image drives both SDRAM chips, and from 1.8
  ASPECT holds the picture shape, and from 1.9 the rotation.
  From 1.10 `AUDIO_CAP_CSR` (0x38) and `AUDIO_CAP_POP` (0x3c) expose a 48 kHz
  stereo `0x4143` audio capture FIFO (`fes_audio_capture_fifo`) matching the
  PR shell's capture registers.
  A GPO write while one is in flight is dropped and recorded in FAULT, so
  the host polls `GPO_BUSY` first. Nothing here can hold the bus.
- **File data burst (1.6).** Over GP each 16-bit word of a file costs the
  host four GPO writes and two waits for the core's ack to cross back, about
  0.4 MB/s. [`fes_mister_file_burst.v`](fes_mister_file_burst.v) moves the
  handshake into the fabric instead. After sending the `0x54`
  (`FIO_FILE_TX_DAT`) command word over GP, with the file target still
  selected and its strobe low, the host writes the data words two at a time
  (FILE_DATA, the first in bits 15:0) into one of two 1024-word banks in
  M20K, then FILE_COMMIT with the bank's word count. The commit crosses to
  the core's `clk_sys` as a toggle, and the core side strobes each word into
  `hps_io` exactly as the host would: `io_din`, `io_clk` high until `io_ack`,
  low until it falls. `io_wait` (the core's `ioctl_wait`) holds each strobe
  as it holds the host's, so no core changes. One bank fills while the
  other drains. STATUS `FILE_READY` says the bank being filled is free and
  `FILE_BUSY` that a committed bank has not drained; the host waits for
  `FILE_BUSY` to clear before it touches GPO again. A FILE_DATA or
  FILE_COMMIT the shell cannot take (no free bank, a full bank, a count of
  zero or past the words written) changes nothing and sets FAULT bit 4. A
  word costs about seven core clocks, so the host's MMIO writes set the
  pace. `sim.py --file` is its bench.
  From 1.11 the shell also drains a bank while the user target is selected,
  so the words behind a `0x17` (`UIO_SECTOR_RD`) can go the same way. A PSX
  disc needs it: double speed is 0.35 MB/s of raw sectors, and the core stops
  the machine whenever a sector is late. An SD slot has no
  wait of its own, so the runtime bursts them only for a slot whose core stores a
  word on every strobe. The NES writes a save to SDRAM as it arrives, so its
  saves stay on GP.
- **Video (1.3 CPU-HDMI capture).** `fes_mister_capture.v` measures the core's
  native picture in `clk_vid` (up to `800x600`, packed as RGB565 `FV56` into a
  2-bank M20K line buffer) and streams lines in `machine_clk` into
  `fes_de25_raw_capture_dyn` and the HPS DDR capture window
  (`fes.fabric.de25-hps-window` / `fes.capture.de25-native`) so Cortex-A76 CPU
  HDMI scales, applies Screen FX/CRT, and composites overlays onto
  `fes_de25_min_scanout`. `MENU_CONTROL(index=1)` handles presenter
  suppression and `960x720` crop control.
- **Picture shape (1.8).** `fes_mister_aspect.v` moves the core's `VIDEO_ARX`
  and `VIDEO_ARY` together from `CLK_VIDEO` to the peripheral clock, and the
  ASPECT register holds them (`ARX` in bits 28:16, `ARY` in 12:0) with
  upstream's meaning: a ratio, or both 0 for the full screen, or a size in
  pixels when bit 12 of either is set. The shell only reports them. The CPU
  HDMI presenter shapes the picture.
- **Rotation (1.9).** ASPECT bits 30:29 are the rotation the core's
  `screen_rotate` asks for: 0 none, 1 a quarter turn clockwise, 2
  anticlockwise, 3 upside down. They cross with the shape, which already is
  the turned picture's. The CPU HDMI presenter turns the picture.
- **Audio.** The core's left and right 16-bit samples play on the left and
  right HDMI channels, blended as the core's `AUDIO_MIX` asks (0 separate, 1
  and 2 an eighth or a quarter of the other channel, 3 mono), with the blend
  upstream's `audio_out.v` uses. As there, a 20 kHz low-pass filter
  (`fes_mister_audio_lowpass.v`) first averages an output that switches
  faster than anyone can hear. A DC blocker (`fes_mister_dc_blocker.v`) then
  takes out the level a core rests at, which is the bottom of the range for
  one with unsigned samples (`AUDIO_S` = 0). It also hides the step a core
  makes to its running level when its game starts: sound begins 84 ms after
  the core's output first moves.
  `sim.py --audio` runs their benches.
  From 1.10 the final stereo pair also crosses into `clk_sys` through a
  closed-loop toggle handshake and feeds a 2048-deep 48 kHz `0x4143` capture
  FIFO (`AUDIO_CAP_CSR` `0x38`, `AUDIO_CAP_POP` `0x3c`) for network audio.
- **Clocks.** `CLK_50M` is the board's 50 MHz `CLOCK1_50` itself, as a
  core clock. The machine PLL (`machine_pll.ip`) on that pin makes the
  12.288136 MHz audio master clock (+11 ppm). The core's own `altera_pll`
  becomes an Agilex IOPLL, `fes_mister_core_pll`. Its reference is
  `CLK_50M` through the core clock network. An IOPLL in `CLOCK1_50`'s HVIO
  bank cannot feed another IOPLL that way, which is why `CLK_50M` is the pin
  and not a PLL output. It is generated by `ip-deploy` with the parameters
  the core's `rtl/pll` asked for. The board build records the achieved rates in
  `generated-ip.json`.
- **UART (1.2).** `fes_mister_uart_rx.v` receives the core's `UART_TXD`
  8N1 at upstream's default 115200 baud on the 100 MHz peripheral clock,
  through a two-register synchroniser, into a 256-byte FIFO. Reading the
  UART register takes the oldest byte (bit 31 VALID); bit 30 OVERFLOW says
  a newer byte was dropped while the FIFO was full, after the bytes it
  still holds. The flag clears on that read. A core that ties `UART_TXD` low sends
  nothing: every frame it makes has a low stop bit and is dropped. The
  other UART pins stay idle.
- **SDRAM (1.1).** The core's `SDRAM_*` drive the board's own SDRAM pins:
  the first of its two IS42VM16320G-6 chips, which has the 13-bit row,
  10-bit column, four-bank, 16-bit shape of MiSTer's SDRAM module and real
  byte-mask pins (`SDRAM_DQML`/`SDRAM_DQMH` become `DRAM_LDQM`/`DRAM_UDQM`).
  `DRAM_CS_n[1]` holds the second chip deselected, unless the port's SDRAM
  table asks for both chips (1.7, below). The core drives `DQ` and
  its output enable itself, so `DQ` is one inout from `emu` to the pins
  (`SDRAM_PADS = "bidir"` in `../machine/board.py`). Upstream forwards
  `SDRAM_CLK` through a Cyclone V `altddio_out`, which Agilex 5 lacks;
  [`sys/altddio_out.v`](sys/altddio_out.v) stands in for it in the one form
  upstream controllers use, the inverted controller clock. The core's own
  source is not edited for it. `mister-shell-clocks.sdc` declares
  `DRAM_CLK` from that cell and constrains the command, address and write
  pins against the chip's data sheet. The read is the port's: see below.
- **SDRAM read timing.** Which CAS latency the controller programs and which
  edge takes the word are the core's own design, so a port that drives
  `SDRAM_*` declares them in a reviewed table in its fork,
  `fes/sdram.toml`:

  ```toml
  version = 1
  cas_latency = 2        # 2 or 3, as the controller's mode register sets it
  read_clock = 3         # controller clocks from the edge that puts READ on
                         # the pins to the edge whose register takes the word
                         # (2.5 = a falling-edge register)
  controller_clock = 0   # the core PLL output that clocks the controller
  chips = 2              # optional, 1 if absent (1.7): both board chips
  capture_clock = 1      # optional: the core reads through the shell's
                         # capture, clocked by this core PLL output
  forwarded_clock = 3    # optional: the core PLL output altddio_out forwards,
                         # when it is not the controller's clock (a table
                         # has this or capture_clock, not both)
  ```

  `forwarded_clock` is for a core that gives the chip a phase of its own (N64:
  62.5 MHz at 3.556 ns). It is an output at the controller clock's rate and
  half duty, in a PLL that is not retuned, and the word is taken on a rising
  edge. `DRAM_CLK` then follows that output, and the read's multicycle goes to
  the controller's clock, found by its output index.

  With `chips = 2` the component's `SDRAM_CHIPS` parameter is 2 and the
  core's `SDRAM_nCS` picks one of the two chips, as on MiSTer's 128 MB
  module: `DRAM_CS_n[0]` is `nCS` and `DRAM_CS_n[1]` its inverse. Upstream's
  two-chip controllers (Neo Geo's `sdram.sv`) drive `nCS` as address bit 26
  and run init and refresh on each chip in turn. Every other pin, `DQM`
  included, is already shared by the two chips on the board, so the pins'
  constraints are the same at one chip or two. STATUS bit 7
  (`SDRAM_TWO_CHIPS`) tells the runtime which the image was built with, and
  the runtime then tells the core it has 128 MB (UIO `0x31`), as Main does
  for a 128 MB module.

  `build.py` writes the read's constraints from it after the shell's: the
  chips' access time for that CAS latency (tAC <= 8 ns at 2, 5.5 ns at 3, and
  tOH >= 2.5 ns, the board's IS42VM16320G-6; see
  [DE25 board SDRAM](../../../../../docs/de25-sdram.md)) on `DRAM_DQ`, and the
  multicycle to the capture edge on the controller clock (DRAM_CLK's master),
  only for registers on that edge. It refuses a port that drives `SDRAM_*`
  without a table, a table for a core that ties them off, and a controller
  clock faster than the chips allow at its CAS latency (100 MHz at 2,
  166.667 MHz at 3) in any PLL setting. The table's digest is the build parameter
  `port_sdram_sha256`. Upstream controllers take the word `cas_latency + 1`
  clocks after READ (SNES and NES: 3 at CAS 2). The hold check stays at the
  capture edge against the next DRAM_CLK edge's word (hold multicycle 0).
  Measured on the DE25 (December 2026, Quartus Pro 26.3), the forwarded
  clock's pin delay moves about 3 ns between the slow and fast corners. An
  upstream-shaped CAS 2 read at 85.909 MHz closes with +0.07 ns setup
  (Slow 100C) and +0.10 ns hold (Fast 0C); NES at CAS 3 with +1.11 / +0.33.
  At 100 MHz CAS 2 has no window. STA decides, and nothing is relaxed.
- **SDRAM read capture.** Above about 100 MHz at CAS 3 a controller's own
  registers cannot take `DRAM_DQ`: the chips hold the word for less time than
  the FPGA's pin delays spread over process, voltage and temperature (at
  Archie's 126 MHz, 4.9 ns against about 5.3 ns). A port that fast reads
  through [`sys/fes_sdram_capture.v`](sys/fes_sdram_capture.v) instead. Its
  fork changes three things, each marked `// FES:`:

  1. its PLL gains an output at the controller's rate, with the phase the
     pins are sampled at;
  2. its controller instantiates `fes_sdram_capture` (`capture_clock`,
     `clock`, `SDRAM_DQ`, `data`, and `FALLING` 0 or 1) and reads `data`
     where it registered `SDRAM_DQ`;
  3. its `fes/sdram.toml` names that PLL output as `capture_clock`, and its
     `read_clock` becomes the edge of the module's hand-off register.

  The module takes the word in the DQ pins' own input registers on the
  capture clock, where the delay spread is smallest, and hands it to one
  register on the controller's clock: rising edge, or falling with
  `FALLING = 1` (a `read_clock` with a half). The hand-off takes the word of
  the capture edge at least half a clock and less than a clock and a half
  before its own edge. From the table and the PLL's settings `build.py`
  works out which capture edge samples the pins and writes both steps'
  constraints: the chips' tAC and tOH on `DRAM_DQ` with the setup multicycle
  to that capture edge (hold multicycle 0), and, when the hand-off is a
  clock or more, a setup multicycle of 2 from the capture registers to the
  hand-off register with its hold multicycle stated as 0, the default, so
  that the hold check keeps the next capture's word behind it. It writes no
  false path and no delay of its own, and the generated comment states the
  sample point and the hand-off in nanoseconds. For such a port it also
  times the SDRAM outputs' setup against the fitted -6 grade's 1.5 ns in
  place of the shell's worst-of-grades 2.0 ns, which half a clock at
  126 MHz does not leave at the pins; their hold, and every other port's
  outputs, stay as the shell's SDC has them.
  It refuses a `capture_clock` beside a `forwarded_clock` (the sample point
  is worked out for a pin clock that is the controller's, inverted), a PLL
  the plan does not build with both clocks on one IOPLL, an output that is not the controller's rate at
  half duty, a capture edge within 2% of a clock of an edge it is timed
  against, a core and a table that do not agree (no instance or more than
  one, an instance without the key, `FALLING` against `read_clock`), and, in
  the fit, any other reader of `DRAM_DQ` or of the capture registers.
  For such a port `SDRAM_CLK` leaves through the pin's own DDIO cell
  ([`sys/altddio_out_cell.v`](sys/altddio_out_cell.v), staged as
  `sys/altddio_out.v`), as in the RAM tester's 126 MHz build; every other
  port keeps the fabric cell. A word read this way reaches the controller
  later than upstream's own register would have it: at 126 MHz and CAS 3 the
  fixture's hand-off is 5 clocks after READ where an upstream controller
  reads at 4, so the fork's state machine waits one clock more.
  `sim.py --capture` is its bench; the fixture is `sim/sdram_capture`.

  The PLL may be one the core retunes between NTSC and PAL (Mega Drive's
  107.386 and 106.407 MHz). Such a PLL is an HVIO IOPLL, and it recalibrates
  at the end of every clock change and, behind a first stage, once after
  start-up. All its outputs then rise together: a phase set in its IP is gone,
  while the timing analysis still counts on it
  ([what the kit showed](../../../../../docs/de25-sdram.md#on-a-pll-the-core-retunes)).
  So the shell gives this capture clock no phase. The output rises with the
  controller's clock and stays high for the phase the core's `altera_pll` asks
  for, to the nearest whole VCO period, and the PLL wrapper inverts it: the
  core still gets a clock that rises there. `build.py plan` prints the phase
  asked for and the one built. The analysis takes a duty cycle in whole
  percents, so the generated constraints give the difference up in both steps
  of the read, in setup and in hold.

  That high time is a count of VCO periods in the output's C counter word, so
  the plan gives every setting of `fes/pll_reconfig_profiles.json` the same C
  counters: a retune moves only N and M, and the bridge never writes a C word.
  Every period, and the high time, is then longer by one ratio in the slower
  setting. The fit times the PLL's own setting, which must be the fastest, and
  every check of the read gains time in the slower ones except the hold at the
  pins, whose loss the generated constraints take off tOH. `build.py` refuses
  settings without common counters, a setting faster than the PLL's own, a
  controller clock with a phase, and a hand-off more than a clock after the
  capture edge (its hold would shrink too; use the edge half a clock earlier).
- **PLL phases.** An output of the core's PLL may ask for a phase only when the
  plan is one IOPLL (`build.py plan` says `mode: single`), as N64's and PSX's
  forwarded SDRAM clocks do. Every other plan has an IOPLL that recalibrates,
  after start-up or at a retune, and drops its phases while the timing analysis
  still counts on them. `build.py` refuses such a phase, except the capture
  clock's above. Upstream's offset for `CLK_VIDEO` is for an analogue output;
  behind the shell ask for 0 ps.
- **DDRAM (1.4).** The core's `DDRAM_*` reach the same 256 MiB HPS DDR
  window the kernel grants for capture (`fes.fabric.de25-hps-window` 1.0),
  through the shell's one 128-bit window master. Upstream's map is kept: a
  `DDRAM_ADDR` is a 64-bit word address, and its byte address less
  `0x30000000` is the window offset, so a core that uses
  `{4'b0011, offset[27:3]}` as upstream's do needs no edit. Bursts, byte
  enables, `DDRAM_BUSY` as waitrequest and in-order `DOUT_READY` with no
  backpressure behave as on a DE10.
  [`fes_mister_ddram.v`](fes_mister_ddram.v) takes them in the core's own
  `DDRAM_CLK` into dual-clock FIFOs; it accepts a read only when the return
  FIFO is sure to hold all of it. [`fes_mister_window.v`](fes_mister_window.v)
  in `machine_clk` checks each command, packs 64-bit words into 128-bit beats
  (the half a burst does not cover is masked on a write and dropped on a
  read), splits it at 4 KiB, rebases it on the grant and shares the master
  with capture, a write burst at a time. The bridge may reorder a read and a
  write, so a DDRAM read waits for the earlier DDRAM writes it shares a beat
  with, and passes the rest and capture's; a DDRAM write waits for all read
  data. Capture keeps its slots at window offsets `0x0A00000-0x0FFFFFF`,
  where every DE25 runtime reads them, so DDRAM offsets in that range are
  moved to the window's top 6 MiB: a core sees one contiguous 250 MiB from
  `0x30000000` to `0x3F9FFFFF`. A DDRAM command past that, or without a grant,
  is never issued and latches the window's
  fault (port bit 1), and the core waits on it, as a pc386 port does. A hold
  (RUN clear, or a fresh grant) finishes a DDRAM write burst on the master
  with byte enables cleared, drops read data still owed and flushes the
  FIFOs; the core is in reset meanwhile. The window is about 50 MHz x 128
  bits, through the F2SDRAM bridge, so a read waits several hundred
  nanoseconds where a DE10's DDR3 answers in about a hundred: a core that
  stalls on each read runs slower. A one-word read with no other read owed
  therefore fetches its whole 32-byte line, and the reads that follow take the
  line's other words at once. Each kept word is given once, a write to the line
  drops it, and it lasts 511 `DDRAM_CLK` clocks at most, so a core that polls a
  word the HPS writes still sees the change. `sim.py --ddram` is its bench.
- **DDRAM on the FPGA's own memory.** The board has 1 GiB of LPDDR4 wired to
  the FPGA alone. A port whose core waits on every DDRAM read (N64) asks for
  it with a reviewed `fes/ddram.toml` in its fork:

  ```toml
  version = 1
  memory = "fpga"
  clock = 2      # the core PLL output that is DDRAM_CLK
  ```

  Its optional `single_pll_ppm = N` builds the core's `pll` as one IOPLL, with
  every output within N ppm of the core's setting. The two-stage plan the
  shell picks for exact clocks (PSX) has twice the clock uncertainty, which can
  fail the memory controller's own hold limit in the `DDRAM_CLK` domain. The
  number is a reviewed statement that the core runs right that far off; a plan
  further off is refused. `build.py plan` prints the result. Clock names change
  with the plan (`pll|fes_mister_core_pll_outclkN` in place of
  `pll|u_s2|fes_mister_core_pll_s2_outclkN`), so rows of the port's
  `fes/signoff.toml` that name them change with it.

  [`fpga_ddr.py`](fpga_ddr.py) then builds the shell with
  [`fes_mister_lpddr.v`](fes_mister_lpddr.v) in place of `fes_mister_ddram`.
  It is an AXI4 manager, 256 bits wide, in the core's own `DDRAM_CLK`, wired
  straight to the vendor's memory controller in the board top
  ([`fes_mister_lpddr_board.v`](fes_mister_lpddr_board.v)), so a read crosses
  no clock and no interconnect. A read waits only for earlier writes to the
  same beats, and a write only for earlier reads of them. The core's port is
  the same; its byte address below 1 GiB is the memory's. `DDRAM_BUSY` stays
  high until the memory has calibrated, and a hold completes what the core has
  sent before the shell reports itself drained. `DDRAM_CLK` must come from a
  PLL that is never retuned.
  [`fes_mister_lpddr_calibration.v`](fes_mister_lpddr_calibration.v) reads the
  controller's calibration status until it is set. It runs in `machine_clk` on
  the machine's reset, which the component passes out with the conduit, so the
  board gains no second reset synchronizer in that clock.

  **The HPS cannot reach this memory.** A core whose host loads files straight
  into DDRAM, or reads them back, must not ask for it. Capture keeps the HPS
  window either way. A port without the file has none of this in its build: the
  same sources, pins and constraints as before. `sim.py --fpga-ddr` runs
  the benches. The one Design Assistant finding the memory controller brings
  (its own minimum-delay constraint) is in the shell's reviewed table,
  [`signoff_bases.py`](signoff_bases.py), which no other port's report matches.

## What a port may contain

`port.py` reads a port the way upstream's Quartus project does: its
`files.qip`, its `rtl/pll` parameters and its own SDC. `build.check_port(tree)`
returns every reason the shell refuses a port. The build, the port farm's
`--check-only` and a fork's CI all call it, so the rules are in one place.
A port must meet all of these:

- Every file `files.qip` names exists in the tree.
- There is no `sys/` directory and no `build_id.v`. The shell writes both.
- If the project file beside the emu top (`PSX.qsf` beside `PSX.sv`) names
  `VHDL_INPUT_VERSION`, it names one, `VHDL_1993` or `VHDL_2008`. The shell
  compiles the project's VHDL to that standard, as upstream's Quartus does;
  with none named, Quartus reads VHDL-93.
- Active `VERILOG_MACRO` assignments in that project file are checked:
  `MISTER_FB` (with `screen_rotate`) enables the shell's framebuffer ports;
  upstream `sys/`-only options (`MISTER_DEBUG_NOHDMI`,
  `MISTER_DISABLE_ADAPTIVE`, `MISTER_DISABLE_ALSA`, `MISTER_DISABLE_HQ2X`,
  `MISTER_DISABLE_YC`, `MISTER_DOWNSCALE_NN`, `MISTER_ENABLE_YC`,
  `MISTER_SMALL_VBUF`) are ignored because the shell replaces `sys/`;
  `MISTER_FB_PALETTE`, `MISTER_DUAL_SDRAM`, `MISTER_FB`/`QUARTUS` values other
  than `1`, conflicting definitions, and unsupported Tcl expressions are
  refused by `check_port`. Any other active macro (such as a core's own
  `MISTER_K503=1`) is passed through to Quartus and Verilator and recorded in
  the build's external identity (`port-project/VERILOG_MACRO`).
- There is exactly one Verilog instance of module `pll`, whose reference is
  `CLK_50M` at 50 MHz. The DE25 GHRD already has a module named `pll`, so the
  shell renames that one instance to `fes_mister_core_pll`. In `auto` mode,
  `build.py` keeps a single integer-N IOPLL when all outputs fit within
  50 ppm on Agilex 5 (`A5EB013BB23BE4SCS`), with the plan's own dividers so
  that clock ratios stay exact, and otherwise selects either two
  cascaded integer IOPLLs (`fes_clock_cascade_ctrl`) or single-output HVIO
  `C <-> C+1` divider modulation (`fes_hvio_cdiv_mod` + `fes_dps_hvio_avl`).
  The DE25 has one IOPLL location that drives another over the dedicated
  cascade path, and the GHRD's own PLL holds it, so a cascade's first stage
  runs at twice the second's reference and `mid_div` halves it onto the core
  clock network, as for an HVIO first stage below. The second stage is an
  HVIO IOPLL too: with `permit_cal` it has no placement that takes a core
  reference (PSX), so it leaves configuration uncalibrated, and
  `fes_pll_reconfig_hvio` (`RECAL_ON_INIT=1`, no profiles) resets and
  recalibrates it once the first has locked, holding `locked` until then.
  A recalibration can end without a lock, so it starts again until the PLL
  locks, 50 ms an attempt; the runtime waits 10 s for the core's first answer.
  PSX's 1x/2x/3x clocks come to 1.1 ppm.
  If the port exposes `reconfig_to_pll` / `reconfig_from_pll` and one
  `pll_cfg` instance, the shell selects `hvio-reconfig` mode, renames
  `pll_cfg` to `fes_mister_core_pll_cfg` (`fes_pll_reconfig_hvio`), and
  packs the HVIO `core_avl_*` control signals across the 64-bit conduits;
  ports using `fractional_vco_multiplier = "true"` with dynamic reconfig
  supply their Cyclone V `K` -> `targets_hz` table in
  `fes/pll_reconfig_profiles.json` (or `--reconfig-profiles`).
  When the HVIO IOPLL alone, fed by `CLK_50M`, misses any setting by more
  than 50 ppm, a fixed first IOPLL (`fes_mister_core_pll_s1`, behind
  `fes_clock_cascade_ctrl`) makes its reference instead:
  `pll_calc.best_retune_cascade` picks the frequency that brings every
  setting closest. Quartus cannot cascade an IOPLL into an HVIO IOPLL, so the
  first stage runs at twice that reference, a fabric register (`mid_div`)
  halves it and drives `u_hvio.refclk` over the core clock network. Because `u_hvio` leaves
  configuration before `u_s1` locks, `u_reconfig` (`RECAL_ON_INIT=1`) runs a
  full reset and recalibration on `u_hvio` once `s1_ready` rises (and on any
  `s1_ready` re-assertion) and gates `locked` behind `init_done`. The first
  stage uses normal compensation and the HVIO IOPLL direct, which keeps the
  core's clocks near where one HVIO IOPLL on `CLK_50M` puts them; NES comes to
  24.5 ppm (NTSC) and 14.1 ppm (PAL). A setting still more than 200 ppm off is
  refused. A port whose IOPLLs would not all fit with that first stage writes
  `"first_stage": false` in the object form of its profiles file and keeps one
  HVIO IOPLL on `CLK_50M`: PSX's cascade already takes the IOPLLs the core
  clock network can feed, and its video clock comes to -167 ppm (NTSC) and
  +32 ppm (PAL).
- A port may carry a second PLL module, `pll2` in `rtl/pll2.v` and
  `rtl/pll2/` (1.5), with exactly one instance and the same rules. The shell
  renames it to `fes_mister_core_pll2` and plans its IOPLLs on their own
  (`fes_mister_core_pll2_s1`, `_s2`, `_hvio`), so a core can retune one clock
  without stopping the others: PSX retunes its video clock between NTSC
  (53.693175 MHz), PAL (53.203425 MHz) and fast forward (85 MHz) while its
  CPU clocks run on. One of `pll` and `pll2` at most has reconfig ports, and
  the core's one `pll_cfg` retunes it; `fes/pll_reconfig_profiles.json` and
  `--reconfig-profiles` describe that module's settings. `--pll-mode` and the
  SDRAM table's `controller_clock` refer to `pll`. `build.py plan` prints
  each module's plan. The shell's SDC makes `pll`'s and `pll2`'s clocks
  asynchronous groups, as upstream's separate oscillators are: each crossing
  between them is then a CDC finding that the shell's or the port's reviewed
  table must name. The link takes the core's `VGA_VS` (on `CLK_VIDEO`, a
  `pll2` clock in such a core) through its own synchroniser.
- These wrapper renames are the only edits the shell makes to a port's
  source.
- A core that drives `SDRAM_*` forwards `SDRAM_CLK`
  through exactly one `altddio_out`, width 1 with `datain_h` 0 and
  `datain_l` 1, enabled and never cleared: the form every upstream SDRAM
  controller has.
- A port that drives `SDRAM_*` has a reviewed SDRAM table (above).
- No `always` block declares a variable with an initial value. Quartus Pro
  26.3 applies that value on every clock, with or without `static`, so the
  register holds nothing. Declare it at module level instead.
- The port's own SDC says nothing beyond `derive_pll_clocks` and
  `derive_clock_uncertainty`. Upstream constraints name `sys_top` paths and
  cut clock groups wholesale. Every crossing the shell adds is named in
  `mister-shell-clocks.sdc` instead.
- A port whose core needs constraints of its own (a multicycle on its SDRAM
  reads, a false path into one of its synchronisers) has them reviewed in
  its fork as `fes/port.sdc`, beside its signoff table `fes/signoff.toml`. The
  build appends that file to the shell's constraints, so it names the core's
  nodes as `"${base}|emu|..."`, and records its digest as the build
  parameter `port_sdc_sha256`. It names nodes inside `emu` only, and never
  the SDRAM pins (`DRAM_CLK`, `DRAM_DQ`): the shell times those.
- A package is refused when Quartus's synthesis report says a net lost its
  driver: a name used before its declaration (Warning 16746) anywhere, or an
  undriven net (16788) outside the port's own files. Verilator accepts both,
  and the hardware then reads nothing. Declare each net before its first use.

## Building

`build.py` turns a port into a board-machine spec for
[`../machine/board.py`](../machine/board.py). It has a diagnostic CLI:

```sh
python3 boards/de25nano/mister_shell/build.py build --port <tree> \
  --core-id mister.<name> --vendor-archive <DE25 resource package>
```

Before a fit, `plan` prints the clock plan the shell would build and how
close each output comes, in each retune setting, in a second and without
Quartus. `check` lists every reason the shell would refuse the port.

```sh
python3 boards/de25nano/mister_shell/build.py plan --port <tree>
```

The farm producer is `../producers/build_mister_port_package.py`. It reads
`fes/port.toml` and the licence gate, and calls `authenticate`,
`create_build_record(..., port=...)` and `build_port` here. The build
record's `parameters.port` is the port's provenance. The package manifest
names ABI `fes.mister-shell` 1.12 and the shell's interfaces. Its build
record's `guest_memory` is `board-sdram` for a core that drives `SDRAM_*` and
`core-block-ram` otherwise. The runtime runs a package on any image of the
same major whose VERSION minor is at least the one the package declares.

`PARENT_SHA256` pins the peripheral subsystem Qsys generates for the shell.
The shared FIFO reset derivation refuses any other parent, so an RTL or Qsys
change that moves it needs a new review.

## Bench

`sim.py --file` puts the transport, GP crossing, file burst and HPS link in
front of the shell's `hps_io` (`sim/file_bench.v`, `sim/file_tb.cpp`), WIDE
and 8-bit, with the core's clock at 21.48, 96 and 142.9 MHz against the
transport's 100 MHz. Files of 1 to 40000 words go both ways a runtime sends
them, a word a GP handshake and by burst, while the core's `ioctl_wait`
stalls at random; every word must reach `ioctl_*` in order at the addresses
`hps_io` counts. The runtime's keyboard commands must each make the right
`ps2_key` change and leave whole on the PS/2 lines, a full FIFO included. Its mounts must reach the
slot they name, and 1 and 32 blocks must cross whole each way. It also checks each burst refusal and that both banks wait
until the host selects the file target.

`sim.py` runs `Template_MiSTer` behind the shell in Verilator (`sim/`). It
drives the host side the way the runtime does and checks the magic, the
CONF_STR read over user I/O 0x14, the status word, and the 720p raster with
the native picture placed in it.

`sim.py --sdram` runs the shell's own fixture core (`sim/sdram_probe`, a
port the shell's check accepts) on a model of the board's SDRAM chip
(`sim/sdram_tb.cpp`). It checks that the pins carry the core's commands,
addresses and masks, that DQ passes both ways through the one inout and is
never driven from both ends, that the second chip stays deselected (or, in
its second run with `SDRAM_CHIPS` 2, takes the inverse of `nCS`, and STATUS
says so), and that
`DRAM_CLK` is the core clock inverted. The model answers with zero delay:
the pins' real timing is STA's and the kit's. The probe runs twice, at 40 MHz
and, after it retunes its PLL through `pll_cfg` with a K profile, at 43.33 MHz
(an M change, so the bridge resets and recalibrates the PLL), and counts each
pass's clock against `CLK_50M`. Its verdict goes out once on `UART_TXD`
("SDRAM probe: match" or "mismatch"). On a kit its picture is blue while
running, green when both passes matched at their rates and red otherwise, with
its state bits in bands down the left. It is built as `mister.sdram-probe`,
with reviewed constraints and an empty signoff table in its own `fes/`
folder, as a kit-test package only.

`sim.py --capture` runs the read capture's bench (`sim/capture_tb.cpp`): the
capture fixture's controller (`sim/sdram_capture/rtl/scan.sv`, CAS latency 3,
bursts of four) reading through `sys/fes_sdram_capture.v`, with the
controller's clock, `DRAM_CLK` and the capture clock at their real phases and
a chip model that drives each word when a real chip would, moved by the
board's delays, and junk between words. The model also checks the power-up
sequence, both mode registers, tRCD, tRAS, tRC, tRP, tWR and tRFC in clocks
at 126 MHz, and that a refresh comes often enough. Two scans must match; a
second run with the chip's words a clock late must end in a mismatch. It then
elaborates the whole fixture behind the shell. On a kit the fixture
(`mister.sdram-capture`) scans the whole first chip for ever, about two
seconds a scan, each odd scan the complement of the one before: its picture
is blue until two scans have matched, then green, and red for good from the
first mismatch; the bands down the left show the PLL's lock, two beats and
the low three bits of the scan count; `UART_TXD` says the first verdict once
("SDRAM capture: match" or "mismatch").

## Runtime

`libmister-runtime`'s `De25MisterShellCoreDriver` serves
`de25-mister-shell-v1`. Identify proves the shell's ID and that its VERSION
offers at least the minor the package declares, holds the
core in reset, reads the magic and the CONF_STR, and sets status bit 0.
Start sets RUN and clears that bit. Quiesce clears RUN. While the core
runs, the runtime drains the UART register every 20 ms and emits each line
as an `fpga` `core.uart` diagnostic event (`/run/mister-runtime.events.json`).
On an image of 1.6 or later, the data words of each `0x54` file command
go through the file burst; on an older image, a word a GP handshake. FES draws
no OSD menu. On an image of 1.12 or later the runtime opens and closes it
(the OSD target's `0x41` and `0x40`, which drive `OSD_STATUS`) to read an
arcade game's high scores: MiSTer's `hiscore.v` copies them out of game RAM
when the menu opens.
