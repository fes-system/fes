package catalog

// Schema 15 admits the cassette role beside blob and disk. SQLite cannot
// alter a CHECK constraint, so the table is rebuilt the same way as version 13.
const schemaV15 = `
CREATE TABLE core_entries_v15 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  firmware_required INTEGER NOT NULL DEFAULT 0,
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette') AND length(media_id) = 64))
);
INSERT INTO core_entries_v15(game_id, core_id, package_id, media_role, media_id, firmware_required)
  SELECT game_id, core_id, package_id, media_role, media_id, firmware_required FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v15 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
PRAGMA user_version = 15;
`

// Schema 16 stores a presentation badge; it never grants hardware admission.
const schemaV16 = `
ALTER TABLE core_expansions ADD COLUMN in_progress INTEGER NOT NULL DEFAULT 0 CHECK (in_progress IN (0,1));
PRAGMA user_version = 16;
`

// Video profiles are household mappings to exact immutable shell/part pairs.
// They are separate from CPU expansion inventory and never imply resource fit.
const schemaV17 = `
CREATE TABLE core_video_parts (
  part_id TEXT PRIMARY KEY,
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  shell_package_id TEXT NOT NULL,
  profile TEXT NOT NULL CHECK (profile IN ('direct', 'scanlines')),
  UNIQUE(shell_package_id, profile)
);
PRAGMA user_version = 17;
`

// A SAVE "NAME" image is ordinary core media plus the machine it belongs to.
// The bytes stay content-addressed; this row is what the cassette picker lists.
const schemaV18 = `
CREATE TABLE zx81_saves (
  game_id TEXT NOT NULL REFERENCES games(game_id) ON DELETE CASCADE,
  media_id TEXT NOT NULL REFERENCES core_media(media_id) ON DELETE CASCADE,
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (game_id, media_id)
);
PRAGMA user_version = 18;
`

// Schema 19 admits the hard-disk role and its CHS geometry override, with the
// table rebuilt as in version 13. Zero geometry means the host infers it from
// the image's master boot record at launch.
const schemaV19 = `
CREATE TABLE core_entries_v19 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  firmware_required INTEGER NOT NULL DEFAULT 0,
  disk_cylinders INTEGER NOT NULL DEFAULT 0,
  disk_heads INTEGER NOT NULL DEFAULT 0,
  disk_sectors INTEGER NOT NULL DEFAULT 0,
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk') AND length(media_id) = 64)),
  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
    (media_role = 'hard-disk' AND disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
);
INSERT INTO core_entries_v19(game_id, core_id, package_id, media_role, media_id, firmware_required)
  SELECT game_id, core_id, package_id, media_role, media_id, firmware_required FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v19 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
PRAGMA user_version = 19;
`

// Schema 20 keeps the admitted basename of the selected media, so a host
// view can name an imported cassette. Empty means no name was recorded.
const schemaV20 = `
ALTER TABLE core_entries ADD COLUMN media_name TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 20;
`

// Schema 21 records only entries generated for kit-host launches.
const schemaV21 = `
CREATE TABLE kit_host_entries (
  identity TEXT PRIMARY KEY,
  game_id TEXT NOT NULL UNIQUE REFERENCES core_entries(game_id) ON DELETE CASCADE,
  source_game_id TEXT NOT NULL DEFAULT ''
);
-- An edited helper becomes an ordinary user entry immediately.
CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_rom_insert AFTER INSERT ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_rom_update AFTER UPDATE ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_rom_delete AFTER DELETE ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER kit_host_expansion_insert AFTER INSERT ON core_entry_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_expansion_update AFTER UPDATE ON core_entry_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_expansion_delete AFTER DELETE ON core_entry_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER kit_host_slot_insert AFTER INSERT ON core_entry_slot_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_slot_update AFTER UPDATE ON core_entry_slot_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_slot_delete AFTER DELETE ON core_entry_slot_expansions BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
PRAGMA user_version = 21;
`

// Schema 22 retains the remote origin without hiding the ordinary title.
// A package or media selection consumes the pending automatic binding even
// when the selected values happen to be unchanged.
const schemaV22 = `
CREATE TABLE remote_core_entries (
  game_id TEXT PRIMARY KEY REFERENCES core_entries(game_id) ON DELETE CASCADE,
  source_id TEXT NOT NULL,
  source_game_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_id TEXT NOT NULL,
  media_name TEXT NOT NULL DEFAULT '',
  pending INTEGER NOT NULL DEFAULT 1 CHECK (pending IN (0, 1)),
  UNIQUE (source_id, source_game_id)
);
CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id, media_role, media_id ON core_entries BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
PRAGMA user_version = 22;
`

// Schema 23 lets one title bind each named ROM independently. The kit-host
// edit triggers are recreated after copying so migration does not detach
// generated entries, while subsequent edits still do.
const schemaV23 = `
DROP TRIGGER kit_host_rom_insert;
DROP TRIGGER kit_host_rom_update;
DROP TRIGGER kit_host_rom_delete;
CREATE TABLE core_entry_roms_v23 (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  package_id TEXT NOT NULL,
  rom_id TEXT NOT NULL,
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  source_size INTEGER NOT NULL CHECK(source_size > 0),
  PRIMARY KEY(game_id, rom_id)
);
INSERT INTO core_entry_roms_v23(game_id,package_id,rom_id,media_id,source_size)
  SELECT game_id,package_id,rom_id,media_id,source_size FROM core_entry_roms;
DROP TABLE core_entry_roms;
ALTER TABLE core_entry_roms_v23 RENAME TO core_entry_roms;
DROP TABLE core_firmware;
CREATE TRIGGER kit_host_rom_insert AFTER INSERT ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_rom_update AFTER UPDATE ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_rom_delete AFTER DELETE ON core_entry_roms BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
PRAGMA user_version = 23;
`

// Only newly created remote imports can be proved remote-only. An attempted
// ordinary reimport or local adoption makes an existing object ineligible for
// remote cleanup, including an older still-running client's no-op reimport.
const schemaV24 = `
CREATE TABLE remote_cached_media (
  media_id TEXT PRIMARY KEY REFERENCES core_media(media_id) ON DELETE CASCADE
);
CREATE TRIGGER core_media_import_protect BEFORE INSERT ON core_media BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_entry_roms_cache_adopt_insert AFTER INSERT ON core_entry_roms BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_entry_roms_cache_adopt_update AFTER UPDATE OF media_id ON core_entry_roms BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_expansions_cache_adopt_insert AFTER INSERT ON core_expansions BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_expansions_cache_adopt_update AFTER UPDATE OF media_id ON core_expansions BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_video_parts_cache_adopt_insert AFTER INSERT ON core_video_parts BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_video_parts_cache_adopt_update AFTER UPDATE OF media_id ON core_video_parts BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER zx81_saves_cache_adopt_insert AFTER INSERT ON zx81_saves BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER zx81_saves_cache_adopt_update AFTER UPDATE OF media_id ON zx81_saves BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
PRAGMA user_version = 24;
`

// Schema 25 marks the library disks a person made on the kit: a new blank
// disk, or a copy. They belong on a family's disk shelf whether or not they
// have been written to. Removing the entry removes the mark.
const schemaV25 = `
CREATE TABLE shelf_disks (
  game_id TEXT PRIMARY KEY REFERENCES core_entries(game_id) ON DELETE CASCADE
);
CREATE TRIGGER shelf_disks_entry_removed AFTER DELETE ON core_entries BEGIN
  DELETE FROM shelf_disks WHERE game_id = OLD.game_id;
END;
PRAGMA user_version = 25;
`

// Schema 26 lets a title hold a disk set. Disk 1 stays the entry's own
// media_id; this table holds disks 2 to N, in order, in the same role and
// drive, each disk once, each with the basename it was imported under (a live
// disk change picks its path from the name). Any change to disk 1 ends the
// set. A set member is a
// library reference like disk 1: it protects its media from remote-cache
// cleanup and detaches a generated kit-host entry when edited.
const schemaV26 = `
CREATE TABLE core_entry_media_set (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (position BETWEEN 2 AND 16),
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  media_name TEXT NOT NULL CHECK (media_name <> ''),
  PRIMARY KEY (game_id, position),
  UNIQUE (game_id, media_id)
);
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entries
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER core_entry_media_set_cache_adopt AFTER INSERT ON core_entry_media_set BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER kit_host_media_set_insert AFTER INSERT ON core_entry_media_set BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_set_delete AFTER DELETE ON core_entry_media_set BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
PRAGMA user_version = 26;
`

// Schema 27 admits the floppy role, a pc386 raw floppy image and its disk
// set, with the table rebuilt as in version 19. Dropping the table drops the
// triggers on it, so they are created again as versions 21, 22, 24, 25 and
// 26 left them.
const schemaV27 = `
CREATE TABLE core_entries_v27 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  firmware_required INTEGER NOT NULL DEFAULT 0,
  disk_cylinders INTEGER NOT NULL DEFAULT 0,
  disk_heads INTEGER NOT NULL DEFAULT 0,
  disk_sectors INTEGER NOT NULL DEFAULT 0,
  media_name TEXT NOT NULL DEFAULT '',
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy') AND length(media_id) = 64)),
  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
    (media_role = 'hard-disk' AND disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
);
INSERT INTO core_entries_v27(game_id, core_id, package_id, media_role, media_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, media_name)
  SELECT game_id, core_id, package_id, media_role, media_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, media_name FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v27 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id, media_role, media_id ON core_entries BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER shelf_disks_entry_removed AFTER DELETE ON core_entries BEGIN
  DELETE FROM shelf_disks WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entries
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id;
END;
PRAGMA user_version = 27;
`

// Schema 28 adds optional BIOS CMOS 39h translation mode (0=none, 1=lba,
// 2=large, 3=rechs) to core_entries for DE25 paged ATA hard disks up to 2 GiB.
const schemaV28 = `
ALTER TABLE core_entries ADD COLUMN disk_translation INTEGER NOT NULL DEFAULT 0 CHECK (disk_translation BETWEEN 0 AND 3);
PRAGMA user_version = 28;
`

// Schema 29 records when each object was last imported. An import returns a
// digest that a later request binds to a title; unused-media cleanup leaves
// recent imports alone so it cannot remove bytes between those two steps.
// Objects imported before this version have no row and count as old.
const schemaV29 = `
CREATE TABLE IF NOT EXISTS core_media_imports (
  media_id TEXT PRIMARY KEY REFERENCES core_media(media_id) ON DELETE CASCADE,
  imported_ns INTEGER NOT NULL
);
PRAGMA user_version = 29;
`

// Schema 30 adds game_key: one game across systems (see GameKey).
// migrateGameKeys adds the column when it is missing, then fills it from
// each row's canonical title.
const schemaV30 = `
CREATE INDEX IF NOT EXISTS games_game_key ON games(game_key, game_id);
PRAGMA user_version = 30;
`

// Schema 31 admits the cd role (ATAPI CD-ROM images up to 900 MiB), rebuilding
// core_entries while keeping disk_translation and every trigger on core_entries.
const schemaV31 = `
CREATE TABLE core_entries_v31 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  firmware_required INTEGER NOT NULL DEFAULT 0,
  disk_cylinders INTEGER NOT NULL DEFAULT 0,
  disk_heads INTEGER NOT NULL DEFAULT 0,
  disk_sectors INTEGER NOT NULL DEFAULT 0,
  media_name TEXT NOT NULL DEFAULT '',
  disk_translation INTEGER NOT NULL DEFAULT 0 CHECK (disk_translation BETWEEN 0 AND 3),
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy', 'cd') AND length(media_id) = 64)),
  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
    (media_role = 'hard-disk' AND disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
);
INSERT INTO core_entries_v31(game_id, core_id, package_id, media_role, media_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, media_name, disk_translation)
  SELECT game_id, core_id, package_id, media_role, media_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, media_name, disk_translation FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v31 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id, media_role, media_id ON core_entries BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER shelf_disks_entry_removed AFTER DELETE ON core_entries BEGIN
  DELETE FROM shelf_disks WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entries
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id;
END;
PRAGMA user_version = 31;
`

// Schema 32 moves per-entry media selections into core_entry_media keyed by
// (game_id, unit) and scopes core_entry_media_set to (game_id, unit), dropping
// the legacy single-slot media_role, media_id and media_name columns from
// core_entries. Existing rows are migrated once to their explicit unit:
// cd -> 3, floppy -> 1, Spectrum disk -> 1, all others -> 0.
const schemaV32 = `
DROP TRIGGER IF EXISTS core_entry_media_set_ends;
DROP TRIGGER IF EXISTS kit_host_entry_edit;
DROP TRIGGER IF EXISTS remote_core_entry_selected;
DROP TRIGGER IF EXISTS local_entry_cache_adopt_insert;
DROP TRIGGER IF EXISTS local_entry_cache_adopt_update;
DROP TRIGGER IF EXISTS shelf_disks_entry_removed;
CREATE TABLE core_entry_media (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  unit INTEGER NOT NULL CHECK (unit BETWEEN 0 AND 7),
  media_role TEXT NOT NULL CHECK (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy', 'cd')),
  media_id TEXT NOT NULL CHECK (length(media_id) = 64) REFERENCES core_media(media_id),
  media_name TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (game_id, unit)
);
CREATE INDEX core_entry_media_media_id ON core_entry_media(media_id);
INSERT INTO core_entry_media(game_id, unit, media_role, media_id, media_name)
SELECT game_id,
  CASE
    WHEN media_role = 'cd' THEN 3
    WHEN media_role = 'floppy' THEN 1
    WHEN media_role = 'disk' AND core_id LIKE 'fes.spectrum%' THEN 1
    ELSE 0
  END,
  media_role, media_id, media_name
FROM core_entries
WHERE media_id <> '';
CREATE TABLE core_entry_media_set_v32 (
  game_id TEXT NOT NULL,
  unit INTEGER NOT NULL CHECK (unit BETWEEN 0 AND 7),
  position INTEGER NOT NULL CHECK (position BETWEEN 2 AND 16),
  media_id TEXT NOT NULL CHECK (length(media_id) = 64) REFERENCES core_media(media_id),
  media_name TEXT NOT NULL CHECK (media_name <> ''),
  PRIMARY KEY (game_id, unit, position),
  UNIQUE (game_id, unit, media_id),
  FOREIGN KEY (game_id, unit) REFERENCES core_entry_media(game_id, unit) ON DELETE CASCADE
);
INSERT INTO core_entry_media_set_v32(game_id, unit, position, media_id, media_name)
  SELECT s.game_id, em.unit, s.position, s.media_id, s.media_name
  FROM core_entry_media_set s
  JOIN core_entry_media em ON em.game_id = s.game_id;
DROP TABLE core_entry_media_set;
ALTER TABLE core_entry_media_set_v32 RENAME TO core_entry_media_set;
CREATE TABLE core_entries_v32 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  firmware_required INTEGER NOT NULL DEFAULT 0,
  disk_cylinders INTEGER NOT NULL DEFAULT 0,
  disk_heads INTEGER NOT NULL DEFAULT 0,
  disk_sectors INTEGER NOT NULL DEFAULT 0,
  disk_translation INTEGER NOT NULL DEFAULT 0 CHECK (disk_translation BETWEEN 0 AND 3),
  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
    (disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
);
INSERT INTO core_entries_v32(game_id, core_id, package_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, disk_translation)
  SELECT game_id, core_id, package_id, firmware_required,
    disk_cylinders, disk_heads, disk_sectors, disk_translation FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v32 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id ON core_entries BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER shelf_disks_entry_removed AFTER DELETE ON core_entries BEGIN
  DELETE FROM shelf_disks WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER kit_host_media_insert AFTER INSERT ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_update AFTER UPDATE ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_delete AFTER DELETE ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER remote_core_entry_media_insert AFTER INSERT ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_media_update AFTER UPDATE ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_media_delete AFTER DELETE ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entry_media BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entry_media BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entry_media
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id AND unit = NEW.unit;
END;
CREATE TRIGGER core_entry_media_set_removed AFTER DELETE ON core_entry_media BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = OLD.game_id AND unit = OLD.unit;
END;
CREATE TRIGGER core_entry_media_set_cache_adopt AFTER INSERT ON core_entry_media_set BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER kit_host_media_set_insert AFTER INSERT ON core_entry_media_set BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_set_delete AFTER DELETE ON core_entry_media_set BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
PRAGMA user_version = 32;
`

// Schema 33 widens core_entry_media.media_role to admit format-6 cartridge and
// romset roles alongside the existing media roles (#724, ADR 0016).
const schemaV33 = `
CREATE TABLE core_entry_media_v33 (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  unit INTEGER NOT NULL CHECK (unit BETWEEN 0 AND 7),
  media_role TEXT NOT NULL CHECK (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy', 'cd', 'cartridge', 'romset')),
  media_id TEXT NOT NULL CHECK (length(media_id) = 64) REFERENCES core_media(media_id),
  media_name TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (game_id, unit)
);
INSERT INTO core_entry_media_v33(game_id, unit, media_role, media_id, media_name)
  SELECT game_id, unit, media_role, media_id, media_name FROM core_entry_media;
DROP TABLE core_entry_media;
ALTER TABLE core_entry_media_v33 RENAME TO core_entry_media;
CREATE INDEX core_entry_media_media_id ON core_entry_media(media_id);
CREATE TRIGGER kit_host_media_insert AFTER INSERT ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_update AFTER UPDATE ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER kit_host_media_delete AFTER DELETE ON core_entry_media BEGIN
  DELETE FROM kit_host_entries WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER remote_core_entry_media_insert AFTER INSERT ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_media_update AFTER UPDATE ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_media_delete AFTER DELETE ON core_entry_media BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entry_media BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entry_media BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entry_media
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id AND unit = NEW.unit;
END;
CREATE TRIGGER core_entry_media_set_removed AFTER DELETE ON core_entry_media BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = OLD.game_id AND unit = OLD.unit;
END;
PRAGMA user_version = 33;
`

// local_copies are the games on network shares with a copy on the card
// (local_copies.go), and what each copy was made from: the game's own file,
// and in files a digest of every file it needs.
const schemaV34 = `
CREATE TABLE IF NOT EXISTS local_copies (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  source_size INTEGER NOT NULL,
  modified_ns INTEGER NOT NULL,
  files TEXT NOT NULL,
  bytes INTEGER NOT NULL
);
PRAGMA user_version = 34;
`

// Schema 35 remembers the scanned disc of an entry that has no media of its
// own: the disc stays in its games folder. Unlike kit_host_entries, the row
// outlives an edit of the entry.
const schemaV35 = `
CREATE TABLE IF NOT EXISTS core_entry_folder_discs (
  game_id TEXT PRIMARY KEY REFERENCES core_entries(game_id) ON DELETE CASCADE,
  source_game_id TEXT NOT NULL
);
PRAGMA user_version = 35;
`
