# Catalog core media

The catalog stores immutable media bytes in SQLite, addressed by lowercase
SHA-256. The public comparable values expose IDs and metadata, never filesystem
paths:

- CoreEntry holds `Media []SlotMedia` (omitted from JSON when empty), optional
  `FirmwareRequired` for titles that need firmware, and optional `DiskGeometry`
  for hard-disk overrides. Each `SlotMedia` binds one explicit `(unit, role)`
  slot (units `0..7`) to a `media_id`, optional `name`, and optional `more`
  disk/disc set.
- ROM bindings identify each title, package and named ROM requirement. Coleco
  BIOS and cartridge selections are independent; the catalog verifies the
  selected object's exact size and content, and the service checks the named
  requirement against the package manifest. No BIOS/ROM bytes are stored in git.
- CoreMedia contains MediaID and Size.
- MaxCoreMediaBytes is protocol.MaxStreamContentBytes (256 MiB), independent of
  target development-media limits; snapshots larger than 64 MiB spill from the
  temp dir into the store's media directory so kits do not exhaust tmpfs RAM.
  The allocating ImportCoreMedia helper remains capped at
  protocol.MaxContentBytes (32 MiB). CoreMediaChunkBytes is 64 KiB.
- ImportCoreMediaStream(ctx, size, body) returns (CoreMedia, created, error).
  It validates an exact 1..256 MiB body into a private 0600 temporary file while
  hashing, before acquiring a database writer. Publication of metadata and
  chunks is atomic. Reimport verifies an existing object without overwriting it.
  Cleanup errors are returned even after commit; metadata and created still
  reflect the committed result.
- CoreMediaInfo(ctx, id) returns (CoreMedia, error), verifying all bytes into
  io.Discard under a read transaction.
- OpenCoreMedia(ctx, id) returns (CoreMedia, io.ReadCloser, error). It verifies
  a private file snapshot and releases the database transaction before returning
  the reader positioned at zero. Close removes the snapshot and is idempotent.
- These streaming operations use O(chunk) memory. ImportCoreMedia(ctx, data)
  and CoreMedia(ctx, id) remain allocating compatibility/test helpers.
- CreateCoreMediaEntry(ctx, title, coreID, packageID, media) returns
  (CoreEntry, error), inserting zero or more explicit `SlotMedia` rows in
  `core_entry_media` (and any `more` rows in unit-scoped
  `core_entry_media_set`). The catalog checks role names and unit bounds; the
  service checks each slot against the package's declared contract and size.
  Referenced bytes must exist and pass integrity validation in the transaction.
- SelectCoreEntryMedia(ctx, gameID, expectedPackageID, unit, expectedMediaID,
  mediaRole, mediaID) returns (CoreEntry, error). Both expected IDs must match
  for `unit`; an empty replacement pair clears only that unit (and clears
  `disk_*` geometry only when `unit` is `AtaDiskUnit`). The package, game
  identity, and all other units remain untouched.

CreateCoreEntry delegates with empty media. SelectCoreEntry changes only the
package, retaining media. Distinct titles for one core coexist; duplicate
core/title pairs conflict. Titles are trimmed as before. New game rows use their
GameID as relative_path. New IDs hash the core ID and exact trimmed title,
so titles with identical display slugs remain distinct. Existing rows and
GameIDs are not rewritten.

Malformed media, invalid role/digest pairs, and corrupt stored bytes return
ErrInvalidCoreMedia. Missing media returns ErrCoreMediaNotFound. Selection uses
the existing ErrCoreEntryNotFound and ErrCoreEntryConflict sentinels.

The schema 7 migration copies existing selections and imports the historical
Coleco diagnostic from seeds/coleco-controllers.hex with its adjacent MIT license.
Only entries already present with core ID fes.coleco receive that selection.
The seed is ordinary stored media after migration. New entries receive no
implicit media, and reopening never restores a cleared selection.

Schema 8 leaves legacy inline blobs intact and limits their actual length to
the historical 16 KiB contract. New rows have empty inline data and ordered
core_media_chunks rows. Reads reject mixed representations, missing or reordered
chunks, incorrect full-chunk/tail lengths, invalid total size, and digest
mismatch. SQL CASE expressions bound each blob before it reaches the driver.
Entry creation and media selection use the streaming verifier in their existing
transactions. Failed imports roll back all rows and close/remove temporary files.
Media over 64 MiB (hard disk and CD images) is copied through a file in
`<catalog>.media` instead of the temporary directory, which is in RAM on a kit.

Schema 12 adds `slot_index` to imported expansions (0 for single-socket
carts) and `core_entry_slot_expansions`, one card per `(game_id, slot)` for
multi-socket shells. `SelectCoreEntrySlotExpansion(ctx, gameID, packageID,
slot, expected, expansionID)` is compare-and-swap on that slot: the entry must
still select the package, the slot's current card must equal `expected`, and a
new card must be imported for that shell and slot. Single-expansion rows and
their API are unchanged.

Schema 13 admits the `disk` role. SQLite cannot change a CHECK constraint, so
the migration rebuilds `core_entries` on the migration connection with foreign
keys off (a DROP would otherwise cascade into child selections), then runs
`foreign_key_check` before commit and restores foreign keys.

Schema 23 preserves existing named ROM selections and removes the household
firmware slot. Its media objects remain stored. Existing titles that used the
household BIOS must explicitly select their BIOS for the title again.

Favorites and play history are owned by libraryuser and keyed by stable GameID.
Catalog migration and selection preserve that identity. Service, API, CLI, and
runtime media delivery are separate consumers of these catalog interfaces.

Schema 29 adds `core_media_imports`, the last import time of each object. Every
local import, including a reimport of existing bytes, refreshes it; rows
cascade with their object. Objects from before version 29 have no row.

`MediaStorage` reads object and byte totals, the unused share, and the catalog
file's page total and free pages in one read transaction. `RemoveUnusedMedia`
deletes, under the writer transaction, every object that nothing references
(`mediaUnreferenced`, the same rule remote-cache cleanup uses) and that was not
imported within `UnusedMediaGrace` (15 minutes), so bytes imported for a title
that is still being created survive. `RemoveUnusedMediaObject` applies the same
rule to one object and refuses with `ErrCoreMediaInUse`. SQLite keeps the freed pages for
later imports. From 32 MiB of free pages on, both removals also shrink the file
if at most 64 MiB of it is in use, because each change of kit software copies
the whole file within a fixed time.

Schema 32 moves per-entry media selections out of `core_entries` into
`core_entry_media` keyed by `(game_id, unit)` and scopes `core_entry_media_set`
to `(game_id, unit)`, dropping the legacy `media_role`, `media_id` and
`media_name` columns from `core_entries`. Existing rows are migrated once to
their explicit unit (`cd -> 3`, `floppy -> 1`, Spectrum `disk -> 1`, all others
`-> 0`). All kit-host, remote-origin, remote-cache adoption, and set-ending
triggers are recreated on `core_entry_media` and `core_entry_media_set`.
