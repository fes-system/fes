package catalog

import (
	_ "embed"
)

const schemaVersion = 28

const schemaV8 = `
CREATE TABLE core_media_chunks (
  media_id TEXT NOT NULL REFERENCES core_media(media_id) ON DELETE CASCADE,
  chunk_index INTEGER NOT NULL,
  data BLOB NOT NULL,
  PRIMARY KEY(media_id, chunk_index)
);
PRAGMA user_version = 8;
`

// This historical asset is used only by the schema 7 migration. New entries
// always require an explicit media selection, including new Coleco entries.
//
//go:embed seeds/coleco-controllers.hex
var legacyColecoMediaHex string

const schemaV1 = `
CREATE TABLE libraries (
  id TEXT PRIMARY KEY,
  system TEXT NOT NULL,
  root TEXT NOT NULL UNIQUE,
  online INTEGER NOT NULL,
  generation INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE games (
  game_id TEXT PRIMARY KEY,
  library_id TEXT NOT NULL REFERENCES libraries(id),
  system TEXT NOT NULL,
  relative_path TEXT NOT NULL,
  title TEXT NOT NULL,
  source_kind TEXT NOT NULL,
  source_state TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  source_size INTEGER NOT NULL,
  modified_ns INTEGER NOT NULL,
  zip_member TEXT NOT NULL DEFAULT '',
  zip_size INTEGER NOT NULL DEFAULT 0,
  zip_crc32 INTEGER NOT NULL DEFAULT 0,
  zip_entry_count INTEGER NOT NULL DEFAULT 0,
  seen_generation INTEGER NOT NULL,
  content_sha256 TEXT,
  content_size INTEGER,
  content_extension TEXT,
  UNIQUE(library_id, relative_path)
);
PRAGMA user_version = 1;
`

const schemaV2 = `
ALTER TABLE games ADD COLUMN search_text TEXT NOT NULL DEFAULT '';
UPDATE games SET search_text = lower(title) || ' ' || lower(game_id) || ' ' || lower(system);
CREATE INDEX games_system_title_id ON games(system, lower(title), game_id);
CREATE VIRTUAL TABLE games_fts USING fts5(
  search_text,
  content='games',
  content_rowid='rowid',
  tokenize='unicode61'
);
INSERT INTO games_fts(rowid, search_text) SELECT rowid, search_text FROM games;
CREATE TRIGGER games_ai AFTER INSERT ON games BEGIN
  INSERT INTO games_fts(rowid, search_text) VALUES (new.rowid, new.search_text);
END;
CREATE TRIGGER games_ad AFTER DELETE ON games BEGIN
  INSERT INTO games_fts(games_fts, rowid, search_text) VALUES('delete', old.rowid, old.search_text);
END;
CREATE TRIGGER games_au AFTER UPDATE ON games BEGIN
  INSERT INTO games_fts(games_fts, rowid, search_text) VALUES('delete', old.rowid, old.search_text);
  INSERT INTO games_fts(rowid, search_text) VALUES (new.rowid, new.search_text);
END;
PRAGMA user_version = 2;
`

const schemaV3 = `
DROP INDEX IF EXISTS games_system_title_id;
CREATE INDEX games_system_title_id ON games(system, lower(title), game_id);
PRAGMA user_version = 3;
`

const schemaV4 = `
ALTER TABLE games ADD COLUMN canonical_title TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN region TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN revision TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN dump_flags TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN group_key TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN first_seen_ns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE games ADD COLUMN genre TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN year TEXT NOT NULL DEFAULT '';
ALTER TABLE games ADD COLUMN search_aliases TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS games_group_key ON games(group_key, game_id);
CREATE INDEX IF NOT EXISTS games_region ON games(region, group_key);
CREATE INDEX IF NOT EXISTS games_first_seen ON games(first_seen_ns DESC, game_id);
CREATE INDEX IF NOT EXISTS games_genre ON games(genre);
CREATE INDEX IF NOT EXISTS games_year ON games(year);
PRAGMA user_version = 4;
`

const schemaV5 = `
CREATE TABLE core_entries (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL UNIQUE,
  package_id TEXT NOT NULL
);
PRAGMA user_version = 5;
`

const schemaV6 = `
DROP TRIGGER IF EXISTS games_au;
CREATE TRIGGER games_au AFTER UPDATE ON games
WHEN new.search_text IS NOT old.search_text
BEGIN
  INSERT INTO games_fts(games_fts, rowid, search_text) VALUES('delete', old.rowid, old.search_text);
  INSERT INTO games_fts(rowid, search_text) VALUES (new.rowid, new.search_text);
END;
PRAGMA user_version = 6;
`

const schemaV7 = `
CREATE TABLE core_media (
  media_id TEXT PRIMARY KEY,
  size INTEGER NOT NULL,
  data BLOB NOT NULL
);
CREATE TABLE core_entries_v7 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  CHECK ((media_role = '' AND media_id = '') OR (media_role = 'blob' AND length(media_id) = 64))
);
INSERT INTO core_entries_v7(game_id, core_id, package_id)
  SELECT game_id, core_id, package_id FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v7 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
PRAGMA user_version = 7;
`

const schemaV9 = `
ALTER TABLE core_entries ADD COLUMN firmware_required INTEGER NOT NULL DEFAULT 0;
CREATE TABLE core_firmware (
  slot TEXT PRIMARY KEY,
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  CHECK (slot = 'firmware')
);
PRAGMA user_version = 9;
`

const schemaV10 = `
CREATE TABLE core_expansions (
  expansion_id TEXT PRIMARY KEY,
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  shell_package_id TEXT NOT NULL
);
CREATE TABLE core_entry_expansions (
  game_id TEXT PRIMARY KEY REFERENCES core_entries(game_id) ON DELETE CASCADE,
  expansion_id TEXT NOT NULL REFERENCES core_expansions(expansion_id)
);
PRAGMA user_version = 10;
`

const schemaV11 = `
CREATE TABLE core_entry_roms (
  game_id TEXT PRIMARY KEY REFERENCES core_entries(game_id) ON DELETE CASCADE,
  package_id TEXT NOT NULL,
  rom_id TEXT NOT NULL,
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  source_size INTEGER NOT NULL CHECK(source_size > 0)
);
PRAGMA user_version = 11;
`

// Schema 12 records each imported card's physical slot (0 for single-socket
// expansions) and a title's per-slot selections for multi-socket shells.
// Existing expansions and single-expansion selections are unchanged.
const schemaV12 = `
ALTER TABLE core_expansions ADD COLUMN slot_index INTEGER NOT NULL DEFAULT 0 CHECK (slot_index BETWEEN 0 AND 7);
CREATE TABLE core_entry_slot_expansions (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  slot INTEGER NOT NULL CHECK (slot BETWEEN 1 AND 7),
  expansion_id TEXT NOT NULL REFERENCES core_expansions(expansion_id),
  PRIMARY KEY(game_id, slot)
);
PRAGMA user_version = 12;
`

// Schema 13 admits the removable-disk media role beside blob. SQLite cannot
// alter a CHECK constraint, so the table is rebuilt with foreign keys
// disabled for the migration connection; child selections keep referencing
// core_entries by name and are verified with foreign_key_check.
const schemaV13 = `
CREATE TABLE core_entries_v13 (
  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
  core_id TEXT NOT NULL,
  package_id TEXT NOT NULL,
  media_role TEXT NOT NULL DEFAULT '',
  media_id TEXT NOT NULL DEFAULT '',
  firmware_required INTEGER NOT NULL DEFAULT 0,
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk') AND length(media_id) = 64))
);
INSERT INTO core_entries_v13(game_id, core_id, package_id, media_role, media_id, firmware_required)
  SELECT game_id, core_id, package_id, media_role, media_id, firmware_required FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v13 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
PRAGMA user_version = 13;
`

// Presentation belongs to the household catalogue, not the immutable expansion
// identity or its compatibility contract.
const schemaV14 = `
ALTER TABLE core_expansions ADD COLUMN label TEXT NOT NULL DEFAULT '';
ALTER TABLE core_expansions ADD COLUMN description TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 14;
`
