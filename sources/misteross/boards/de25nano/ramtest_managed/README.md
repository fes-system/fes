# Managed DE25 board-SDRAM test

This development producer adds a `fes.ramtest` package for the managed DE25
computer profile. It destructively tests the **128 MiB board SDRAM**; it does not test either LPDDR bank. The text
screen names the build's SDRAM rate and CAS latency, then says `SDRAM 128M PASS`,
`FAIL`, `RUNNING`, `WAIT` or `STOPPED` in green, red, amber, blue or white. Below
that, in hexadecimal: the pattern (of eight) and address being tested, the error
count, the first error's address with the expected and read words, the bits that
have failed anywhere, and the shortest and longest read latency in controller
clocks. FPGA and HPS LPDDR are marked `NOT TESTED`. A quiet tone accompanies failure. This is a board-SDRAM test,
not whole-board acceptance or a replacement for the standalone three-bank
[JTAG diagnostic](../ramtest/README.md).

The existing scan engine performs eight write/read/byte-enable patterns and
latency samples through the shared SDRAM controller, `fes_sdram`, behind the
DE25 PHY and the old controller's Avalon port (`fes_sdram_de25_avalon`, #2451 S3). It starts fresh on each
normal computer Execution release and the controller is
ready. A Hold request stops the scan and is forwarded to the ordinary mailbox
only after accepted traffic drains. Missing memory responses keep Hold pending;
a timeout does not create drain. The existing kernel-owned display allocation,
F2SDRAM topology, and reset/epoch checks are unchanged. The package never
addresses HPS DDR as a tester. Its fixed-video/session-display route and
computer mailbox use the existing interface and programming profile.

### Read-window sweep models

The `sweep100c2`, `sweep100c3`, `sweep133c3`, `sweep150c3` and `sweep166c3`
models (`model_clocks.py`) measure where the board SDRAM's read words can be
sampled before they scan. `sweep_control.v` writes a 1 KiB block once, then
moves the read-capture clock across three whole clocks after each READ in steps
of an eighth of the PLL's VCO period (about 42 ps at 100 MHz). It moves the
clock through the machine PLL's HVIO reconfiguration bus (`fes_dps_hvio_avl`,
output 2's C counter) and reads the block back 16 times at each step. The
capture path is `fes_sdram_de25_sweep`. The screen shows the eye under the scan's
text: one row per clock after the READ, one cell per VCO period, green where
every step read back, amber where some did and dark red where none did. Below
it are the widest window's width and start and the chosen sample, in decimal
picoseconds after the DRAM_CLK edge that launches the word. The capture clock
stays in the middle of that window for the full scan. If no step reads back,
the screen says `NO READ WINDOW FOUND` and the scan runs at the last position
and fails.

These models are diagnostic only. By the owner's decision of 2026-12-19, their
constraints do not time the DQ pins' read inputs into the capture registers,
because the sweep measures that path on the kit. They hold the capture clock's
handoff into the machine clock to a quarter clock, which then holds at every
phase. All other paths stay timed. No core uses these constraints.

Each sweep model's PLL IP and Qsys parent are generated with Quartus. Until
their digests are recorded in `model_clocks.py`, the board flow refuses the
model. Quartus documents no live phase update through the HVIO bus, so the
first kit run also shows whether the moves take effect. If they don't, the eye
shows the same result along each row, changing only at the PHY's path
boundaries.

```sh
make sim
```

This runs the real scan controller against a backpressured model, a real-mailbox burst-drain test, a raster test that renders a frame in each result state and reads it with the kit runner's screen check (`scripts/de25_boot_screen.py`), a sweep model's screen, and the actual three-clock standard shell
against the board-SDRAM pin model, including corruption and interruption. The
sweep bench (`sweep_bench.v`) runs the sweep against the timing-checking chip
models, with a PLL model that moves the capture clock. At 100 MHz (CAS 2 and 3),
133 MHz and 166 MHz, it must find the model's one-clock window and centre the
sample within two steps. A shorter scan is selected only in
simulation; the producer selects the complete bank. The high-address pattern,
together with the address-XOR pattern, distinguishes every halfword address
bit; this is not a claim about all possible analogue or timing faults.
These tests do not prove fitting, timing, signal integrity, the LPDDR banks,
or physical kit behavior.

The registered producer is `../producers/build_ramtest_package.py`; it uses
Quartus Pro 26.3 and the existing managed machine timing, source identity and
package gates. A build must use clean committed source and an authenticated
vendor archive. An independent D12 twin, any seal, and exact-package J8G
acceptance remain separate evidence. No command in this directory programs a
kit.
