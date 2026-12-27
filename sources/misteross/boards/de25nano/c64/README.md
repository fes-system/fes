# DE25 standard Commodore 64

This lane brings the FES Commodore 64, with every model of the DE10 core's
Model setting, to the DE25-Nano on the managed
MENU/ZX81 board recipe: the same GHRD, HDMI shell, kernel-owned allocated
display and atomic computer transport at peripheral offset `0x10300`, through
the shared machine builder `../machine/board.py` that the Spectrum and Atari
ST use. Its producer is `../producers/build_c64_package.py`, selected by the
`de25-nano` `fes.c64` recipe. Nothing here programs a kit.

## What differs from the DE10 core

The machine sources under `cores/fes-c64/rtl` are compiled as they are, apart
from the derivations below. Two things the DE10 shell relies on do not exist
on this board:

| DE10 | DE25 |
| --- | --- |
| BASIC, KERNAL, character and 1541 ROMs linked into 36 placed blank M10K lanes at install (format 3) | `../shared-rtl/fes_c64_firmware_rom.v`: block RAM filled at launch through [`fes.fabric.firmware-upload`](../../../../mister-packages/docs/firmware-upload.md), one 36,864-byte image in `c64_rom`'s order |
| 52.224 MHz system PLL on the fabric | `../machine/machine_pll.ip` on `CLOCK1_50`: 52.222222 MHz for the machine and 12.287582 MHz for audio (both -34 ppm, in the DE10 ratio) |

The firmware RAM keeps `c64_rom`'s read ports and latencies: two clocks for
the CPU, one for the VIC's character fetch and one for the 1541. The VIC has
its own copy of the character ROM, written with the CPU's, so every region is
one write port and one read port.

The 64 KiB guest RAM, colour RAM, firmware, 1541 GCR track cache and three
VIC-II frame pages use block RAM. The 174,848-byte D64 image occupies byte
addresses 0 through 174,847 in board SDRAM rank 0. The board SDRAM controller
runs on the machine clock. D64 writes acknowledge through the existing media
backpressure path after the SDRAM write response. HOLD resets the drive and
its track builder while SDRAM keeps refreshing the committed image.
The TAP occupies a separate 16 MiB region at 0x01000000. A grant
holds each host or 1541 store through its response. A tape byte fetch,
a frozen disk snapshot read and a track cache miss share one tagged
halfword cache, in that priority order.
Both cartridge sockets are vacant
(an all-zero response), as the DE10 shell's are without a linked card.

`../shared-rtl/fes_c64_core.v` is the portable core: firmware front end,
mailbox and machine, with the picture scanned out in the pixel clock as on
the DE10 and handed to the session display. `derive.py` makes the only source
changes, at build time and with exact anchors, and a changed anchor fails the
build:

- `c64_machine.sv`: the `c64_rom` instance becomes `fes_c64_firmware_rom`,
  and the machine gains the firmware write port.
- `c64_machine.sv` also declares its CPU read bus, `read_data`, before the
  VIC's port list uses it. The DE10 source declares it later; Quartus then
  makes an implicit one-bit net and leaves the 6510's read data undriven,
  which Yosys and Verilator do not.
- `c64_machine.sv`: the system reset is registered, with one preserved copy
  for each of the CPU, both CIAs, the 1541, its GCR reader, the VIC and the
  SID. As one combinational term it reached some six thousand registers,
  which signoff refuses for endpoint tension. Every copy changes on the same
  machine clock, one clock after the DE10's term. `fes_c64_core` registers
  the machine's reset input the same way.
- `c64_ram.v`, `c64_color_ram.v`: the block RAM hint names `M20K`.
- `c64_machine.sv` and `c64_d64_medium.sv`: the machine uses the shared
  `fes_media_sdram` byte-fetch port instead of the block-RAM disk store. The
  GCR builder waits for each byte and builds the same local track cache.
- `c64_frame_store.sv`: three inferred pages each pack two successive
  four-bit pixels into one byte. The writer stores each pair on the second
  pixel and the pixel clock registers the read nibble along with its byte.
  Page handoff and the one-pixel-edge read latency stay the same. Its crossings take the
  shape the Spectrum and Atari ST pass signoff with. The reader's reset was
  the machine's combinational reset sampled directly in the pixel clock; here
  it is registered once in the machine clock and enters the pixel clock
  through two registers. The toggle synchronizers drop their synchronous
  reset and power up zero. The page number crosses as a held code loaded on
  the synchronized strobe, so no crossing register feeds another register
  directly. The first Quartus signoff flagged the DE10 shape as four
  insufficiently constrained 1-bit transfers (CDC-50002).
- The MOS8580 op-amp tables (`c64_sid_8580_lookup.sv`) become inferred block
  ROMs with the same registered read.
- The shared transport is sliced out of the ZX81 computer file.

The opt-in reSID filter chain (`RESID_FILTER`, off in the package) uses
Cyclone V ROM primitives and is not compiled.

The computer slave and its transport stay on the 100 MHz peripheral clock;
`fes_gp_crossing` carries the GP words to the machine clock. `c64-clocks.sdc`
names each crossing, including the frame store's publish and acknowledge
toggles, its held page number and its reset level. No clock group is cut.

## Run

```sh
make test   # derivation contracts; no simulator or Quartus
make sim    # the open diagnostic through the real computer slave
make project VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
make build QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
```

`sim` assembles the open diagnostic firmware (without its cartridge stages,
since the sockets are vacant) and the synthetic D64, then drives the
component's Avalon computer slave on three unrelated clocks. It checks
identity and capabilities (`0x1c02304f`), that the Model setting refuses an unknown
model, that execution cannot be released
without firmware, a wrong size and a wrong CRC, every stored firmware byte in
each region, every byte of the D64 committed through the mailbox (a 7-byte
first chunk puts later pairs at odd addresses) into a logical SDRAM model,
TAP insertion and independent ejection, all 174848 frozen disk bytes,
joystick and keyboard input, the diagnostic running to its PASS
stage (CPU, CIA timers and interrupts, SID audio and the native 1541 reading
the committed disk), that a hold keeps the firmware and disk, and that the
captured frame has the model's height and palette. It runs the PAL C64 and the
NTSC C64C. It then runs the DE10 frame-store bench against the derived store:
page handoff at three producer rates, reader coherence and every stored
address. The HPS, scanout memory master, PLLs, SDRAM pad timing and HDMI are not modeled.

`project` permits inspection of local edits. `generate` and `build` require
clean committed source and an output directory that does not exist.

## Open

- Hardware acceptance on Kit D25, and the DE25 tier 1 bar in archive DeanoC/fes#2042:
  the game corpus against a reference emulator, and conformance on the kit.
- The audio-clock review uses `de25-machine-pll-audio-clocks-v1`, which is
  unreviewed (shared with the Spectrum and Atari ST).
- Linkable cartridge cards and the expansion socket.
