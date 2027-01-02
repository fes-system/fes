# Bundled firmware

**Status:** implemented. Kit software still stages the bundled set.
[ADR 0014](adr/0014-firmware-from-the-catalog.md) moves firmware and disks
to the catalog; bundled objects stay until kits on every channel read the
catalog's. No kit check has been run on the original bundle; see
[Kit check](#kit-check).

FES v1 ships the firmware it may redistribute as separate, replaceable files
beside the cores, and one disk: the PC/XT's FreeDOS boot disk ([below](#the-pcxt-freedos-disk)). The host imports each one into its core-media store and
selects it by default for titles that have no firmware chosen. A user can
still choose their own image for any title. None of the bundled images listed
below is in Git or in a sealed core package.

## What ships

Deano chose the set on 1 November 2026, from the
[firmware licensing research](plans/v1-firmware-licensing.md).

| Object | Core and ROM | Image | SHA-256 | Licence |
| --- | --- | --- | --- | --- |
| `amstrad-spectrum` | `fes.spectrum` `spectrum-firmware` | 48K ROM, 128K ROMs 0–1, +2A/+3 ROMs 0–3, then 48 KiB blank for the Pentagon; 160 KiB | `bb74294a…f6b1` | Amstrad's 1999 permission |
| `emutos-192uk` | `fes.atari-st` `atari-st-firmware` | EmuTOS 1.4 `etos192uk.img`, 192 KiB | `2d6f3f6f…f0f3` | GPL-2.0-only |

The Spectrum image holds the ROMs the
[2026-10-22 kit check](validation/2026-10-22-spectrum-models-seal.md#kit-a-check)
booted on each model (`48.rom`, `128.rom` and `plus3.rom`). They come from
Debian's `spectrum-roms_20081224.orig.tar.gz`: `48.rom`, `128-0.rom` +
`128-1.rom`, and `plus3-0.rom` to `plus3-3.rom`, concatenated in that order.
Other versions of these ROMs are not bundled; users can still choose them.

EmuTOS is labelled GPL-2.0-only. Its own files allow later versions, but the
Caldera GEM files it contains do not. Its object carries the GPL text from the
binary archive (`LICENSE.txt`) and names the corresponding source,
`emutos-src-1.4.tar.gz` (SHA-256 `98977ab2…9702`, tag `VERSION_1_4`). GPL v2
§3 needs that tarball to be offered from the same place as the binary, so the
release page must carry it;
`scripts/bundled_firmware.py --sources DIR` fetches it.

It is the UK image because that one starts the ST at 50 Hz, as European machines
did. The US image starts it at 60 Hz, and the copy protection of many European
games (Rob Northen's Copylock) then waits for 50 Hz for ever, on a white screen.
The UK image also takes the keyboard to be a British one: Shift+2 types `"`. Users
who want another layout can choose their own image.

## The PC/XT FreeDOS disk

Deano chose on 21 November 2026 to ship the PC/XT's FreeDOS boot disk as a
bundled object, for core screens slice 5 (#1960). The host starts the PC/XT
from it while a title has no disk, and copies it for each new disk that
starts FreeDOS.

| Object | Core | Image | SHA-256 | Licence |
| --- | --- | --- | --- | --- |
| `freedos-xt-360` | `fes.pcxt-dos` | 360 KiB FAT12 boot floppy | `140a2d0a…5e5c` | GPL-2.0-or-later (kernel) and GPL-2.0 (FreeCOM) |

It is the pinned image the PC/XT core names in
[`hardware-dos.json`](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pcxt/firmware/hardware-dos.json), which
`build_pcxt_freedos_image.py` assembled from the FreeDOS 1.4 kernel's boot
code and `KERNL86N.SYS` and FreeCOM 0.86a's `COMMAND.COM`. Staging reads it at
a pinned commit of [fes-pc](https://github.com/fes-system/fes-pc), the PC
family's repository. Its origins are the official
FreeDOS 1.4 [`kernel.zip`](https://www.ibiblio.org/pub/micro/pc-stuff/freedos/files/repositories/1.4/base/kernel.zip)
(SHA-256 `43ed55fe…06d6`) and [`freecom.zip`](https://www.ibiblio.org/pub/micro/pc-stuff/freedos/files/repositories/1.4/base/freecom.zip)
(SHA-256 `3a7cfa03…b6f0`) packages. Staging refuses the image unless both
binaries are in it byte for byte. Each package also carries its complete
source (`SOURCE/*/SOURCES.ZIP`), so the same two zips are its corresponding
source, and they go on the release page beside the bundle as EmuTOS's
tarball does. The object
carries the GPL v2 text from `kernel.zip` (`DOC/KERNEL/COPYING`).

## The PC386 General MIDI SoundFont

`fes.pc386` pairs MPU-401 hardware with TinySoundFont in `mister-runtime`. To
give players working General MIDI music out of the box without a manual upload,
FES ships Debian main's compact `TimGM6mb.sf2` bank as a bundled/catalog object
(`kind = "soundfont"`). FogCast stages it onto the kit automatically on
`pc386` launch when `[midi].soundfont` is not explicitly configured.

| Object | Core | File | SHA-256 | Licence |
| --- | --- | --- | --- | --- |
| `timgm6mb` | `fes.pc386` | `TimGM6mb.sf2` (5,969,788 bytes) | `c5378b62…c854` | GPL-2.0-only |

Its pinned origin archive is Debian main's
[`timgm6mb-soundfont_1.3.orig.tar.gz`](https://deb.debian.org/debian/pool/main/t/timgm6mb-soundfont/timgm6mb-soundfont_1.3.orig.tar.gz)
(SHA-256 `af8f3a00…df99b`), which also serves as its corresponding source. The
object carries the GPL-2.0 text from `sources/FogCast/licenses/spdx/GPL-2.0.txt`.

## Firmware supplied separately

Kit software omits the ZX81, ZX80, TS1000, TS1500 and C64 ROMs.
[Catalog staging](#catalog-only-objects) builds free replacements. Until a
channel lists them, users select a file themselves. The whole 48 KiB Pentagon
ROM remains user-supplied (its TR-DOS half has no permission).
Nothing is preinstalled on sold hardware.

The Amstrad permission asks that the copyright messages stay unaltered, that
no one charges for the ROMs, and that this sentence is shown:

> Amstrad have kindly given their permission for the redistribution of their
> copyrighted material but retain that copyright.

The Spectrum object's notice carries it, and the first-use card shows it.

## Objects

[`scripts/bundled_firmware.py`](../scripts/bundled_firmware.py) pins every
archive by URL and SHA-256 and every image by SHA-256. It writes one directory
per object:

```text
firmware/
  amstrad-spectrum/       manifest.json  spectrum-family.rom
  emutos-192uk/           manifest.json  etos192uk.img  LICENSE.txt
  freedos-xt-360/         manifest.json  freedos-xt-360.img  LICENSE.txt
  timgm6mb/               manifest.json  TimGM6mb.sf2  LICENSE.txt
  …
```

`manifest.json` (format 2) names the object `kind` (`firmware`, `disk`, or
`soundfont`),
`id` (its directory), `name`, `version`, `core_id`, for firmware its
`rom_id`, `file`, `size`, `sha256`, `licence` (SPDX, or
`LicenseRef-Amstrad-ROM-permission`), `licence_name`, `notice`, the optional
`licence_file`, `origins` (each archive the bytes came from, by URL and
SHA-256) and, for free software, `sources` (each corresponding source
archive). Format 2 replaced format 1's single `origin` and `source` when the
FreeDOS disk, made from two packages, joined; a host reads only its own
format, so roll a host back with the objects staged for it. FogCast's
[`bundledfirmware`](../sources/FogCast/bundledfirmware/bundledfirmware.go)
reads it strictly: unknown fields, a missing field, a bad digest or size, a
bad RIFF/sfbk header on a SoundFont, a symlink, a second firmware object for
the same core and ROM, a second disk for the same core, or a second SoundFont
for the same core skips that object, and the rest still load.

```sh
python3 scripts/bundled_firmware.py --output /tmp/fes-firmware
```

Downloads use the shared recipe cache at `out/cache/firmware` and are reused
only while their digest matches. `FES_CACHE_ROOT` relocates the shared cache;
the standalone downloader and `make kit-software` use the same firmware
subdirectory.

### Catalog-only objects

FES's own open ROMs reach kits only through the catalog (ADR 0014),
never kit software. `--catalog` stages them instead of the bundled set:

```sh
python3 scripts/bundled_firmware.py --catalog --output /tmp/fes-catalog-firmware --commit <pushed commit>
```

It takes a core family's ROMs and starter disks from the family's
[`fes/firmware.toml`](native-core-repos.md#fesfirmwaretoml), so a family in its
own repository keeps their builders and sources there.

For the ZX81, in [fes-zx81](https://github.com/fes-system/fes-zx81), it
assembles the open ZX81 ROM and the work-in-progress open ZX80 ROM into the one
12 KiB image `fes.zx81` takes (`fes-open-zx81`) with
[`build_zx81_openrom.py`](https://github.com/fes-system/fes-zx81/blob/main/scripts/build_zx81_openrom.py),
which takes a few minutes. The licence is GPL-2.0-or-later with the GPL-2.0
text beside the image; `origins` and `sources` are the commit's assembler
files, font and build scripts on GitHub, each with its SHA-256. The commit
must be pushed, and the tree must match it, or nothing is staged. Publish the
directories with `[[firmware]] dir = "..."` in the catalog spec.

### FES Open C64

The C64 family declares [FES Open C64](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/README.md)
in its `fes/firmware.toml`, and `--catalog` builds it with
[`build_c64_openrom.py`](https://github.com/fes-system/fes-c64/blob/main/scripts/build_c64_openrom.py)
as `fes-open-c64/c64-firmware.bin`. It fills all 36 KiB of `fes.c64`'s
`c64-firmware` input on DE10 and DE25. It boots to BASIC without a disk and
can load programs from 35-track D64 media through the native 1541.
Version 1.2 adds disk writes and standard-speed program tapes to the
firmware. On standalone FES packages, `fes.media.c64-disk-write` enables
the [writable disk shelf](../sources/FogCast/docs/core-package-library.md#writable-c64-disks-and-cassettes)
and `fes.media.c64-tape` enables TAP playback. Recording to device 1 needs
a recording transport. Older packages with only the disk interface stay
write-protected. A user can select original firmware for ROM-specific
loaders.

The object includes the GPL v3 and MIT texts and notices for the FES code,
the FES font and assembler, and the port of
[Microsoft 6502 BASIC](https://github.com/microsoft/BASIC-M6502/tree/7460af2c03ae19c0e60ff327489229d2005b9357).
The source list pins every assembly file, font input, build script, licence
and build instructions at the staged commit. Distribute the corresponding
sources with the binary or keep them available at those locations.
No Commodore ROM image is used. Staging does not publish an index.
[ADR 0014](adr/0014-firmware-from-the-catalog.md) requires reader support
and Deano's approval before listing the first firmware entries.

### Field Notes 64

On a channel carrying the Field Notes 64 disk, installing either C64
package also downloads a clean notebook. At **Your disks**, select
**New Field Notes 64 notebook** and then **Make the notebook**. Choose
**Start the computer with this disk** and press Shift+Escape at READY.
You can also enter `LOAD"NOTES",8` and then `RUN`. The C64 still boots to
BASIC without a disk.

- Press 1 through 8 to edit a line. Each holds 32 characters. Press Return
  to finish it. Double quotes are reserved for the file format.
- Press W and choose an unused slot from 1 through 8. Wait for
  `SAVED FES NOTE 1.` when writing the first page. An occupied slot
  reports `FILE EXISTS` and keeps the original page.
- Press C to clear the screen. Press R and the same slot number to read
  the page. X cancels a slot choice and Q returns to BASIC.
- To keep your notebook, stop normally and reopen the same library disk
  on the same kit. To start another one, make a new notebook. Removing or
  replacing the template leaves personal disks and saved pages alone.

The `field-notes-64` object is a 35-track disk for `fes.c64` with
`kind = "disk"` and no ROM ID. It needs `fes.media.c64-disk-write`.
The publisher checks the sealed package for each board. A C64 shelf
requires writable disk support. A cassette label or a `.tap` extension
requires `fes.media.c64-tape`. If qualification keeps an older package
without those interfaces, publishing the new profile fails.
The [BASIC listing](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/examples/NOTES.bas) and
[builder](https://github.com/fes-system/fes-c64/blob/main/scripts/c64_basic_media.py) ship under
GPL-3.0-or-later. The catalog manifest pins both files and the licence
to the source commit. Build your own media from a checkout of the C64 family with
Python 3.11 or later. Each command requires a new output file.

```sh
listing=cores/fes-c64/openrom/examples/NOTES.bas
python3 scripts/c64_basic_media.py NOTES.d64 "$listing" --label "FIELD NOTES 64"
python3 scripts/c64_basic_media.py NOTES.prg "$listing"
python3 scripts/c64_tape.py NOTES.prg NOTES.tap --name NOTES
```

For the [BASIC Lab menu and editable examples](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/examples/README.md),
run `python3 scripts/c64_basic_media.py --lab basic-lab.d64`.
Start the disk with Shift+Escape and press **4** to open the notebook.

The tape carries the BASIC program. Keep a writable disk in drive 8 to
save pages. Each page is a two-sector SEQ file named `FES NOTE 1` through
`FES NOTE 8`, with the marker `FESNOTE1` and eight quoted fixed-width
lines. Reading a page validates it before replacing the text on screen.

### Starter games

[`scripts/starter_games.py`](../scripts/starter_games.py) stages the
catalog's starter games the same way (format 1 objects for
[`internal/startergame`](../sources/FogCast/internal/startergame/startergame.go)):
the game, `LICENSE.txt` and `manifest.json`, each taken from the author's
release archive pinned by SHA-256, which is listed as both origin and source.
The set is Thwaite 0.03 and Concentration Room 0.02 for the NES, both by
Damian Yerrick under GPL-3.0-or-later. Publish them with
`[[starter_games]] dir = "..."`.

```sh
python3 scripts/starter_games.py --output /tmp/fes-starter-games
```

## Where it ships

`make kit-software` stages the objects into the bundle at
`share/fogcast/firmware/`, so a kit has them at `/usr/share/fogcast/firmware/`.
The bundle receipt lists each object's ID, SHA-256 and size under
`bundled_firmware`.

The firmware-aware host bundle includes the config entry that points at its
own firmware directory:

```toml
[firmware]
bundled_dir = "/usr/share/fogcast/firmware"
```

A host on a PC or Powerboat points `bundled_dir` at the output of
`scripts/bundled_firmware.py` instead. With no `[firmware]` table, or a
missing directory, the host has no bundled firmware and behaves as before.
The setting ships with the firmware-aware host in its software bundle because
older host binaries reject unknown config keys. Roll back the whole software
bundle, including its config, when selecting an older host; remove the section
if managing that config separately.

### From the catalog

Catalog v2 can also list each object as a `firmware` entry ([ADR 0014](adr/0014-firmware-from-the-catalog.md)), so kits fetch a core's firmware with the core instead of every kit carrying all of it. A publisher spec names each staged directory:

```toml
[[firmware]]
dir = "staged-firmware/emutos-192uk"
```

`fes-catalog-publish` checks the object as a host does, packs it as one tar (`manifest.json`, the image, any licence text) and lists it. `verify` unpacks each local archive and holds it to its entry. `config/catalog-v2/official.toml` currently has no `[[firmware]]` entries. No channel lists firmware until kits read it; bundled objects stay in kit software until then. FesOS has no catalog firmware store (ADR 0014) and keeps its bundled files until it does.

On a kit, Tenfoot's catalog manager installs a core's firmware entries with the core, and catches up for cores already installed, through the kit host (`PUT /api/v1/library/firmware/catalog/{id}`, body the archive). The host unpacks it under `[firmware] catalog_dir` (`/run/fogcast/fesdata3/firmware` on kits, on FESDATA3 so it outlives a restart), checks it beside any older copy before replacing it, and imports it. A catalog object wins over a bundled one for the same core and ROM; `GET /api/v1/library/firmware/bundled` marks it `"catalog": true`.

For objects built from the pinned FES sources, the distribution can declare
`dir = "generated-firmware/<id>"`. The [nightly publisher](nightly-qualification.md)
builds those objects once per feed in private scratch. It ignores any old
files in that location in the distribution checkout. The build uses the same
source and licence checks as `--catalog`. A declaration is still required for
each object and the first listing remains subject to ADR 0014.

### FES XT BIOS

The PC family declares the FES XT BIOS in its
[`fes/firmware.toml`](https://github.com/fes-system/fes-pc/blob/main/fes/firmware.toml). Kit
software also ships it, from the same pinned fes-pc commit as the FreeDOS disk.
The DE10 XT package contains the locked, original 8 KiB FES XT BIOS.
DE25 uses the same ROM through its firmware-upload interface, as the
73,728-byte FES XT BIOS object (system ROM window, CGA and MDA fonts).
The staged object is GPL-3.0-only with public-domain fonts. Its manifest
links each corresponding source file at the exact source commit, and
includes the complete GPL licence text. The DE25 host selects this object
by default for new PC/XT entries without a saved ROM choice.

## Host behaviour

At start the host imports every valid object into the core-media store; the
media ID is the image's SHA-256, so a restart imports nothing new. When a
format-3 title has no saved selection, its effective default is the bundled
image whose core ID, ROM ID and exact size match the package. The default is
derived for reads and launches, not saved as a user choice, so a future bundle
update supplies the new default. An explicit user selection remains saved.
Library readiness uses the startup-validated bundled object metadata without
rehashing the same image for every title; launch still verifies the stored
bytes. See the [named ROM selection](../sources/FogCast/docs/core-package-library.md#named-rom-selection-for-format-3-packages)
rules for explicit selections and package changes.

`GET /api/v1/library/firmware/bundled` lists the loaded objects without their
bytes: `id`, `name`, `version`, `core_id`, `rom_id`, `size`, `media_id`,
`licence`, `licence_name`, `licence_text`, `notice`, `origin_url` and, for
free software, `source_url` and `source_sha256` (firmware has one origin and
at most one source). It lists bundled disks under `disks`, with `id`, `name`,
`version`, `core_id`, `size`, `media_id`, the licence fields, `notice`, and
`origins` and `sources` as lists. Paired kits may read it.

The host used to embed the ZX81 BASIC ROM and select it for every ZX81 title.
That embed is gone: ZX81-family firmware is user-supplied in v1.

## The first-use card

The system view and the Sinclair setup room ask tenfoot for a family's
firmware card when they open. Tenfoot shows it
once per family: **A** (*Continue to …*) records the family in `tenfoot.json`
under `firmware_info_seen`; **B** closes the card and leaves the page
without recording it, so it shows again next time. **Y Menu › Firmware** on
the system view, and the Sinclair setup's **Firmware** button, reopen it at any
time.

The card is a retro window like the system view's Y menu: a bevelled panel
with the kicker on a header strip, the pixel face for its title and buttons,
the terminal face for its copy, and the licence notice in an inset well. The
primary action sits on the selection bar with the focus frame. Other themes
draw the same layout in their own colours and faces. Captures:
`TestFirmwareCardRender` with `FES_ROOM_SCREENSHOT_DIR` set.

The card says which models' firmware is built in, with the licence name and
notice, or which file each other model needs and that it is chosen in
**Set up system**. **Y** opens the licence page (licence, notice, origin,
source and the full licence text) when anything is built in, or system setup
when nothing is. The d-pad moves over the card's buttons, **A** presses the
one in focus, and each can be clicked. On an FES the card also has **Add a
file** when a model takes a file of the player's: they pick a file, plain or
zipped, and FES copies it into the system's BIOS folder on the card, where a
launch finds it. Guided setup preselects the bundled image for a firmware ROM
and shows it as *built in*.

On an FES, a core that lacks only firmware the host supplies needs no setup:
**Start** on its system view makes its library entry with the bundled image and
starts it. **Y Menu › Set up system** adds an entry with a ROM of the player's
own. The ROM's page there lists the built-in image, then the files in that
system's library folders whose size fits, plain or as the only fitting file in
a zip, then the folders. It has no path to type.

Host and kit software ship separately. Tenfoot reads the list from the new
route; a host without it answers 404, and tenfoot then claims no built-in
firmware: every model's card names the file the user needs. If the host
cannot be asked at all, the first-use card is skipped and not recorded.

The existing per-title ROM route also stays usable by older kit clients. For
an unsaved bundled default, it returns `media_id: ""` and puts the built-in
digest in `bundled_media_id` with `bundled_default: true`. Older clients treat
the empty ID as no saved choice and can select a user ROM; newer clients use
the separate digest for compare-and-swap. A real saved selection remains in
`media_id`.

Settings › Firmware lists each v1 family as Built in, Ready (a file of the
player's own is in a BIOS folder; for the Amigas, one that starts that model)
or Needs your files, and opens the family's card. An installed package says
whether it takes a file; the catalog's file for the core counts only while the
installed cores can't be read, or the package doesn't tell. A package with its
firmware in the bitstream reads Built in. Only installed cores have a row: a
removed core's saved catalog entry doesn't keep one. With nothing to list, one
row says that no systems need firmware files. The systems whose BIOS the host reads by itself (Neo Geo, N64,
PlayStation and so on) have a row and a card too, which shows each file as
found or missing and adds one the same way. While network folders are still
being read the card says so instead of calling a file missing. Home family tiles route into each family's
core screen, which also opens the first-use card on arrival and provides a
**Firmware** button to reopen it. Returning an explicitly overridden title
to the built-in image remains open.

## Kit check

Owed before release, on a kit-software bundle built from this change and
installed on the kit's running image:

1. A Spectrum 48K title with no user ROM boots to the Sinclair copyright
   screen on `amstrad-spectrum`.
2. An Atari ST title with no user ROM boots EmuTOS 1.4 on `emutos-192uk`.
3. The first-use card shows once per family, the Firmware button reopens it,
   and B leaves it unrecorded.
