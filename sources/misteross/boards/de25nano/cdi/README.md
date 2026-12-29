# DE25 CD-i

This lane puts the [FES CD-i](../../../cores/fes-cdi/README.md) (`cdi_490`,
a 490 with its FMV board and its memories in one SDRAM) behind the DE25-Nano's standard shell,
as the [Atari ST](https://github.com/fes-system/fes-atari-st/blob/main/boards/de25nano/atari-st/README.md) has it. It provides:

- the managed board recipe's computer transport;
- a launch-time upload of the 490's ROMs as one 640 KiB image: the 512 KiB
  system ROM, then the FMV board's 128 KiB ROM (a dump of the board's ROM
  that is 256 KiB is two copies of it: its first half);
- the board SDRAM at 90 MHz;
- frames written into HPS DDR for CPU-HDMI;
- the session display;
- the I2S audio output in stereo;
- the CD drive, `fes.media.atapi-cd` with no ATA disk: unit 3 is the shared
  ATAPI unit, and the player reads the runtime's CD service through HPS DDR.

It has a simulated component and a package producer,
`../producers/build_cdi_package.py`, on the shared machine producer. The DE25
recipe `fes.cdi` in `config/core-recipes.toml` seals and kit-tests it
([kit HIL](../../../../../docs/de25-kit-hil.md#cd-i)); it is in no catalog. The package declares fes.computer 1.1: the
shell's video, keyboard, audio and session display, HPS DDR, the CD drive and
the window. The player has no keyboard, but the runtime refuses a standard
DE25 machine without one (its first kit run, 21 Dec 2026, stopped there), so
the mailbox reports it and the core ignores the rows. There are no gamepad
ports yet. Identity requires the mailbox to report exactly these capabilities
(low word `0x300B`, high word `0x0200`). The sim and the producer's tests
both check that.

Its first fit (012ca8391, seed 1) met timing on every clock, with 36,922 of
46,800 ALMs. Its sign-off findings are admitted by `signoff_bases.py`: the
minimal scanout's crossings, as the Atari ST's, and two advisories inside the
core (endpoint tension, and two nets that drive both a synchronous clear and
a clock enable). The HDMI reference review and the audio-clock review
(`machine_pll.ip` pinned, stereo PCM) list it beside the other machines.

## What is here

| Part | Where |
| --- | --- |
| Shell | `../shared-rtl/fes_cdi_core.sv`. It does five things: the firmware-upload endpoint, writing the ROMs through `cdi_490`'s load port while the machine is held; the mailbox with the session display, audio and the CD drive (unit 3 is `pc386_atapi_media`; units 0..2 and 4..7 answer as having no disk interface); `cdi_disc_ring`, the player's disc from the runtime's CD service, held while its window port is; resets; `fes_sdram_de25` for both chips; and a packer that writes the picture (the MCD212's, the FMV board's where VSD asks) as `FVC1` (BGRX8888) beats, four pixels a beat. |
| Component | `fes_de25_cdi_standard.v` and `_hw.tcl`. They come from the ST's: the same transport, capture writer and session display, with `fes_de25_raw_capture_dyn` given `FVC1` and its 800-pixel row (200 words), the pitch the kit's CPU-HDMI reader takes for every FVC1 frame (`cpu_hdmi.hpp`); the first kit run, at the picture's 768, showed the shell sheared. The HPS window is the shared one (`../shared-rtl/fes_de25_hps_window.v`, its arbiter, and its guard as `../machine/window_guard.py` derives it): port 0 the capture, port 1 the disc, port 2 the sound's record: `cores/fes-common/rtl/pc386_native_pcm.sv` writes what the HDMI output gets, left and right averaged, 48,000 times a second, into the `PCM1` ring at window offset `0x01005000`, which the runtime's network audio stream reads on any core. So a kit with no HDMI capture can still be heard, in mono. Its ports take the DE10 window's addresses, so the capture's and the CD page's add `FES_APPLICATION_HPS_DDR_WINDOW_BASE`. The shell holds the window master to 12 write bursts unanswered (the bridge allows 16), as the capture window did. |
| Clocks | `machine_pll.ip`, from `CLOCK1_50` through one 3060 MHz VCO: 30 MHz for the machine, 12.289156 MHz for the audio master (48.0045 kHz, 94 ppm fast), 90 MHz for the SDRAM controller (rising edges on the machine's), and 90 MHz 10.008 ns later for the read capture. `cdi-clocks.sdc` is the ST's, with DRAM_CLK from output 2 and the capture multicycle on `dq_capture`. |
| Spec | `build.py`, for `../machine/board.py`; `STEREO_AUDIO` gives left and right their own wires, as for pc386. |
| Bench | `make sim` (in CI as `sim-fes-de25-cdi`, the `cdi` lane): `cdi_standard_bench.sv` and `standard_tb.cpp`, with the component, two timing-checking SDRAM chips and the runtime's own CD service (`libmister-runtime` `atapi_cd.cpp`) on a made-up 3000-frame disc. |
| Contracts | `make test`: the files staged, the PLL's asked clocks, the capture phase against the read sample, the stride and the stereo top. |

## What the bench shows

The bench runs its own 640 KiB image (a program, then an FMV ROM of `hFF`
bytes), not the 490's ROMs, and checks six
things:

- The mailbox: capabilities (the CD drive in the high word and no ATA disk,
  at ABI minor 1), the upload's Info, and a release refused before the upload.
- The CD unit: empty, then ready after Prepare, a disc and Commit, as the
  runtime does it; the units without a disk interface read 0 and refuse
  what they must.
- The disc: the player finds it through the window (its length and
  lead-out), and again after a hold.
- The window: with reads 20..60 clocks late, write responses 400..600 late
  and waitrequest now and then, then write responses 30,000 clocks late, no
  more than 12 write bursts are left unanswered and 12 are reached; the
  capture and the disc's reads go on.
- The sound's record: with two known ramps in place of the player's left and
  right, every sample of the ring's blocks is their average, one every 625
  machine clocks with none missing, again after a hold, and the runtime's own
  reader (`AudioTap`) returns the newest block.
- The upload: the program is written with its CRC and the state reaches 2.
- A boot: a release, then the program draws plane A full of one CLUT colour.
  The run must give a 768x280 frame in HPS DDR whose every pixel is that
  colour.
- A hold and release: the program draws its frame again. The ROM survives
  the hold and the SDRAM is not reset by it.
- No window, transport or chip timing fault, and refresh keeping up
  throughout.

Mutations it catches:

- the ROM's bytes unswapped;
- the pixel's channels as RGBX;
- the SDRAM reset tied to the hold.

## Not done, and what is not known

- **No light gun.** The mouse and the first pad (`fes.mouse.relative`,
  `fes.gamepad.ports`) are the player's first pointing device and the second
  pad its second. The pads are digital: a stick arrives as directions, so its
  deflection does not set the speed.
- **The standalone `make build` stops before the fit.** The shared machine
  builder asks for the timed reset profile, which only a build with a package
  identity may use. Build through the producer instead.
- **The player's own sound is not checked through the shell.** With no disc
  it makes none, so the bench puts its ramps on the player's output. The
  stereo wiring to HDMI is checked only as text, and the record is mono: it
  cannot tell left from right. The MCD221's 37.8 kHz (or 18.9 kHz) samples are held
  into the 48 kHz output, not resampled. A resampler is the alternative if
  the held samples sound rough.
- **The capture phase is provisional.** 15.564 ns (10.008 ns from the
  controller's edge) is the nearest the PLL places to the 100 MHz CAS-3 row's
  sample time. No check fit has set it for 90 MHz.
- **A frame's geometry is its field's predecessor's.** The capture writer
  latches the size at the start of a field. A frame after a change of width
  therefore carries the old size for one field.
- **A mid-line change of CF.** A CPU write that sets CF partway through a line
  shows six more pixel slots on that line after its first blanking edge. The
  packer counts that line twice, which happened once in the bench. What the
  MCD212 does in that case is not known.
- **The machine's SDRAM rules rest on simulation.** In simulated runs of the
  490's ROMs, Mad Dog McCree's intro clip plays to its end: every picture equal
  to the board model's and in its order, every sample equal to the audio
  decoder's twin, no channel word late and no refresh forced.
- **Late disc data.** The disc ring holds 16 frames (213 ms). A slower read on
  the kit pauses a film's sound, and it goes on with nothing lost: two kit runs
  did this before the runtime read CD images ahead, and none of the five since.

## What the kits have shown

The board has run on DE25-Nano kits as sealed development packages, with the
490's ROMs and discs that are not in this repository. Ten titles have run from
their start with nothing pressed, before there was a pointer: The 7th Guest,
Mad Dog McCree, Mad Dog II, Zelda, Burn:Cycle, Hotel Mario, Flashback, Chaos
Control, Soccer and Backgammon. Pictures were looked at in captured frames.
Sound was taken from the mono record in HPS DDR: Flashback's and Backgammon's
opening tunes are the disc's, sample for sample, and the other titles' agree
with simulated runs or with earlier kit runs. Backgammon's tune ends before the
conformance recording starts, so its audio step fails there.

These runs were of the revisions named in the branch history before this code
came into this repository. They are not a release qualification.
