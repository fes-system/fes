package fogcast

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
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

// Stand-ins, for no Kickstart is in this repository: the files of a BIOS
// folder in the forms that ROM collections use.
func TestAmigaFirmwareTakesTheModelsKickstart(t *testing.T) {
	dir := t.TempDir()
	image := func(seed byte, size int) []byte {
		out := make([]byte, size)
		for i := range out {
			out[i] = byte(i*3) + byte(i>>8) + seed
		}
		return out
	}
	sum := func(data []byte) string { return fmt.Sprintf("%x", sha1.Sum(data)) }
	zipped := func(members ...[]byte) []byte {
		var out bytes.Buffer
		w := zip.NewWriter(&out)
		for i, data := range members {
			member, err := w.Create(fmt.Sprintf("chip%d.bin", i))
			if err != nil {
				t.Fatal(err)
			}
			member.Write(data)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	// The two chips of a 32-bit ROM.
	chips := func(rom []byte) (high, low []byte) {
		for i := 0; i < len(rom); i += 4 {
			high = append(high, rom[i+1], rom[i])
			low = append(low, rom[i+3], rom[i+2])
		}
		return high, low
	}
	const size = 1024
	a500, a600, old, stock, a4000 := image(1, size/2), image(2, size), image(3, size), image(4, size), image(5, size)
	oldHigh, oldLow := chips(old)
	bigHigh, bigLow := chips(a4000)
	for name, data := range map[string][]byte{
		"1.3.rom":       append(bytes.Clone(a500), a500...),
		"a600.zip":      zipped(a600),
		"a1200-old.zip": zipped(oldHigh, oldLow),
		"a4000.zip":     zipped(bigLow, bigHigh),
		"patched.rom":   image(6, size),
		"stock.rom":     stock,
		"notes.zip":     zipped([]byte("read me")),
		".hidden.rom":   stock,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saved := amigaKickstarts
	amigaKickstarts = map[string][]string{
		"fes.amiga":          {sum(a500)},
		"fes.amiga-600":      {sum(a600)},
		"fes.amiga-1200":     {sum(stock), sum(old)},
		"fes.amiga-1200-030": {sum(stock), sum(old)},
		"fes.amiga-4000":     {sum(a4000)},
	}
	t.Cleanup(func() { amigaKickstarts = saved })
	for _, c := range []struct {
		coreID string
		size   int64
		want   []string
		first  []byte
	}{
		{"fes.amiga-ntsc", size / 2, []string{"1.3.rom"}, a500},
		{"fes.amiga-600", size, []string{"a600.zip", "patched.rom"}, a600},
		{"fes.amiga-1200", size, []string{"stock.rom", "a1200-old.zip", "patched.rom"}, stock},
		{"fes.amiga-1200-030-fpu-ntsc", size, []string{"stock.rom", "a1200-old.zip", "patched.rom"}, stock},
		{"fes.amiga-4000", size, []string{"a4000.zip", "patched.rom"}, a4000},
	} {
		own, ok := amigaKickstartsFor(c.coreID)
		if !ok {
			t.Fatalf("%s is no Amiga", c.coreID)
		}
		roms := amigaFirmware(own, []string{dir}, c.size)
		var got []string
		for _, rom := range roms {
			got = append(got, filepath.Base(rom.path))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s = %v, want %v", c.coreID, got, c.want)
			continue
		}
		if data, err := roms[0].data(); err != nil || !bytes.Equal(data, c.first) {
			t.Errorf("%s: wrong image, err=%v", c.coreID, err)
		}
	}
	if _, ok := amigaKickstartsFor("fes.c64"); ok {
		t.Error("a C64 has Kickstarts")
	}
	// The menu hears of the sizes that known images have, not only of the
	// files' own.
	s, _ := catalogServiceFixture(t)
	root := catalog.Root{ID: "amiga", System: amigaSystem, Path: t.TempDir()}
	if err := os.CopyFS(filepath.Join(root.Path, catalog.BIOSFolder), os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	s.roots = []catalog.Root{root}
	if sizes := s.SystemBIOSFileSizes()[amigaSystem]; !slices.Contains(sizes, size/2) {
		t.Errorf("BIOS sizes = %v, without the A500's %d", sizes, size/2)
	}
	// A file that changes is read again.
	path := filepath.Join(dir, "stock.rom")
	if err := os.WriteFile(path, append(stock, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rom := range amigaFirmware([]string{sum(stock)}, []string{dir}, size) {
		if rom.path == path {
			t.Error("the changed file is still listed")
		}
	}
}

func TestEveryAmigaModelHasItsKickstart(t *testing.T) {
	for _, coreID := range []string{"fes.amiga", "fes.amiga-500plus", "fes.amiga-600", "fes.amiga-1200", "fes.amiga-1200-030", "fes.amiga-4000", "fes.amiga-4000-fast"} {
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
	var ownZIP bytes.Buffer
	archiver = zip.NewWriter(&ownZIP)
	if member, err = archiver.Create("Kickstart 3.1.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(own); err != nil {
		t.Fatal(err)
	}
	if err := archiver.Close(); err != nil {
		t.Fatal(err)
	}
	var setZIP bytes.Buffer
	archiver = zip.NewWriter(&setZIP)
	for _, d := range []struct {
		name string
		fill byte
	}{{"Set/Game (Disk 2).adf", 2}, {"Set/Game (Data Disk).adf", 0}, {"Set/readme.txt", 1}, {"Set/Game (Disk 1).adf", 1}, {"Set/Game (Save Disk).adf", 0}} {
		if member, err = archiver.Create(d.name); err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(bytes.Repeat([]byte{d.fill}, int(protocol.AdfBytes))); err != nil {
			t.Fatal(err)
		}
	}
	if err := archiver.Close(); err != nil {
		t.Fatal(err)
	}
	var tracksZIP bytes.Buffer
	archiver = zip.NewWriter(&tracksZIP)
	for i, name := range []string{"Protected (Disk 1).ipf", "Protected (Disk 2).ipf"} {
		if member, err = archiver.Create(name); err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(ipfFixture(1, uint32(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := archiver.Close(); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string][]byte{
		filepath.Join(root.Path, "tracks.ipf"):   ipfFixture(1, 0),
		filepath.Join(root.Path, "tracks.zip"):   tracksZIP.Bytes(),
		filepath.Join(root.Path, "set.zip"):      setZIP.Bytes(),
		filepath.Join(root.Path, "lemmings.adf"): make([]byte, protocol.AdfBytes),
		filepath.Join(root.Path, "lotus.zip"):    zipped.Bytes(),
		filepath.Join(bios, "a600.rom"):          other,
		filepath.Join(bios, "kick31.zip"):        ownZIP.Bytes(),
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
	for _, id := range []string{protocol.PcFloppyInterface().ID, protocol.PcFloppyAdfInterfaceID, protocol.PcFloppyTracksInterfaceID} {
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
	if err != nil || len(games) != 5 {
		t.Fatalf("games=%+v err=%v, want two plain disks, a zipped one and two zipped sets", games, err)
	}
	for _, game := range games {
		entry, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if err != nil || len(entry.Media) != 1 {
			t.Fatalf("%s: entry=%+v err=%v", game.RelativePath, entry, err)
		}
		m := entry.Media[0]
		if m.Unit != protocol.PcFloppyUnitA || m.Role != protocol.FloppyRole || path.Ext(m.Name) != map[bool]string{true: ".ipf", false: ".adf"}[strings.HasPrefix(game.RelativePath, "tracks")] {
			t.Fatalf("%s: media=%+v", game.RelativePath, m)
		}
		if game.RelativePath == "lotus.zip" && m.MediaID != fmt.Sprintf("%x", sha256.Sum256(disk)) {
			t.Fatalf("zipped disk=%+v, want the image inside", m)
		}
		if m.Name == "tracks.ipf" || game.RelativePath == "tracks.zip" {
			// The library holds raw tracks, made from the file. Those of
			// the two fixtures in the zip are equal.
			if media, err := s.CoreMedia(ctx, m.MediaID); err != nil || media.Size != protocol.TrackImageBytes {
				t.Fatalf("%s: media=%+v err=%v", game.RelativePath, media, err)
			}
			if game.RelativePath == "tracks.zip" && m.Name != "Protected (Disk 1).ipf" {
				t.Fatalf("zipped tracks=%+v", m)
			}
		}
		if game.RelativePath == "set.zip" {
			id := func(fill byte) string {
				return fmt.Sprintf("%x", sha256.Sum256(bytes.Repeat([]byte{fill}, int(protocol.AdfBytes))))
			}
			// The two blank disks are one.
			more := []catalog.SetMedia{{MediaID: id(2), MediaName: "Game (Disk 2).adf"}, {MediaID: id(0), MediaName: "Game (Data Disk).adf"}}
			if m.MediaID != id(1) || m.Name != "Game (Disk 1).adf" || !slices.Equal(m.More, more) {
				t.Fatalf("zipped set=%+v", m)
			}
			if again, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID); err != nil || again.GameID != entry.GameID {
				t.Fatalf("a second start made %+v, %v", again, err)
			}
		}
		bound, err := s.CoreEntryROM(ctx, entry.GameID, "machine-rom")
		if err != nil || bound.MediaID != fmt.Sprintf("%x", sha256.Sum256(own)) {
			t.Fatalf("%s: firmware=%+v err=%v, want the A1200's", game.RelativePath, bound, err)
		}
	}

	// An older package has no drive for raw tracks, and the person reads why.
	older := strings.Replace(text, "\n[[interfaces]]\nid = \""+protocol.PcFloppyTracksInterfaceID+"\"\nmajor = 1\nminor = 0\nrequired = true\n", "", 1)
	archive = tarMembers([2][]byte{[]byte("manifest.toml"), []byte(older)}, [2][]byte{[]byte("core.rbf"), payload}, [2][]byte{[]byte("rom-map.json"), mapping})
	if pkg, _, err = s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	for _, game := range games {
		if !strings.HasPrefix(game.RelativePath, "tracks") {
			continue
		}
		var refused *protocol.APIError
		if _, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID); !errors.As(err, &refused) || !refused.ForUser || !strings.Contains(refused.Message, "can't play IPF disks") {
			t.Fatalf("%s: %v, want a message for the person", game.RelativePath, err)
		}
	}
}

// Settings calls a model ready only with a file that a launch would take: a
// Kickstart known to be another model's does not count, nor is it accepted.
func TestAnotherAmigasKickstartDoesNotCount(t *testing.T) {
	rom := func(seed byte) []byte { return append(bytes.Repeat([]byte{seed}, 1023), seed+1) }
	sum := func(data []byte) string { return fmt.Sprintf("%x", sha1.Sum(data)) }
	saved := amigaKickstarts
	amigaKickstarts = map[string][]string{"fes.amiga-600": {sum(rom(1))}, "fes.amiga-1200": {sum(rom(2))}}
	t.Cleanup(func() { amigaKickstarts = saved })
	root := catalog.Root{ID: "amiga", System: amigaSystem, Path: t.TempDir()}
	s := &Service{roots: []catalog.Root{root}, rootsByID: map[string]catalog.Root{root.ID: root}}
	dir := filepath.Join(root.Path, catalog.BIOSFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a600.rom"), rom(1), 0o600); err != nil {
		t.Fatal(err)
	}
	for coreID, want := range map[string]int{"fes.amiga-600": 1, "fes.amiga-1200": 0, "fes.amiga-1200-ntsc": 0} {
		if files, ok := s.AmigaFirmwareFiles(coreID, amigaSystem, 1024); !ok || len(files) != want {
			t.Errorf("%s: %v %v, want %d files", coreID, files, ok, want)
		}
		if got := s.ForAnotherAmiga(coreID, rom(1)); got != (want == 0) {
			t.Errorf("%s: the A600's Kickstart is another model's = %v", coreID, got)
		}
		if s.ForAnotherAmiga(coreID, rom(9)) {
			t.Errorf("%s: an unknown Kickstart is refused", coreID)
		}
	}
	if _, ok := s.AmigaFirmwareFiles("fes.c64", "c64", 1024); ok {
		t.Error("a C64 has Kickstarts")
	}
}
