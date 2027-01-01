package fogcast

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

func TestKitHostEntryPreparesScannedCartridgeAndPreservesSelections(t *testing.T) {
	ctx := context.Background()
	s, pong := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "sms", System: protocol.SystemSMS, Path: t.TempDir()}
	path := filepath.Join(root.Path, "Cartridge.sms")
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	scanner := catalog.Scanner{Store: store}
	if _, err := scanner.Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	gameID := games[0].ID
	raw := sizedSetupArchive(t, "fes.sms", 1024)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.sms", PackageID: pkg.PackageID}, {CoreID: "fes.pong", PackageID: pong}}, nil
	}
	type preparedResult struct {
		entry catalog.CoreEntry
		err   error
	}
	results := make(chan preparedResult, 6)
	for i := 0; i < cap(results); i++ {
		go func() {
			entry, err := s.KitHostEntry(ctx, pkg.PackageID, gameID)
			results <- preparedResult{entry, err}
		}()
	}
	var first catalog.CoreEntry
	for i := 0; i < cap(results); i++ {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		if i == 0 {
			first = got.entry
		} else if got.entry.GameID != first.GameID {
			t.Fatalf("concurrent requests created different entries: %+v %+v", first, got.entry)
		}
	}
	if first.Title != "Cartridge" {
		t.Fatalf("title %q", first.Title)
	}
	if got, err := store.Game(ctx, first.GameID); err != nil || got.ID != first.GameID {
		t.Fatalf("direct helper lookup=%+v err=%v", got, err)
	}
	for _, grouped := range []bool{false, true} {
		page, err := s.QueryGames(ctx, catalog.Query{Text: "Cartridge", Grouped: grouped, Limit: 20})
		if err != nil || len(page.Games) != 1 || page.Games[0].ID != gameID {
			t.Fatalf("library grouped=%v page=%+v err=%v", grouped, page, err)
		}
	}
	users, err := libraryuser.Open(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	s.users = users
	if err := s.RecordPlay(ctx, first.GameID); err != nil {
		t.Fatal(err)
	}
	recent, err := s.QueryGames(ctx, catalog.Query{Collection: "recents", Limit: 20})
	if err != nil || len(recent.Games) != 1 || recent.Games[0].ID != gameID {
		t.Fatalf("recent=%+v err=%v", recent, err)
	}

	binding, err := s.CoreEntryROM(ctx, first.GameID, pkg.Descriptor.ROM.ID)
	if err != nil || binding.MediaID == "" {
		t.Fatalf("binding=%+v err=%v", binding, err)
	}
	again, err := s.KitHostEntry(ctx, pkg.PackageID, gameID)
	if err != nil || again.GameID != first.GameID {
		t.Fatalf("repeat=%+v err=%v", again, err)
	}
	if _, err := s.KitHostEntry(ctx, pong, gameID); err == nil {
		t.Fatal("accepted a package that takes no cartridge")
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{2}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KitHostEntry(ctx, pkg.PackageID, gameID); err == nil {
		t.Fatal("accepted file changed since scan")
	}
	if _, err := scanner.Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.KitHostEntry(ctx, pkg.PackageID, gameID)
	if err != nil || changed.GameID == first.GameID || changed.Title != "Cartridge (2)" {
		t.Fatalf("changed=%+v err=%v", changed, err)
	}
	prior, err := s.CoreEntryROM(ctx, first.GameID, pkg.Descriptor.ROM.ID)
	if err != nil || prior.MediaID != binding.MediaID {
		t.Fatalf("prior=%+v err=%v", prior, err)
	}
	changedBinding, err := s.CoreEntryROM(ctx, changed.GameID, pkg.Descriptor.ROM.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(ctx, first.GameID, pkg.PackageID, binding.ROMID, binding.MediaID, changedBinding.MediaID); err != nil {
		t.Fatal(err)
	}
	visible, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundEdited := false
	for _, game := range visible {
		if game.ID == first.GameID {
			foundEdited = true
		}
		if game.ID == changed.GameID {
			t.Fatal("unchanged helper visible")
		}
	}
	if !foundEdited {
		t.Fatal("edited helper did not become visible")
	}

	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	replacement, err := s.KitHostEntry(ctx, pkg.PackageID, gameID)
	if err != nil || replacement.GameID == first.GameID {
		t.Fatalf("replacement=%+v err=%v", replacement, err)
	}
	customized, err := s.CoreEntryROM(ctx, first.GameID, pkg.Descriptor.ROM.ID)
	if err != nil || customized.MediaID != changedBinding.MediaID {
		t.Fatalf("user edit overwritten: %+v %v", customized, err)
	}
	// A room selection that has changed must not start an old retained package.
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.sms", PackageID: strings.Repeat("e", 64)}}, nil
	}
	if _, err := s.KitHostEntry(ctx, pkg.PackageID, gameID); err == nil {
		t.Fatal("accepted stale selected package")
	}
}

func TestKitHostEntryReusesBlankCore(t *testing.T) {
	s, pkg := catalogServiceFixture(t)
	s.kitHost = true
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.pong", PackageID: pkg}}, nil
	}
	inspection, err := s.installedCoreInspection(context.Background(), pkg)
	if err != nil {
		t.Fatal(err)
	}
	userEntry, err := s.CreateCoreEntry(context.Background(), inspection.Descriptor.Core.Name, pkg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.KitHostEntry(context.Background(), pkg, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.GameID == userEntry.GameID {
		t.Fatal("adopted independently configured user entry")
	}
	again, err := s.KitHostEntry(context.Background(), pkg, "")
	if err != nil || first.GameID != again.GameID {
		t.Fatalf("first=%+v again=%+v err=%v", first, again, err)
	}
	s.kitHost = false
	if _, err := s.KitHostEntry(context.Background(), pkg, ""); err == nil {
		t.Fatal("accepted request outside kit mode")
	}
}

// A core that only lacks firmware the host supplies starts from its package:
// its entry is made with that firmware, once.
func TestKitHostEntryUsesBundledFirmware(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, entry, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	s.kitHost = true
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.zx81", PackageID: entry.PackageID, Needs: "firmware"}}, nil
	}
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x42}, 8192)), "")
	first, err := s.KitHostEntry(ctx, entry.PackageID, "")
	if err != nil {
		t.Fatal(err)
	}
	compositions, err := s.CoreCompositions(ctx, []string{first.GameID})
	if err != nil || !compositions[first.GameID].FirmwareReady {
		t.Fatalf("compositions %+v err=%v", compositions, err)
	}
	again, err := s.KitHostEntry(ctx, entry.PackageID, "")
	if err != nil || again.GameID != first.GameID {
		t.Fatalf("first=%+v again=%+v err=%v", first, again, err)
	}
}

// A cartridge of any scanned system becomes an entry for the package the
// launcher picked for that system, not only Master System ones.
func TestKitHostEntryPreparesAnySystemsCartridge(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "nes", System: protocol.SystemNES, Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "Thwaite.nes"), bytes.Repeat([]byte{3}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	raw := sizedSetupArchive(t, "mister.nes", 1024)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "mister.nes", PackageID: pkg.PackageID}}, nil
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, games[0].ID)
	if err != nil || entry.Title != "Thwaite" || entry.PackageID != pkg.PackageID {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	if _, err := s.KitHostEntry(ctx, "", games[0].ID); err == nil {
		t.Fatal("prepared a cartridge without a package")
	}
}

// A MiSTer core picks a file's type by its extension, so a scanned game goes
// under its own name, a ZIP's with its member's extension.
func TestKitHostEntryKeepsTheScannedFilesType(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "gb", System: protocol.SystemGameBoy, Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "Links (Europe).GB"), bytes.Repeat([]byte{3}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	archive := zip.NewWriter(&packed)
	member, err := archive.Create("roms/Tetromino.gb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(bytes.Repeat([]byte{4}, 1024)); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "Packed.zip"), packed.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	raw := colecoLibraryPackageFixture(t)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 2 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	want := map[string]string{"Links (Europe).GB": "Links (Europe).gb", "Packed.zip": "Packed.gb"}
	for _, game := range games {
		entry, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if err != nil || len(entry.Media) != 1 || entry.Media[0].Role != "blob" || entry.Media[0].Name != want[game.RelativePath] {
			t.Fatalf("%s: entry=%+v err=%v", game.RelativePath, entry, err)
		}
		if again, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID); err != nil || again.GameID != entry.GameID {
			t.Fatalf("%s again: entry=%+v err=%v", game.RelativePath, again, err)
		}
		// Older kit software made this game's entry without the name. It gets
		// the name and stays the game's entry, so its saves stay too.
		mediaID := entry.Media[0].MediaID
		identity := fmt.Sprintf("%x", sha256.Sum256([]byte(pkg.PackageID+"\x00"+game.ID+"\x00"+mediaID)))
		if err := store.ForgetKitHostEntry(ctx, identity, entry.GameID); err != nil {
			t.Fatal(err)
		}
		older, err := store.CreateKitHostEntry(ctx, "Older "+game.Title, entry.CoreID, pkg.PackageID, []catalog.SlotMedia{{Role: "blob", MediaID: mediaID}}, catalog.KitHostEntryIdentity{Identity: identity, SourceGameID: game.ID})
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			named, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
			if err != nil || named.GameID != older.GameID || named.Media[0].Name != want[game.RelativePath] {
				t.Fatalf("%s from older software: entry=%+v err=%v", game.RelativePath, named, err)
			}
		}
		if source, generated, err := store.KitHostPlaySource(ctx, older.GameID); err != nil || !generated || source != game.ID {
			t.Fatalf("%s from older software: source=%q generated=%v err=%v", game.RelativePath, source, generated, err)
		}
	}
}

// An SG-1000 game is entered for the ColecoVision core that plays it.
func TestKitHostEntryPreparesAnSG1000GameForItsColecoCore(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "sg1000", System: protocol.SystemSG1000, Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "Own.sg"), bytes.Repeat([]byte{5}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	raw := slottedLibraryPackageFixture(t)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, games[0].ID)
	if err != nil || len(entry.Media) != 1 || entry.Media[0].Role != protocol.CartridgeRole || entry.Media[0].Name != "Own.sg" {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	media, err := s.readCoreEntrySlots(ctx, pkg.Descriptor, entry)
	if err != nil || len(media) != 1 || !media[0].stream || !misterTypedMedia(pkg.Descriptor, media) {
		t.Fatalf("launch media=%+v err=%v", media, err)
	}
	if err := closeCoreEntryMediaList(media); err != nil {
		t.Fatal(err)
	}
}

// A package that declares its slots takes a scanned cartridge in the slot for
// its type, and refuses a file that none of them lists.
func TestKitHostEntryUsesTheDeclaredCartridgeSlot(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "coleco", System: protocol.SystemColecoVision, Path: t.TempDir()}
	for i, name := range []string{"Own.col", "Other.rom"} {
		if err := os.WriteFile(filepath.Join(root.Path, name), bytes.Repeat([]byte{byte(i + 1)}, 1024), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	raw := slottedLibraryPackageFixture(t)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 2 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	for _, game := range games {
		entry, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if game.RelativePath == "Other.rom" {
			if err == nil {
				t.Fatalf("a type no slot lists was prepared: %+v", entry)
			}
			continue
		}
		if err != nil || len(entry.Media) != 1 || entry.Media[0].Role != protocol.CartridgeRole || entry.Media[0].Name != "Own.col" {
			t.Fatalf("%s: entry=%+v err=%v", game.RelativePath, entry, err)
		}
		media, err := s.readCoreEntrySlots(ctx, pkg.Descriptor, entry)
		if err != nil || len(media) != 1 || !media[0].stream || media[0].extension != "col" {
			t.Fatalf("%s: launch media=%+v err=%v", game.RelativePath, media, err)
		}
		if err := closeCoreEntryMediaList(media); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKitHostEntrySkipsRetainedUserTitle(t *testing.T) {
	ctx := context.Background()
	s, pkg := catalogServiceFixture(t)
	s.kitHost = true
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: "fes.pong", PackageID: pkg}}, nil
	}
	inspection, err := s.installedCoreInspection(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	title := kitHostEntryTitle(inspection.Descriptor.Core.Name, "fes.pong", "")
	store := s.catalog.(*catalog.Store)
	user, err := store.CreateCoreEntry(ctx, title, "fes.pong", pkg)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := store.ImportCoreMedia(ctx, []byte{0, 10, 0x76})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertZX81Save(ctx, user.GameID, media.MediaID, "Retained save"); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveCoreEntry(ctx, user.GameID); err != nil {
		t.Fatal(err)
	}
	helper, err := s.KitHostEntry(ctx, pkg, "")
	if err != nil {
		t.Fatal(err)
	}
	if helper.GameID == user.GameID || helper.Title != title+" (2)" {
		t.Fatalf("helper claimed retained title: %+v", helper)
	}
	saves, err := store.ListZX81Saves(ctx, user.GameID)
	if err != nil || len(saves) != 1 || saves[0].Name != "Retained save" {
		t.Fatalf("retained saves=%+v err=%v", saves, err)
	}
}

// A computer that loads cassettes starts a tape found in a games folder: the
// entry holds it in the tape unit under its file name.
func TestKitHostEntryLoadsAScannedTape(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "zx81", System: protocol.System("zx81"), Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "Mazogs.p"), bytes.Repeat([]byte{0x76}, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "Notes.txt"), []byte("not a tape"), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	archive, _ := hardwareZX81ContractFixture(t, false, false, "fes.computer", "fes.media.zx81-tape", strings.Repeat("2", 40))
	pkg, _, err := s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if len(protocol.FolderMedia(pkg.Descriptor)) == 0 || corepackage.TakesCartridge(pkg.Descriptor) {
		t.Fatalf("fixture tapes=%+v", protocol.FolderMedia(pkg.Descriptor))
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var tape catalog.Game
	for _, g := range games {
		if g.RelativePath == "Mazogs.p" {
			tape = g
		}
	}
	if tape.ID == "" {
		t.Fatalf("games=%+v", games)
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, tape.ID)
	if err != nil || entry.Title != "Mazogs" || len(entry.Media) != 1 {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	if m := entry.Media[0]; m.Unit != protocol.Zx81TapeUnit || m.Role != protocol.CassetteRole || m.Name != "Mazogs.p" {
		t.Fatalf("media=%+v", m)
	}
	if again, err := s.KitHostEntry(ctx, pkg.PackageID, tape.ID); err != nil || again.GameID != entry.GameID {
		t.Fatalf("again=%+v err=%v", again, err)
	}
}

// A tape may be larger than any cartridge: the unit's own bound applies.
func TestKitHostEntryTakesATapeLargerThanACartridge(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "spectrum", System: protocol.System("spectrum"), Path: t.TempDir()}
	// TAP blocks of a flag, data and XOR checksum, past the cartridge limit.
	var tap bytes.Buffer
	for tap.Len() <= maxLocalCartridgeBytes {
		block := append([]byte{0xff}, bytes.Repeat([]byte{0x13}, 60000)...)
		sum := byte(0)
		for _, b := range block {
			sum ^= b
		}
		block = append(block, sum)
		tap.Write([]byte{byte(len(block)), byte(len(block) >> 8)})
		tap.Write(block)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "Long.tap"), tap.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	raw := spectrumPlus3MultiSlotPackage(t)
	pkg, _, err := s.corePackages.Import(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if tape, ok := protocol.FolderMediaFor(pkg.Descriptor, "tap"); !ok || tape.MaxBytes <= maxLocalCartridgeBytes {
		t.Fatalf("fixture tape = %+v %v", tape, ok)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("games=%+v err=%v", games, err)
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, games[0].ID)
	if err != nil || len(entry.Media) != 1 || entry.Media[0].Unit != protocol.SpectrumTapeUnit || entry.Media[0].Name != "Long.tap" {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
}

// A computer with a disk drive starts a disk found in a games folder: the
// entry holds it in the first drive under its file name (the Atari ST's A:).
func TestKitHostEntryLoadsAScannedDisk(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "atari-st", System: protocol.System("atari-st"), Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "st-one.st"), make([]byte, protocol.AtariStFloppyBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "large.st"), make([]byte, 1440<<10), 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	archive, _ := hardwareZX81ContractFixture(t, false, false, "fes.computer", "fes.media.atari-st-floppy", strings.Repeat("3", 40))
	pkg, _, err := s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := protocol.FolderMediaFor(pkg.Descriptor, "st"); !ok || corepackage.TakesCartridge(pkg.Descriptor) {
		t.Fatalf("fixture media=%+v", protocol.FolderMedia(pkg.Descriptor))
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var disk, large catalog.Game
	for _, g := range games {
		if g.RelativePath == "large.st" {
			large = g
		}
		if g.RelativePath == "st-one.st" {
			disk = g
		}
	}
	if disk.ID == "" {
		t.Fatalf("games=%+v", games)
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, disk.ID)
	if err != nil || entry.Title != "st-one" || len(entry.Media) != 1 {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	if m := entry.Media[0]; m.Unit != protocol.AtariStFloppyUnit || m.Role != protocol.DiskRole || m.Name != "st-one.st" {
		t.Fatalf("media=%+v", m)
	}
	var refused *protocol.APIError
	if _, err := s.KitHostEntry(ctx, pkg.PackageID, large.ID); !errors.As(err, &refused) || !refused.ForUser ||
		!strings.HasPrefix(refused.Message, "This disk image holds 1440 KB.") || !strings.HasSuffix(refused.Message, " reads disks of 720 KB.") {
		t.Fatalf("a disk of a wrong size: %v", err)
	}
}

// withManifestText is a package with more at the end of its manifest.
func withManifestText(t *testing.T, archive []byte, more string) []byte {
	t.Helper()
	var members [][2][]byte
	for reader := tar.NewReader(bytes.NewReader(archive)); ; {
		header, err := reader.Next()
		if err == io.EOF {
			return tarMembers(members...)
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if header.Name == "manifest.toml" {
			data = append(data, more...)
		}
		members = append(members, [2][]byte{[]byte(header.Name), data})
	}
}

// An Atari ST disk in an IPF file goes in as the sectors on it, under the name
// of the .st image that the library keeps, and a zip of several is one game.
func TestKitHostEntryMakesSectorsOfAnAtariSTDisk(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "atari-st", System: protocol.System("atari-st"), Path: t.TempDir()}
	var set bytes.Buffer
	archive := zip.NewWriter(&set)
	for name, file := range map[string]string{"Game (Disk 2).ipf": "atari-st-2.ipf", "Game (Disk 1).ipf": "atari-st-1.ipf"} {
		data, err := os.ReadFile(filepath.Join("../amigatracks/testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		member, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"Game.zip": set.Bytes(), "amiga.ipf": ipfFixture(1, 0)} {
		if err := os.WriteFile(filepath.Join(root.Path, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	core, _ := hardwareZX81ContractFixture(t, false, false, "fes.computer", "fes.media.atari-st-floppy", strings.Repeat("3", 40))
	pkg, _, err := s.corePackages.Import(ctx, int64(len(core)), bytes.NewReader(core))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, game := range games {
		ids[game.RelativePath] = game.ID
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, ids["Game.zip"])
	if err != nil || len(entry.Media) != 1 {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	disk := entry.Media[0]
	if disk.Role != protocol.DiskRole || disk.Name != "Game (Disk 1).st" || len(disk.More) != 1 || disk.More[0].MediaName != "Game (Disk 2).st" {
		t.Fatalf("media=%+v", disk)
	}
	for _, id := range []string{disk.MediaID, disk.More[0].MediaID} {
		if media, err := s.CoreMedia(ctx, id); err != nil || media.Size != protocol.AtariStFloppyBytes {
			t.Fatalf("media=%+v err=%v", media, err)
		}
	}
	// The made-up disks have short tracks, which a drive for raw tracks gets.
	tracked := withManifestText(t, core, `
[[interfaces]]
id = "fes.media.atari-st-floppy-geometry"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.media.atari-st-floppy-tracks"
major = 1
minor = 0
required = false
`)
	if pkg, _, err = s.corePackages.Import(ctx, int64(len(tracked)), bytes.NewReader(tracked)); err != nil {
		t.Fatal(err)
	}
	if entry, err = s.KitHostEntry(ctx, pkg.PackageID, ids["Game.zip"]); err != nil || len(entry.Media) != 1 || len(entry.Media[0].More) != 1 || entry.Media[0].Name != "Game (Disk 1).st" {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	for _, id := range []string{entry.Media[0].MediaID, entry.Media[0].More[0].MediaID} {
		if media, err := s.CoreMedia(ctx, id); err != nil || media.Size != protocol.TrackImageBytes {
			t.Fatalf("raw tracks=%+v err=%v", media, err)
		}
	}
	var refused *protocol.APIError
	if _, err := s.KitHostEntry(ctx, pkg.PackageID, ids["amiga.ipf"]); !errors.As(err, &refused) || !refused.ForUser || !strings.Contains(refused.Message, "not an Atari ST disk") {
		t.Fatalf("an Amiga disk: %v", err)
	}
}

// A folder game's machine takes its firmware from the system's BIOS folder,
// where the games page puts it, and keeps the entry once it has firmware:
// the next start must not make a second entry that asks again.
func TestKitHostEntryTakesFirmwareFromTheBIOSFolder(t *testing.T) {
	t.Run("beside the games", func(t *testing.T) { testKitHostEntryBIOSFolder(t, false) })
	// The read of a share's BIOS folders takes longer than a menu waits.
	// The game waits for it, and doesn't ask for a file that is there.
	t.Run("on a slow share", func(t *testing.T) { testKitHostEntryBIOSFolder(t, true) })
}

func testKitHostEntryBIOSFolder(t *testing.T, slowShare bool) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "atari-st", System: protocol.System("atari-st"), Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "st-one.st"), make([]byte, protocol.AtariStFloppyBytes), 0600); err != nil {
		t.Fatal(err)
	}
	archive, firmware := hardwareZX81ContractFixture(t, true, false, "fes.computer", "fes.media.atari-st-floppy", strings.Repeat("4", 40))
	bios := filepath.Join(root.Path, catalog.BIOSFolder)
	if slowShare {
		bios = t.TempDir()
	}
	if err := os.MkdirAll(bios, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bios, "machine.rom"), firmware, 0600); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.roots = []catalog.Root{root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	pkg, _, err := s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Descriptor.ROM == nil || pkg.Descriptor.ROM.Role != protocol.FirmwareRole {
		t.Fatalf("fixture rom=%+v", pkg.Descriptor.ROM)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var disk catalog.Game
	for _, g := range games {
		if g.RelativePath == "st-one.st" {
			disk = g
		}
	}
	if slowShare {
		s.roots = append(s.roots, catalog.Root{ID: "share", System: root.System, Path: catalog.NetworkShareMountDir + "/nas/Games/Atari ST"})
		_, far := s.biosPlaces()
		c, reading := &s.shareBIOSFolders, make(chan struct{})
		c.reading, c.began = reading, time.Now().Add(-sharedBIOSWait)
		time.AfterFunc(100*time.Millisecond, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.key, c.at, c.reading = far.key(), time.Now(), nil
			c.index = biosIndex{folders: map[protocol.System][]string{root.System: {bios}}}
			close(reading)
		})
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, disk.ID)
	if err != nil {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
	bound, err := s.CoreEntryROM(ctx, entry.GameID, pkg.Descriptor.ROM.ID)
	if err != nil || bound.MediaID != fmt.Sprintf("%x", sha256.Sum256(firmware)) {
		t.Fatalf("firmware=%+v err=%v", bound, err)
	}
	again, err := s.KitHostEntry(ctx, pkg.PackageID, disk.ID)
	if err != nil || again.GameID != entry.GameID {
		t.Fatalf("again=%+v err=%v, want the same entry %s", again, err, entry.GameID)
	}
	// Turned on without a game, the computer takes the same file by its system.
	machine, err := s.KitHostMachine(ctx, pkg.PackageID, root.System, protocol.KitHostModel{})
	if err != nil || len(machine.Media) != 0 || machine.GameID == entry.GameID {
		t.Fatalf("machine=%+v err=%v", machine, err)
	}
	if bound, err = s.CoreEntryROM(ctx, machine.GameID, pkg.Descriptor.ROM.ID); err != nil || bound.MediaID != fmt.Sprintf("%x", sha256.Sum256(firmware)) {
		t.Fatalf("machine firmware=%+v err=%v", bound, err)
	}
}

// Firmware the person picks when a folder game first starts stays with the
// game's entry, and serves the machine's other games: no start asks again.
func TestKitHostEntryKeepsFirmwareThePersonPicked(t *testing.T) {
	ctx := context.Background()
	s, _ := catalogServiceFixture(t)
	s.kitHost = true
	s.uploadTimeout = time.Minute
	root := catalog.Root{ID: "atari-st", System: protocol.System("atari-st"), Path: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Path, "st-one.st"), make([]byte, protocol.AtariStFloppyBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "st-two.st"), bytes.Repeat([]byte{1}, int(protocol.AtariStFloppyBytes)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "st-three.st"), bytes.Repeat([]byte{2}, int(protocol.AtariStFloppyBytes)), 0600); err != nil {
		t.Fatal(err)
	}
	archive, firmware := hardwareZX81ContractFixture(t, true, false, "fes.computer", "fes.media.atari-st-floppy", strings.Repeat("5", 40))
	store := s.catalog.(*catalog.Store)
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	s.rootsByID = map[string]catalog.Root{root.ID: root}
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}
	pkg, _, err := s.corePackages.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var disk, second, third catalog.Game
	for _, g := range games {
		switch g.RelativePath {
		case "st-one.st":
			disk = g
		case "st-two.st":
			second = g
		case "st-three.st":
			third = g
		}
	}
	entry, err := s.KitHostEntry(ctx, pkg.PackageID, disk.ID)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := s.ImportCoreMedia(ctx, int64(len(firmware)), bytes.NewReader(firmware))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(ctx, entry.GameID, pkg.PackageID, pkg.Descriptor.ROM.ID, "", media.MediaID); err != nil {
		t.Fatal(err)
	}
	again, err := s.KitHostEntry(ctx, pkg.PackageID, disk.ID)
	if err != nil || again.GameID != entry.GameID {
		t.Fatalf("again=%+v err=%v, want the same entry %s", again, err, entry.GameID)
	}
	if bound, err := s.CoreEntryROM(ctx, again.GameID, pkg.Descriptor.ROM.ID); err != nil || bound.MediaID != media.MediaID {
		t.Fatalf("firmware=%+v err=%v", bound, err)
	}
	// The next game on the same machine takes it too.
	other, err := s.KitHostEntry(ctx, pkg.PackageID, second.ID)
	if err != nil || other.GameID == entry.GameID {
		t.Fatalf("other=%+v err=%v", other, err)
	}
	if bound, err := s.CoreEntryROM(ctx, other.GameID, pkg.Descriptor.ROM.ID); err != nil || bound.MediaID != media.MediaID {
		t.Fatalf("the second game's firmware=%+v err=%v", bound, err)
	}
	// A new choice for the first game counts from then on, although the
	// second game took the old one later.
	changed := bytes.Clone(firmware)
	changed[0] ^= 0xff
	newer, _, err := s.ImportCoreMedia(ctx, int64(len(changed)), bytes.NewReader(changed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(ctx, entry.GameID, pkg.PackageID, pkg.Descriptor.ROM.ID, media.MediaID, newer.MediaID); err != nil {
		t.Fatal(err)
	}
	last, err := s.KitHostEntry(ctx, pkg.PackageID, third.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bound, err := s.CoreEntryROM(ctx, last.GameID, pkg.Descriptor.ROM.ID); err != nil || bound.MediaID != newer.MediaID {
		t.Fatalf("the third game's firmware=%+v err=%v", bound, err)
	}
}
