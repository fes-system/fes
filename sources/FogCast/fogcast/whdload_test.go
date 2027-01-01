package fogcast

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
	"github.com/fes-system/fes/sources/software/whdload"
)

func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for name, data := range files {
		member, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A WHDLoad package in the Amiga games folder starts from a hard disk that
// the host makes, once the BIOS folder has all it needs.
func TestKitHostEntryStartsAWHDLoadPackage(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost, s.uploadTimeout, s.storageDir = true, time.Minute, t.TempDir()
	root := catalog.Root{ID: "amiga", System: "amiga", Path: t.TempDir()}
	bios := filepath.Join(root.Path, catalog.BIOSFolder)
	if err := os.MkdirAll(bios, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Stand-ins for the game, WHDLoad and the ROMs.
	write(filepath.Join(root.Path, "Turrican.zip"), zipOf(t, map[string][]byte{
		"Turrican/Turrican.Slave": []byte("WHDLOADS 34005.a500\x00"), "Turrican/disk.1": []byte("data"),
	}))
	// A CD game made into a package: over the limit of ordinary files, in
	// bytes and in the number of files.
	cd := map[string][]byte{"CD/CD.Slave": []byte("WHDLOADS\x00"), "CD/speech": make([]byte, protocol.MaxContentBytes+1)}
	rand.New(rand.NewSource(1)).Read(cd["CD/speech"]) // stays its size in the zip
	for i := range 4096 {
		cd[fmt.Sprintf("CD/line%d", i)] = []byte("x")
	}
	write(filepath.Join(root.Path, "CD.zip"), zipOf(t, cd))
	archive, err := os.ReadFile("../whdload/testdata/lh5.lha")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root.Path, "Fixture.lha"), archive)
	kick13 := bytes.Repeat([]byte{0x11, 0x14, 0x4e}, 100)
	saved := whdloadKickstarts
	whdloadKickstarts = map[string]string{"34005.A500": fmt.Sprintf("%x", sha1.Sum(kick13))}
	t.Cleanup(func() { whdloadKickstarts = saved })

	store := s.catalog.(*catalog.Store)
	scan := func() map[string]catalog.Game {
		t.Helper()
		if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
			t.Fatal(err)
		}
		games, err := store.Games(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]catalog.Game{}
		for _, game := range games {
			if game.State != catalog.SourceStateAvailable || game.Kind != catalog.SourceKindRaw {
				t.Fatalf("game = %+v", game)
			}
			out[game.Title] = game
		}
		return out
	}
	games := scan()
	if again := scan(); len(games) != 3 || len(again) != 3 || again["Turrican"].Fingerprint != games["Turrican"].Fingerprint {
		t.Fatalf("games = %+v, then %+v", games, again)
	}
	s.rootsByID, s.roots = map[string]catalog.Root{root.ID: root}, []catalog.Root{root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}

	pkg := importAmigaHardDiskPackage(t, s, "fes.amiga-1200")
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.amiga-1200", PackageID: pkg}}, nil
	}
	refused := func(title, want string) {
		t.Helper()
		_, err := s.KitHostEntry(ctx, pkg, games[title].ID)
		var api *protocol.APIError
		if !errors.As(err, &api) || !api.ForUser || !strings.Contains(api.Message, want) {
			t.Fatalf("%s: err = %v, want one about %s", title, err, want)
		}
	}
	refused("Fixture", "WHDLoad_usr.lha")
	loader := append([]byte{0, 0, 3, 0xf3}, "$VER: WHDLoad 20.0 [build 1]"...)
	write(filepath.Join(bios, "WHDLoad_usr.zip"), zipOf(t, map[string][]byte{"WHDLoad/C/WHDLoad": loader, "WHDLoad/ReadMe": []byte("x")}))
	refused("Turrican", "Kickstart kick34005.A500")
	write(filepath.Join(bios, "Kickstart 1.3.rom"), append(bytes.Clone(kick13), kick13...))
	refused("Turrican", "kick34005.A500.RTB")
	write(filepath.Join(bios, "kick34005.a500.rtb"), []byte("table"))

	for _, title := range []string{"Turrican", "Fixture", "CD"} {
		entry, err := s.KitHostEntry(ctx, pkg, games[title].ID)
		if err != nil || len(entry.Media) != 1 {
			t.Fatalf("%s: entry=%+v err=%v", title, entry, err)
		}
		m := entry.Media[0]
		if m.Unit != protocol.AtaDiskUnit || m.Role != protocol.HardDiskRole {
			t.Fatalf("%s: media=%+v", title, m)
		}
		_, reader, err := store.OpenCoreMedia(ctx, m.MediaID)
		if err != nil {
			t.Fatal(err)
		}
		image, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.HasPrefix(image, []byte("RDSK")) || !bytes.Contains(image, loader) ||
			bytes.Contains(image, kick13) != (title == "Turrican") {
			t.Fatalf("%s: wrong disk of %d bytes, err=%v", title, len(image), err)
		}
		if _, err := protocol.InferDiskGeometryFor(image[:protocol.DiskStartBytes], int64(len(image)), protocol.AtaDiskLargeMaxBytes); err != nil {
			t.Errorf("%s: %v", title, err)
		}
		// The game keeps its entry, and with it its saves.
		again, err := s.KitHostEntry(ctx, pkg, games[title].ID)
		if err != nil || again.GameID != entry.GameID {
			t.Errorf("%s: second start gives %+v, err=%v", title, again, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(s.storageDir, "fogcast-whdload-*")); len(left) != 0 {
		t.Errorf("temporary files stay: %v", left)
	}
	old := importAmigaHardDiskPackage(t, s, "fes.amiga")
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.amiga", PackageID: old}}, nil
	}
	a1200 := pkg
	pkg = old
	refused("Turrican", "Use the Amiga 1200, which Get More can install.")
	// Both A4000s start it. The one with a 68040 needs GuardRAM for that.
	for _, id := range []string{"fes.amiga-4000", "fes.amiga-4000-ntsc", "fes.amiga-4000-fast", "fes.amiga-4000-fast-ntsc"} {
		a4000 := importAmigaHardDiskPackage(t, s, id)
		s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
			return []localcores.Core{{CoreID: id, PackageID: a4000}}, nil
		}
		entry, err := s.KitHostEntry(ctx, a4000, games["Turrican"].ID)
		if err != nil || len(entry.Media) != 1 {
			t.Fatalf("%s: entry=%+v err=%v", id, entry, err)
		}
		_, reader, err := store.OpenCoreMedia(ctx, entry.Media[0].MediaID)
		if err != nil {
			t.Fatal(err)
		}
		image, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || bytes.Contains(image, whdload.GuardRAM.Data) != strings.Contains(id, "-fast") {
			t.Errorf("%s: wrong image, err=%v", id, err)
		}
	}

	// Chosen alone, as on its own page, it names the installed one that can.
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.amiga", PackageID: old, Name: "Amiga"}, {CoreID: "fes.amiga-1200", PackageID: a1200, Name: "Amiga"}}, nil
	}
	pkg = old
	refused("Turrican", "Use the installed Amiga 1200.")

	// With both installed, the host takes the one that runs WHDLoad, also when
	// the player's choice, the first, can't.
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.amiga", PackageID: old}, {CoreID: "fes.amiga-1200", PackageID: a1200}}, nil
	}
	for _, offered := range [][]string{{old, a1200}, {a1200, old}, {a1200}} {
		entry, err := s.KitHostEntryFrom(ctx, offered, games["Turrican"].ID, false, protocol.KitHostModel{})
		if err != nil || entry.PackageID != a1200 {
			t.Errorf("offered %v: entry=%+v err=%v", offered, entry, err)
		}
	}
	// A floppy starts on the first of them.
	write(filepath.Join(root.Path, "Floppy.adf"), make([]byte, 901120))
	floppy := scan()["Floppy"].ID
	for _, offered := range [][]string{{old, a1200}, {a1200, old}} {
		entry, err := s.KitHostEntryFrom(ctx, offered, floppy, false, protocol.KitHostModel{})
		if err != nil || entry.PackageID != offered[0] {
			t.Errorf("floppy offered %v: entry=%+v err=%v", offered, entry, err)
		}
	}
	// Play on names the game, not the file. Each Amiga starts the copy it can,
	// and one that takes both starts the floppy. Without anyCopy the file the
	// player chose stays.
	write(filepath.Join(root.Path, "Turrican_.adf"), bytes.Repeat([]byte{1}, 901120))
	disk := scan()["Turrican_"].ID
	for _, c := range []struct {
		offered []string
		game    string
		anyCopy bool
		want    string
		role    string
	}{
		{[]string{old, a1200}, games["Turrican"].ID, true, old, protocol.FloppyRole},
		{[]string{a1200, old}, games["Turrican"].ID, true, a1200, protocol.FloppyRole},
		{[]string{old}, disk, true, old, protocol.FloppyRole},
		{[]string{a1200, old}, games["Turrican"].ID, false, a1200, protocol.HardDiskRole},
	} {
		entry, err := s.KitHostEntryFrom(ctx, c.offered, c.game, c.anyCopy, protocol.KitHostModel{})
		if err != nil || entry.PackageID != c.want || len(entry.Media) != 1 || entry.Media[0].Role != c.role {
			t.Errorf("%+v: entry=%+v err=%v", c, entry, err)
		}
	}
	if _, err := s.KitHostEntryFrom(ctx, []string{old}, games["Turrican"].ID, false, protocol.KitHostModel{}); err == nil {
		t.Error("a chosen WHDLoad file was exchanged for another copy")
	}
	// A copy that can't be used gives way to the next one, on the same Amiga
	// or on the next.
	write(filepath.Join(root.Path, "Turrican_.adf"), make([]byte, 1000))
	disk = scan()["Turrican_"].ID
	for _, offered := range [][]string{{a1200, old}, {old, a1200}} {
		entry, err := s.KitHostEntryFrom(ctx, offered, disk, true, protocol.KitHostModel{})
		if err != nil || entry.PackageID != a1200 || len(entry.Media) != 1 || entry.Media[0].Role != protocol.HardDiskRole {
			t.Errorf("with a broken floppy, offered %v: entry=%+v err=%v", offered, entry, err)
		}
	}
	if _, err := s.KitHostEntryFrom(ctx, []string{old}, disk, true, protocol.KitHostModel{}); err == nil {
		t.Error("a broken floppy started")
	}
}

// importAmigaHardDiskPackage installs a package with a hard disk and floppy
// drives, and returns its id.
func importAmigaHardDiskPackage(t *testing.T, s *Service, coreID string) string {
	t.Helper()
	payload, mapping := misterossROMFixture(t, "blank.rbf"), misterossROMFixture(t, "map.json")
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(`id = "fes.pong"`, `id = "`+coreID+`"`, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0", "id = \"fes.computer\"\nmajor = 1\nminor = 1",
		`id = "fes.gamepad"`, `id = "fes.keyboard"`, "size = 12", fmt.Sprintf("size = %d", len(payload)),
		"e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", fmt.Sprintf("%x", sha256.Sum256(payload)),
		"format = 2", "format = 3").Replace(string(manifest))
	for _, id := range []string{protocol.PcFloppyInterface().ID, protocol.PcFloppyAdfInterfaceID, protocol.AtaDiskInterface().ID} {
		text += "\n[[interfaces]]\nid = \"" + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n"
	}
	text += fmt.Sprintf("\n[rom]\nid = \"machine-rom\"\nrole = \"firmware\"\nsource_size = %d\nfile = \"rom-map.json\"\nsize = %d\nsha256 = \"%x\"\n",
		len(misterossROMFixture(t, "ramp.rom")), len(mapping), sha256.Sum256(mapping))
	archive := tarMembers([2][]byte{[]byte("manifest.toml"), []byte(text)}, [2][]byte{[]byte("core.rbf"), payload}, [2][]byte{[]byte("rom-map.json"), mapping})
	pkg, _, err := s.corePackages.Import(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if !startsWHDLoad(pkg.Descriptor) {
		t.Fatalf("%s has no hard disk: %+v", coreID, pkg.Descriptor.Interfaces)
	}
	return pkg.PackageID
}
