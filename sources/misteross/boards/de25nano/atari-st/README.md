# DE25 standard Atari ST

This lane brings the FES Atari 520ST to the DE25-Nano behind the same shell
as the [standard ZX Spectrum](https://github.com/fes-system/fes-spectrum/blob/main/boards/de25nano/spectrum/README.md): the managed board
recipe's atomic computer transport and allocated display, launch-time firmware
upload, the board SDRAM and a 52.222222 MHz machine clock. It has a simulated
component and a Quartus project on the shared builder. Its producer is
`../producers/build_atari_st_package.py`, selected by the `de25-nano`
`fes.atari-st` recipe. The 520ST signs off and packages, the runtime and
FogCast admit it, and Kit D25 has booted it to the EmuTOS desktop (#1937) and
the TOS 1.04 desktop. The work toward tier 1 on DE25 is tracked in #2042.

## What differs from the DE10 core

The machine sources under `cores/fes-atari-st/rtl` are compiled as they are,
including `st_memory` with its phase slots and posted CPU writes.
`../shared-rtl/fes_atari_st_core.v` replaces the DE10 shell:

| DE10 | DE25 |
| --- | --- |
| 192 KiB ROM linked into blank M10K lanes at install (format 3) | `fes_st_rom_sdram`: the ROM in SDRAM at halfword `c0000`, filled through [`fes.fabric.firmware-upload`](../../../../mister-packages/docs/firmware-upload.md) and read through the CPU's memory port |
| MiSTer addon SDRAM, masks shared with A11/A12, Cyclone V DDR clock cell | Board SDRAM rank 0 with its own mask pins; `derive.py` swaps the forwarded-clock cell for the inverted clock |
| Native video frame store: 234 hand-chunked 1024x9 memories written from one `case` | `derive.retarget_native_low_stream` keeps the Low-res calibrated `MLAB` line cache on `clk_sys` (`52.222 MHz`) and streams active/border `416x276` (PAL) / `416x255` (NTSC) pixels as `FV56` (`RGB565`), while `fes_st_med_high_capture` emits Medium (`640x200`) and High (`640x400`) frames on `clk_sys` |
| 720p word straight to HDMI through the video socket | `fes_de25_raw_capture_dyn` + `fes_de25_hps_window_capture` write `FV56` frames into HPS DDR (3 slots) alongside `fes_de25_min_session_display` (`fes_de25_min_scanout`) on `clk_sys`, so CPU-HDMI scales/filters and composites the overlay |
| One machine reset register, and the 68000's RESET output, each reaching the whole machine | A reset register each for the bus, the processor, the I/O decode, the keyboard and serial chips, the sound chip, and the memory and video raster, all loaded from the same logic on the same clock; `derive.py` adds the RESET register's copies to `m68000` and the group reset ports to `st_system`, `st_machine` and `st_io` |
| `fes_computer_mailbox_direct` | The mailbox with the session display, as on the Spectrum and ZX81 |

The device has 358 M20K blocks. When this lane was built the GHRD's on-chip
memory took 128 of them, so the ROM could not sit in block RAM beside the frame
store. The v4 shell removed that memory (#1956) and the 520ST now fits in 172
blocks, which leaves room for a 192 KiB block-RAM ROM again; the ROM is still
in SDRAM. `derive.py` gives
`st_memory`'s CPU port a ROM region; a ROM read takes the CPU's phase slot as
a RAM read does. It also has `st_machine` launch a ROM read on the edge that
sees the address strobe and complete it as a RAM read, as it does for RAM;
launched a clock later from the latched cycle, a ROM read missed its slot and
waited a whole bus slot for the next (#2437). A timing boot sector now gives
the DE10's counts on Kit D25
([record](../../../../../docs/validation/2026-11-29-de25-atari-st-rom-timing-fix/summary.md)). Firmware is written there while the machine is held, when the
memory's phase slots turn on a free count because the raster stands still.

The expansion and video sockets are vacant. RAM (512 KiB) and the floppy image
keep their DE10 halfword offsets in the first SDRAM rank; the second chip is
never selected. The wrapper is the Spectrum's: the computer slave stays on the
100 MHz peripheral clock and `fes_gp_crossing` carries the GP words to the
machine clock.

`atari-st-clocks.sdc` and `clocks_min.sdc` (bound in `signoff_bases.py`) name every
path between the machine clock (`52.222 MHz`), the peripheral clock (`100 MHz`),
the HDMI pixel clock (`74.25 MHz`), and the audio clock (`12.288 MHz`), including
the `fes_de25_hps_window_control` and `fes_de25_min_scanout` crossings. The
inventory comes from the fitted design, so any unreviewed crossing surfaces as
a signoff failure.

## Run

```sh
make test   # derivation contracts; no simulator or Quartus
make sim    # the component through its real computer slave
make build QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
```

`sim` first runs the `clk_sys` Low/Med/High capture stream bench (`stream_capture_tb`),
then assembles the open diagnostic firmware and drives the Avalon computer
slave, `fes_de25_hps_window_control`, `fes_de25_min_session_display`, and the
`FV56` capture master on independent clocks against logical SDRAM and HPS DDR
windows. It checks identity and capabilities (`0x378f`), that execution cannot be
released without firmware, the upload, that the 68000 runs the uploaded ROM with
its RAM in SDRAM until the vacant expansion fails the diagnostic's probe at stage 5
(the DE10 machine bench's result), a 360 KiB floppy image committed while the
machine runs and stored big-endian in the media region without disturbing RAM,
a mouse report, a `416x276` `FV56` frame + `RAST` beacon capture under periodic
`waitrequest`, `MENU_CONTROL index=1`, and that a hold keeps the firmware. The
HPS DDR phy, PLLs, SDRAM pad timing and ADV7513 HDMI are verified on hardware.

The exact-main package passes conformance and the DE10 game corpus under
user-supplied TOS 1.04 UK on Kit D25
([record](../../../../../docs/validation/2026-11-30-de25-atari-st-reacceptance/summary.md)).

## Open

- The 520ST [passes signoff and packages](../../../docs/validation/2026-11-18-de25-machine-signoff/README.md).
  Its audio-clock review uses the new `de25-machine-pll-audio-clocks-v1` policy,
  which is unreviewed.
- SDRAM on the board. The chips are mobile SDRAM: the ramtest controller
  programs their extended mode register and this controller does not. Pad
  timing at the machine clock meets the datasheet delays in analysis, with a
  falling-edge sample, and is unproven on the board.
- Medium and High resolution visual checks on DE25 CPU-HDMI (verified in
  `stream_capture_tb`; Low-res PAL TOS boot verified on Kit D25 CBL).
