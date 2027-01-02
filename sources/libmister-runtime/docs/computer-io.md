# Home-computer I/O

The `fes.computer` 1.0 and 1.1 ABIs use identity tag 4 on the existing `fes-gp-v1`
programming profile and GP transport. The authoritative wire contract is
mister-packages [home-computer I/O](../../mister-packages/docs/computer-io.md);
the constants are generated from `packages/abi/fes_computer.yaml` into
`src/native/generated/fes_computer.hpp`. The consumers are the FES Apple II,
the FES ZX Spectrum, the FES Commodore 64 and the FES Atari 520ST, all on ABI
1.0, and the FES pc386 on ABI 1.1. The PC/XT read-only floppy endpoint is
exercised in host simulation; hardware acceptance remains separate.
Existing `fes.simple-game`, `fes.simple-computer` and `fes.application`
packages keep their requirements, wire identities and startup behavior.

The common GP transport samples responses without reissuing requests. Once
ACK matches the outstanding request, it holds GPO, allows a one-microsecond
settling guard and requires two identical complete valid GPI reads. Changes
in the response/error payload may settle within the original exchange
deadline, capped at 100 ms. ACK reversion, malformed signature/reserved bits,
MMIO error or instability beyond that bound fails and poisons the link; no
partial response is returned. Re-alignment applies the same read-only check.
Host coverage of this policy is separate from physical diagnostic results
and exact-artifact acceptance.

## Admission

A package declares `fes.computer` major 1 with `fes-gp-v1`. Minor versions
0 and 1 are supported; versions above 1 and any `core.system` value are
rejected. Minor 1 adds identity word 16 and capability bits 16..31 for
`fes.media.ata-disk` 1.0 (unit 0, requiring `fes.memory.hps-ddr`),
`fes.media.pcxt-floppy` 1.0, `fes.persistence.words` 1.0 with its
`fes.pc386.machine` 1.0 layout, and `fes.rtc.wall-clock` 1.0. A 1.0 package
that declares any of them is refused as an unsupported ABI. `fes.video.fixed-720p60` 1.0
is required. The recognized operational set is `fes.video.fixed-720p60`,
`fes.keyboard.hid`, `fes.gamepad.ports`, `fes.audio.pcm-s16-stereo-48k`,
`fes.media.apple2-floppy`, `fes.media.zx81-tape`, `fes.media.c64-disk`,
`fes.media.atari-st-floppy`, `fes.media.pcxt-floppy`, `fes.media.ata-disk` and
`fes.media.spectrum-disk`, each 1.0, and
`fes.media.spectrum-tape` 2.0; each must be declared required when present. A
shell declares at most one unit-0 medium. The PC/XT floppy requires
`fes.computer` 1.1; `fes.media.spectrum-disk` is supported only
beside `fes.media.spectrum-tape` and `fes.memory.hps-ddr`. `fes.expansion.apple2-bus` 1.0,
`fes.expansion.spectrum-bus` 1.0, `fes.expansion.c64-bus` 1.0 and
`fes.expansion.atari-st-bus` 1.0 are manifest-only buses and must be optional.
Unknown or unsupported-version optional declarations are ignored and grant nothing;
unknown or unsupported required declarations fail admission.

`fes.media.spectrum-snapshot`, `fes.media.spectrum-snapshot-128` and
`fes.media.spectrum-snapshot-plus3` 1.0 are recognized optional package metadata.
The runtime reports a declared matching version as active for the host media
picker; these interfaces add no runtime operation, media unit or capability bit.

Format 2 and format 3 with a `firmware` ROM are admitted. Format 3 with a
`cartridge` ROM and format 4 are rejected: this ABI releases execution right
after identity and has no media gate that could hold a linked cartridge.
Firmware ROM packages activate through `load_rom_core`,
`load_rom_library_core` or `load_rom_composed_core` with the existing
`rom_link` receipt. A DE25 package that declares
`fes.fabric.firmware-upload` 1.0 passes `firmware_path` (the ROM source) in
place of `programmed_path` on the first two: the runtime uploads it over
opcodes 29..32 while execution is held, before any initial disk and before the
release. `load_rom_library_core` with `firmware_path` also takes the game's
`ata_disk`, `floppies` and `cd_image` (below), but not together with `initial_media`. ABI 1.0 has no core-scoped persistence interface; ABI 1.1
adds `fes.persistence.words` for the pc386 machine record. An explicit writable
Atari ST initial library disk or later library insertion supplies its disk
persistence and changes the active persistence mode. The PC/XT floppy is
read-only and does not use that initial-library-disk path.

Native capabilities advertise each minor as its own ABI entry, so a 1.0
package keeps matching its exact ABI. The 1.0 entry has every recognized 1.0
interface:

```json
{"id":"fes.computer","major":1,"minor":0,"interfaces":[{"id":"fes.audio.pcm-s16-stereo-48k","major":1,"minor":0},{"id":"fes.expansion.apple2-bus","major":1,"minor":0},{"id":"fes.expansion.atari-st-bus","major":1,"minor":0},{"id":"fes.expansion.c64-bus","major":1,"minor":0},{"id":"fes.expansion.spectrum-bus","major":1,"minor":0},{"id":"fes.gamepad.ports","major":1,"minor":0},{"id":"fes.keyboard.hid","major":1,"minor":0},{"id":"fes.media.apple2-floppy","major":1,"minor":0},{"id":"fes.media.atari-st-floppy","major":1,"minor":0},{"id":"fes.media.c64-disk","major":1,"minor":0},{"id":"fes.media.spectrum-disk","major":1,"minor":0},{"id":"fes.media.spectrum-snapshot","major":1,"minor":0},{"id":"fes.media.spectrum-snapshot-128","major":1,"minor":0},{"id":"fes.media.spectrum-snapshot-plus3","major":1,"minor":0},{"id":"fes.media.spectrum-tape","major":2,"minor":0},{"id":"fes.media.zx81-tape","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0}]}
```

`fes.memory.hps-ddr` 1.0 is added, and sorted with the rest, when the boot
core latched the port layout, including a kit without presentation adapters.
`fes.video.session-display` 1.0 is added only when that layout and both
presentation adapters are present, together with its shared plane
`fes.fabric.video.display-plane` 1.0. That plane has no capability bit; a
package declaring either one without the other is refused at compatibility. A
computer that does not implement the plane leaves the session-display bit clear.
The 1.1 entry has the same interfaces plus `fes.media.pcxt-floppy`, `fes.pc386.machine`,
`fes.persistence.words` and `fes.rtc.wall-clock`, each 1.0, and
`fes.media.ata-disk` 1.0, `fes.media.pc-floppy` 1.0 and `fes.media.atapi-cd` 1.0
when the DDR layout is latched and the window driver is available.

## Lifecycle

Identity must equal the manifest: tag 4, the declared ABI version and build ID.
For 1.0, the registered low capability bits must equal the declared required
recognized set. Version 1.1 retains those identity words and reads word 16 for
capability bits 16..31. Registered high bits must match the declared set;
unassigned bits outside the registered mask are ignored. Bit 20 identifies
`fes.media.pcxt-floppy`. Discovery then reads MediaInfo fields 0 through 5 for
every declared media unit.
`fes.media.apple2-floppy`, `fes.media.spectrum-tape`, `fes.media.zx81-tape`,
`fes.media.c64-disk`, `fes.media.atari-st-floppy` and `fes.media.pcxt-floppy`
are each unit 0. A shell declares one of them. A Spectrum uses unit 1 for
`fes.media.spectrum-disk`, a C64 for `fes.media.c64-tape`. Each declared unit must be present
and empty, with 512-byte chunks and 1 <= minimum <= maximum <=
`FesComputerMediaMaxBytes` (32 MiB); otherwise activation fails as an identity
mismatch. The runtime does not substitute interface sizes for live Info: an
Apple II core reports 143,360 for both limits, a Spectrum core reports 1 and
65,536, and a Commodore 64 core reports 174,848 for both limits. The Atari ST
legacy contract requires exactly 737,280 for both limits; its geometry
extension has different declared limits as described below. The PC/XT contract
requires exactly 368,640 bytes for both limits: 40 cylinders, two heads, nine
512-byte sectors per track. The runtime checks those limits at discovery and
before insertion, rejecting a mismatch before MediaBegin.

After verified identity, ADV7513 audio packets follow the audio declaration
exactly as for applications. A launch of a package with `fes.pc386.machine`
and `fes.memory.hps-ddr` first zeroes the guest's memory through fes-window
grants of 4 MiB: guest RAM, window `0x04000000..0x05FFFFFF`, and VRAM,
`0x00800000..0x0083FFFF`. It is logged as phase `guest_memory` with the time
taken; a failure fails the launch. Only a launch clears memory, so a guest
reset keeps it, as an AT's does. A library launch of a package with
`fes.persistence.words` then restores its game's 72-word `fes.pc386.machine`
record (DataControl Begin, 72 DataWrite on opcodes 24..27, Commit) while
held; a missing record restores the layout's defaults. A package with
`fes.rtc.wall-clock` then gets the kit's local time in four WallClock words.
The core stores the weekday unchecked, so the runtime sends the local time's
own. A kit time before 2026-01-01 means the kit's clock never synced (it
counts from 1970). The runtime then sends the record's last clock, decoded from
its CMOS bytes by register B with the century from 32h, when that is a valid
time no earlier than 2026-01-01, and otherwise 2026-01-01 12:00:00, a
Thursday; either is logged as phase `wall_clock`. A leap second holds at 59,
and an unavailable local time fails the launch.
Wall-clock command rejection or timeout remains a `transport`-phase failure;
the seed is sent before Start.

## ATA hard disk

A `load_library_core` of a package with `fes.media.ata-disk`, or its
`load_rom_library_core` with an uploaded ROM, may carry its game's disk; it
requires `game_id`:

```json
{"protocol":2,"operation":"load_library_core","package_path":"/tmp/fogcast-development/core-packages/example","package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","data_root":"/media/fat/fogcast/core-data","game_id":"ultima-vi","ata_disk":{"path":"/media/fat/fogcast/disk-images/a.img","size":2098688,"base_media_id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","data_root":"/media/fat/fogcast/core-data/media","cylinders":4,"heads":16,"sectors_per_track":63}}
```

The base image path must name a regular file. Non-regular paths such as FIFOs
are rejected without waiting for a writer.

The image is 1..128 MiB in whole sectors on DE10 (`fes.media.ata-disk` only),
or 1..2048 MiB in whole sectors on DE25 cores that also declare
`fes.fabric.de25-ata-paged` 1.0. With the optional
`fes.fabric.de25-ata-paged-large` 1.0 beside it, the limit is 128 GiB less one
sector, and 65,535 cylinders. Optional `"translation"` (`0` none, `1` LBA,
`2` LARGE, `3` R-ECHS) is accepted on DE25 paged ATA and passed in `DiskCommit`
word 7 bits `1:0` to populate CMOS `39h`; DE10 requires `translation == 0`.
Its geometry must fit the image as DiskCommit requires. Before programming the
runtime opens the image (no symlinks; its size must equal `size`), opens the
`fes.ata-disk.delta` namespace of core, game and base digest under
`ata_disk.data_root`, reads the manifest and checks that the namespace is
writable. A pc386 package without `ata_disk` launches with its drive empty.

On DE25 cores declaring `fes.fabric.de25-ata-paged` 1.0, the runtime does not
copy the disk into DDR at launch. Instead it grants and maps the 8 KiB shared
control and sector buffer at window offset `0x08000000`, publishes the magic
word, starts `De25PagedAtaServer`, sends Prepare and DiskCommit (with `crc=0`
and word 7 carrying the 2-bit CMOS translation mode), and serves guest sector
reads and copy-on-write 64 KiB chunk updates on demand. Each base chunk is
checked against the image's
[chunk list](../../mister-packages/docs/media-data.md#staged-image-chunk-list)
as it is read. Without a valid list, the launch hashes the whole image first
and writes one. At Stop, Freeze drains
any in-flight RPC before dirty 64 KiB chunks are written and published to
`fes.ata-disk.delta`, and execution hold stops the server and revokes its 8 KiB
range before releasing the HPS DDR window.

On DE10, after identity and the record restore, while held, the runtime sends
Prepare and writes the image into the DDR window from `0x08000000` through
fes-window grants of 4 MiB in turn: each 64 KiB chunk is the base's bytes, or
the delta's chunk file when the manifest names it. It hashes the base as it
reads it and CRC-32s what it writes. Each grant is revoked before the next,
which writes back and invalidates its lines in L1 and the PL310. A base whose
SHA-256 differs from `base_media_id` fails the launch with `corrupt_data` in
phase `identity`: the staged file itself is wrong. A missing or altered chunk
file fails it with `corrupt_data` in phase `media_data`, and a CRC the core
does not match with `corrupt_data` in phase `input`, since the file can be
right while the window is not. Then DiskCommit words 0..7 and Commit, and
DiskInfo is polled until the core's CRC pass ends. Status lists the disk as unit 0 with interface
`fes.media.ata-disk`, 65,536-byte chunks and its binding's revision. It is
fixed: media insert, eject and save refuse it.

Stop and fault cleanup save it before the record: Freeze, the 128 DiskDirty
words, then each dirty chunk read through a fresh grant (taken after Freeze
has fenced the core's writes, so no line cached before them can exist) and
written as a synced content-addressed file. The merged manifest is published
against the revision read under the namespace lock, chunk files it does not
name are deleted, and Saved is sent. A Stop with no dirty chunk publishes
nothing. A failed save leaves the disk frozen and returns `save_failed`; recovery
resumes the disk and any machine-data snapshot before restoring host input.
Packages without a host input recipe still resume machine data. An explicit
Atari ST initial library disk is uploaded and confirmed ready before Start;
otherwise the drive stays empty. The PC/XT floppy is read-only and does not
use that initial-library-disk path.
Start sends only Execution release, with no media gate and no neutral writes,
because programming starts held with neutral input. No evdev
input worker is opened. Stop and replacement send Execution hold before
reprogramming. Hold neutralizes every key row and both ports in the core, so no
neutral writes follow it; the runtime treats its own input state as neutral.

## PC floppy drives

`fes.media.pc-floppy` 1.0 is pc386's A: (unit 1, 3.5" 1.44M) and B: (unit 2,
5.25" 1.2M). A: reads 720K, 1.44M and 1.68M DMF images, and B: reads 160K,
180K, 320K, 360K and 1.2M images; any other size, or a size the drive cannot
read, is refused before any exchange. No size fits both drives.

With `fes.media.pc-floppy-adf` 1.0 beside it (DE25 only) the drives are an
Amiga's DF0: and DF1:. Both read an ADF of 901,120 bytes and nothing else, and
status reports that size as the minimum and the maximum. Since a disk fits either
drive, two writable launch disks with one base digest are refused, as a live
insert refuses a writable disk that is bound in the other drive.

A package that also declares the optional `fes.media.pc-floppy-tracks` 1.0 has
drives that take a second size, the 2,752,512 bytes of an
[image of raw tracks](../../mister-packages/docs/computer-io.md#images-of-raw-tracks-fesmediapc-floppy-tracks-10).
Status lists the interface among the active ones, and the drive's minimum and
maximum stay the ADF's.

The same two operations may carry launch disks, at most one per drive:

```json
{"protocol":2,"operation":"load_library_core","package_path":"/tmp/fogcast-development/core-packages/example","package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","data_root":"/media/fat/fogcast/core-data","game_id":"freedos","floppies":[{"unit":1,"path":"/media/fat/fogcast/disk-images/boot.img","size":1474560,"data_root":"/media/fat/fogcast/core-data/media","base_media_id":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"},{"unit":2,"path":"/media/fat/fogcast/disk-images/b.img","size":1228800,"data_root":"/media/fat/fogcast/core-data/media","base_media_id":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee","write_protected":true}]}
```

Each disk binds the request's `game_id`, which `floppies` requires.
`write_protected` is optional and false by default. Before programming the
runtime refuses `floppies` for a package without `fes.media.pc-floppy`, and
reads each image, checks its SHA-256 and, for a writable disk, reads its
record and checks that the namespace is writable. After the ATA
disk, while held, the runtime inserts each disk as a live insert does (below),
so the BIOS, which boots A: then C:, reads A:'s disk at its first boot read.

`insert_library_media` with unit 1 or 2 inserts a disk while the machine runs
and takes the same optional `write_protected`; units other than 1 and 2 refuse
it. The runtime reads the image, checks its SHA-256 against `base_media_id`,
and for a writable disk opens its `fes.pc386-floppy.image` record. The key is
core, game, base digest and namespace unit 1 whichever drive holds the disk,
so a disk keeps its saved bytes in either drive. A disk already in the drive
is saved and ejected first, and the record is read again after, so a disk put
back into its own drive gets the bytes just saved. Then Prepare, the image (or
the record's bytes) written through the window at `0x01800000` plus 4 MiB per
drive after A:, and DiskCommit words `unit*8+0..7` with the geometry, the
image's CRC-32 and word 7 bit 0 write-protect. A write-protected disk reads
its base and binds no record.

Stop, replacement and fault cleanup save the floppies before the ATA disk: for
each writable disk, Freeze; if DiskInfo flags it dirty, the image is read
through the window and the record published against the revision it was read
at; then Saved. A failed save returns `save_failed`; recovery resumes every
loaded writable drive. `eject_media` on unit 1 or 2 saves and ejects that
drive. Status lists units 1 and 2 with interface `fes.media.pc-floppy`,
163,840 to 2,949,120 bytes (901,120 for an ADF drive) and 512-byte chunks.

## Save memory

A package that declares `fes.fabric.de25-save-memory` 1.0
([protocol](../../mister-packages/docs/computer-io.md#save-memory)) is launched
with `data_root` in `cd_image`: the absolute media-data root for its record
`fes.save-memory.image`, bound to the core, `game_id` and `base_media_id`, unit 0.
`load_library_core` and `load_rom_library_core` refuse such a package without
`data_root`, and any other package with it. A launch without `cd_image` starts
with blank memory and keeps nothing.

The runtime restores the image before it releases execution. A core that does not
answer within the core I/O deadline fails the launch. A record of another size
fails it with `incompatible_data` and stays as it is.

Stop and replacement publish the newest image against the revision it was read
at, and skip an unchanged one. A failure there returns `save_failed` and the
machine runs on. The runtime then holds the machine, waits for the window to
drain and reads the image again, for a save that ended in between. The log phase
of that last step is `save_memory`. The machine cannot run on after it, so a failure
to store that image leaves the held core and its window in place: Stop or the
replacement reports recovery, nothing is programmed, and `recover_idle` tries to
store the image again before it loads idle. A disc swapped while the machine runs keeps the record of the
launch. Status does not list the save memory, and the persistence mode is that of
a launch without it.

## ATAPI CD read-ahead and delay events

The `fes.media.atapi-cd` service reads the disc image from the SD card. When a
READ CD or READ CD MSF continues the previous one, a helper thread also reads
the sectors after it: four more commands of the same size, 300 sectors at most.
It only brings them into the page cache; each command still reads its own data.
READ(10), READ(12) and a READ CD that does not continue the last one read
nothing past their own end. CD-DA playback and a disc held in memory start no
read-ahead.

A data read of any length is made in pieces of 75 sectors. The service makes the
next piece when the ring has taken the last one, and the helper thread reads the
command's following sectors, 300 at most, meanwhile. The response gives the
length of the whole read as soon as the first piece is ready. If that piece cannot
be read, the command fails with no data. If a later one cannot be read, or the
disc is changed, the rest of the length is filled with zeros and the command ends
with CHECK CONDITION and the sense data of the error.

Three `runtime` diagnostic events report delays that can leave a core without
disc data. Each has the longest delay (`max_us`), the number of delays since the
last such event (`count`), and the `opcode` and `lba` of the longest one.

| Event | Reported when |
| --- | --- |
| `atapi_cd.slow_poll` | one pass of the service took 100 ms or more |
| `atapi_cd.late_worker` | the service ran 50 ms or more after its last pass |
| `atapi_cd.slow_read_ahead` | one read-ahead sector took 100 ms or more (`opcode` 0) |

An event of each kind is written at most every 5 s, only while the service is
idle, and once more for any delay still pending when the service stops.

## Protocol 2 operations

Every field is required and no other field is accepted. Generations are
positive integers. Each operation binds the exact active package and
generation and follows the existing lifecycle busy boundary, so input and media
requests are serialized with each other, Stop and replacement.

Keyboard matrix and HID requests also carry the runtime instance returned by
status. It is a nonzero 128-bit lowercase hexadecimal identity created for
each runtime authority, not a generation counter. The runtime checks the
instance, package and generation together before starting a keyboard write.
For a contained development matrix session, `package_id` is explicitly the
empty string; it is not a wildcard. Missing or mismatched identity is rejected.
The agent and runtime must use the matching protocol contract in the same
software bundle.

### `set_keyboard_hid`

```json
{"protocol":2,"operation":"set_keyboard_hid","runtime_instance":"<32 lowercase hex>","package_id":"<64 lowercase hex>","expected_generation":3,"rows":[16,0,0,0,0,0,0,0,2]}
```

`rows` is exactly nine integers 0..65535. Row 0 bits 0..3 (HID error usages)
and row 8 bits 8..15 must be zero. The active generation must be a
`fes.computer` package declaring required `fes.keyboard.hid` 1.0 or
`fes.keyboard.events` 1.0, or a `fes.mister-shell` package declaring required
`fes.keyboard.hid` 1.0; otherwise the result is `unsupported_interface`
(phase `compatibility`). The request is a
complete snapshot. KeyboardHid (opcode 3) replaces a single row, so the driver
sends ordinary-key releases, modifier releases, modifier presses, then ordinary
key presses. It writes rows in ascending order within each phase and skips
unchanged rows; a row with both releases and presses is written twice. When the
last acknowledged state is unknown, including after Start or an error, the
driver first writes all eight ordinary rows and then the modifier row to zero,
then applies the requested modifiers and ordinary keys. A failed row exchange
retires the generation through the one-shot input-fault cleanup, as for
`set_controller`.

These exchanges are not an atomic snapshot. The interface requires the core
to group row bursts, and the host must space each press and release by about a
millisecond. A slow multi-row handover can expose intermediate states, including
when two physical usages map to the same machine key. This order reduces
modifier/key inversions but does not turn the existing interface into an atomic
one or guarantee arbitrarily short taps.

For `fes.keyboard.events` the same snapshot is the keys that are down, and
the driver sends key events instead of rows
([key events](../../mister-packages/docs/computer-io.md#key-events)). It keeps
the set the core has accepted and the queued events not yet delivered
(`KeyboardEvents`). The request sends the difference, in the same order, until
the core refuses an event. While part of the difference is refused or an
event is undelivered, a runtime thread takes the later steps: one a
millisecond, then one every ten once 32 have passed without settling. A step
takes the hardware as any request does and is skipped while another request
has it, so a request that arrives during a step is refused `busy` as it
would be during any other. A core rejection, a missing acknowledgement or an
impossible status word in a step is an input fault. Hold empties both sets.

### `set_controller`

The existing request shape is unchanged:

```json
{"protocol":2,"operation":"set_controller","package_id":"<64 lowercase hex>","expected_generation":3,"port":0,"buttons":17,"keypad":0}
```

The usual `fes.computer` path for `fes.gamepad.ports` uses ControllerButtons
(opcode 4). The DE25 Nintendo DS loader accepts all twelve digital buttons
through its Keys register. On either port, bits 0 through 11 of `buttons`
mean Up, Down, Left, Right, A, B, Select, Start, X, Y, L and R. Each update
replaces that port's state. A held button stays down until both ports
release it. A nonzero `keypad` is unsupported on this ABI.

### `insert_media`

```json
{"protocol":2,"operation":"insert_media","path":"/absolute/disk.dsk","expected_package_id":"<64 lowercase hex>","expected_generation":3,"unit":0,"size":143360}
```

`unit` is 0..7 and must belong to a declared media interface of the active
`fes.computer` generation (`unsupported_interface` otherwise). `size` is
1..33554432 and must lie within the unit's observed `min_bytes..max_bytes`;
the file is snapshotted with its CRC32 and must be exactly `size` bytes. File
admission failures send nothing to the core.

The transfer never holds execution reset: MediaInfo fields 0..5 (state must
not be absent, 512-byte chunks, `size` within the live limits), MediaBegin
words 0..3 (total, CRC32), then for each 512-byte chunk MediaChunk words 0..2
and ceil(length/2) MediaData words, MediaCommit, and finally MediaInfo state
must be ready. A failed preflight or completed rejection of the first Begin
word preserves the current disk. ST insert/eject rejects while the guest writer
is busy, including collection and sector commit. Once Begin word 0 is accepted
or ambiguously issued, a transfer failure, including a rejected later request,
a CRC mismatch or an ambiguous handshake, ejects that unit once
(MediaEject) and reports the original error; an ambiguous mailbox is first
realigned from the live ACK and re-identified, and the ambiguous request is
never repeated. If that eject also fails the message gains
`"; media eject failed: <cause>"` and the unit is reported `loading`
(not known to be ready). Execution stays released and the generation stays
active in every case; `eject_media` or another `insert_media` re-establishes
the unit. Inserting a PC/XT disk into a running empty drive does not restart
the guest or automatically retry a failed boot. A boot path needs suitable
initial-media handling or an explicit guest retry or warm reset.

### `eject_media`

```json
{"protocol":2,"operation":"eject_media","expected_package_id":"<64 lowercase hex>","expected_generation":3,"unit":0}
```

It realigns and re-identifies an ambiguous mailbox first, sends MediaEject for
the unit, then confirms MediaInfo state empty. Eject is idempotent.
If the eject exchange becomes ambiguous after the command is sent, the runtime
returns its input-phase `io_failed` result after best-effort realignment; the
core may already have accepted the eject. A completed loader rejection remains
retryable `busy` and confirms that the media was not changed by that attempt.

### Status

While a `fes.computer` generation is active, `capabilities.media_units`
reports each declared unit in ascending unit order, with limits and state from
the unit's most recent live MediaInfo or acknowledged transition. The list is
empty for a computer without media interfaces and absent for other ABIs and
while idle:

```json
"media_units":[{"unit":0,"interface":{"id":"fes.media.apple2-floppy","major":1,"minor":0},"min_bytes":143360,"max_bytes":143360,"chunk_bytes":512,"state":"empty"}]
```

`state` is `empty`, `loading` or `ready`. Every operation response carries
this status, so a successful `insert_media` returns `ready`.
[`tests/fixtures/protocol-v2-computer-responses.jsonl`](../tests/fixtures/protocol-v2-computer-responses.jsonl)
holds serializer-emitted responses that FogCast checks byte for byte.

## Multi-slot composition

A `fes.computer` shell that declares optional `fes.expansion.apple2-bus` 1.0
is composed with one card per Apple II slot. `load_composed_core`,
`load_rom_composed_core` and `load_initialized_composed_core` accept, instead
of `expansion_path` and a single-socket tuple, an `expansions` array and a
multi-slot `composition` tuple. A single linked ROM on a slotted
`fes.computer` 1.1 machine with `fes.machine.model` may also carry
`data_root` and `game_id` together on `load_rom_composed_core`. The library
launch uses them to restore the game's model and memory settings before
execution, even with no disk inserted. An initial disk must name that same
game. The runtime rejects incomplete bindings, and rejects these fields
on single-socket, parts and two-ROM compositions.

An example with two cards follows.

```json
{"protocol":2,"operation":"load_rom_composed_core","package_path":"/pkg","package_id":"<P>","expansions":[{"slot":4,"path":"/cards/4"},{"slot":6,"path":"/cards/6"}],"payload_path":"/composition/linked.rbf","composition":{"composition_id":"<C>","package_id":"<P>","expansions":[{"slot":4,"expansion_id":"<E4>"},{"slot":6,"expansion_id":"<E6>"}],"shell_sha256":"<S>","payload_sha256":"<L>","payload_size":1816338},"programmed_path":"/programmed.rbf","rom_link":{...}}
```

`expansions` lists one to seven entries with ascending unique slots 1..7; the
tuple lists the same slots in the same order. `payload_size` is
40408..33554432 and the tuple `package_id` must equal the request. Each
expansion directory holds exactly `manifest.json` and `cart.rbf`. The manifest
is the canonical compact JSON of the single-socket grammar with `slot_index`
between `slot` and `slot_major`:

```json
{"cart_sha256":"…","cart_size":40408,"device":"5CSEBA6U23I7","format":1,"map":"fes.apple2-bus.slots/1","recipe_sha256":"…","revision":"…","shell_build_id":"…","shell_package_id":"…","shell_sha256":"…","slot":"fes.expansion.apple2-bus","slot_index":6,"slot_major":1,"slot_minor":0}
```

`slot_index` must equal the request slot and belong to the map's socket set.
The physical socket set of `fes.apple2-bus.slots/1` is not final, so every slot
1..7 is admitted until the shell's socket table is sealed. Each manifest binds
the exact shell package, BUILD_ID and payload digest, its cart digest and size.
The expansion ID is SHA-256 of `fes-expansion-v1`, NUL and the manifest bytes.
The composition ID is SHA-256 of `fes-composition-v2`, NUL, the package ID,
NUL, then for each slot in ascending order the decimal slot, `:`, the
expansion ID and NUL, then the linked payload SHA-256.

As for single-socket compositions the target agent links with the shared
misteross implementation; the runtime verifies the result by hash, retains
every manifest, cart and the linked payload, and rehashes all of them
immediately before programming. It does not relink. Status reports the same
object under `active_package.composition`:

```json
"composition":{"composition_id":"<C>","package_id":"<P>","expansions":[{"slot":4,"expansion_id":"<E4>"},{"slot":6,"expansion_id":"<E6>"}],"shell_sha256":"<S>","payload_sha256":"<L>","payload_size":1816338}
```

`fes.expansion.c64-bus` 1.0 uses the same composition operations. Its map
`fes.c64-bus.sockets/1` admits only socket 1 (ROM window) and socket 2 (I/O
window), at most two cards. `fes.media.c64-disk` 1.0 is unit 0, an exact
174,848-byte D64. A package that also declares `fes.media.c64-disk-write`
lets the guest write sectors. Only disks bound to library entries keep
their changes between sessions. The save
captures all 683 sectors, including the final 256-byte half chunk.
`fes.media.c64-tape` adds independent TAP v0/v1 playback on unit 1, with
limits of 21 and 16,777,216 bytes. Inserting or ejecting tape leaves the
disk binding in place.

`fes.expansion.spectrum-bus` 1.0 uses the
same operations. Its map `fes.spectrum-bus.sockets/2` admits the one edge socket, 1.
`fes.media.spectrum-tape` 2.0 is media unit 0, a 10..16,777,216-byte PZX
stream; the host converts `.tzx`, `.tap`, `.csw` and `.pzx` images to it.
`fes.media.zx81-tape` 1.0 is media unit 0, a 1..16,384-byte `.p`. Begin and
Eject wait while that core reports the loader busy.

`fes.expansion.atari-st-bus` 1.0 uses the same slot-composition operations
with map `fes.atari-st-bus.socket/1`, physical socket 1 and at most one card.
Its shared CRAM map reserves `[1769,32,2806,1722]` and the 56-bit request,
32-bit response boundary. `fes.media.atari-st-floppy` 1.0 is media unit 0,
an exact 737,280-byte read-only raw `.st` image. Host tests cover contract
admission, exact live limits, full insertion while execution is released,
ready confirmation, ejection and socket composition; hardware acceptance is
pending.

Single-socket ZX81 composition admits optional `fes.expansion.zx81-bus` 1.0
or 2.0 on `fes.simple-computer` 1.0 and supported `fes.computer` 1.0 or 1.1.

## Evidence

Host tests replay the shared golden exchanges through the GP transport, check
them against an independent C++ reference endpoint, and drive the driver's
identity, HID deltas, controller ports, release, hold and live media
transfers against it, including the synthetic 1..1030-byte unit, CRC, lost and
rejected requests and failed cleanup. Admission, protocol, runtime binding,
multi-slot composition and a runtime lifecycle over native hardware are
covered. The PC/XT endpoint and 360 KiB insertion also have host simulation
coverage. The diagnostic package producer enables this endpoint, but no
physical PC/XT media acceptance is claimed.

Stop and core replacement save before programming. Successful programming
retires the previous disk's in-memory binding, including when Stop returns to
the configured menu or splash. Without explicit initial library media, the
next ST load is empty and volatile until `insert_library_media` restores its
record. A failed save retains
the current binding and generation for recovery. Host regressions cover both
idle paths and replacement without restarting the runtime daemon.

## Initial library disk during ROM activation

`load_rom_core`, `load_rom_library_core` and `load_rom_composed_core` accept an
optional `initial_media` object. It has exactly these fields:

```json
{"path":"/media/fat/fogcast/staging/disk.st","size":737280,"unit":0,"data_root":"/media/fat/fogcast/core-data/media","game_id":"st-game","base_media_id":"<lowercase SHA-256 of the immutable base disk>"}
```

This example requests a library disk for format-3 Atari ST firmware with
the floppy and writable-floppy interfaces. For a C64 with both disk
interfaces the same object names a 174,848-byte D64 on unit 0. The package
determines the media type. Admission checks the firmware role, unit and
geometry before programming. The local agent supplies its trusted media-data
root and rejects initial media on development requests. The object's
media-data root is separate from the top-level core-data root for settings.

Admission snapshots and hashes the complete source, validates the durable
record and checks namespace writability before retiring the previous session.
After outgoing save, it refreshes the incoming record; the same namespace
therefore restores the just-published bytes. Programming and identity discovery
precede disk upload. Every upload chunk, commit and ready confirmation occurs
while the new machine remains in reset. Binding metadata is published only after
ready; Start then releases execution. Load status reports a ready persistent
unit with the requested game/base identities and the selected record revision.
A failed upload never releases execution or replays its ambiguous command;
existing launch recovery owns cleanup. A failed outgoing save retains the
previous disk and generation.

If execution release fails ambiguously after binding the disk, failed-launch
cleanup first performs the existing fault-save capture and durable publication.
The release command is never resent. A completed release rejection proves the
guest did not run and proceeds directly to idle cleanup; a lost or unstable
acknowledgement still requires fault-save recovery. Successful save allows idle
replacement; failed save retains the newly selected package/generation and
persistent disk in recovery, blocking generic idle programming and replacement.

Omitting this object preserves an empty volatile drive at launch: diskless
boot to GEM remains supported even when the package requires both floppy
interfaces. Those requirements describe hardware capabilities, not inserted
media. Ordinary live insertion remains available. Two-source ROM loads reject
initial media. This startup path has host coverage and the
[exact-package automatic-boot diagnostic](../../../docs/validation/2026-10-06-atari-st-auto-boot.md); assembled appliance acceptance remains pending.

Required `fes.media.atari-st-floppy-geometry` 1.0 permits the 12 uniquely sized
raw ST layouts with 80–82 tracks, one/two heads, nine/ten sectors and 512-byte
sectors (368640–839680 bytes). Discovery proves capability bit 10 and exact
extended live limits. The boot BPB need not match; saved
records use minor 1, retain guest BPB edits, and must match the base length
before restore. Legacy 737280-byte behavior and minor-0 bytes are unchanged.
This extension has software coverage; no new hardware acceptance is claimed.

With the optional `fes.media.atari-st-floppy-tracks` 1.0 (DE25 only) the drive
also takes the 2,752,512 bytes of an
[image of raw tracks](../../mister-packages/docs/computer-io.md#fesmediaatari-st-floppy-tracks-10),
at launch and as a live library insert. Status lists the interface among the
active ones, and the unit's minimum and maximum stay those above. Such a disk
keeps its library binding, with the revision `absent` and `"saveable": false`:
the runtime never reads it back and writes no record for it.
