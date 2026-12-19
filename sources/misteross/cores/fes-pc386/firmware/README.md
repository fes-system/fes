# pc386 firmware

The [FES AT and Super VGA BIOS](fes_at/README.md) pair builds from
original GPL-3.0-only sources, including the fonts. Both the DE10 and
DE25 486 package recipes (`fes.pc386`) link it by default, and
`sim_fes_pc386.py` selects it by default across its suites (`--bochs-bios`
selects the legacy Bochs BIOS and LGPL VGABios). Select FES AT/VGA with
`--fes-bios` in the DE25 Pentium simulator.

The DE25 Pentium package recipe (`fes.pcp5`) defaults to the locked
Bochs BIOS and LGPL VGABios below. See the [pc386 machine firmware design](../../../docs/pc386-machine-design.md#firmware)
and [firmware builder](../../../scripts/build_pc386_firmware.py).

| Image | Source | Build | Size | Licence |
| --- | --- | --- | --- | --- |
| `pc386-bios.bin`, at F0000h | [`rombios/`](rombios/): the Bochs ROM BIOS `rombios.c` at Bochs `REL_3_1_FINAL` (`30cfd566`) | `BIOS-bochs-legacy`: `-DLEGACY`, no 32-bit part | 64 KiB | LGPL-2.1-or-later |
| `pc386-vgabios.bin`, at C0000h | [`vgabios/`](vgabios/): the LGPL VGABios 0.9d (`12d978bd`) | with `-DVBE`, without `-DPCIBIOS` | 32 KiB | LGPL-2.1-or-later |

Each tree's `source.json` records the upstream repository and commit, every
file's upstream path and hash, and the dated local changes; a changed file
keeps its upstream hash beside its own. The build fetches dev86 (`bcc`,
`as86`; GPL-2.0) at tag `v1.0.1` into the ignored `build/` directory only with
`--download`, from dev86's repository or, when that cannot supply the commit,
from the mirror archive `firmware.lock` pins by SHA-256 (a shallow repository
of that one commit, so git still checks the commit itself), preprocesses with the host gcc as the upstream makefiles do,
and checks both images against [`firmware.lock`](firmware.lock), which also
fixes the build-date strings so the images are reproducible. The lock pins the
SHA-256 of `pc386-rom.hex` too (`rom_hex`), and the script never writes a ROM
hex that differs from it. The pc386 seal does not run this script's code: it
checks the ROM hex the script wrote, at the path `pc386_system.sv` reads,
against that pin before and after Yosys elaborates the machine (#1984).
`--update-lock` records new digests, the ROM hex's included, after a
deliberate change.

```sh
python3 scripts/build_pc386_firmware.py --download
```

## Local changes

Marked in the source with `FES <date>` comments, as LGPL-2.1 section 2 asks of
a modified library:

- `rombios.h`: `BX_PCIBIOS`, `BX_APM` and `BX_PNPBIOS` are 0. pc386 has no PCI
  bus, APM or PnP; the legacy build's PCI BIOS would only find FFh at CF8h.
- `rombios.c`: the POST call to `pci_set_pam_regs_ro` is built only with the
  PCI BIOS; upstream it is unconditional and does not assemble without it.
- `rombios.c`: INT 16h AH=03h AL=00h/05h sets the typematic rate and delay
  with keyboard command F3h, and INT 16h AH=09h reports it.
- `rombios.c`: A20 goes through both of pc386's controls, the 8042's output
  port bit 1 and port 92h bit 1, since A20 is on while either is set.
  - **POST** gates A20 off for the OS through both. It reads the output port
    with D0h and writes it back with D1h, with bit 1 clear and bit 0 set (clear
    resets the CPU). This happens in `keyboard_init` while the keyboard is
    disabled and the aux interface is off, so the D0h response cannot meet a
    device byte. A shutdown-byte resume skips it and keeps its A20 state.
  - **`set_enable_a20`** (INT 15h AX=2400h/2401h, 87h and 89h) enables
    through port 92h only when A20 is off. To disable, it clears port 92h and
    then, if A20 is still on, writes the output port with the AT BIOS's DDh.
    So 87h puts back exactly the state it found.
  - **AX=2402h** reports the state memory sees (`get_enable_a20`, a wrap test
    at 500h).

  Upstream drove port 92h alone, so on pc386 A20 stayed on through POST and
  through every BIOS disable.
- `rombios.c`: INT 15h C2xx, the PS/2 pointing-device services, run with the
  keyboard interface disabled ([#1330](https://github.com/DeanoC/fes/issues/1330)).
  They exchange bytes with the aux device through the 8042 with interrupts
  off. Upstream, a key byte in the output buffer was read as the command
  byte, or held the device's reply behind it while `get_mouse_data` spun
  forever.
  - `int15_handler_mouse` calls `mouse_exchange_begin` before each call and
    `mouse_exchange_end` (AEh) after it, so every exit path enables the
    keyboard again.
  - `mouse_exchange_begin` sends ADh. A byte already in the output buffer
    goes to its interrupt handler, INT 09h or INT 74h, with interrupts on, so
    a key is not lost. A byte that no handler takes within 4,096 status
    reads (its IRQ masked, or a higher IRQ in service) is discarded.
    INT 09h sends AEh as it exits, so ADh is sent again until the buffer is
    empty behind it.
  - `get_kbd_command_byte` reads the command byte (20h) for
    `inhibit_mouse_int_and_events` and `enable_mouse_int_and_events`,
    discarding an aux byte ahead of the reply.

- `rombios.c`, `rombios.h`: POST programs PIT counter 1, the refresh timer,
  as an AT BIOS does: binary, LSB only, mode 2, count 18 (15.09 µs). Port 61h
  bit 4 toggles with its output, and INT 15h AH=86h counts those toggles as
  15 µs each. Bochs toggles the bit by itself, so upstream never set the
  counter, and on pc386 every AH=86h wait that needed a toggle never returned
  ([#1150](https://github.com/DeanoC/fes/issues/1150)). `rombios.h` names port
  41h `PORT_PIT_COUNTER1`.
- `rombios.c`, `rombios.h`: POST programs PIT counter 2, the speaker timer, in
  the mode an AT BIOS's POST beep leaves it: binary, LSB then MSB, mode 3, with
  the IBM BIOS BEEP routine's count 0533h (896 Hz). Port 61h's gate and speaker bits stay off, so it does not beep. Games such as
  Ultima VI write only a count to port 42h and toggle port 61h bits 0 and 1,
  so they need that mode. Upstream never programs the counter, which then stays
  in KF8253's reset state (mode 0, MSB-only counts), and those games' speaker
  effects played no tones ([#1457](https://github.com/DeanoC/fes/issues/1457)).
  `rombios.h` names port 42h `PORT_PIT_COUNTER2`.
- `rombios.c`: after the copyright line the ROM carries a BIOS identification
  line, `Compatible: IBM PC/AT 1984, FES pc386 BIOS.`, in the shape of a period
  AT BIOS's copyright line. That shape is a 198x year, then a comma, dash or
  space, then a capitalised name ending in a full stop. 1984 is the PC/AT's
  year. Programs find the BIOS vendor by such a year, and every AT BIOS of the
  time has one; the upstream ROM's only year is 2001-2026. SpeedSys 4.78's scan
  leaves DS at F000h when it finds no year, so its speed test then sorted the
  VGA ROM for ever ([#1557](https://github.com/DeanoC/fes/issues/1557)).
  `tests/test_pc386_machine.py` replays that scan on the line and on a built
  image.
- `rombios.c`: INT 13h AH=08h reports the highest cylinder below the AT's
  diagnostic cylinder: the parameter table's count less two, as the IBM PC/AT
  BIOS reports it. Upstream took off only one, while its own AH=15h already
  left the diagnostic cylinder out of the disk's size. Windows' 32-bit disk
  driver, WDCTRL, compares AH=08h with the INT 41h table, allows for the AT's
  reserved cylinder, and refused the disk at "phase 03"
  ([#1719](https://github.com/DeanoC/fes/issues/1719)). Partitions still reach
  the last cylinder: reads and writes check the drive's own geometry. A
  one-cylinder disk reserves none, in AH=08h and AH=15h alike; upstream's
  AH=15h reported it as empty.
- `rombios.c`: the INT 75h handler (IRQ 13, the coprocessor's error) keeps
  AX and writes 00h to port F0h, as the IBM PC/AT BIOS's `INT_287` does
  (PUSH AX, OUT F0h, EOI to both PICs, POP AX, INT 02h). Upstream left the EOI
  value in AL. FreeDOS's interrupt-stack switcher keeps its stack size in AX
  across the handler it calls, so each IRQ 13 moved its stack pool by the
  difference, onto the MCB chain
  ([#1768](https://github.com/DeanoC/fes/issues/1768)).
- `vgabios.c`: INT 10h AH=00h, the mode set, keeps every register but AL, as
  IBM's VGA BIOS does: the dispatcher saves ES, DS and the general registers
  around `biosfn_set_video_mode`. Upstream saved only DS, BX, CX and AX, so the
  mode set returned with DX changed. MicroProse's `MGRAPHIC.EXE`, which
  Darklands and its Art Gallery load, keeps the mode it asked for in DL and
  compares it with INT 10h AH=0Fh's AL, so it judged mode 13h unsupported and
  printed its message from the wrong offset
  ([#1553](https://github.com/DeanoC/fes/issues/1553)). SCROLLT.COM's
  `modeset` check (`--suite scroll`) sets modes 13h, 93h and 03h and counts
  the registers kept.
- VBE ([#2217](https://github.com/DeanoC/fes/issues/2217)): `vbe.c` and
  `vbe.h` are vendored and the VGA BIOS is built with `-DVBE`, for the DISPI
  interface pc386's VGA has where its `VBE` parameter is on
  ([design](../../../docs/pc386-machine-design.md#vbe)). Where it is off,
  `vbe_init` reads no DISPI ID back and the BIOS offers no VBE. Four local
  changes: POST does not print VBE's banner ("Bochs VBE Display Adapter
  enabled", or its red "NO Bochs VBE Support" line), so the boot screen is
  the same with and without DISPI; `pci_get_lfb_addr` in `vgabios.c` returns "no PCI LFB" without
  probing ports CF8h and CFCh, since pc386 has no PCI; `vbe.h` puts the LFB
  at 03E00000h, the top 2 MiB of the CPU's 64 MiB physical space, instead
  of E0000000h; and `mode_info_check_mode` in `vbe.c` rejects the 4-bit
  planar modes, which the hardware does not support yet. The image ends at
  7EDAh, 294 bytes short of 32 KiB.

- `rombios.c`, `rombios.h`: the floppy change line, slice F2 of
  [removable media](../../../../../docs/design/pc386-removable-media.md)
  ([#1694](https://github.com/DeanoC/fes/issues/1694)).
  - **INT 13h AH=15h** returns AH=02h, a drive with a change line, when the
    drive's CMOS 10h type is 2-5, as an AT BIOS reports a 1.2M, 720K, 1.44M
    or 2.88M drive. Type 1 (360K) keeps AH=01h and an absent drive AH=00h.
  - **INT 13h AH=16h** answers from the controller's DIR for such a drive: it
    selects the drive and its motor as `floppy_prepare_controller` does,
    reads 3F7h bit 7, and returns AH=00h with CF clear when it is clear. On a
    change it clears the drive's recalibration bit in 40:3E and the "media
    type established" bit of its media state at 40:90, so the next access
    senses the medium and rereads the disk, then returns AH=06h with CF.
    A 360K drive (type 1) always reports a change, and an absent drive a
    timeout (AH=80h), as the AT BIOS's DISK_CHANGE does.
  - **`floppy_drive_recal`** steps the head in one cylinder, with a Seek to
    cylinder 1, before the Recalibrate when the change line is active. A
    drive resets that line only when it sees a step pulse with a disk in it,
    and Recalibrate issues step pulses only "as long as the TRKO pin is low"
    (82077SL datasheet 290410-001, RECALIBRATE; the 82077AA's superset), so a
    head already at cylinder 0 would leave the line set and every later
    access would be told the disk had changed again. INT 0Eh ends the seek
    with its own Sense Interrupt Status, as it does for the Recalibrate.

  Upstream always reported no change line, so DOS treated the drives as
  XT-style and assumed a change after two idle seconds. The IBM PC/AT BIOS's
  own diskette listing (5170 BIOS source, `DSKETTE.ASM`) settles each answer:
  `DISK_TYPE` returns CHGLN for an 80-track drive and NOCHGLN for a 40-track
  one; `DISK_CHANGE` reads 3F7h through `READ_DSKCHNG`, which turns the motor
  on first, and reports a timeout when there is no drive; and `MED_CHANGE`
  resets the change signal with "THIS SEQUENCE OF SEEKS", a seek to cylinder 1
  and back to cylinder 0, after clearing the drive's media state. This BIOS
  puts that seek in `floppy_drive_recal`, which the media sense calls on the
  next access. `--suite floppy` checks the whole sequence across four swaps.
- `rombios.c`: POST takes a reset with the 8042's system flag (status bit 2)
  clear as a power-on, ignores the CMOS 0Fh shutdown status, and still clears
  it. The IBM PC/AT BIOS's POST does the same (5170 BIOS source, `TEST1.ASM`,
  "CHECK FOR PROCESSOR SHUTDOWN": `IN AL,STATUS_PORT`, `TEST AL,SYS_FLAG`, and
  without the flag `JMP SHUT0`, the power-on code). `keyboard_init` writes
  command byte 65h, not upstream's 61h, so the flag stays set after POST, as
  the IBM BIOS's 45h and 4Dh keep it, and a CPU reset after POST still resumes
  through its shutdown status. `pc386_kbc` already clears the flag at a machine
  reset, sets it on self-test AAh and keeps it across a CPU reset.

  The `fes.pc386.machine` record keeps CMOS across launches. A Stop while a DOS
  extender runs can save the status the extender left in 0Fh (09h under
  DOS/4GW, DOOM's extender), and upstream's POST then panicked on 09h, or
  resumed into the launch's cleared memory, with a black screen (#2353). The
  `a20` suite launches with CMOS 0Fh = 09h: the boot must reach the prompt and
  its `resume` check must still resume through 0Ah.
- **ATA PIO writes wait for `!BSY` (`rombios.c`):** `ata_cmd_data_io` now calls
  `await_ide(NOT_BSY, iobase1, IDE_TIMEOUT)` unconditionally before reading the
  status register after transferring each sector. Upstream only awaited `!BSY`
  on reads (`ioflag == 0`), assuming writes completed asynchronously in a host
  buffer; DE25 demand-paged ATA keeps `BSY` asserted after the last sector word
  until the sector write RPC finishes so RPC errors report on the write command,
  which caused BIOS writes to see `BSY=1` and return `INT 13h AH=0Ch` (#2635).

The boot order and the boot device need no patch: the machine writes CMOS
2Dh, 38h, 3Dh and 3Fh from the launch's boot device. The floppy POST and INT
13h floppy paths reach the floppy controller (`pc386_fdc`) only when CMOS 10h
fits a drive, which slice F2 drives from the machine's configuration; the
sealed core still fits none until slice F3 reads them from the
`fes.pc386.machine` record. The Bochs debug ports
400h-403h and VGABios's 500h are the machine's debug sink.

## Licence obligations

The images are separate programs loaded into ROM, not linked with the RTL.
Their corresponding source is these trees and patches at the package's source
revision, with the build script, in the public FES repository; `COPYING` in
each tree is the LGPL-2.1 text and the upstream notices are kept.
