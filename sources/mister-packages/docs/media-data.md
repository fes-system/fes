# Durable removable-media data

The shared layout `fes.atari-st-floppy.image` 1.0 is the complete 737280-byte
raw ST disk image. It uses the writable computer mailbox's whole-image capture;
libmister-runtime owns capture and durable publication, and FogCast supplies
the explicit library binding. Original imported media bytes remain immutable.
Development inserts are volatile, even when their title resembles a game.

The namespace is lowercase SHA256 of these concatenated UTF-8 bytes:
`fes-media-data-v1`, NUL, core ID, NUL, game ID, NUL, decimal unit, NUL,
lowercase base-image SHA256. Unit is 0. Package, firmware and video versions
do not name the record. This lets a compatible new package restore the same
disk, while two games or two base disks remain independent.

The canonical file is `<namespace>/record.bin` under the runtime's trusted
media-data root. A missing record restores the immutable base image. A corrupt
or incompatible record blocks restoration and later publication; it is never
silently replaced with defaults. Revision is lowercase SHA256 of the complete
record; `absent` means no record. Publication compares the expected revision
under the namespace lock.

| Offset | Size | Bytes |
| --- | --- | --- |
| 0 | 8 | ASCII `FESDISK1` |
| 8 | 32 | SHA256 of UTF-8 core ID |
| 40 | 32 | SHA256 of UTF-8 game ID |
| 72 | 32 | Raw immutable base-image SHA256 |
| 104 | 2 | Little-endian unit (0) |
| 106 | 2 | Little-endian layout major (1) |
| 108 | 2 | Little-endian layout minor (0) |
| 110 | 2 | Little-endian layout ID byte length (25) |
| 112 | 4 | Little-endian payload byte length (737280) |
| 116 | 25 | UTF-8 `fes.atari-st-floppy.image` |
| 141 | 737280 | Complete raw disk image |
| 737421 | 32 | SHA256 of every preceding record byte |

There is no padding or trailing data. Total size is 737453 bytes. An envelope
checksum mismatch is corruption; a valid envelope with a different binding or
layout is incompatible. The independent patterned golden vector in
[`testdata/media-data-v1/atari-st.json`](../testdata/media-data-v1/atari-st.json)
pins the header, payload hash, checksum, revision and namespace without storing
a large binary fixture.

Storage retains the existing trusted-root/no-follow directory policy. It
locks the namespace, writes a private same-directory temporary file completely,
syncs it, atomically renames it to `record.bin`, then syncs the directory.
Saved is acknowledged only after this completes. A failure before rename
preserves the prior record. A directory-sync failure after rename may leave
the new canonical bytes visible and still reports save failure; the retained
capture permits reconciliation with the authoritative current revision.

Opening the namespace takes that same exclusive lock before any read. It then
deletes leftover files named `.record-<pid>-<sequence>` or
`.probe-<pid>-<sequence>`. Those are the private save temporary and the write
probe. A crash, or a cleanup that does not finish, can leave them behind. A
save still holding the lock keeps its file. `record.bin` and every other name
stay.

Sector writes stage a complete 512-byte sector before changing the emulated
disk. Once publication to SDRAM starts it drains through warm reset or force
interrupt before capture proceeds. This prevents a torn sector in a captured
image. It makes no claim that several guest filesystem writes form one atomic
transaction or that unflushed guest changes survive physical power loss.

Layout `fes.atari-st-floppy.image` 1.1 retains the 1.0 envelope and namespace,
using minor 1 for the eleven nonlegacy lengths in [computer I/O](computer-io.md).
Record length is exactly payload length plus 173 bytes; maximum payload is
839680. 737280-byte records always use minor 0 with byte-identical encoding.
Decoders reject unknown minors, invalid lengths, mismatched minor/length,
identity or checksum. Endpoint admission still requires the extension and
restores reject saved/base length mismatch before hardware transfer. Saved BPB
edits do not change physical geometry. `atari-st-geometry.json` independently
fixes the 839680-byte patterned header, checksum, revision and namespace.

## Inspecting, exporting and discarding a record

A record can be named without loading a package: the caller gives core ID,
game ID, unit and base-image SHA256, and the runtime derives the namespace.
These three requests apply to whole-image records. They never create a
namespace, so a query for a disk that was never written leaves no directory.

- **Inspect** returns `state`, `revision`, `bytes` and `changed`. `absent`
  has revision `absent` and zero bytes. `present` means the envelope decodes
  for that identity. `corrupt` covers a bad checksum and a valid envelope
  bound to a different identity or layout; it still has a revision, so it
  can be discarded. `changed` is true for a present record whose payload
  SHA256 is not the base-image SHA256. Stop saves a bound disk whether or
  not it was written to, so a disk that was only played is `present` and
  not `changed`.
- **Export** writes the record's payload, the raw disk image, to a new file
  the caller names. It refuses a record whose revision is not the expected
  one, and a corrupt record. The record is unchanged.
- **Discard** unlinks `record.bin` when its revision is the expected one,
  syncs the directory, and removes the namespace directory when it is empty.
  The next launch restores the immutable base image. The runtime refuses it
  unless it is idle: a running core holds its disk in memory and would
  publish it again at Stop.

All three take the namespace lock. A revision that no longer matches is a
stale-revision refusal and changes nothing.

## PC/XT floppy capture

`fes.pcxt-floppy.image` 1.0 uses the same namespace, binding, publication,
and field order as the ST record. Its magic is `FESPCXT1`, its layout ID has
21 bytes, and the payload is exactly 368640 bytes. Its total length is
368809 bytes. A record names its layout by its magic, and the runtime binds
it to the floppy the machine declares (`fes.media.pcxt-floppy` or
`fes.media.atari-st-floppy`), never to the core ID, so a valid ST or tape
envelope is refused for a PC/XT disk and a renamed core keeps its disks. Before releasing the
CPU, a library launch validates the immutable base and restores a valid saved
revision, or uses the base when no record exists. A corrupt, incompatible or
stale record fails closed. Raw development inserts have no durable binding.

## pc386 floppy image

`fes.pc386-floppy.image` 1.0 is a whole floppy from a `fes.media.pc-floppy`
drive, saved before Eject and at Stop. It uses the same namespace,
publication and field order as the ST record. Its magic is `FES386F1`, its
layout ID is the 22 bytes `fes.pc386-floppy.image`, and its payload is the
whole image, 163,840..2,949,120 bytes in one of the formats the
[PC floppy](computer-io.md#pc-floppy) admits, an ADF among them; the total is payload + 170
bytes. A machine that declares `fes.media.pc-floppy` expects this layout,
whatever its core ID; any other saved layout in the namespace is refused.

**The namespace unit is 1 for every pc386 floppy, in either drive.** The drive
a disk sits in (unit 1 or 2 on the wire) is never part of the key, so the
base image alone tells disks apart: disk 2 of a set keeps its saved changes
whether it goes in A: or B:. The record's unit field is 1 as well. A runtime
refuses to put a writable disk into one drive while its namespace is bound to
the other, so each record has one writer; a write-protected disk is never
saved and may sit in both.

## ZX81 tape capture

`fes.zx81-tape.image` 1.0 is the `.p` captured by `fes.media.zx81-tape-write`.
The envelope matches the ST record field order with a different magic and
layout id, so an ST decoder rejects it. Payload length is 1..16384. Layout
minor is 0. The namespace uses the same `fes-media-data-v1` binding. Record
length is the payload length plus 167 bytes (116-byte prefix, 19-byte layout
id `fes.zx81-tape.image`, 32-byte checksum).

| Offset | Size | Bytes |
| --- | --- | --- |
| 0 | 8 | ASCII `FESTAPE1` |
| 8 | 96 | Core, game and base-image SHA256, as in the ST record |
| 104 | 2 | Little-endian unit (0) |
| 106 | 2 | Little-endian layout major (1) |
| 108 | 2 | Little-endian layout minor (0) |
| 110 | 2 | Little-endian layout ID byte length (19) |
| 112 | 4 | Little-endian payload byte length |
| 116 | 19 | UTF-8 `fes.zx81-tape.image` |
| 135 | N | Raw `.p` image |
| 135+N | 32 | SHA256 of every preceding record byte |

The interim host library stores that raw `.p` as core media so the Workshop
cassette picker can select it. The kit-as-host store is a separate change.

## Save memory

`fes.save-memory.image` 1.0 is the save memory of a core that declares
[`fes.fabric.de25-save-memory`](computer-io.md#save-memory), such as the Amiga
CD32's EEPROM. The envelope is the ZX81 tape's with magic `FESSAVM1` and layout
id `fes.save-memory.image` (21 bytes). The payload is the whole memory,
1..65,536 bytes, so a record is the payload length plus 169 bytes.

The namespace is the `fes-media-data-v1` one with unit 0 and the SHA-256 of the
disc the game was launched with. So each library game has its own save memory
for each disc, where a real machine shares one between all games. A game that
never saves has no record. A record whose length is not the core's size blocks
the launch and stays as it is.

## ATA disk delta

`fes.ata-disk.delta` 1.x is the durable record of a `fes.media.ata-disk`
image ([computer I/O](computer-io.md#ata-hard-disk)). The imported base image
stays immutable; the record names the 64 KiB chunks the guest changed. Its
namespace is the `fes-media-data-v1` namespace above, with unit 0 and the
base image's SHA-256, so two games or two base images never share a record.

`<namespace>/record.bin` is a manifest:

| Offset | Size | Bytes |
| --- | --- | --- |
| 0 | 8 | ASCII `FESDELT1` |
| 8 | 96 | Core, game and base-image SHA-256, as in the ST record |
| 104 | 2 | Little-endian unit (0) |
| 106 | 2 | Little-endian layout major (1) |
| 108 | 2 | Little-endian layout minor: 0, or 1 when the base is larger than 2 GiB |
| 110 | 2 | Little-endian layout ID byte length (18) |
| 112 | 4 | Little-endian base size: in bytes (minor 0) or 512-byte sectors (minor 1) |
| 116 | 4 | Little-endian chunk size in bytes (65536) |
| 120 | 4 | Little-endian chunk count N |
| 124 | 18 | UTF-8 `fes.ata-disk.delta` |
| 142 | 36N | Per chunk: little-endian u32 chunk index, then SHA-256 of its data |
| 142+36N | 32 | SHA-256 of every preceding record byte |

The size is exactly 174 + 36N bytes. The base size is a whole number of
512-byte sectors from 1 MiB to 128 MiB for DDR-resident `fes.media.ata-disk`
1.0, or up to 2 GiB (2,147,483,648 bytes, 32,768 chunks) for demand-paged
`fes.fabric.de25-ata-paged` 1.0, and equals the bound base image's
length. `fes.fabric.de25-ata-paged-large` 1.0 goes on to 0x0FFFFFFF sectors
(2,097,152 chunks). The size alone picks the minor: a record of the other
minor is rejected. Indices are strictly ascending and below ceil(base size / 65536).
Chunk `i` covers base bytes `65536 × i` up to the next chunk or the end of the
image, so the last chunk of an image that is not a whole number of chunks is
short. An `FESDISK1` or `FESTAPE1` decoder rejects the record by its magic.

Each chunk's data is the file `<namespace>/chunk-<lowercase SHA-256>`,
holding exactly the chunk's bytes. Equal chunks share a file. Revision is
lowercase SHA-256 of `record.bin`; `absent` means no record and restores the
base image unchanged.

Restoring writes the base image and then every named chunk over it. A chunk
file that is missing or whose bytes do not match its hash is corruption: it
blocks the launch like a corrupt manifest and is never replaced silently.

Saving at Stop reads the core's dirty map after
Freeze, reads those chunks from the window, writes and syncs each new chunk
file under a private temporary name, then merges the new indices into the
existing manifest, keeping entries for chunks the guest did not touch.
The merged manifest is published with the temporary-file, rename and
directory-sync rule above, under the namespace lock and against the
expected revision. Still under the lock, chunk files the published manifest
does not name are deleted. Only then does the core receive Saved.
Opening the namespace also removes leftover private temporaries named
`.chunk-<pid>-<sequence>`. A whole-image record would rewrite up to 128 MiB
at every Stop after a game install; the delta writes only changed chunks.

[`ata-disk-delta.json`](../testdata/media-data-v1/ata-disk-delta.json) is the
golden vector: a 2,098,688-byte patterned base, chunks 0, 5, 31 and the
1,536-byte tail chunk 32, the complete manifest, its revision and namespace,
the restored image's SHA-256 and CRC-32, and rejected manifests.

## Staged image chunk list

A kit keeps a hard-disk image under its SHA-256. For demand-paged disks the
file `<image>.chunks` beside it lists the hash of every 64 KiB chunk, so that
the runtime checks the chunks a guest reads and does not hash gigabytes from
the SD card at each launch:

| Offset | Size | Bytes |
| --- | --- | --- |
| 0 | 8 | ASCII `FESCHNK1` |
| 8 | 32 | SHA-256 of the whole image |
| 40 | 8 | Little-endian image size in bytes |
| 48 | 4 | Little-endian chunk size in bytes (65536) |
| 52 | 4 | Little-endian chunk count N, ceil(size / 65536) |
| 56 | 32N | SHA-256 of each chunk; the last may be short |
| 56+32N | 32 | SHA-256 of every preceding byte |

The agent writes the list while it receives the image, from the same bytes
whose digest it checks. A list is a cache, not a record: if it is missing,
malformed or for another digest or size, the runtime hashes the whole image,
compares it with the media identity and writes a new list. A chunk that does
not match its entry fails the guest's read and removes the list. The next
launch then hashes the whole image, finds it corrupt and refuses it, and the
agent removes it so that it is staged again.

## Game Boy MBC1 battery RAM

The pinned Game Boy profile admits a monochrome 64 KiB MBC1+RAM+battery
cartridge with 8 KiB of RAM. Binding uses core ID `mister.gameboy`, the
library game ID, unit 0, and the immutable ROM digest. An absent record
restores an all-`FF` RAM image. Stop captures RAM before MENU replacement.

The envelope retains the namespace and digest fields above. It uses magic
`FESGBRM1`, layout `mister.gameboy.sram` 1.0, and an 8,192-byte complete RAM
payload. The checksum and revision cover the same fields as the disk record.

The MiSTer SNES trial stores the complete 8 KiB LoROM battery RAM under
the library game ID and immutable ROM digest for core `mister.snes`.
The record uses magic `FESSNRM1` and layout `mister.snes.sram` 1.0.

The MiSTer NES trial uses magic `FESNERM1` and layout `mister.nes.sram` 1.0
for the complete 8 KiB MMC1 battery NVRAM, bound to the core, library game
and immutable ROM digest.

The PC Engine HuCard trial uses magic `FESPCBR1` and layout
`mister.pce.bram` 1.0 for the internal 2 KiB backup memory. A record binds
the core, library game ID and ROM digest. Memory Base 128 is disabled.

The MiSTer PSX port uses magic `FESPSMC1` and layout `mister.psx.memcard`
1.0 for memory card 1, the complete 128 KiB card image the core reads and
writes through its SD slot. A record binds the core, library game ID and
disc digest, so each game keeps its own card.

A MiSTer port behind the DE25 shell keeps its battery save with magic
`FESMSAV1` and layout `mister.save.image` 1.0: the bytes its core wrote to SD
slot 0, which is the `.sav` file Main_MiSTer would keep. The payload is 1 byte
to 1 MiB, whatever the cartridge needs, and the field order is the ST record's.
A record binds the core, library game ID and the digest of the game's own file,
without the boot ROMs that may travel ahead of it. Core IDs that a DE10 profile
also uses (`mister.nes`, `mister.snes`, `mister.gba`) take this layout on the
shell. A game that never saved leaves no record.
