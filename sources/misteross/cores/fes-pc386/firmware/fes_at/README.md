# FES AT and Super VGA BIOS 1.00

These two ISA ROMs are the default firmware for the DE10 `fes.pc386` and
DE25 486SX/486DX packages and optional for Pentium-class machines. The reset
vector enters the system ROM, which initializes the AT, checks the option ROM
header and checksum, calls `C000:0003`, selects colour text mode and boots
floppy, primary IDE disk or ATAPI CD-ROM (El Torito no-emulation and floppy
emulation) according to CMOS `3Dh`/`38h`.
The option ROM installs INT 10h, supplies the fonts and programs VGA
and the FES DISPI extension. POST reports VESA support from the controller
query and Setup uses an 80 × 25 text display.

Both ROMs, the NASM source, the FES Console glyph designs and build script
are original work under [GPL-3.0-only](COPYING). The design follows the
FES register, geometry and CMOS interfaces and the guest behavior exercised
by the PC tests. No external BIOS binary, vendor code, font or logo is
needed. The production firmware and its lock remain separate.

The shared VGA source also builds a separately locked 286 ISA VGA option
ROM for the PC286 core. The 286 configuration uses 16-bit register saves,
80286 instruction encodings, standard VGA modes and the same original
FES Console fonts, without the DISPI/VBE services. See the [286 core
guide](../../../fes-pc286/README.md#fes-vga286-option-rom) for its
independent build and qualification.

## Build

Run `python3 build.py` in this directory with Python 3 and NASM installed.
A standalone build writes the binaries and assembly listings under `build/`.
The in-tree output directory is `sources/misteross/build/firmware/fes-at/`.

| File | Size | Mapping |
| --- | --- | --- |
| `fes-at.bin` | 64 KiB | F0000h, reset jump at FFFF0h |
| `fes-vga.bin` | 32 KiB | C0000h, 55h AAh header and 64 units of 512 bytes |

The builder generates font data in a temporary directory, assembles both
images with fixed revision data and sets each final byte so the sum of all
bytes in that ROM is zero modulo 256. In the tree, run the following from
`sources/misteross` for the additional `fes-at.hex` pair in the board's
128-bit format. The optional `--download` permits fetching missing tools.

```sh
python3 cores/fes-pc386/firmware/fes_at/build.py --rom --download
```

## At power-on

For an interactive preview from `sources/misteross`, run
`python3 cores/fes-pc386/firmware/fes_at/build.py --preview gtk --download`.
Use `sdl` or `curses` in place of `gtk` for another QEMU display backend.
The preview uses a temporary disk overlay on the FES FreeDOS image.
Closing QEMU discards disk and CMOS changes. Append `--wfw` with `gtk` or
`sdl` to use the locally installed `wfw-msdos` drive. Type `win` at the DOS
prompt. On QEMU, acknowledge the WDCTRL warning to run on BIOS disk I/O.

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
  LARGE or R-ECHS translation. Legacy requests issue CHS commands when
  IDENTIFY confirms a matching geometry so the completed ATA registers
  identify the sector that WDCTRL requested. Translated and packet calls
  use LBA28. Both paths wait for every store to complete. Functions 41h,
  42h, 43h and 48h support extension discovery, reads, writes and parameters.
  Transfers use conventional segment addresses and up to 127 sectors.
* INT 16h handles US keyboard input, a BIOS key queue, enhanced reads and
  typematic programming. `keyboard_irq` skips only auxiliary (PS/2 mouse)
  bytes (`0x64` bit 5) rather than requiring `OBF=1`, so DOS games that hook
  INT 09h, read port `0x60` and chain to the BIOS handler still populate
  INT 16h from the latched 8042 output byte. `init_keyboard` keeps IRQ1
  masked in the 8042 command byte across `AAh`/`55h` and `F4h`/`FAh`, and
  BIOS polling paths (`init_keyboard`, `INT 16h AH=03h`, `INT 15h C2xx`)
  clear any already-consumed pending `IRQ1` via master 8259 poll (`0Eh`)
  and specific EOI (`61h`) so stale `60h` bytes are not decoded once `IF`
  resumes. INT 15h C2xx supports a three-byte PS/2 mouse,
  reset, ID, sample rate, resolution, scaling, status, callback installation
  and enable/disable. IRQ12 and the detected drive's IRQ14 are unmasked
  for protected-mode drivers. INT 1Ah handles
  BIOS ticks and BCD date/time. A CPU reset with the 8042 system flag set
  and CMOS shutdown code 0Ah resumes at the far pointer in 0040h:0067h.
* INT 19h boots floppy drive A: when CMOS 3Dh selects A:-first boot and drive A:
  is fitted, falling back to IDE drive 80h if absent or unbootable, and enters
  with DL=00h or DL=80h respectively. INT 13h also handles AT floppy drives
  00h–01h (reset, status, read/write/verify sectors, format track, parameters,
  disk type, change line, media type) via DMA channel 2 and IRQ6. INT 18h
  handles a boot failure. Port 80h emits POST progress
  including 51h for the Setup key window, 52h for Setup, 60h for boot,
  7Ch for handoff, E1h–E4h for video, boot, keyboard or RAM errors and
  E5h for an unhandled divide, opcode or coprocessor fault.

This is a DOS-oriented subset. It has no CD boot, PCI, PnP, APM,
serial or printer hardware support. Only the fixed VGA option ROM runs.
The US keyboard layout and the tested Windows configuration are the
current compatibility targets.

## Video services

* INT 10h provides text pages, cursor position and shape, rectangular
  scrolling, character and string output, teletype, legacy pixel I/O,
  attribute and DAC access, font loading, display identification and
  selected video-state save and restore. The ROM supplies 8 × 8, 8 × 14
  and 8 × 16 CP437 bitmaps. Box rules reach the cell edges and the VGA
  line-graphics setting extends them through column nine.
* The mode table covers 00h–07h and 0Dh–13h. Primary checks cover
  03h colour text, 12h planar 640 × 480, 13h packed 320 × 200 and
  unchained VGA register programming by applications. The 04h regression
  covers CGA memory layout and scrolling. Alternate timings, monochrome
  palettes and font changes have less coverage.
* With DISPI present, VBE 2.0 real-mode functions 4F00h–4F0Ah provide
  controller and mode information, mode set/get, state, window A, logical
  pitch, display start, DAC width, BGR palette transfers and the 32-bit
  protected-mode interface (`SetWindow`, `SetDisplayStart`, `SetPaletteData`,
  I/O port list). The display
  supports 2 MiB of indexed video RAM, a 64 KiB bank at A000h and a
  linear window at physical 03E00000h on the DE25 machine. The QEMU ISA
  preview has a different memory map and uses banked access.
* The ROM advertises only 8-bit packed modes. There is no high-colour
  driver or VBE graphics text console.
  WfW uses its standard 16-colour VGA driver. The VESA tests use separate
  disks and check the linear window on the FES model.

| VBE mode | Width × height |
| --- | --- |
| 100h | 640 × 400 |
| 101h | 640 × 480 |
| 103h | 800 × 600 |
| 150h | 320 × 200 |
| 151h | 320 × 240 |

## Reproduce the checks

Run from `sources/misteross`. The live QEMU checks use `qemu-system-i386`
with the ISA PC machine, 16 MiB RAM, the FES VGA image and temporary
disk overlays. The DOS input test uses mtools and the existing FreeDOS
fixture builder. The three RTL commands use Verilator (tested with 5.032),
a C++ compiler and make.

```sh
python3 tests/test_pc386_fes_at_bios.py
python3 tests/test_pc386_fes_at_bios.py --qemu --download
python3 scripts/sim_fes_pc386.py --suite vga --fes-bios --download
python3 scripts/sim_fes_pc386.py --suite vbe --fes-bios --download
python3 boards/de25nano/pc386/sim.py --model 486sx --fes-bios probe --download
python3 boards/de25nano/pc386/sim.py --model 486dx --fes-bios probe --download
python3 cores/fes-pcp5/sim/at_system.py --fes-bios probe --download
```

QEMU saves `post.ppm`, `setup.ppm`, `freedos.ppm` and the banked
`vesa.ppm` colour chart in `build/firmware/fes-at/`. The VGA and VBE
machine suites boot their existing test disks with the 486 CPU oracle
and FES peripherals. They compare the presenter and replay captured
register and memory accesses against the Bochs VGA device model.
Reports under `build/sim/fes-at-486/` include both ROM hashes.

The RTL probe checks VGA text memory, drives
Setup through the keyboard mailbox and boots a disposable test disk. It
checks the CMOS edit, BIOS services, extended memory, paged ATA transfers
and an 8042 CPU reset. Only FES exercises the CPU-only reset. The QEMU
system reset exercises saved settings across a fresh POST.

Use `--fes-bios boot` for the longer FreeDOS machine bench. The default
simulation profile uses the Bochs BIOS and LGPL VGABios.

The DE25 486SX and 486DX package producer
(`boards/de25nano/producers/build_pc386_package.py`) links FES AT and Super
VGA by default. For a manual build, run `build.py --rom` as shown above
before invoking the producer. The combined ROM build uses the pinned
NASM 2.16.03 toolchain. The managed DE25 seal generates the ROMs automatically. The Pentium producer
(`boards/de25nano/producers/build_pcp5_package.py`) selects this pair with
`--fes-bios`.

The producers check both ROMs and their combined hex against `roms.lock`
and bind all three digests to the build record. Source and the GPLv3 license
are in this directory. Each candidate goes through the normal timing, seal
and exact-artifact DE25 hardware checks.


## Windows for Workgroups 3.11

These opt-in checks require the hash-pinned, private `wfw-msdos` drive
described in `docs/pc386-windows-corpus.md` under misteross. Supply the
drive locally. Never distribute Windows files, frames or the disk with the ROMs.

```sh
python3 tests/test_pc386_fes_at_bios.py --qemu --wfw --download
python3 scripts/sim_fes_pc386.py --suite wfw --fes-bios --cpu rtl --drive wfw-msdos --download
```

The first command runs the 486 and Pentium QEMU models with a fresh
snapshot for each. QEMU advances the final sector number, so WDCTRL
reports phase 07,02 with native CHS. The test acknowledges that specific
message. It detects Program Manager and Main on two consecutive frames,
maximizes and restores the window by mouse and keyboard, opens a full-screen
DOS session, saves a second file in Notepad, exits Windows and reads both
unique strings back in DOS. Temporary Windows captures are discarded.

The second command uses the FES display, storage and keyboard models.
The oracle boots MS-DOS and hands off to the 486SX RTL at the prompt.
The existing WfW check types `win` and requires consecutive Program
Manager frames without acknowledging a disk warning or handing execution
back to the oracle. The private frames stay under the ignored simulation
directory. This checks startup. Verifying 32-bit disk access in Control
Panel and running the full kit workflow are separate checks.


On CBL, set `FES_DE25_COMPANION_BIOS=1` for the managed DE25 runner with
an exact-head sealed package and the local `wfw-msdos` drive. The test enters
Setup over HDMI and launches Windows from MS-DOS. It uses the existing mouse,
DOS session and Notepad checks, verifies the files after Stop and relaunch,
and reads the active disk mode in Control Panel. Keep Windows frames and the
private drive off the repository and out of uploaded evidence.
