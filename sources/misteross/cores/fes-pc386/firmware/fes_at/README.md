# FES AT System BIOS 1.00

FES AT is an experimental 64 KiB system ROM for the DE25 486SX, 486DX
and Pentium-class machines. It runs from the x86 reset vector, initializes
the AT devices, calls the independent VGA option ROM, and boots the primary
IDE disk. POST and Setup use 80 × 25 colour text, the VGA character set,
and an original FES design.

The system ROM, its NASM sources and build script are original work under
[GPL-3.0-only](COPYING). The design follows the machine's register interfaces,
the FES disk geometry and CMOS contracts, and the guest-visible behavior
exercised by the PC tests. No vendor firmware, fonts, logos or Bochs system
BIOS code are included in the system ROM. The separate FES VGA option ROM
at C0000h retains its LGPL-2.1-or-later licence.

## Build

With Python 3 and NASM installed, run `python3 build.py` in this directory.
The standalone source distribution writes `build/fes-at.bin` and a NASM
listing beside it. Inside FES, these commands run from `sources/misteross`.

```sh
python3 cores/fes-pc386/firmware/fes_at/build.py
python3 cores/fes-pc386/firmware/fes_at/build.py --rom --download
```

The first command writes `build/firmware/fes-at/fes-at.bin`. It assembles
`bios.asm`, fills unused space with FFh and sets the last byte so the
8-bit sum of the system ROM is zero. The ROM maps at F0000h, with the
reset jump at FFFF0h and a fixed revision date. The second command also
writes `build/firmware/fes-at/fes-at.hex` in the board's 128-bit word
format. It checks the VGA image's SHA-256 against `firmware.lock`. If
the VGA binary is missing, the existing FES firmware recipe builds both
of its locked images. Only its VGA binary enters the experimental pair.
In-tree `--download` permits fetching missing pinned tools.

## At power-on

For an interactive preview from `sources/misteross`, run
`python3 cores/fes-pc386/firmware/fes_at/build.py --preview gtk --download`.
Use `sdl` or `curses` in place of `gtk` for another QEMU display backend.
The preview uses a temporary disk overlay on the FES FreeDOS image.
Closing QEMU discards disk and CMOS changes.

Press **Delete** or **F2** during POST to enter Setup. **Enter** boots
immediately. A missing disk or invalid boot signature leaves **Enter** for
retry and **Delete** for Setup. The setup utility shows the CPU, RAM,
primary master, display and current RTC. FES supplies the installed hardware,
launch time and disk selection.

Use **Up** and **Down** to select a row. **Enter**, **Space**, **Left**,
**Right**, **Page Up**, **Page Down**, **+** and **−** change a value.
**F6** loads defaults into the editor. **F10**, **Y** saves and boots.
**Esc** exits and asks before discarding edits.

| Setting | Default | Effect |
| --- | --- | --- |
| Quick Power On Test | Enabled | Disable to sample and restore a word per KiB of conventional memory on the next POST, skipping reserved and stack areas. |
| Boot Up NumLock | On | Select numeric or cursor input on the keypad. |
| Power On Beep | Enabled | Enable a short PIT channel 2 tone at POST. |
| BIOS Disk Writes | Allowed | Block CHS and packet writes through INT 13h. Direct IDE commands remain possible. |
| Typematic Rate | Normal | Choose 10 characters/s after 500 ms or 30 characters/s after 250 ms. |
| Setup Key Delay | 1 sec | Allow one or three seconds to enter Setup on subsequent boots. |
| INT 13h Extensions | Enabled | Disable packet disk calls for CHS-only software. |

CMOS 68h–6Bh contains `F1`, seven option bits in table order, and the
complement of the option byte. The first signature byte is written last.
Missing settings select defaults. A damaged signed record displays a
warning and selects defaults. Saving writes guest CMOS. Persistence across
FES launches depends on the existing machine record save and restore path.

## Guest interface

* The PIC, PIT, AT DMA cascade, keyboard controller and RTC are initialized
  before the VGA option ROM is checked and called. VGA supplies INT 10h.
  The AT numeric error interrupt acknowledges IRQ13 and calls INT 02h.
* INT 11h and 12h report equipment and 639 KiB conventional RAM. The EBDA
  occupies the last KiB at 9FC00h. INT 15h provides C0h/C1h configuration,
  A20 control, a timed wait at the POST timer rate, an AH=87h protected-mode
  block copy for the 16 MiB machine, and 88h/E801h/E820h memory queries.
* INT 13h handles a single LBA28 master at 1F0h, exposed as drive 80h.
  IDENTIFY provides capacity and geometry. CMOS 39h selects direct, LBA,
  LARGE or R-ECHS translation. CHS and 16-byte disk packets share the PIO
  transfer path, including a busy wait after every store. Functions 41h,
  42h, 43h and 48h support extension discovery, reads, writes and parameters.
  Transfers use conventional segment addresses and up to 127 sectors.
* INT 16h handles US keyboard input, a BIOS key queue, enhanced reads and
  typematic programming. INT 15h C2xx supports a three-byte PS/2 mouse,
  reset, ID, callback installation and enable/disable. INT 1Ah handles
  BIOS ticks and BCD date/time. A CPU reset with the 8042 system flag set
  and CMOS shutdown code 0Ah resumes at the far pointer in 0040h:0067h.
* INT 19h loads sector zero at 0000h:7C00h, checks for 55h AAh and enters
  with DL=80h. INT 18h handles a boot failure. Port 80h emits POST progress
  including 51h for the Setup key window, 52h for Setup, 60h for boot,
  7Ch for handoff, and E1h–E4h for video, boot, keyboard or RAM errors.

This is a DOS-oriented subset. It has no floppy or CD boot, PCI, PnP, APM,
serial or printer hardware support. Only the fixed VGA option ROM runs.
Other BIOS functions, complete keyboard layouts, DOS extenders and Windows
compatibility need further coverage.

## Reproduce the checks

Run from `sources/misteross`. The live QEMU checks use `qemu-system-i386`
with the ISA PC machine, 16 MiB RAM, the locked VGA image and temporary
disk overlays. The DOS input test uses mtools and the existing FreeDOS
fixture builder. The three RTL commands use Verilator (tested with 5.032),
a C++ compiler and make.

```sh
python3 tests/test_fes_at_bios.py
python3 tests/test_fes_at_bios.py --qemu --download
python3 boards/de25nano/pc386/sim.py --model 486sx --fes-bios probe --download
python3 boards/de25nano/pc386/sim.py --model 486dx --fes-bios probe --download
python3 cores/fes-pcp5/sim/at_system.py --fes-bios probe --download
```

QEMU saves `post.ppm`, `setup.ppm` and `freedos.ppm` in
`build/firmware/fes-at/`. The RTL probe checks VGA text memory, drives
Setup through the keyboard mailbox and boots a disposable test disk. It
checks the CMOS edit, BIOS services, extended memory, paged ATA transfers
and an 8042 CPU reset. Only FES exercises the CPU-only reset. The QEMU
system reset exercises saved settings across a fresh POST.

Use `--fes-bios boot` for the longer FreeDOS machine bench. Omitting
`--fes-bios` selects the existing locked firmware. The experimental
outputs live in a separate `fes-at/` simulation directory. No production
firmware lock, package, timing check or seal changes. A shipping build
needs its own recorded ROM identity, timing, seal and exact-artifact
DE25 hardware validation on each affected model.
