# DE25-Nano FPGA bring-up

The [SST-1 replay machine](voodoo/README.md) drives a Voodoo Graphics
register stream directly, renders in LPDDR4 B and reads the published surface
for HDMI and native capture. The standalone tests need no guest CPU.

The standalone [pipelined x87 arithmetic backend](x87/README.md) targets a
future DE25 386, with full 80-bit operands, precision/rounding control,
DSP multiplication and buffered fast/slow execution. It has a host-x87
simulation and a 200 MHz virtual-pin Quartus fit; CPU integration and
physical acceptance are separate work.

The [base-plus-persona composition proof](link-proof/README.md) explores a
Quartus-built fixed shell with two interchangeable PR personas and a static
AArch64 offline bundle composer. It is diagnostic-only; production expansion
admission and physical PR loading remain closed.

The [reference computer](reference-computer/README.md) is the small machine that
the runtime's DE25 clients are tested against. It is simulation-only.

The [Dreamcast VRAM diagnostic](dreamcast/README.md) connects the combined
SH-4 and Holly RTL to the FPGA-side LPDDR4 B user port and targets a 200 MHz
fabric clock. Other diagnostic endpoints use virtual pins.

The [three-memory RAM Tester](ramtest/README.md) provides a standalone
diagnostic for FPGA LPDDR4 B, board SDRAM and a staged HPS allocation. Its
JTAG controller permits destructive local-memory tests and refuses HPS writes;
physical Linux DMA binding and board acceptance remain open.
The separate [managed board-SDRAM test](ramtest_managed/README.md) scans the
128 MiB board SDRAM and explicitly leaves both LPDDR banks untested.
The [dual fractional-clock test](clktest/README.md) demonstrates both Agilex 5
fractional synthesis techniques (cascaded integer IOPLLs and HVIO `core_avl_*`
Dynamic Phase Shifting) side-by-side on the managed 720p HDMI shell.

The [HPS-controlled ZX81 diagnostic](https://github.com/fes-system/fes-zx81/blob/main/boards/de25nano/zx81/hps/README.md) connects the preserved
GHRD lightweight bridge to the current computer mailbox for keyboard and
CRC-checked tape delivery. Its computer/control runs at 100 MHz independently
of the HDMI pixel clock. Production MMIO/runtime binding remains closed.

The [standard ZX Spectrum](https://github.com/fes-system/fes-spectrum/blob/main/boards/de25nano/spectrum/README.md) (now in its family repository) reuses the DE10 machine sources
behind a DE25 shell, apart from the derivations its `derive.py` records:
launch-time firmware upload, the tape in board SDRAM and its own machine
clock. It and the [Atari ST](https://github.com/fes-system/fes-atari-st/blob/main/boards/de25nano/atari-st/README.md) (also moved)
have producers (`producers/build_spectrum_package.py`,
`producers/build_atari_st_package.py`) that export a format-3 package whose
ROM map names only the uploaded firmware size. Both pass the producer's
signoff gate and package as candidates
([record](../../docs/validation/2026-11-18-de25-machine-signoff/README.md)).
Both have since booted on Kit D25 (#1937, #2046). Their kit acceptance is in
the [DE25 tier 1 progress](../../../../docs/support-matrix.md#de25-tier-1-progress).

The [standard Commodore 64](https://github.com/fes-system/fes-c64/blob/main/boards/de25nano/c64/README.md), in
[fes-c64](https://github.com/fes-system/fes-c64), uses the same machine builder and
uploaded firmware, with its own producer `producers/build_c64_package.py`. Its RAM,
frame pages and D64 stay in block RAM as on the DE10, so it leaves the board
SDRAM idle.

The standard pc386 (`pc386/`) provides 486SX and 486DX models behind the same
shell, with all of their memory in a window in HPS DDR. The SX runs
`fes_i386_cpu` with x87 disabled. The DX registers a derived CPU and x87 fork;
its four-entry queue renames stack registers so qualifying `FXCH` and ordinary
`FLD m32` can proceed while older masked arithmetic runs. Younger arithmetic
can queue for the single executor, while stores, synchronization and operations
requiring precise exception handling drain older work. Its producer,
`producers/build_pc386_package.py`, adds named signoff bases for the window
bridge's reset synchronisers (`scanout/bridge_reset.py`) and the machine's
findings (`scanout/machine_findings.py`). It packages a format-2 candidate
([record](../../../../docs/validation/2026-11-20-de25-pc386-shell-s3/signoff.md))
that has not run on hardware.

The [standard PC/XT](pcxt/README.md) is the DE10 DOS machine on the same
shell with the DE10's own clocks: the shared machine builder takes its 100 MHz
PLL and SDRAM phases from the machine's spec. Its producer is
`producers/build_pcxt_package.py`; GLaBIOS's window and the CGA font are
uploaded at launch.

The [CD-i 490](cdi/README.md) is the FES CD-i with its Digital Video board on
the same shell, at 30 MHz with the SDRAM at 90 MHz. Its producer is
`producers/build_cdi_package.py`; the 490's ROMs are uploaded at launch, and
its disc is the runtime's CD service (`fes.media.atapi-cd`) through pc386's
HPS window. Its recipe is `fes.cdi`; it is in no catalog.

DE25-only menu adaptations live under `shared-rtl/`; the DE10 core
sources remain byte-identical to `origin/main`. The three HDMI board shells
register D/DE/HS/VS at the pixel clock and constrain the ADV7513's documented
video setup/hold requirements. Board flight time, I2C timing and physical
acceptance remain open.

The [ZX81 diagnostic](https://github.com/fes-system/fes-zx81/blob/main/boards/de25nano/zx81/README.md) builds the real NMOS Z80/ZX81 machine
with internal RAM and 720p HDMI, local reset and an ENTER button. It is a
standalone FPGA diagnostic; HPS input, tape delivery and runtime launch are
not implemented by this lane.

The separate [idle/menu scanout diagnostics](display/README.md) build
FPGA-only 720p HDMI SOFs with Quartus Pro 26.3. They reuse portable FES video
RTL and the pinned Terasic HDMI/Agilex reference; menu mode is a local pattern
diagnostic without HPS, DDR, GP or runtime presentation support.

The separate [HPS-first U-Boot boot splash](splash/README.md) lane
(`splash/build.py`) builds the fabric-only `hps/linux-boot.core.rbf` (`f2s=0`,
`f2sdram=0`, `h2f=0`, `Rst_hps_warm_en=true`) for opt-in `--boot-splash` /
`APPLIANCE_BOOT_SPLASH` DE25-Nano Linux boot media (`/splash.rbf` +
`/boot.scr.uimg`). It stays distinct from the standalone `display/` and
`combined/` JTAG diagnostics and leaves `/idle.rbf`, QSPI, SPL, TF-A BL31,
`u-boot.itb`, kernel, DTB and `mister-runtime` unchanged.

The [allocated-buffer scanout diagnostic](scanout/README.md) connects the real
menu reader to the preserved HPS memory path through explicit clock-crossing
bridges. It tests full-frame completion and buffer ownership while production
Linux binding and physical board acceptance remain closed.

This standalone FPGA diagnostic targets the Terasic DE25-Nano with
`A5EB013BB23BE4SCS`. It counts upward on the eight active-low user LEDs once
every half second, using the 50 MHz `CLOCK0_50` input. Clock and LED pins use
the `1.1-V` I/O standard. The Reset Release IP holds the counter reset until
the FPGA finishes initialization; reset then releases through two registers
in the 50 MHz domain. The HPS, SDRAM, LPDDR4, HDMI and expansion headers are
not instantiated.

The separate [HPS mailbox diagnostic](hps/README.md) extends the pinned vendor
GHRD with a small bridge-relative register block and a transaction simulation.
It preserves the vendor HPS/LPDDR4 configuration and tracks its own generation,
compiler and firmware-compatibility evidence.

Run from this directory:

```sh
make sim
make test
make project
make build QUARTUS_ROOTDIR=/absolute/path/to/quartus-pro-26.3
```

`project` needs only Python and copies a self-contained project into a fresh
directory beneath `../../build/diagnostic/de25nano/`. `OUTPUT=/new/directory`
selects an explicit new destination. Existing outputs are never overwritten.
`build` requires an explicit Quartus Prime **26.3.0 Pro Edition** installation
with Agilex 5 device support and the required authorization. Device, pin and
configuration settings follow Terasic's rev. B golden project. Compilation
uses two CPU workers. It does not use the DE10-Nano's Quartus Lite
17.0.2 oracle helper or the Cyclone V OSS toolchain. The project preserves
the golden project's active-serial x4 scheme and 125 MHz `OSC_CLK_1`
initialization clock. It generates the Reset Release IP with the same
installation's `quartus_ipgenerate` before compiling.

Each build retains copied sources, `inputs.json`, `quartus-version.txt`,
`ip-generation.log`, `compile.log` and Quartus output reports. A successful compile adds
`build.json` and `output_files/de25nano_blinky.sof`. The SOF is a standalone
JTAG SRAM diagnostic, not an FES core package or an image payload. No command
programs hardware or writes flash. Compile success does not establish timing
or hardware acceptance; the clock is constrained at 50 MHz, while LED outputs
have no external synchronous timing contract and remain visible as
unconstrained I/O in TimeQuest.

Pins and device identity come from the official [Terasic rev. B resource
package v1.0.0](https://dl2.terasic.com/resources/de25-nano/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip),
`Demonstration/FPGA/Golden_top/golden_top.qsf`. The downloaded ZIP SHA-256 is
`f79f0eff3b0f9d042fdb61ddcf43efec77b0ebc13248eea100b94e47a1189b66`;
the golden QSF SHA-256 is
`de1431e72627743c7fa3ba7d6b8a833c54a28b9a3c0bfa76292126175bcea105`.
The manuals list an `A5EB013BB23BE4SR1` device, while the golden project and
current vendor BSP specify `A5EB013BB23BE4SCS`; this project targets the latter
explicitly. An R1-marked board needs its own device qualification. The rev. A
and rev. B manual clock/LED pin tables agree; no memory support is implied.

[`ip/ip_files.tcl`](ip/ip_files.tcl) makes `reset_release.ip` during a build,
from Reset Release IP 19.4.9 of the installed Quartus. The same script makes the
pixel PLL of every DE25 design. The
[Agilex 5 configuration guide](https://docs.altera.com/r/docs/813773/26.1/device-configuration-user-guide-agilextm-5-fpgas-and-socs/understanding-the-reset-release-ip-requirement)
requires this IP because fabric sectors enter user mode at different times.
The Verilator bench uses a separate controllable `reset_release_model.v`;
it checks delayed initialization, asynchronous reset assertion, synchronous
release and the unchanged hardware divider. That functional model does not
prove configuration behavior on a physical FPGA.

The [2026-10-28 compiler record](../../docs/validation/2026-10-28-de25-quartus-26.3/README.md)
retains a successful Quartus 26.3.0 Build 114 diagnostic compile. Required
50 MHz fabric timing passes; LED output timing, electrical qualification and
MTBF remain open, and overall design closure is not established. The record
identifies the two retained warnings and exact SOF digest.

The next hardware check is a manual JTAG SRAM load of that exact SOF on an
identified SCS board. Verify the eight LEDs count at half-second intervals and
retain the board/device identity. This check does not establish Linux boot,
display, memory or runtime support.
