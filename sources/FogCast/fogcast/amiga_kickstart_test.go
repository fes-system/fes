package fogcast

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

func TestFirmwareFilesForTakesTheModelsKickstart(t *testing.T) {
	// Stand-ins: no Kickstart is in this repository.
	dir := t.TempDir()
	write := func(name string) (path, sum string) {
		path = filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		return path, fileSHA1(path)
	}
	a600, a600Sum := write("a600.rom")
	old, oldSum := write("old-a1200.rom")
	patched, _ := write("patched.rom")
	stock, stockSum := write("stock-a1200.rom")
	saved := amigaKickstarts
	amigaKickstarts = map[string][]string{
		"fes.amiga-600":      {a600Sum},
		"fes.amiga-1200":     {stockSum, oldSum},
		"fes.amiga-1200-030": {stockSum, oldSum},
	}
	t.Cleanup(func() { amigaKickstarts = saved })
	files := []string{a600, old, patched, stock}
	for coreID, want := range map[string][]string{
		"fes.amiga-1200":              {stock, old, patched},
		"fes.amiga-1200-030-fpu-ntsc": {stock, old, patched},
		"fes.amiga-600-ntsc":          {a600, patched},
		"fes.c64":                     files,
	} {
		if got := firmwareFilesFor(coreID, files); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", coreID, got, want)
		}
	}
}

func TestEveryAmigaModelHasItsKickstart(t *testing.T) {
	for _, coreID := range []string{"fes.amiga", "fes.amiga-500plus", "fes.amiga-600", "fes.amiga-1200", "fes.amiga-1200-030", "fes.amiga-4000"} {
		if len(amigaKickstarts[coreID]) == 0 {
			t.Errorf("no Kickstart known for %s", coreID)
		}
	}
}

// A disk in the Amiga games folder starts in DF0:, with the Kickstart of the
// chosen model from the folder's BIOS folder, also when another model's comes
// first by name.
func TestKitHostEntryStartsAnAmigaDisk(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "amiga", System: "amiga", Path: t.TempDir()}
	bios := filepath.Join(root.Path, catalog.BIOSFolder)
	if err := os.MkdirAll(bios, 0o700); err != nil {
		t.Fatal(err)
	}
	own := misterossROMFixture(t, "ramp.rom")
	other := bytes.Repeat([]byte{0x5a}, len(own))
	sum := func(data []byte) string { return fmt.Sprintf("%x", sha1.Sum(data)) }
	saved := amigaKickstarts
	amigaKickstarts = map[string][]string{"fes.amiga-600": {sum(other)}, "fes.amiga-1200": {sum(own)}}
	t.Cleanup(func() { amigaKickstarts = saved })
	disk := bytes.Repeat([]byte{7}, int(protocol.AdfBytes))
	var zipped bytes.Buffer
	archiver := zip.NewWriter(&zipped)
	member, err := archiver.Create("Lotus.adf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(disk); err != nil {
		t.Fatal(err)
	}
	if err := archiver.Close(); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string][]byte{
		filepath.Join(root.Path, "lemmings.adf"): make([]byte, protocol.AdfBytes),
		filepath.Join(root.Path, "lotus.zip"):    zipped.Bytes(),
		filepath.Join(bios, "a600.rom"):          other,
		filepath.Join(bios, "kick31.rom"):        own,
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	payload, mapping := misterossROMFixture(t, "blank.rbf"), misterossROMFixture(t, "map.json")
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(`id = "fes.pong"`, `id = "fes.amiga-1200"`, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0", "id = \"fes.computer\"\nmajor = 1\nminor = 1",
		`id = "fes.gamepad"`, `id = "fes.keyboard"`, "size = 12", fmt.Sprintf("size = %d", len(payload)),
		"e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", fmt.Sprintf("%x", sha256.Sum256(payload)),
		"format = 2", "format = 3").Replace(string(manifest))
	for _, id := range []string{protocol.PcFloppyInterface().ID, protocol.PcFloppyAdfInterfaceID} {
		text += "\n[[interfaces]]\nid = \"" + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n"
	}
	text += fmt.Sprintf("\n[rom]\nid = \"machine-rom\"\nrole = \"firmware\"\nsource_size = %d\nfile = \"rom-map.json\"\nsize = %d\nsha256 = \"%x\"\n", len(own), len(mapping), sha256.Sum256(mapping))
	archive := tarMembers([2][]byte{[]byte("manifest.toml"), []byte(text)}, [2][]byte{[]byte("core.rbf"), payload}, [2][]byte{[]byte("rom-map.json"), mapping})

	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID, s.roots = map[string]catalog.Root{root.ID: root}, []catalog.Root{root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	pkg, _, err := s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 2 {
		t.Fatalf("games=%+v err=%v, want the plain and the zipped disk", games, err)
	}
	for _, game := range games {
		entry, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if err != nil || len(entry.Media) != 1 {
			t.Fatalf("%s: entry=%+v err=%v", game.RelativePath, entry, err)
		}
		m := entry.Media[0]
		if m.Unit != protocol.PcFloppyUnitA || m.Role != protocol.FloppyRole || !strings.HasSuffix(m.Name, ".adf") {
			t.Fatalf("%s: media=%+v", game.RelativePath, m)
		}
		if game.RelativePath == "lotus.zip" && m.MediaID != fmt.Sprintf("%x", sha256.Sum256(disk)) {
			t.Fatalf("zipped disk=%+v, want the image inside", m)
		}
		bound, err := s.CoreEntryROM(ctx, entry.GameID, "machine-rom")
		if err != nil || bound.MediaID != fmt.Sprintf("%x", sha256.Sum256(own)) {
			t.Fatalf("%s: firmware=%+v err=%v, want the A1200's", game.RelativePath, bound, err)
		}
	}
}
