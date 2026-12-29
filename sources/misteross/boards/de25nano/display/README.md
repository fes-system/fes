# DE25 idle and menu scanout diagnostics

These separate Quartus Pro 26.3 lanes build FPGA-only `A5EB013BB23BE4SCS`
SOFs for the DE25-Nano revision-B HDMI connector. `idle` renders the existing
FES splash logo and autonomous motion. `menu-pattern` exercises the existing
menu reader, synchronous FIFO, sequence submission and 720p scanout against
its local pattern responder, alternating slots every 60 frames.

Neither is the described `fes.menu` package or an appliance boot image.
They instantiate no HPS, LPDDR4 controller, GP mailbox, framebuffer-upload
interface or blitter. DE10 producers, packages, profiles and image inputs
remain unchanged.

From this directory:

```sh
make test
make sim
make project MODE=idle VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
make idle QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
make menu-pattern QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
```

Each command prepares a fresh private output; `OUTPUT=/new/directory`
selects an explicit one and existing outputs are refused. Builds require
clean committed FES source, copy their functional closure from that Git
revision, generate IP with the explicitly selected Quartus installation and
compile with two CPU workers. Run the full compiler jobs serially.
`inputs.json` records source/vendor hashes, prepared project hashes, mode,
device and the reviewed IP metadata corrections. `build.json` records the
SOF digest, exact source revision/tool commands and report/SDC hashes.
The runner never programs a device, creates a JIC or writes flash.

The complete vendor ZIP is SHA-256 locked; extraction uses the exact bytes
that were hashed. Terasic's `Demonstration/FPGA/HDMI_ASx4/` is only a reference; none
of its files enter the project. [`../ip/ip_files.tcl`](../ip/ip_files.tcl) makes
the 50 to 74.25 MHz PLL and the Reset Release IP from the installed Quartus. Every
setting must equal the reference's, except for the ones that
`OWN_PLL_SETTINGS` in `build.py` lists with both values: the device, and unused
settings that a newer version of the IP adds or defaults differently. The
settings must also survive generation and compile; a change fails with a
retained review. The FPGA sets up the ADV7513 with our own
[`fes_de25_scanout_hdmi_config.v`](../scanout/README.md).

The DE25 producers use their copies in `../shared-rtl/` for DE25 menu
reader/video extensions. The reader's Cyclone V `M10K` hint is illegal on
Agilex, so preparation derives `fes_menu_reader_de25.v` by replacing only the
guarded FIFO RAM-style hint with `M20K`. Both hashes and the exact replacement
are recorded. The DE10 reader and video sources remain at their `origin/main`
bytes; DE25-only behavior stays outside their functional closures.

The pin locations and IO standards come from our `../hps/golden_top.qsf`. They
must be those of the vendor's HDMI example and of the SCS
`Demonstration/FPGA/Golden_top/golden_top.qsf`, line for line. No DE10 pin names,
Cyclone V PLL/HPS primitives, HPS I2C BEL or DDR layout is reused.
Reset release is synchronized separately in the reference and pixel domains;
PLL loss/configuration reset blanks RGB and sync without another pixel edge.
SDC exceptions cover only four dedicated reset synchronizer clear pins and
the paths from the two HDMI input pins to their first synchronizer registers,
leaving stage data and reset fanout timed. Generated PLL SDC owns its clocks.

`make sim` checks the actual wrapper, video cores and reset RTL with
controllable digital models for the PLL, configuration endpoint and I2C
initializer. It checks full 1650 by 750 frame periods, 1280 by 720 active
pixels, sync widths, idle logo/motion, 120-frame pattern switching without
underflow, silent audio pins and immediate blanking/relock. These models do
not validate PLL frequency/lock, serial I2C transfers, transmitter register
acceptance or the electrical link; the scanout `hdmi-io` simulation covers the
I2C transfers.
Audio pins are tied low; no audio stream is implemented.

The ADV7513 video inputs use one aligned pixel-clock output register stage.
Their SDC uses the Hardware User's Guide Rev. 0 minimum setup/hold values
(1.0 ns and 0.7 ns) with zero assumed board flight time; I2C timing and
electrical acceptance remain open. Retained reports expose remaining external
IO/I2C timing coverage; internal timing alone does not establish HDMI
acceptance. An unresolved electrical-document
discrepancy also remains: vendor QSFs assign HDMI clock DJ24 `1.1-V`, while
revision-B manual table 3-13 says 3.3 V. The recipe preserves the SCS QSF.
Board rail/translation evidence and a link test are required for acceptance.

These SOFs do not preserve a running HPS/LPDDR4 boot design and are not
paired with the BSP's factory QSPI image, bridge-enable boot sequence, DTB
or Linux framebuffer. Do not install them as `/idle.rbf` or infer firmware
compatibility from compilation.

Runtime-presentable menu firmware next needs an explicit Agilex HPS/LPDDR4
and framebuffer-allocation contract, then integration of the real DDR reader,
menu display/control and blitter with DE25 transport and runtime admission.
The local responder supplies none of these. Hardware awaits the physical board.
