package fogcast

import (
	"bytes"
	"context"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

func TestListsLeaveOutTheGamesThatDontWorkOnACore(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost, s.uploadTimeout, s.storageDir = true, time.Minute, t.TempDir()
	users, err := libraryuser.Open(filepath.Join(t.TempDir(), "user.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { users.Close() })
	s.users = users
	root := catalog.Root{ID: "amiga", System: "amiga", Path: t.TempDir()}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root.Path, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	disk := func(fill byte) []byte { return bytes.Repeat([]byte{fill}, 901120) }
	write("Package.zip", zipOf(t, map[string][]byte{"Package/Package.Slave": []byte("WHDLOADS\x00")}))
	archive, err := os.ReadFile("../whdload/testdata/lh5.lha")
	if err != nil {
		t.Fatal(err)
	}
	write("Archive.lha", archive)
	write("Loose.adf", disk(1))
	write("Loose (other copy).adf", disk(1))
	write("Zipped.zip", zipOf(t, map[string][]byte{"renamed.adf": disk(2)}))
	write("Zipped (other copy).zip", zipOf(t, map[string][]byte{"Zipped.adf": disk(3)}))
	write("Fine.adf", disk(4))

	saved := knownFailures
	knownFailures = []knownFailure{
		{GameCopy: catalog.GameCopy{Name: "Loose.adf", Size: 901120, CRC32: crc32.ChecksumIEEE(disk(1))}, coreIDs: []string{"fes.amiga"}, why: "It needs an A1200."},
		{GameCopy: catalog.GameCopy{Name: "Zipped.adf", Size: 901120, CRC32: crc32.ChecksumIEEE(disk(2))}, coreIDs: []string{"fes.amiga"}, why: "It needs PAL."},
	}
	t.Cleanup(func() { knownFailures = saved })

	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID, s.roots = map[string]catalog.Root{root.ID: root}, []catalog.Root{root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, game := range games {
		ids[game.RelativePath] = game.ID
	}
	window := func(core string, show bool) ([]string, catalog.WindowPage) {
		t.Helper()
		page, err := s.QueryWindow(ctx, catalog.WindowQuery{
			Query:    catalog.Query{Platforms: []protocol.System{"amiga"}, Limit: 50},
			HiddenOn: core, ShowHidden: show,
		})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, game := range page.Games {
			names = append(names, game.RelativePath)
		}
		slices.Sort(names)
		if page.Total != len(names) {
			t.Errorf("total = %d for %v", page.Total, names)
		}
		return names, page
	}
	all := []string{"Archive.lha", "Fine.adf", "Loose (other copy).adf", "Loose.adf", "Package.zip", "Zipped (other copy).zip", "Zipped.zip"}
	works := []string{"Fine.adf", "Loose (other copy).adf", "Zipped (other copy).zip"}
	if names, page := window("fes.amiga", false); !slices.Equal(names, works) || page.Hidden != 4 {
		t.Errorf("A500 lists %v and hides %d", names, page.Hidden)
	}
	names, page := window("fes.amiga", true)
	if !slices.Equal(names, all) || page.Hidden != 4 || len(page.HiddenWhy) != 4 ||
		page.HiddenWhy[ids["Loose.adf"]] != "It needs an A1200." || page.HiddenWhy[ids["Archive.lha"]] == "" {
		t.Errorf("A500 shows %v, hides %d: %v", names, page.Hidden, page.HiddenWhy)
	}
	if names, page := window("fes.amiga-1200", false); !slices.Equal(names, all) || page.Hidden != 0 {
		t.Errorf("A1200 lists %v and hides %d", names, page.Hidden)
	}
	if names, _ := window("", false); !slices.Equal(names, all) {
		t.Errorf("the library lists %v", names)
	}

	// The player's word wins, on that core alone.
	for name, hidden := range map[string]bool{"Fine.adf": true, "Zipped.zip": false} {
		if err := s.SetHidden(ctx, ids[name], "fes.amiga", hidden); err != nil {
			t.Fatal(err)
		}
	}
	works = []string{"Loose (other copy).adf", "Zipped (other copy).zip", "Zipped.zip"}
	if names, page := window("fes.amiga", false); !slices.Equal(names, works) || page.Hidden != 4 {
		t.Errorf("after the player's choices the A500 lists %v and hides %d", names, page.Hidden)
	}
	if names, _ := window("fes.amiga-1200", false); !slices.Equal(names, all) {
		t.Errorf("after the player's choices the A1200 lists %v", names)
	}

	// Play takes a core the game works on, and one where it is known to fail
	// only when there is no other.
	old, a1200 := importAmigaHardDiskPackage(t, s, "fes.amiga"), importAmigaHardDiskPackage(t, s, "fes.amiga-1200")
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.amiga", PackageID: old}, {CoreID: "fes.amiga-1200", PackageID: a1200}}, nil
	}
	for _, c := range []struct {
		name    string
		offered []string
		anyCopy bool
		want    string
	}{
		{"Loose.adf", []string{old, a1200}, false, a1200},
		{"Fine.adf", []string{old, a1200}, true, a1200},
		{"Zipped.zip", []string{old, a1200}, false, old},
		{"Loose.adf", []string{old}, false, old},
	} {
		entry, err := s.KitHostEntryFrom(ctx, c.offered, ids[c.name], c.anyCopy, protocol.KitHostModel{})
		if err != nil || entry.PackageID != c.want {
			t.Errorf("%+v: entry=%+v err=%v", c, entry, err)
		}
	}
}
