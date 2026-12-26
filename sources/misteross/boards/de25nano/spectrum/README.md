# DE25 standard ZX Spectrum

This lane brings the FES ZX Spectrum to the DE25-Nano on the managed
MENU/ZX81 board recipe: the same GHRD, HDMI shell, kernel-owned allocated
display and atomic computer transport at peripheral offset `0x10300`. It
builds one core that is the 48K, the 128K/+2, the +2A/+3 or the Pentagon 128 by
setting. Its producer is
`../producers/build_spectrum_package.py`, selected by the `de25-nano`
`fes.spectrum` recipe. The one-core package has simulation evidence only; the
four one-model packages it replaces signed off, showed the 48K BASIC screen and
the 128K menu on kit D25 (#1937) and booted +3 and TR-DOS disks (#2046). The work toward tier 1 on DE25 is tracked in #2042.

## What differs from the DE10 core

The machine sources under `cores/fes-spectrum/rtl` are compiled as they are.
Three things the DE10 shell relies on do not exist on this board, and each has
a DE25 replacement in `../shared-rtl/`:

| DE10 | DE25 |
| --- | --- |
| ROM bytes linked into blank M10K lanes at install (format 3) | `fes_spectrum_firmware_rom`: block RAM filled at launch through [`fes.fabric.firmware-upload`](../../../../mister-packages/docs/firmware-upload.md) |
| Tape image in the reserved HPS DDR window (`fes_media_ddr`) | `fes_media_sdram`: the same client ports over the board SDRAM |
| 52.224 MHz system PLL on the fabric | `../machine/machine_pll.ip` on `CLOCK1_50`: 52.222222 MHz for the machine and 12.287582 MHz for audio (both -34 ppm, in the DE10 ratio), in place of the stock audio PLL |

`fes_spectrum_core` is the portable core: firmware front end, mailbox,
keyboard, tape store, machine, 720p capture and the audio mix. Its edge
sockets are vacant. `derive.py` makes the only source changes, at build time
and with exact anchors: the machine's ROM instance gains the firmware write
port, three inferred memories take the `M20K` hint, and the shared transport
is sliced out of the ZX81 computer file. A changed anchor fails the build.

`fes_firmware_upload` sits between the transport and the mailbox. It answers
the four firmware opcodes, refuses an Execution release until a complete image
with a matching CRC-32 is committed, and passes everything else to the mailbox
unchanged. The mailbox and its capability word are the DE10's; the display has
no HPS DDR window bit, as on the ZX81. No Sinclair or Amstrad ROM bytes are in
this repository or in a build.

The computer slave and its transport stay on the 100 MHz peripheral clock, so
the Qsys topology and its qualified reset and crossing constraints are the
ZX81's. The machine clock enters the component as a bare clock.
`fes_gp_crossing` carries the GP request and reply words between the two
clocks with the mailbox's own toggle handshake; transport health and the reset
release cross as single levels. `spectrum-clocks.sdc` names each crossing; no
clock group is cut.

The tape is the first 16 MiB of the SDRAM, through the ramtest lane's
`fes_de25_sdram` controller on the machine clock, one halfword a command. The
disk (media unit 1), which the +2A/+3 and the Pentagon read, is the next 16 MiB. One
`fes_media_sdram` holds both: the unit number is its top address bit, the deck
streams the tape from byte 0, and the disk controller reads track bytes
through the fetch port. Fetches go before the stream, so the two never issue
SDRAM commands at once. The disk is read-only, as on the DE10.

## Run

```sh
make test   # derivation contracts; no simulator or Quartus
make sim    # all four models through the real computer slave
make project VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
make build QUARTUS_ROOTDIR=/absolute/altera_pro/26.3 \
  VENDOR_ARCHIVE=/absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip OUTPUT=/new/private/path
```

`sim` assembles the open diagnostic firmware and drives the component's
Avalon computer slave on three unrelated clocks, against a logical SDRAM
model. It checks identity and capabilities, that execution cannot be released
without firmware, a wrong size, a wrong CRC and out-of-order data, the stored
image, a PZX tape committed in two chunks (one byte pair straddling a
halfword) and read back from SDRAM by the firmware's loader, HID and
controller input, and that a hold keeps the firmware. On the +2A/+3 and the
Pentagon it also commits an 8 KiB disk to media unit 1, checks it lands 16 MiB
up without touching the tape, and waits for the drive to read the disk's
header back through the fetch port. The HPS, scanout memory
master, PLLs, SDRAM pad timing and HDMI are not modeled.

`build.py` is this machine's spec for the shared builder, `../machine/board.py`,
which the Atari ST uses too. `project` permits inspection of local edits. `generate` and `build` require
clean committed source and an output directory that does not exist. A build is
a diagnostic candidate with the HPS-first Linux artifacts beside it; it has no
timing review, no reviewed input/output reference and no package identity.

## Open

- The one-core build has not been fitted. The 48K and 128K builds before it
  [passed signoff](../../../docs/validation/2026-11-18-de25-machine-signoff/README.md).
- The frame-bank load at frame end assumes a machine frame (about 20 ms) is
  longer than a pixel frame (16.7 ms).
- SDRAM pad timing at the machine clock. The controller was qualified on the
  board at 50 MHz; the half-period sample is 4% shorter here.
- The edge sockets. The package declares the tape and the disk and, optional as
  on DE10, the three snapshot classes and both disk controllers
  (`fes.media.spectrum-disk-plus3` and `fes.media.spectrum-disk-trdos`), from
  which FogCast chooses the disk format and the model. Kit conformance
  (`config/de25-conformance.json`) runs one title through all four models with
  tapes, snapshots and disks; the one-core package has not run it yet.
