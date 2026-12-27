# FES Open C64

This is a free replacement for the four ROMs a `fes.c64` machine needs.
Build it on a machine with Python 3 and a checkout of FES. No part of a
Commodore ROM, font dump, disk image, or external assembler is an input.

```sh
make -C sources/misteross c64-openrom
```

Select `sources/misteross/build/c64-openrom/c64-firmware.bin` in the
C64 workbench as the **one** firmware file. On a Linux channel carrying
the `fes-open-c64` catalog object, installing the core supplies that default.
An explicit firmware choice still wins. See [catalog staging](../../../../docs/bundled-firmware.md#fes-open-c64)
for the publication step. The core package, OS and SD card stay unchanged.

## Try it

At the blue `READY.` screen, type these lines. Use RETURN after each one.

```basic
10 FOR I=1 TO 5
20 PRINT I;I*I
30 NEXT I
LIST
RUN
```

Use the cursor keys to edit a listed line, then press RETURN to enter
the changed line. RUN/STOP interrupts a running program. Shift and the
Commodore key together switch between upper-case/graphics and mixed case.
The FES keyboard uses the native layout. For example, Shift+2 types a
double quote, the right bracket key types an asterisk and Escape is
RUN/STOP.

Mount a standard 35-track D64 in drive 8. To see the directory, use
`LOAD"$",8` followed by `LIST`. This replaces the program in RAM.
Use `LOAD"NAME",8,1` for a particular PRG, or `LOAD"*",8,1` for the
first program. Type `RUN` for a BASIC program or follow the author's
start instructions for machine code. Shift+RUN/STOP types the first-file
load and queues `RUN`.

Try [BASIC Lab](examples/README.md) for a menu and editable programs.
Build it from the FES root with
`python3 sources/misteross/scripts/c64_basic_media.py --lab basic-lab.d64`.
Start the disk with Shift+Escape. Press **4** to open Field Notes 64,
edit a line with **1** and Return, then press **W** and **1** to save
the first page on a writable disk. Press **R** and **1** to read it.

## What runs

The computer boots directly to a tokenizing interpreter with 38,911 BASIC
bytes free. It supports the BASIC V2 keyword set, including floating point
and integer variables, arrays, strings, user functions, the clock, PEEK,
POKE, SYS, file channels, LOAD and VERIFY. A cartridge with a CBM80 header
can take control at reset.

The six BASIC vectors at $0300 through $030B support wedges that chain
the saved addresses. The keyboard tables start at $EB81, $EBC2, $EC03 and
$EC78. Common calls include SYS 58640 after setting the cursor column
and row in 211 and 214, SYS 58692 to clear the screen and SYS 64738 to reset.
The cc65 C64 console can call $EA24 after PLOT to set the color pointer
at $F3 from the screen pointer at $D1.

The KERNAL implements the jump table at $FF81 through $FFF3, RAM vectors,
matrix scan, jiffy clock, two-row screen editor, PETSCII controls, channel
selection and serial bus. A separate 6502 runs the drive. The two sides
communicate over the normal IEC wires. The drive steps the head, detects
sync, decodes GCR and checks header and data checksums. It reads PRG,
sequential and user data, wildcard names, directories and direct blocks.
Channel 15 supplies status and accepts initialization, U1, B-R, B-P and
binary M-R, M-W and M-E. Two direct buffers are available with `"#"`.

Use secondary address 0 for a formatted directory. Readers such as
GET# and cc65's `cbm_readdir` can release the bus between bytes. The
drive keeps the current line until the listener acknowledges its last
byte. If another file uses the sector buffer, the drive repeats the
directory search and skips the entries it already sent. Closing and
reopening the directory starts from its two-byte load address.

To check this from BASIC with a D64 mounted, run the following program.
Each GET# reads one byte. Adding a zero byte makes ASC work when the
value is zero.

```basic
10 OPEN1,8,0,"$"
20 FOR I=1 TO 7:GET#1,A$:PRINT ASC(A$+CHR$(0));:NEXT:PRINT
30 CLOSE1
RUN
```

Expect `1 8 1 1 0 0 18`. The first two bytes encode $0801. The next
five begin the title line. The catalog identifies this firmware as
version 1.2. The drive identification on channel 15 stays `FES DOS 1.0`.

## Saving programs

The firmware can write through the 1541 VIA and use a Datasette on
device 1. Both need corresponding hardware. A FES package that holds
the drive write-protected still returns `?WRITE PROTECT ERROR`. A package
without a cassette transport cannot play or record a tape. Updating
firmware alone does not change those capabilities.

On standalone FES packages with `fes.media.c64-disk-write`, create a blank
35-track disk in **Your disks**, insert it and use device 8. Wait for
`READY.` before stopping. A normal stop keeps your library disk changes.
The [disk and cassette guide](../../../FogCast/docs/core-package-library.md#writable-c64-disks-and-cassettes)
explains how to make an independent copy and how to discard changes.

On a writable 1541, start with a blank disk or a copy. To make a fresh
35-track image, run this from the FES root. It refuses to overwrite a file.

```sh
python3 sources/misteross/scripts/sim_c64_openrom.py --blank-disk work.d64
```

Mount it as drive 8. Type these commands, pressing RETURN after each.

```basic
10 PRINT "SAVED ON DISK"
SAVE"HELLO",8
VERIFY"HELLO",8
NEW
LOAD"HELLO",8
RUN
```

SAVE refuses duplicate names. Use `SAVE"@0:HELLO",8` for an intentional
replacement with enough free space for both programs. The drive verifies
each GCR write by reading it back. It reserves new blocks, publishes the
directory entry and only then releases the old chain. Leave the disk in
the drive until the command finishes. An interrupted metadata update
can still leave allocated blocks. Keep a backup.

One writer can use PRG, SEQ or USR channels. Use
`OPEN2,8,2,"NOTES,S,W"`, `PRINT#2,"ONE"` and `CLOSE2` to finish a
sequential file. Close the writer before using other files or direct
buffers. Closing channel 15 also finishes the open writer before
closing all drive channels. It accepts exact-name `R:NEW=OLD` and `S:NAME`, and
direct sector commands U2, UB and B-W. Direct sector commands can
overwrite the directory or allocation map. Format, append and wildcard
scratch are unsupported.

## Program tapes

On FES, `fes.media.c64-tape` provides TAP playback. Insert a C64 TAP,
type `LOAD`, wait for `READY.` and type `RUN`. Inserting the tape presses
PLAY. Eject and insert it again to rewind. Drive 8 stays mounted.
Use a disk for saves on these packages.

For a standard-speed recording use `SAVE"HELLO",1` and press RECORD and
PLAY on a recordable tape. Rewind, enter `LOAD"HELLO",1` and press PLAY.
Bare `LOAD` reads the next program. A named file defaults to drive 8
unless you specify device 1. Use `VERIFY"HELLO",1` on a rewound tape to
compare against RAM. RUN/STOP cancels a transfer. The screen blanks
during cassette I/O and the motor stops on completion.

The KERNAL reads and writes type 1 (relocatable) and type 3 (absolute)
program blocks with an odd parity bit, XOR checksum and a second copy.
To make a TAP v1 image from a PRG with its two-byte load address, run
`python3 sources/misteross/scripts/c64_tape.py hello.prg hello.tap`.
Add `--absolute` for a type 3 header. Sequential tape files, RS-232,
printer emulation and REL positioning are unavailable. Programs
that patch a specific ROM, jump to private routines, rely on exact glyph
shapes, or upload loaders that assume a particular drive memory map or
timing may require a user's original firmware. A working interpreter
and IEC loader do not establish compatibility with every game or demo.

## Source and redistribution

First-party system and drive code and the new glyphs are GPL-3.0-or-later
([COPYING](../../../../LICENSE)). The combined image includes MIT code and
artwork. Distribute the licence texts and make the corresponding sources
available at the build revision. The catalog recipe supplies the notices,
licences, source paths and hashes.

* `basic.asm` and `math.asm` are a port of Microsoft's
  [MIT-licensed BASIC-M6502](https://github.com/microsoft/BASIC-M6502/tree/7460af2c03ae19c0e60ff327489229d2005b9357),
  copyright (c) Microsoft Corporation. The upstream `m6502.asm` SHA-256 is
  `8f9e48dcae34eefce0462f1e7c4379dfe2c8aa98c0b772041d9989b40bcbff3b`.
  [LICENSE.microsoft](LICENSE.microsoft) accompanies the port.
* The maintained source here is ordinary two-pass 6502 assembly. The port
  selects Microsoft's PET I/O configuration (`REALIO=3`) with ROM code,
  five-byte floats, integer support, extended I/O and long errors. It
  expands the original assembler's conditionals and macros, converts
  numeric expressions and tables, places workspace in `basic.inc`, and
  moves the math tail into the system bank. FES supplies startup, the
  editor, the board-specific callbacks and file statements. The build
  uses the port directly and needs no upstream download or preprocessing.
* [asm6502.py](../../cores/fes-c64/diagnostic/asm6502.py) and the
  [FES block face](../../cores/fes-c64/diagnostic/font.py) are MIT
  ([LICENSE.fes](LICENSE.fes)). `characters.py` draws additional letters,
  signs, line graphics and block patterns, then derives both inverse banks.
* Functional references include the
  [KERNAL interface](https://www.pagetable.com/c64ref/kernal/),
  [memory map](https://www.pagetable.com/c64ref/c64mem/),
  [character assignments](https://www.pagetable.com/c64ref/charset/),
  [PETSCII symbols](https://en.wikipedia.org/wiki/PETSCII),
  [SYS calls](https://www.c64-wiki.com/wiki/SYS),
  [interrupts](https://www.c64-wiki.com/wiki/Interrupt),
  [cassette framing](https://www.c64-wiki.com/wiki/Datassette_Encoding),
  [TAP format](https://vice-emu.sourceforge.io/vice_17.html),
  [GCR coding](https://www.c64-wiki.com/wiki/GCR) and
  [IEC bus protocol](https://janderogee.com/projects/1541-III/files/pdf/IEC_disected-IEC_1541_info.pdf).
  The system ROM, glyph generator and drive code are original FES work.

## Image and tests

[The builder](../../scripts/build_c64_openrom.py) links the computer and
drive address spaces separately. The combined image is the DE10 ROM-link
and DE25 firmware-upload input. The separate files and symbol maps help
debug the same bytes in a simulator.

| Offset | File | CPU address | Length |
| --- | --- | --- | --- |
| 0 | basic.rom | $A000 | 8192 |
| 8192 | kernal.rom | $E000 | 8192 |
| 16384 | chargen.rom | $D000 | 4096 |
| 20480 | drive.rom | 1541 $C000 | 16384 |

```sh
python3 -m unittest discover -s sources/misteross/tests -p test_c64_openrom.py
make -C sources/misteross sim-fes-c64-openrom
make -C sources/misteross sim-fes-c64-openrom-ntsc
```

With the optional Python package `py65`, the unit command also changes
eleven keyboard chords at every possible column sample during key-down
and release, with interrupts both enabled and masked. It checks the
SCNKEY jump-table entry, stack balance and resulting PETSCII bytes.

[The machine test](../../scripts/sim_c64_openrom.py) cold boots the FES
RTL, types `?6*7` and Shift+RUN/STOP via HID and uses a synthetic D64.
It releases Shift before the other key in each chord.
It checks the screen, region flag, every loaded byte, a SYS store from
the final sector and the BASIC result. The directory and three linked
sectors span the four disk speed zones. The test never injects a PRG.

For independent system tests, set `FES_C64_X64SC` to an absolute path
to VICE x64sc (tested with 3.9) and run the unit command above with
`-p 'test_c64_openrom*.py'`. Set `FES_C64_VICE_DATA` if its data directory
is outside the normal search path. These tests run with the four built
ROMs and true drive emulation. They check the interpreter, directory
resumption after an interleaved file read, end-of-file status,
wildcards, DOS status, block reads, repeated GET#, error paths and a
cyclic disk. They write disposable D64 images, compare sectors, test
replacement and a full disk, then reload in a fresh process. The cassette
tests check PAL and NTSC recordings against independent pulse sequences,
reopen them and inject parity and checksum errors into test copies.
VICE is optional and is never part of a build.

For a separate hardware run, write the same disk to a local file
with `python3 sources/misteross/scripts/sim_c64_openrom.py --disk-only open.d64`.
Mount it, use Shift+RUN/STOP, expect `OPEN DISK OK 55` and `READY.`,
then check that `PRINT PEEK(49152)` returns 209.
