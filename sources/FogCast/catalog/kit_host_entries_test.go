package catalog

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestKitHostEntryMigrationAndAtomicCreation(t *testing.T) {
	ctx := context.Background()
	store, path := mediaTestStore(t)
	pkg, identity := strings.Repeat("a", 64), strings.Repeat("b", 64)
	prior, err := store.CreateCoreEntry(ctx, "User machine", "fes.sms", pkg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, dropRemoteCacheSchemaForTest+`DROP TRIGGER remote_core_entry_selected; DROP TABLE remote_core_entries; DROP TRIGGER kit_host_entry_edit; DROP TRIGGER kit_host_rom_insert; DROP TRIGGER kit_host_rom_update; DROP TRIGGER kit_host_rom_delete; DROP TRIGGER kit_host_expansion_insert; DROP TRIGGER kit_host_expansion_update; DROP TRIGGER kit_host_expansion_delete; DROP TRIGGER kit_host_slot_insert; DROP TRIGGER kit_host_slot_update; DROP TRIGGER kit_host_slot_delete; DROP TABLE kit_host_entries; CREATE TABLE core_firmware (slot TEXT PRIMARY KEY, media_id TEXT NOT NULL REFERENCES core_media(media_id), CHECK (slot = 'firmware')); PRAGMA user_version = 20`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if got, err := store.CoreEntry(ctx, prior.GameID); err != nil || !reflect.DeepEqual(got, prior) {
		t.Fatalf("prior=%+v err=%v", got, err)
	}
	bad := KitHostEntryIdentity{Identity: identity, ROMID: "cart", ROMMediaID: strings.Repeat("c", 64), ROMSourceSize: 1024}
	if _, err := store.CreateKitHostEntry(ctx, "Generated", "fes.sms", pkg, nil, bad); err == nil {
		t.Fatal("accepted missing ROM")
	}
	if _, found, err := store.KitHostEntry(ctx, identity); err != nil || found {
		t.Fatalf("failed create mapped: found=%v err=%v", found, err)
	}
	entries, err := store.CoreEntries(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed create left entry: %+v %v", entries, err)
	}
	entry, err := store.CreateKitHostEntry(ctx, "Generated", "fes.sms", pkg, nil, KitHostEntryIdentity{Identity: identity})
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := store.KitHostEntry(ctx, identity); err != nil || !found || !reflect.DeepEqual(got, entry) {
		t.Fatalf("mapping=%+v %v %v", got, found, err)
	}
	if _, err := store.db.ExecContext(ctx, `DELETE FROM games WHERE game_id = ?`, entry.GameID); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.KitHostEntry(ctx, identity); err != nil || found {
		t.Fatalf("deleted mapping found=%v err=%v", found, err)
	}
}

func TestKitHostExpansionEditsDetachMapping(t *testing.T) {
	ctx := context.Background()
	for _, table := range []string{"core_entry_expansions", "core_entry_slot_expansions"} {
		t.Run(table, func(t *testing.T) {
			s, _ := mediaTestStore(t)
			pkg, id, expansion := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
			media, _, err := s.ImportCoreMedia(ctx, []byte("card"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO core_expansions(expansion_id,media_id,shell_package_id) VALUES(?,?,?)`, expansion, media.MediaID, pkg); err != nil {
				t.Fatal(err)
			}
			entry, err := s.CreateKitHostEntry(ctx, "Machine", "fes.sms", pkg, nil, KitHostEntryIdentity{Identity: id})
			if err != nil {
				t.Fatal(err)
			}
			var insert, update, remove string
			if table == "core_entry_expansions" {
				insert = `INSERT INTO core_entry_expansions(game_id,expansion_id) VALUES (?,?)`
				update = `UPDATE core_entry_expansions SET expansion_id=expansion_id WHERE game_id=?`
				remove = `DELETE FROM core_entry_expansions WHERE game_id=?`
			} else {
				insert = `INSERT INTO core_entry_slot_expansions(game_id,slot,expansion_id) VALUES (?,1,?)`
				update = `UPDATE core_entry_slot_expansions SET expansion_id=expansion_id WHERE game_id=?`
				remove = `DELETE FROM core_entry_slot_expansions WHERE game_id=?`
			}
			for i, statement := range []string{insert, update, remove} {
				if i > 0 {
					if _, err := s.db.ExecContext(ctx, `INSERT INTO kit_host_entries(identity,game_id) VALUES (?,?)`, id, entry.GameID); err != nil {
						t.Fatal(err)
					}
				}
				args := []any{entry.GameID}
				if i == 0 {
					args = append(args, expansion)
				}
				if _, err := s.db.ExecContext(ctx, statement, args...); err != nil {
					t.Fatal(err)
				}
				if _, found, err := s.KitHostEntry(ctx, id); err != nil || found {
					t.Fatalf("edit %d: mapped=%v err=%v", i, found, err)
				}
				visible, err := s.CoreEntries(ctx)
				if err != nil || len(visible) != 1 || visible[0].GameID != entry.GameID {
					t.Fatalf("edit %d visible=%+v err=%v", i, visible, err)
				}
			}
		})
	}
}

// A computer that was turned on has a hidden generated entry. The player can
// still add a title of that name, with or without media, and remove it again.
func TestGeneratedEntryLeavesItsTitleToThePlayer(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	generated, err := s.CreateKitHostEntry(ctx, "ZX Spectrum", "fes.zxspectrum", pkg, nil, KitHostEntryIdentity{Identity: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := s.ImportCoreMedia(ctx, []byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	var first CoreEntry
	for _, slots := range [][]SlotMedia{{{Unit: 0, Role: "blob", MediaID: media.MediaID}}, nil} {
		entry, err := s.CreateCoreMediaEntry(ctx, "ZX Spectrum", "fes.zxspectrum", pkg, slots)
		if err != nil {
			t.Fatal(err)
		}
		if entry.GameID == generated.GameID || (first.GameID != "" && entry.GameID != first.GameID) {
			t.Fatalf("entry %+v, generated %+v, first %+v", entry, generated, first)
		}
		first = entry
		listed, err := s.CoreEntries(ctx)
		if err != nil || len(listed) != 1 || listed[0].GameID != entry.GameID {
			t.Fatalf("listed %+v err=%v", listed, err)
		}
		if _, err := s.CreateCoreEntry(ctx, "ZX Spectrum", "fes.zxspectrum", pkg); !errors.Is(err, ErrCoreEntryConflict) {
			t.Fatalf("second title of the same name: %v", err)
		}
		if _, err := s.CreateKitHostEntry(ctx, "ZX Spectrum", "fes.zxspectrum", pkg, nil, KitHostEntryIdentity{Identity: strings.Repeat("c", 64)}); !errors.Is(err, ErrCoreEntryConflict) {
			t.Fatalf("generated entry took the player's title: %v", err)
		}
		if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
			t.Fatal(err)
		}
	}
	moved, ok, err := s.KitHostEntry(ctx, strings.Repeat("b", 64))
	if err != nil || !ok || moved.GameID != generated.GameID || moved.Title != "ZX Spectrum (2)" {
		t.Fatalf("generated entry %+v %v %v", moved, ok, err)
	}
	// Edited, the generated entry is the player's too. With both removed, the
	// name can still be used again.
	if err := s.DetachKitHostEntry(ctx, moved.GameID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, moved.GameID); err != nil {
		t.Fatal(err)
	}
	if again, err := s.CreateCoreEntry(ctx, "ZX Spectrum", "fes.zxspectrum", pkg); err != nil || again.GameID != first.GameID {
		t.Fatalf("again %+v err=%v", again, err)
	}
}
