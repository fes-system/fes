# Core settings and progress

For core-defined controls, per-disk profiles and game overrides in Tenfoot,
see [Core options](core-options.md). The settings and progress API below
describes the records a core saves when a session ends.

Standalone FES Pong packages with the persistence interfaces store paddle speed
and best rally on the kit. A successful Stop saves the complete record. The next
launch starts a new game with settings and progress restored, rather than the
previous ball position. Best rally counts player-paddle returns in one rally,
including an unfinished rally when you exit.

See the [validation record](validation/2026-09-09-core-persistence.md) for tested
artifacts and hardware acceptance status. An older image's validation does not
cover these changes.

## Use it

Install and select the described package through the [package library](core-packages.md).
Use the stable library game ID returned when creating its entry:

```sh
./out/native-integration-dev/fogcast core-settings GAME_ID
./out/native-integration-dev/fogcast core-progress GAME_ID
./out/native-integration-dev/fogcast core-settings-set GAME_ID PACKAGE_ID REVISION 2
```

Speed is 0 slow, 1 normal (default), or 2 fast. Copy `package_id` and `revision`
from the settings response into the update; a missing record has revision
`absent`. Updates reject stale revisions, preserve best rally and apply to the
next launch. Stop an active session for that core before editing. The CLI uses
the existing host API/configuration conventions.

Launch through the library, play, then Stop or hold Select+Start to return to the
launcher. GET reports durable data, not the active score. Sudden power loss can
lose progress since the last successful save boundary. Development package loads
remain volatile and neither read nor overwrite library progress. Raw RBFs keep
their MiSTer interpretation. The factory set has no SNES package.

## Identity and version changes

Each validated `core.id` has one profile on the kit at
`/media/fat/fogcast/core-data/<sha256-of-core-id>/record.bin`, separate from
package staging, ROM caches and the replaceable Linux image. Package hashes,
versions and display names do not name save files. Different kits have separate
data; synchronization is not included.

Versions with the same data contract share progress. Selecting a version that
removes persistence or changes its layout is rejected, even before an active
core's first save. Installation alone does not select a version. There is no
implicit migration or reset during rollback.

Missing data starts with defaults. Corrupt or incompatible data blocks launch
and is never silently replaced. Back up this directory separately from system
images while the core is stopped. Core IDs are operator-trusted namespaces,
not authenticated publisher identities.

## Errors and retry

A failed save is not successful Stop. When safe, the runtime resumes the same
game and input so you can fix storage and retry. Unsafe resume reports recovery
and retains ownership and the available snapshot. Do not delete data or force
release merely to hide a save error.

Atomic publication leaves an old or complete new record, never a partial one.
A sync failure after replacement can leave uncertain durability and is reported
as an error. Startup, fault cleanup and failed launch do not save unverified
gameplay state. Periodic checkpoints and host backup are separate future work.

## API for the UI team

| Operation | Host route |
| --- | --- |
| Read saved settings | `GET /api/v1/library/core-entries/{game_id}/settings` |
| Read saved progress | `GET /api/v1/library/core-entries/{game_id}/progress` |
| Change next-launch settings | `PUT /api/v1/library/core-entries/{game_id}/settings` |

PUT accepts `expected_package_id`, `expected_revision` and numeric `paddle_speed`.
Responses identify target, package, core, data layout, mode and durable revision,
plus speed and best rally. The selected target must be available. Each operation
admits exact archive bytes; the UI never supplies target filesystem paths.
See the [component API guide](../sources/FogCast/docs/core-package-library.md).

## Atari ST saved disks

A blank formatted `.st` is created in the host library and bound as the title's
drive A. GEMDOS writes then use the existing durable disk record: Stop and the
next library launch restore that record. The catalog copy stays the formatted
base and is not overwritten. Development insertion remains volatile. The action
is `POST /api/v1/library/atari-st-disks`; see the
[package library guide](../sources/FogCast/docs/core-package-library.md).

The host also keeps a shelf of these disks: the ones made on the kit, and the
game disks with saved changes. It can make a blank disk under a name, copy a
disk as it stands, go back to a disk's original, and rename or delete a disk
made here. The catalog marks a disk made here (schema 25); the saved changes
stay on the kit and are asked for each time. The PC/XT has a shelf of its
own, and both are under `/api/v1/library/disk-shelves/{core_id}` in the same
guide.

## Ownership and extension

mister-packages defines the required `fes.persistence.words` and
`fes.pong.progress` 1.0 interfaces and fixtures. misteross supplies Pong's mailbox
and events; libmister-runtime validates, restores, captures and publishes data.
FogCast supplies library context, leases and APIs. FES selects matching commits
and records acceptance. Another data layout needs an explicit contract and
runtime support, not merely a metadata declaration.

## Writable Atari ST disks

Packages with `fes.media.atari-st-floppy-write` 1.0 can persist drive A's exact
720 KiB `.st` image. Ordinary library Play explicitly binds the stable game ID,
core ID, drive unit and immutable imported disk hash. Writable format-3 ST
launches carry that disk with the selected ROM; the runtime restores and commits
drive A before releasing the CPU. A developer insert stays
volatile. Saved data lives under `/media/fat/fogcast/core-data/media/` in a
hashed namespace, separate from per-core Pong settings and immutable sources.
Package, firmware and video selection do not change that namespace. Opening
the namespace removes leftover private save and probe files before the record
is read.

The runtime freezes new disk writes, drains any accepted sector and captures
the full image before save, Stop, eject or replacement. It publishes a synced,
checksummed record atomically, then acknowledges Saved while retaining the
freeze through the destructive boundary. Corruption blocks restore and saves;
a failed save retains the captured generation and recovery ownership. This is
a save boundary, not a claim that guest filesystem transactions or physical
power loss are atomic. The [shared layout](../sources/mister-packages/docs/media-data.md)
defines the exact envelope and revision contract. Hardware acceptance applies
only to a subsequently named exact package/runtime record.

The runtime can also report, export and discard one saved disk by its
identity, without loading a package. Discard removes the record so the next
launch reads the imported disk again, and is refused while a core runs. The
kit agent exposes these as `/v1/library/media/record`, `.../records`,
`.../record/export` and `.../record/discard`.

For a bound disk, fault cleanup must save the verified image before loading
idle. If capture or publication fails, it retains the disk RAM, generation and
binding in recovery so cleanup cannot silently discard unsaved changes.
