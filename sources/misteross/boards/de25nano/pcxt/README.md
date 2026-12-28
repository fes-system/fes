# DE25 standard PC/XT

This lane brings the FES PC/XT DOS machine (`fes.pcxt-dos`) to the DE25-Nano
behind the shell the [standard ZX Spectrum](https://github.com/fes-system/fes-spectrum/blob/main/boards/de25nano/spectrum/README.md) and
[Atari ST](https://github.com/fes-system/fes-atari-st/blob/main/boards/de25nano/atari-st/README.md) use: the managed board recipe's atomic
computer transport and allocated display, launch-time firmware upload and the
board SDRAM. Its producer is `../producers/build_pcxt_package.py`, selected
by the `de25-nano` `fes.pcxt-dos` recipe. Nothing here programs a kit.

## The DE10 machine

The machine is the DE10 package's `pcxt_system` with its DOS profile, and
every file under `cores/fes-pcxt` is compiled as it is: the MCL86 8088, the
motherboard (8259A, 8253, 8255, 8237A DMA subset, XT keyboard, speaker), the
ISA CGA and MDA cards, the XT floppy adapter with sector writes, the HID
keyboard frontend, `pcxt_memory` and the CAS-3 capture pipeline.
`../shared-rtl/fes_pcxt_core.v` replaces `fes_pcxt_top`'s shell.

The clocks are the DE10 board's. One PLL on CLOCK1_50 (`machine_pll.ip`,
x 30) makes the machine's 100 MHz for the CPU, motherboard and SDRAM, and
beside it the three SDRAM clocks `fes_pcxt_top` takes from its memory PLL:
the forwarded clock's source at +1.25 ns, the CAS-3 read-word handoff and the
DQ capture clock. The handoff is at +9.25 ns, this PLL's nearest phase to the
DE10's +9.375 ns. The capture clock is at +1.5 ns where the DE10's is at
phase 0: this board's pads return the word later. It samples in the same
read window, 7.75 ns before the handoff, so the controller's cycle counts are
the DE10's. Setup and hold are both checked at the capture edge the handoff
consumes, and each moves one for one with the phase. There, phase 0 missed
setup by 1.0 ns (`7f2c0868f`) and +4.0 ns, the phase the `cef5ef7e9` package
was sealed at, misses hold by about 2.0 ns at the fast corner: the window is
about +1.1 to +2.0 ns. +1.5 ns is predicted to leave 0.37 to 0.50 ns of setup
and about 0.5 ns of hold
([record](../../../docs/validation/2026-11-22-de25-pcxt-compile/README.md#the-dq-capture-hold)).
The fifth output is the audio master clock,
12.295082 MHz (/122, +564 ppm); on the DE10 too it is unrelated to the
machine clock, and the speaker's 48 kHz PCM is held across the crossing. The
board's machine builder takes the clocks from this spec (`MACHINE_HZ`,
`PLL_IP`, `PLL_PARAMETERS`, `SDRAM_CLOCKS`, `PLL_COMMENT`); the SDRAM clocks
reach the component on its SDRAM conduit.

| DE10 | DE25 |
| --- | --- |
| FES XT BIOS's 64 KiB window and the CGA font in the bitstream; `pcxt_boot` copies the window into SDRAM at F0000 once after a cold start | Both uploaded at launch through [`fes.fabric.firmware-upload`](../../../../mister-packages/docs/firmware-upload.md) as one 73,728-byte image: the 64 KiB system ROM window, the 4 KiB CGA font, and the 4 KiB MDA font. `fes_pcxt_firmware` drives the same `pcxt_system` firmware port `pcxt_boot` drives, byte by byte, and fills writable copies of both fonts |
| MiSTer addon SDRAM, masks shared with A11/A12, Cyclone V DDR clock cell, `altiobuf` pads | Board SDRAM rank 0 with its own mask pins; the second chip stays deselected. `../machine/sdram.py` swaps the forwarded-clock cell for the inverted clock; the board top owns the DQ tri-state |
| `coleco_video_dpram` as a Cyclone V `altsyncram` under the `QUARTUS` macro | Removed from the DE25 build (`derive.strip_unused_video` drops `pcxt_video_output` inside derived `pcxt_system_de25.sv`) in favor of `fes_de25_raw_capture_dyn` in HPS DDR |
| HPS GP registers, `fes_computer_mailbox_pcxt` | The atomic computer transport, `fes_gp_crossing`, and the same mailbox profile with the session display, HPS DDR capture window (`fes.fabric.de25-hps-window` 1.0 + `fes.capture.de25-native` 1.0), and the shell's gamepad ports (the XT reads none) |
| 720p word straight to HDMI | Raw 100 MHz CGA (`640x200`), MDA (`720x350`), and Hercules (`720x348`) frames captured via `fes_de25_raw_capture_dyn` into HPS DDR as `FVI1` (`INDEX8` + IBM RGBI / Mono palette) for Cortex-A76 CPU-HDMI scaling beside `fes_de25_min_scanout` (`fes_de25_min_session_display`) |

Conventional RAM, the firmware window and the floppy keep their DE10
halfword offsets: the 1 MiB guest map from 0 and the 360 KiB image at
halfword 80000. The 8088 control ROM's byte lanes and facts header are
generated from the vendored `mcl86_ucode.mem` exactly as the DE10 builds
generate them (`derive.control_rom`).

A new image is a new power-on. `pcxt_system` admits one sequential window
after each cold reset, so a pair at byte 0 after an earlier image's bytes
restarts the machine's memory (SDRAM initialization, the BIOS warm-boot word
and the floppy) before it is stored.

`pcxt-clocks.sdc` names every path between the peripheral, machine, pixel
and audio clocks via `clocks_min.sdc`, the `fes_de25_hps_window_control`
handshakes/bundles, GP/display/CPU-HDMI crossings, and the coherent PCM
serializer crossings (`signoff_bases.py`). The SDRAM pins are constrained against the ISSI IS42/45VM16320G
data sheet at CAS latency 3. The capture registers are checked at the second
capture edge after the chip launches a word, the edge the DE10 controller's
read window takes: setup against that word and hold against the next chip
edge's. The hold multicycle is 0, the default, written out so Design
Assistant does not report a setup-only multicycle (TMC-20019); 1 would move
the hold check 10 ns earlier, to a capture edge whose sample nothing reads.

## Run

```sh
make test   # derivation contracts; no simulator or Quartus
make sim    # the component through its real computer slave; sim.py --dos boots FreeDOS
make build QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
```

`sim` drives the Avalon computer slave against a logical SDRAM rank at CAS
latency 3 on the chip's own clock edge, which checks the controller's command
protocol, recovery times and refresh interval. It checks identity, the 1.1
capability words, that execution cannot be released without firmware, an
abandoned image followed by a complete one, the window in SDRAM, FES XT BIOS's
POST banner in CGA text memory with an empty drive, the FreeDOS floppy
committed while the machine runs, and that a hold keeps the firmware. With
`--dos` the BIOS boots the floppy to `A:\>`. The HPS, scanout memory master,
PLL, SDRAM pad timing and HDMI are not modeled.

## Open

The package sealed at `cef5ef7e9`
([record](../../../docs/validation/2026-11-22-de25-pcxt-compile/README.md))
captured DQ at +4.0 ns and checked its hold 10 ns before the edge the handoff
consumes, where it is about -2.0 ns at the fast corner. The source now
captures at +1.5 ns and checks hold at the consumed edge. Its first compile,
at `e40c41731`
([record](../../../docs/validation/2026-11-29-de25-pcxt-reseal/README.md)),
passes every reported timing check: 0.347 ns of setup and 0.550 ns of hold at
the consumed edge. It also passes the input and audio reviews and Design
Assistant with only the reviewed rules. Hardware acceptance follows that
package's exact bytes, because the fitter does not repeat this design's RBF
(#2182). The package sealed at `3f0965af` is kit-accepted on Kit D25
([record](../../../../../docs/validation/2026-11-30-de25-pcxt-closure/summary.md)):
conformance, the DE10 qualification corpus with speed and pitch against MAME,
and a 40-minute `FESMEM` memory test through this SDRAM at 100 MHz with no
errors. Still open: power loss and cold power cycle, memory-bound speed
against DE10 (the kit runs `FESMEM` 1.68 times slower than MAME), the mobile
SDRAM's extended mode register (which the DE10 controller does not program),
and bundled FES XT BIOS/font firmware.
