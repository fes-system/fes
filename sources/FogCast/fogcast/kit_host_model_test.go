package fogcast

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

// Each model of a family core starts from an entry of its own, whether alone
// or with a game, and a file that needs a model gets it whatever was chosen.
func TestKitHostEntryStartsTheChosenModel(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.spectrum128", protocol.SpectrumFirmwareROMID, 32<<10)
	// ROMs for the 48K, 128K and +3, and none for the Pentagon.
	f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.spectrum", protocol.SpectrumFirmwareROMID, spectrumImage([4]byte{1, 2, 3, 0xff})), "")
	f.kitHost = true
	f.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.spectrum", PackageID: f.family.PackageID}}, nil
	}
	root := catalog.Root{ID: "spectrum", System: protocol.System("spectrum"), Path: t.TempDir()}
	for name, data := range map[string][]byte{"Rally.tap": tap(), "Snap.sna": sna128()} {
		if err := os.WriteFile(filepath.Join(root.Path, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store := f.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	f.rootsByID = map[string]catalog.Root{root.ID: root}
	f.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	games := map[string]string{}
	all, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range all {
		games[g.RelativePath] = g.ID
	}

	k128 := protocol.KitHostModel{Value: spectrum128Model, Name: "128K/+2"}
	entries := map[string]bool{}
	for _, tc := range []struct {
		name, game string
		model      protocol.KitHostModel
		want       uint16
		suffix     bool
		typed      string
	}{
		{"48K alone", "", protocol.KitHostModel{}, 0, false, ""},
		{"128K alone", "", k128, spectrum128Model, true, ""},
		{"tape on the 48K", "Rally.tap", protocol.KitHostModel{}, 0, false, "J ctrl+P ctrl+P ENTER"},
		{"tape on the 128K", "Rally.tap", k128, spectrum128Model, true, "ENTER"},
		{"128K snapshot with the 48K chosen", "Snap.sna", protocol.KitHostModel{}, spectrum128Model, false, ""},
	} {
		start := func() catalog.CoreEntry {
			t.Helper()
			var entry catalog.CoreEntry
			var err error
			if tc.game == "" {
				entry, err = f.KitHostMachine(ctx, f.family.PackageID, root.System, tc.model)
			} else {
				entry, err = f.KitHostEntryFrom(ctx, []string{f.family.PackageID}, games[tc.game], false, tc.model)
			}
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			return entry
		}
		entry := start()
		if got := f.client.settings[entry.GameID].Model; got != tc.want {
			t.Fatalf("%s: model %d, want %d", tc.name, got, tc.want)
		}
		load, err := f.LoadKeys(ctx, entry.GameID)
		if err != nil {
			t.Fatal(err)
		}
		if got := keyNames(t, load.Keys); got != tc.typed {
			t.Fatalf("%s: typed %q, want %q", tc.name, got, tc.typed)
		}
		if strings.HasSuffix(entry.Title, " (128K/+2)") != tc.suffix || entries[entry.GameID] {
			t.Fatalf("%s: entry %+v", tc.name, entry)
		}
		entries[entry.GameID] = true
		// The launch leaves the entry as it is, and the next start finds it.
		if err := f.pickModelForMedia(ctx, entry); err != nil {
			t.Fatal(err)
		}
		if again := start(); again.GameID != entry.GameID {
			t.Fatalf("%s: started %q, then %q", tc.name, entry.Title, again.Title)
		}
	}

	_, err = f.KitHostMachine(ctx, f.family.PackageID, root.System, protocol.KitHostModel{Value: pentagonModel, Name: "Pentagon 128"})
	if err == nil || !strings.Contains(err.Error(), "needs a ROM") {
		t.Fatalf("a model with no ROM: %v", err)
	}
}
