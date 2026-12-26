# Save memory for native cores on the DE25

Status: proposal, 26 December 2026, with its first implementation in a pull request of its own. First user: the Amiga CD32 (`fes.amiga-cd32`, `fes.amiga-cd32-ntsc`) in [fes-amiga](https://github.com/fes-system/fes-amiga).

Path convention: `MP/` is `sources/mister-packages/`, `RT/` is `sources/libmister-runtime/`, `FC/` is `sources/FogCast/`.

## Problem

A CD32 keeps its game saves in a 1 KiB EEPROM. The core has that EEPROM, and it lasts only while the core is loaded: Stop loses every save.

The native ABI has no transport that fits:

| Existing way | Why not |
| --- | --- |
| `fes.persistence.words` 1.0 | At most 256 words, and each layout takes a `fes.computer` capability bit. [ADR 0016](../adr/0016-unified-core-abi-and-declarative-slots.md) freezes those. |
| `persist.state` in `fes.core` 2.0 | Also at most 256 words, and the CD32 would have to change ABI first. |
| A writable floppy or disk | The machine has neither, and its ROM would not look for a save there. |

MiSTer ports already have what is wanted: the PSX memory card and the Mega CD backup RAM are restored at launch and saved at Stop, per game and disc. This gives native cores the same.

## Proposal

A manifest-only interface, `fes.fabric.de25-save-memory` 1.0, required when declared, beside `fes.media.atapi-cd` (whose disc names the record) and `fes.fabric.de25-hps-window`. The image passes through the HPS DDR window that such a core already has. There is no opcode, capability bit or register change, as with `fes.media.pc-floppy-adf`, so the freeze holds.

### Window layout

`0x03000000..0x0303FFFF` of the window, which nothing uses today. Values are little-endian. The host clears the control records before it grants the window, so nothing is left over from an earlier session: the kernel zeroes the whole allocation, and FesOS clears the first 64 KiB.

| Offset | Size | Writer | Contents |
| --- | --- | --- | --- |
| `0x00000` | 16 | core | `Offer`: magic, image bytes (1..65,536), two zero words |
| `0x00010` | 16 | runtime | `Restore`: magic, 1 blank or 2 image, two zero words |
| `0x00020` | 16 | core | `Ready`: magic, the `Restore` value it acted on, two zero words |
| `0x00030` | 16 | core | `Head`: magic, sequence, two zero words |
| `0x10000` | 64 KiB | runtime | Image to restore |
| `0x20000` | 64 KiB | core | Saved image, even sequences |
| `0x30000` | 64 KiB | core | Saved image, odd sequences |

The core writes a control record in one 128-bit write. The runtime writes the first eight bytes last, in one store. So neither side acts on half of one.

### Launch, while the machine is held

1. The core writes `Offer` once it has its window.
2. The runtime reads the game's record. If the record has another size than the core offers, the launch fails with `incompatible_data` and the record stays as it is.
3. The runtime writes the image, if there is one, and then `Restore`.
4. The core copies the image into its save memory, or keeps its own blank contents, and writes `Ready`. The runtime releases the machine only after that, within its normal media deadline.

### While it runs

When the machine has written to its save memory and the write has ended, the core copies the whole memory to the slot of the next sequence number, waits for the memory's write responses, and writes `Head` with that number. The first number is 1. One of the two slots is therefore always complete. A CD32 image is 64 window writes.

### Stop, replacement and fault cleanup

The runtime reads the image twice.

While the machine still runs, it reads `Head`, the slot it names, and `Head` again, and repeats if the number changed. Then it publishes the record with the same atomic replace and revision check as every media record. It needs no mailbox command, so a save also survives a core whose mailbox has failed. A sequence of 0 means that the game never saved: no record is written. An unchanged image is not written again.

If publishing fails, Stop reports `save_failed` and the machine keeps running, as with a disk.

A save can still end between that read and the unload, or its copy can be under way. So the runtime then holds the machine, waits until the window reports itself drained, and reads and publishes once more. A held machine finishes no write. The core reports its window drained only when it has copied the last finished write and written its `Head`; a write that the hold cut off is dropped.

If this last step cannot store the image, the machine cannot run on, but nothing is lost: the runtime programs nothing over the core. The image stays in the window with its record's binding, and Stop or the replacement reports that recovery is needed. Recovering to idle first stores the image again, and goes on only when that works.

FesOS holds the machine first in any case, and keeps an image that it could not store for a later try. It needs only the second read.

## Record

A media record ([media data](../../sources/mister-packages/docs/media-data.md)) with magic `FESSAVM1` and layout `fes.save-memory.image` 1.0; the payload is the image. It is bound to core ID, library game ID, unit 0 and the digest of the disc in the drive at launch. A disc swapped while the game runs keeps the save of the launch.

- **One save memory per game.** On a real CD32 all games share the 1 KiB, and it fills up. Here each game has its own, as each PSX game has its own memory card.
- **PAL and NTSC cores do not share saves**, since their core IDs differ.
- **A launch without a disc or a library game saves nothing.** The core gets `blank`. That is a development load, or the CD32's own start screen.
- Inspect, export and discard work as for other media records.

## Changes

| Where | What |
| --- | --- |
| `MP/packages/fabric/` | `fes_fabric_de25_save_memory.yaml` and its generated constants; record layout in `MP/docs/media-data.md` |
| `RT/` | Admission, restore before Start, save at Stop, `cd_image.data_root` in the launch request. Status does not change |
| `FC/` | The agent sends `data_root` with the disc for such a package |
| FesOS | The same admission, restore and save over its own save store |
| fes-amiga | An RTL unit between the EEPROM's second port and the window; the CD32 manifests declare the interface |

Order: fes first (contract, runtime, agent, FesOS), then fes-amiga with a new `fes_ref`. An older runtime refuses a package that requires the interface, so a core never runs where its saves would be lost silently.

[#1257](https://github.com/fes-system/fes/pull/1257) changes some of the same runtime and agent files for large hard disks. The two meet in no interface and no window region.

## Tests

- Runtime: restore, first save, unchanged image, size mismatch, a head that moves during the read, a save just before the hold, failed publication and retry, all against a scripted core endpoint.
- RTL: a unit test for the window protocol with a hold during a copy, and the CD32 board simulation saving, reloading and reading back.
- Kit: a game that saves, Stop, launch again, load. This uses licensed files and needs Deano's approval.

## Not included

- Saving while the game runs. Losing power still loses what was saved since launch, as for every other core. `Head` lets the runtime add this later without a new core.
- DE10-Nano, and save states.
