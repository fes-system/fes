package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/pcdisk"
	"github.com/fes-system/fes/sources/software/protocol"
)

// shelfKitClient is a kit that keeps saved disks by identity.
type shelfKitClient struct {
	*packageLibraryClient
	saved     map[protocol.MediaRecordIdentity][]byte
	corrupt   map[protocol.MediaRecordIdentity]bool
	discarded []protocol.MediaRecordIdentity
	fail      error
	// failDiscard refuses only discards, after any copy has been made.
	failDiscard error
	// startAfterDiscard simulates another host starting the source between
	// the record discard and the library's final target check.
	startAfterDiscard string
	batches           int
}

// The first-party cores these tests make shelves for.
const (
	atariStCoreID = "fes.atari-st"
	pcxtCoreID    = "fes.pcxt-dos"
)

// testShelfFamily is the shelf of the first-party core with that drive.
func testShelfFamily(drive string) shelfFamily {
	id := map[string]string{ShelfDriveAtariSt: atariStCoreID, ShelfDrivePcxt: pcxtCoreID}[drive]
	return shelfFamily{coreID: id, drive: drive, unit: shelfDrives[drive].unit, image: shelfDrives[drive].image}
}

func savedRevision(image []byte) string {
	sum := sha256.Sum256(append([]byte("record:"), image...))
	return hex.EncodeToString(sum[:])
}

func (c *shelfKitClient) record(id protocol.MediaRecordIdentity) protocol.MediaRecord {
	image, ok := c.saved[id]
	if !ok {
		return protocol.MediaRecord{State: protocol.MediaRecordAbsent, Revision: "absent"}
	}
	if c.corrupt[id] {
		return protocol.MediaRecord{State: protocol.MediaRecordCorrupt, Revision: savedRevision(image), Bytes: int64(len(image)) + 173}
	}
	// As on a kit: changed means the saved image is not the base image.
	sum := sha256.Sum256(image)
	return protocol.MediaRecord{
		State: protocol.MediaRecordPresent, Revision: savedRevision(image), Bytes: int64(len(image)) + 173,
		Changed: hex.EncodeToString(sum[:]) != id.BaseMediaID,
	}
}

func (c *shelfKitClient) InspectMediaRecord(_ context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, error) {
	if c.fail != nil {
		return protocol.MediaRecord{}, c.fail
	}
	return c.record(id), nil
}

func (c *shelfKitClient) InspectMediaRecords(_ context.Context, ids []protocol.MediaRecordIdentity) ([]protocol.MediaRecord, error) {
	c.batches++
	if c.fail != nil {
		return nil, c.fail
	}
	out := make([]protocol.MediaRecord, len(ids))
	for i, id := range ids {
		out[i] = c.record(id)
	}
	return out, nil
}

func (c *shelfKitClient) ExportMediaRecord(_ context.Context, d protocol.MediaRecordDiscard) ([]byte, error) {
	if c.fail != nil {
		return nil, c.fail
	}
	if c.record(d.MediaRecordIdentity).Revision != d.ExpectedRevision || c.corrupt[d.MediaRecordIdentity] {
		return nil, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "saved media changed"}
	}
	return append([]byte(nil), c.saved[d.MediaRecordIdentity]...), nil
}

func (c *shelfKitClient) DiscardMediaRecord(_ context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, error) {
	if c.fail != nil {
		return protocol.MediaRecord{}, c.fail
	}
	if c.failDiscard != nil {
		return protocol.MediaRecord{}, c.failDiscard
	}
	// As on a kit: nothing is discarded while a core runs.
	if c.statusResult.State != protocol.StateIdle {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "stop the running core before discarding saved media"}
	}
	if c.record(d.MediaRecordIdentity).Revision != d.ExpectedRevision {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "saved media changed"}
	}
	delete(c.saved, d.MediaRecordIdentity)
	c.discarded = append(c.discarded, d.MediaRecordIdentity)
	if c.startAfterDiscard != "" {
		gameID := c.startAfterDiscard
		c.statusResult = protocol.Status{State: protocol.StateActive, GameID: &gameID}
	}
	return protocol.MediaRecord{State: protocol.MediaRecordAbsent, Revision: "absent"}, nil
}

type shelfFixture struct {
	s       *Service
	kit     *shelfKitClient
	store   *catalog.Store
	pkg     string
	game    catalog.CoreEntry
	gameRaw []byte
}

// newShelf is a library with one ST game disk, "Dungeon", from the games
// folder.
func newShelf(t *testing.T) shelfFixture {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	users, err := libraryuser.Open(filepath.Join(root, "user.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	kit := &shelfKitClient{
		packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}},
		saved:                map[protocol.MediaRecordIdentity][]byte{}, corrupt: map[protocol.MediaRecordIdentity]bool{},
	}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: 10 * time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, kit, WithUserLibrary(users))
	s.corePackages = packages
	raw := atariLibraryPackage(t, true, true, true)
	inspection, _, err := s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	gameRaw := bytes.Repeat([]byte{0xE5}, 737280)
	copy(gameRaw, mustBlank(t, s, inspection.PackageID))
	gameRaw[4096] = 0x42
	media, _, err := s.ImportCoreMedia(ctx, int64(len(gameRaw)), bytes.NewReader(gameRaw))
	if err != nil {
		t.Fatal(err)
	}
	game, err := s.CreateCoreMediaEntry(ctx, "Dungeon", inspection.PackageID, []catalog.SlotMedia{{Unit: protocol.AtariStFloppyUnit, Role: protocol.DiskRole, MediaID: media.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	return shelfFixture{s: s, kit: kit, store: store, pkg: inspection.PackageID, game: game, gameRaw: gameRaw}
}

// mustBlank gives a valid ST boot sector to build a game image on.
func mustBlank(t *testing.T, s *Service, pkg string) []byte {
	t.Helper()
	disk, err := s.CreateBlankAtariStDisk(context.Background(), BlankAtariStRequest{Name: "GAME"})
	if err != nil {
		t.Fatal(err)
	}
	store := s.catalog.(coreMediaCatalog)
	_, reader, err := store.OpenCoreMedia(context.Background(), disk.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f shelfFixture) list(t *testing.T) DiskShelf {
	t.Helper()
	shelf, err := f.s.DiskShelf(context.Background(), atariStCoreID)
	if err != nil {
		t.Fatal(err)
	}
	return shelf
}

func (f shelfFixture) write(entry catalog.CoreEntry, image []byte) string {
	f.kit.saved[testShelfFamily(ShelfDriveAtariSt).identity(entry)] = image
	return savedRevision(image)
}

func (f shelfFixture) media(t *testing.T, id string) []byte {
	t.Helper()
	_, reader, err := f.s.catalog.(coreMediaCatalog).OpenCoreMedia(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func apiCode(err error) protocol.ErrorCode {
	var api *protocol.APIError
	if errors.As(err, &api) {
		return api.Code
	}
	return ""
}

func TestDiskShelfListsMadeDisksAndGameDisksWithChanges(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	if shelf := f.list(t); !shelf.KeptKnown || len(shelf.Disks) != 0 {
		t.Fatalf("an unwritten game disk is on the shelf: %+v", shelf)
	}
	work, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Work disk 2", PackageID: f.pkg})
	if err != nil {
		t.Fatal(err)
	}
	if !work.Made || work.Kept != ShelfKeptNone || work.Size != 737280 || work.Title != "Work disk 2" {
		t.Fatalf("new disk %+v", work)
	}
	// The name is the library title; the volume label is what GEMDOS stores.
	image := f.media(t, work.MediaID)
	root := image[(1+2*5)*512:]
	if got := string(root[:11]); got != "WORK DISK 2" {
		t.Fatalf("volume label %q", got)
	}
	// Two new disks are two media: neither can meet the other's saved changes.
	other, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Letters", PackageID: f.pkg, Tracks: 80, Heads: 1, Sectors: 9})
	if err != nil {
		t.Fatal(err)
	}
	third, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Letters 2", PackageID: f.pkg, Tracks: 80, Heads: 1, Sectors: 9})
	if err != nil {
		t.Fatal(err)
	}
	if other.Size != 368640 || other.MediaID == third.MediaID {
		t.Fatalf("blank disks share a medium or size: %+v %+v", other, third)
	}
	if _, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Letters", PackageID: f.pkg}); apiCode(err) != protocol.CodeBadRequest || !strings.Contains(err.Error(), "already has that name") {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Odd", PackageID: f.pkg, Tracks: 40, Heads: 1, Sectors: 9}); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("bad geometry: %v", err)
	}
	// A game that was only played is saved at Stop with its image unchanged.
	// It has a saved record and is still not on the shelf.
	unwritten := f.write(f.game, append([]byte(nil), f.gameRaw...))
	if shelf := f.list(t); len(shelf.Disks) != 3 {
		t.Fatalf("a played, unwritten game disk is on the shelf: %+v", shelf)
	}
	if _, err := f.s.RevertShelfDisk(ctx, atariStCoreID, f.game.GameID, unwritten); err != nil {
		t.Fatalf("discarding an unchanged record: %v", err)
	}
	played := append([]byte(nil), f.gameRaw...)
	played[9000] = 0x17
	revision := f.write(f.game, played)
	shelf := f.list(t)
	if len(shelf.Disks) != 4 || f.kit.batches < 2 {
		t.Fatalf("shelf %+v", shelf)
	}
	titles := []string{}
	for _, disk := range shelf.Disks {
		titles = append(titles, disk.Title)
		switch disk.Title {
		case "Dungeon":
			if disk.Made || disk.Kept != ShelfKeptChanges || disk.KeptRevision != revision || disk.InDrive {
				t.Fatalf("game disk %+v", disk)
			}
		default:
			if !disk.Made || disk.Kept != ShelfKeptNone || disk.KeptRevision != "" {
				t.Fatalf("made disk %+v", disk)
			}
		}
	}
	if strings.Join(titles, "|") != "Dungeon|Letters|Letters 2|Work disk 2" {
		t.Fatalf("order %v", titles)
	}
	// A disk the kit is running is in the drive.
	running := work.GameID
	f.kit.statusResult = protocol.Status{State: protocol.StateActive, GameID: &running}
	for _, disk := range f.list(t).Disks {
		if disk.InDrive != (disk.GameID == running) {
			t.Fatalf("in drive %+v", disk)
		}
	}
	// So is a disk inserted into another game's session: the drive is bound
	// to the disk, not to the game that was launched.
	f.kit.statusResult = protocol.Status{State: protocol.StateActive, GameID: &f.game.GameID, CorePackage: &protocol.CorePackageStatus{
		MediaUnits: []protocol.MediaUnitStatus{{Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: other.GameID, BaseMediaID: other.MediaID, Revision: "absent"}}},
	}}
	inDrive := map[string]bool{}
	for _, disk := range f.list(t).Disks {
		inDrive[disk.GameID] = disk.InDrive
	}
	if !inDrive[other.GameID] || !inDrive[f.game.GameID] || inDrive[work.GameID] {
		t.Fatalf("in drive with a swapped disk: %v", inDrive)
	}
	if _, err := f.s.CopyShelfDisk(ctx, atariStCoreID, other.GameID, "Mid session"); apiCode(err) != protocol.CodeBusy {
		t.Fatalf("copy of the inserted disk: %v", err)
	}
	f.kit.statusResult = protocol.Status{State: protocol.StateIdle}
	// A launch or stop that holds admission leaves the kit unasked.
	release, err := f.s.acquireLifecycle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if held := f.list(t); held.KeptKnown || len(held.Disks) != 3 {
		t.Fatalf("shelf during a launch: %+v", held)
	}
	release()
	// A kit that cannot be asked leaves saved changes unknown, never "none":
	// only the disks made here are listed.
	f.kit.fail = &protocol.APIError{Code: protocol.CodeBusy, Message: "runtime is busy"}
	shelf = f.list(t)
	if shelf.KeptKnown || len(shelf.Disks) != 3 {
		t.Fatalf("unknown shelf %+v", shelf)
	}
	for _, disk := range shelf.Disks {
		if !disk.Made || disk.Kept != ShelfKeptUnknown {
			t.Fatalf("unknown disk %+v", disk)
		}
	}
	f.kit.fail = nil
	f.kit.corrupt[testShelfFamily(ShelfDriveAtariSt).identity(f.game)] = true
	for _, disk := range f.list(t).Disks {
		if disk.Title == "Dungeon" && (disk.Kept != ShelfKeptDamaged || disk.KeptRevision == "") {
			t.Fatalf("damaged disk %+v", disk)
		}
	}
}

func TestDiskShelfCopyRevertAndDelete(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	played := append([]byte(nil), f.gameRaw...)
	played[8192] = 0x99
	revision := f.write(f.game, played)

	// A copy is the disk as it stands, as a new disk made here.
	copied, err := f.s.CopyShelfDisk(ctx, atariStCoreID, f.game.GameID, "Dungeon save")
	if err != nil {
		t.Fatal(err)
	}
	gameSlot, _ := f.game.Slot(protocol.AtariStFloppyUnit)
	if !copied.Made || copied.Kept != ShelfKeptNone || copied.MediaID == gameSlot.MediaID || !bytes.Equal(f.media(t, copied.MediaID), played) {
		t.Fatalf("copy %+v", copied)
	}
	if len(f.kit.saved) != 1 || len(f.kit.discarded) != 0 {
		t.Fatalf("copy changed the kit: %d saved, %v discarded", len(f.kit.saved), f.kit.discarded)
	}
	if _, err := f.s.CopyShelfDisk(ctx, atariStCoreID, f.game.GameID, "Dungeon save"); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("copy under a taken name: %v", err)
	}
	// A disk with no changes copies its imported image.
	plain, err := f.s.CopyShelfDisk(ctx, atariStCoreID, copied.GameID, "Dungeon save 2")
	if err != nil || plain.MediaID != copied.MediaID {
		t.Fatalf("plain copy %+v %v", plain, err)
	}

	// Going back needs the changes the caller was shown.
	if _, err := f.s.RevertShelfDisk(ctx, atariStCoreID, f.game.GameID, strings.Repeat("0", 64)); apiCode(err) != protocol.CodeStaleRevision {
		t.Fatalf("revert of other changes: %v", err)
	}
	if _, err := f.s.RevertShelfDisk(ctx, atariStCoreID, copied.GameID, strings.Repeat("0", 64)); apiCode(err) != protocol.CodeStaleRevision {
		t.Fatalf("revert with nothing saved: %v", err)
	}
	running := f.game.GameID
	f.kit.statusResult = protocol.Status{State: protocol.StateActive, GameID: &running}
	for name, act := range map[string]func() error{
		"revert": func() error { _, err := f.s.RevertShelfDisk(ctx, atariStCoreID, f.game.GameID, revision); return err },
		"copy":   func() error { _, err := f.s.CopyShelfDisk(ctx, atariStCoreID, f.game.GameID, "Mid game"); return err },
	} {
		if err := act(); apiCode(err) != protocol.CodeBusy {
			t.Fatalf("%s of the disk in the drive: %v", name, err)
		}
	}
	f.kit.statusResult = protocol.Status{State: protocol.StateIdle}
	if len(f.kit.saved) != 1 {
		t.Fatal("a refused request changed the kit")
	}
	reverted, err := f.s.RevertShelfDisk(ctx, atariStCoreID, f.game.GameID, revision)
	if err != nil || reverted.Kept != ShelfKeptNone || reverted.Made || len(f.kit.saved) != 0 {
		t.Fatalf("revert %+v %v", reverted, err)
	}
	if entry, err := f.s.CoreEntry(ctx, f.game.GameID); err != nil {
		t.Fatalf("revert touched the library entry: %v", err)
	} else if es, _ := entry.Slot(protocol.AtariStFloppyUnit); es.MediaID != gameSlot.MediaID {
		t.Fatalf("revert touched the library entry: %+v", entry)
	}

	// Delete is for disks made here, and takes their saved changes with it.
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, f.game.GameID, ""); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("delete of a game disk: %v", err)
	}
	entry, err := f.s.CoreEntry(ctx, copied.GameID)
	if err != nil {
		t.Fatal(err)
	}
	written := f.write(entry, played)
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, copied.GameID, ""); apiCode(err) != protocol.CodeStaleRevision {
		t.Fatalf("delete without the shown changes: %v", err)
	}
	f.kit.fail = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "kit is away"}
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, copied.GameID, written); err == nil {
		t.Fatal("delete went ahead without the kit")
	}
	f.kit.fail = nil
	if _, err := f.s.CoreEntry(ctx, copied.GameID); err != nil {
		t.Fatalf("a refused delete removed the entry: %v", err)
	}
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, copied.GameID, written); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CoreEntry(ctx, copied.GameID); apiCode(err) != protocol.CodeROMNotFound {
		t.Fatalf("deleted disk remains: %v", err)
	}
	if len(f.kit.saved) != 0 {
		t.Fatalf("delete left saved changes on the kit: %v", f.kit.saved)
	}
	titles := []string{}
	for _, disk := range f.list(t).Disks {
		titles = append(titles, disk.Title)
	}
	if strings.Join(titles, "|") != "Dungeon save 2" {
		t.Fatalf("shelf after delete %v", titles)
	}
}

func TestDiskShelfRenameKeepsTheDisk(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	work, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Work", PackageID: f.pkg})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := f.s.CoreEntry(ctx, work.GameID)
	if err != nil {
		t.Fatal(err)
	}
	written := append([]byte(nil), f.media(t, work.MediaID)...)
	written[6000] = 7
	revision := f.write(entry, written)
	if _, err := f.s.RenameShelfDisk(ctx, atariStCoreID, f.game.GameID, "", "Other"); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("rename of a game disk: %v", err)
	}
	if _, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Dungeon"); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("rename onto a game: %v", err)
	}
	if _, err := f.s.CoreEntry(ctx, work.GameID); err != nil || len(f.kit.saved) != 1 {
		t.Fatalf("a refused rename changed the disk: %v", err)
	}
	// Saved changes cannot be discarded while a core runs, so a rename then
	// is refused before anything is copied.
	elsewhere := f.game.GameID
	f.kit.statusResult = protocol.Status{State: protocol.StateActive, GameID: &elsewhere}
	if _, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Letters"); apiCode(err) != protocol.CodeBusy {
		t.Fatalf("rename while a core runs: %v", err)
	}
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, work.GameID, revision); apiCode(err) != protocol.CodeBusy {
		t.Fatalf("delete while a core runs: %v", err)
	}
	if shelf := f.list(t); len(shelf.Disks) != 1 || shelf.Disks[0].GameID != work.GameID || len(f.kit.saved) != 1 {
		t.Fatalf("a refused rename left a second disk: %+v", shelf)
	}
	f.kit.statusResult = protocol.Status{State: protocol.StateIdle}
	renamed, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Letters")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Title != "Letters" || !renamed.Made || !bytes.Equal(f.media(t, renamed.MediaID), written) {
		t.Fatalf("renamed %+v", renamed)
	}
	if _, err := f.s.CoreEntry(ctx, work.GameID); apiCode(err) != protocol.CodeROMNotFound {
		t.Fatalf("old name remains: %v", err)
	}
	if len(f.kit.saved) != 0 {
		t.Fatalf("old saved changes remain: %v", f.kit.saved)
	}
	// A disk made again under a removed disk's name starts as its own
	// image, not with what the earlier disk left on the kit.
	if err := f.s.RemoveCoreEntry(ctx, renamed.GameID); err != nil {
		t.Fatal(err)
	}
	gameSlot, _ := f.game.Slot(protocol.AtariStFloppyUnit)
	leftover := protocol.MediaRecordIdentity{CoreID: atariStCoreID, GameID: renamed.GameID, BaseMediaID: gameSlot.MediaID}
	f.kit.saved[leftover] = written
	again, err := f.s.CopyShelfDisk(ctx, atariStCoreID, f.game.GameID, "Letters")
	if err != nil {
		t.Fatal(err)
	}
	if again.GameID != renamed.GameID || len(f.kit.saved) != 0 || len(f.kit.discarded) == 0 {
		t.Fatalf("copy inherited saved changes: %+v %v", again, f.kit.saved)
	}
}

// A rename is a copy and a delete. When the delete is refused after the copy
// is made, the copy is taken back: the shelf keeps one disk under its old
// name, and the new name is free for a retry.
func TestDiskShelfRenameTakesBackItsCopyWhenTheDeleteFails(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	work, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Work", PackageID: f.pkg})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := f.s.CoreEntry(ctx, work.GameID)
	if err != nil {
		t.Fatal(err)
	}
	written := append([]byte(nil), f.media(t, work.MediaID)...)
	written[6000] = 7
	revision := f.write(entry, written)
	f.kit.failDiscard = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "kit is away"}
	if _, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Letters"); err == nil {
		t.Fatal("rename succeeded although the old disk could not be deleted")
	}
	shelf := f.list(t)
	if len(shelf.Disks) != 1 || shelf.Disks[0].GameID != work.GameID || shelf.Disks[0].Title != "Work" {
		t.Fatalf("a failed rename left %+v", shelf.Disks)
	}
	f.kit.failDiscard = nil
	if renamed, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Letters"); err != nil || renamed.Title != "Letters" {
		t.Fatalf("retried rename: %+v %v", renamed, err)
	}
}

func TestDiskShelfRenameKeepsSavedImageWhenTargetStartsAfterDiscard(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	work, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "Work", PackageID: f.pkg})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := f.s.CoreEntry(ctx, work.GameID)
	if err != nil {
		t.Fatal(err)
	}
	written := append([]byte(nil), f.media(t, work.MediaID)...)
	written[6000] = 7
	revision := f.write(entry, written)
	f.s.targets = []TargetConfig{{Name: f.s.selectedTarget, Enabled: true}}
	f.kit.startAfterDiscard = work.GameID

	if _, err := f.s.RenameShelfDisk(ctx, atariStCoreID, work.GameID, revision, "Letters"); apiCode(err) != protocol.CodeBusy {
		t.Fatalf("rename after the target started: %v", err)
	}
	shelf := f.list(t)
	if len(shelf.Disks) != 2 {
		t.Fatalf("rename discarded the only copy of saved changes: %+v", shelf.Disks)
	}
	var renamed *ShelfDisk
	for i := range shelf.Disks {
		if shelf.Disks[i].Title == "Letters" {
			renamed = &shelf.Disks[i]
		}
	}
	if renamed == nil || !bytes.Equal(f.media(t, renamed.MediaID), written) {
		t.Fatalf("saved image was not retained in the copied disk: %+v", shelf.Disks)
	}
	if _, err := f.s.CoreEntry(ctx, work.GameID); err != nil {
		t.Fatalf("source entry should remain when its removal is refused: %v", err)
	}
	if len(f.kit.saved) != 0 {
		t.Fatalf("source saved record was expected to have been discarded: %v", f.kit.saved)
	}
}

// pcxtShelfPackage is a PC/XT DOS package; writable adds the floppy write
// interface a shelf disk needs.
func pcxtShelfPackage(t *testing.T, writable bool) []byte {
	t.Helper()
	manifest := pcxtDosLibraryManifest(t)
	if !writable {
		return corePackageArchiveFixture(t, manifest)
	}
	manifest = append(manifest, []byte("\n[[interfaces]]\nid = \"fes.media.pcxt-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n")...)
	return corePackageArchiveFixture(t, manifest)
}

// withPcxt adds a writable PC/XT package to the shelf fixture and, when boot
// is set, a bundled FreeDOS disk holding boot's files.
func (f shelfFixture) withPcxt(t *testing.T, boot []byte) string {
	t.Helper()
	ctx := context.Background()
	raw := pcxtShelfPackage(t, true)
	inspection, _, err := f.s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if boot != nil {
		root := t.TempDir()
		addBundledDisk(t, root, pcxtCoreID, boot)
		f.s.LoadFirmware(ctx, root, "")
	}
	return inspection.PackageID
}

// freeDOSLike is a bootable-looking DOS disk: a blank disk with a system
// file in its root and data.
func freeDOSLike(t *testing.T) []byte {
	t.Helper()
	disk, err := pcdisk.Blank("FREEDOS", [4]byte{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	copy(disk[(1+2*2)*512+32:], "KERNEL  SYS\x20")
	copy(disk[14*512:], "kernel code")
	return disk
}

func TestPcxtShelfMakesBlankAndFreeDOSDisks(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	boot := freeDOSLike(t)
	pkg := f.withPcxt(t, boot)

	blank, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "Work disk", PackageID: pkg})
	if err != nil {
		t.Fatal(err)
	}
	dos, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "FreeDOS boot disk", PackageID: pkg, Contents: ShelfContentsFreeDOS})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "FreeDOS boot disk 2", PackageID: pkg, Contents: ShelfContentsFreeDOS})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []ShelfDisk{blank, dos, again} {
		if d.Size != 368640 || !d.Made || d.Kept != ShelfKeptNone {
			t.Fatalf("new PC/XT disk %+v", d)
		}
	}
	if dos.MediaID == again.MediaID {
		t.Fatal("two FreeDOS disks share a medium")
	}
	// A FreeDOS disk is the bundled disk under its own name: the system
	// files are there, and only the label and serial differ.
	image := f.media(t, dos.MediaID)
	root := (1 + 2*2) * 512
	if string(image[root:root+11]) != "FREEDOS BOO" || !bytes.Equal(image[14*512:14*512+11], []byte("kernel code")) {
		t.Fatalf("FreeDOS disk root %q", image[root:root+44])
	}
	for i := range boot {
		if boot[i] != image[i] && !(i >= 0x27 && i < 0x36 || i >= root && i < root+11) {
			t.Fatalf("FreeDOS disk differs from the bundled disk at %#x", i)
		}
	}
	empty := f.media(t, blank.MediaID)
	if string(empty[root:root+11]) != "WORK DISK  " || bytes.Contains(empty, []byte("kernel code")) {
		t.Fatalf("blank disk root %q", empty[root:root+44])
	}
	shelf, err := f.s.DiskShelf(ctx, pcxtCoreID)
	if err != nil || len(shelf.Disks) != 3 {
		t.Fatalf("PC/XT shelf %+v %v", shelf, err)
	}
	// Saved changes are found under the PC/XT drive.
	changed := append([]byte(nil), empty...)
	changed[20*512] = 0x42
	var entry catalog.CoreEntry
	if entry, err = f.s.CoreEntry(ctx, blank.GameID); err != nil {
		t.Fatal(err)
	}
	id := testShelfFamily(ShelfDrivePcxt).identity(entry)
	if id.Unit != protocol.PcxtFloppyUnit {
		t.Fatalf("PC/XT disk keyed under unit %d", id.Unit)
	}
	f.kit.saved[id] = changed
	shelf, _ = f.s.DiskShelf(ctx, pcxtCoreID)
	for _, d := range shelf.Disks {
		if d.GameID == blank.GameID && d.Kept != ShelfKeptChanges {
			t.Fatalf("saved changes not seen: %+v", d)
		}
	}
	copied, err := f.s.CopyShelfDisk(ctx, pcxtCoreID, blank.GameID, "Work copy")
	if err != nil || !bytes.Equal(f.media(t, copied.MediaID), changed) {
		t.Fatalf("copy of a changed PC/XT disk: %+v %v", copied, err)
	}
}

func TestPcxtShelfFreeDOSNeedsTheBundledDisk(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	pkg := f.withPcxt(t, nil)
	if _, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "Boot", PackageID: pkg, Contents: ShelfContentsFreeDOS}); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("FreeDOS disk without a bundled one: %v", err)
	}
	if _, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "Work", PackageID: pkg, Contents: ShelfContentsBlank}); err != nil {
		t.Fatalf("blank disk: %v", err)
	}
}

func TestEachShelfKeepsToItsOwnComputer(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	pkg := f.withPcxt(t, freeDOSLike(t))
	st, err := f.s.NewShelfDisk(ctx, atariStCoreID, ShelfNewDisk{Title: "ST work", PackageID: f.pkg})
	if err != nil {
		t.Fatal(err)
	}
	xt, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "XT work", PackageID: pkg})
	if err != nil {
		t.Fatal(err)
	}
	// The same name may be used once per computer.
	if _, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "ST work", PackageID: pkg}); err != nil {
		t.Fatalf("a PC/XT disk named like an ST disk: %v", err)
	}
	for _, core := range []string{atariStCoreID, pcxtCoreID} {
		shelf, err := f.s.DiskShelf(ctx, core)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range shelf.Disks {
			if d.GameID == st.GameID && core != atariStCoreID || d.GameID == xt.GameID && core != pcxtCoreID {
				t.Fatalf("%s shelf lists another computer's disk %+v", core, d)
			}
		}
	}
	// A disk is reached only through its own computer's shelf.
	if _, err := f.s.CopyShelfDisk(ctx, pcxtCoreID, st.GameID, "Stolen"); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("ST disk through the PC/XT shelf: %v", err)
	}
	if err := f.s.DeleteShelfDisk(ctx, atariStCoreID, xt.GameID, ""); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("PC/XT disk through the ST shelf: %v", err)
	}
	for name, tc := range map[string]struct {
		core string
		req  ShelfNewDisk
		code protocol.ErrorCode
	}{
		"PC/XT geometry":      {pcxtCoreID, ShelfNewDisk{Title: "A", PackageID: pkg, Tracks: 80, Heads: 2, Sectors: 9}, protocol.CodeBadRequest},
		"ST FreeDOS":          {atariStCoreID, ShelfNewDisk{Title: "B", PackageID: f.pkg, Contents: ShelfContentsFreeDOS}, protocol.CodeBadRequest},
		"unknown contents":    {pcxtCoreID, ShelfNewDisk{Title: "C", PackageID: pkg, Contents: "dos"}, protocol.CodeBadRequest},
		"ST package on PC/XT": {pcxtCoreID, ShelfNewDisk{Title: "D", PackageID: f.pkg}, protocol.CodeUnsupportedOperation},
		"PC/XT package on ST": {atariStCoreID, ShelfNewDisk{Title: "E", PackageID: pkg}, protocol.CodeUnsupportedOperation},
		"no C64 package here": {"fes.c64", ShelfNewDisk{Title: "F", PackageID: pkg}, protocol.CodeUnsupportedOperation},
	} {
		if _, err := f.s.NewShelfDisk(ctx, tc.core, tc.req); apiCode(err) != tc.code {
			t.Errorf("%s: %v, want %s", name, err, tc.code)
		}
	}
	if _, err := f.s.DiskShelf(ctx, "fes.c64"); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("C64 shelf: %v", err)
	}
}

func TestPcxtShelfNeedsAWritableFloppyPackage(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	raw := pcxtShelfPackage(t, false)
	inspection, _, err := f.s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.NewShelfDisk(ctx, pcxtCoreID, ShelfNewDisk{Title: "Work", PackageID: inspection.PackageID}); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("read-only PC/XT package: %v", err)
	}
}

// A PC/XT title with no disk keeps its changes on the bundled FreeDOS disk.
// The shelf lists it once it has changes, copies it and takes it back to
// the original, and never renames or deletes it.
func TestPcxtShelfListsTheDefaultFreeDOSDiskOnceChanged(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	boot := freeDOSLike(t)
	pkg := f.withPcxt(t, boot)
	title, err := f.s.CreateCoreEntry(ctx, "PC/XT", pkg)
	if err != nil {
		t.Fatal(err)
	}
	if title.HasMedia() {
		t.Fatalf("fixture title has a disk: %+v", title)
	}
	if shelf, _ := f.s.DiskShelf(ctx, pcxtCoreID); len(shelf.Disks) != 0 {
		t.Fatalf("an unchanged default disk is on the shelf: %+v", shelf)
	}
	// Written as the launch binds it: this title, the bundled image, drive A.
	bootID := fmt.Sprintf("%x", sha256.Sum256(boot))
	id := protocol.MediaRecordIdentity{CoreID: pcxtCoreID, GameID: title.GameID, BaseMediaID: bootID, Unit: protocol.PcxtFloppyUnit}
	changed := append([]byte(nil), boot...)
	copy(changed[30*512:], "my letter")
	f.kit.saved[id] = changed
	shelf, err := f.s.DiskShelf(ctx, pcxtCoreID)
	if err != nil || len(shelf.Disks) != 1 {
		t.Fatalf("shelf %+v %v", shelf, err)
	}
	disk := shelf.Disks[0]
	if disk.GameID != title.GameID || disk.Title != "PC/XT" || disk.MediaID != bootID || disk.Made || disk.Kept != ShelfKeptChanges || disk.Size != 368640 {
		t.Fatalf("default disk %+v", disk)
	}
	copied, err := f.s.CopyShelfDisk(ctx, pcxtCoreID, title.GameID, "My letters")
	if err != nil || !bytes.Equal(f.media(t, copied.MediaID), changed) || !copied.Made {
		t.Fatalf("copy: %+v %v", copied, err)
	}
	if err := f.s.DeleteShelfDisk(ctx, pcxtCoreID, title.GameID, disk.KeptRevision); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("delete of a title's default disk: %v", err)
	}
	if _, err := f.s.RenameShelfDisk(ctx, pcxtCoreID, title.GameID, disk.KeptRevision, "Other"); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("rename of a title's default disk: %v", err)
	}
	reverted, err := f.s.RevertShelfDisk(ctx, pcxtCoreID, title.GameID, disk.KeptRevision)
	if err != nil || reverted.Kept != ShelfKeptNone {
		t.Fatalf("revert: %+v %v", reverted, err)
	}
	if _, ok := f.kit.saved[id]; ok {
		t.Fatal("revert left the saved changes")
	}
	if shelf, _ := f.s.DiskShelf(ctx, pcxtCoreID); len(shelf.Disks) != 1 || shelf.Disks[0].GameID != copied.GameID {
		t.Fatalf("after revert the shelf is %+v", shelf)
	}
	// The title itself still has no disk of its own.
	if entry, _ := f.s.CoreEntry(ctx, title.GameID); entry.HasMedia() {
		t.Fatalf("the default was saved as the title's disk: %+v", entry)
	}
}

// Home and the core screen learn which disk a diskless PC/XT starts from.
func TestComputerPackagesNameThePcxtStartDisk(t *testing.T) {
	ctx := context.Background()
	for _, bundled := range []bool{true, false} {
		f := newShelf(t)
		var boot []byte
		if bundled {
			boot = freeDOSLike(t)
		}
		pkg := f.withPcxt(t, boot)
		if _, err := f.s.CreateCoreEntry(ctx, "PC/XT", pkg); err != nil {
			t.Fatal(err)
		}
		_, packages, err := f.s.ShelfComputers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, p := range packages {
			got[p.PackageID] = p.StartDisk
		}
		want := ""
		if bundled {
			want = "Test boot disk"
		}
		if v, ok := got[pkg]; !ok || v != want || got[f.pkg] != "" {
			t.Fatalf("bundled=%v start disks %q, want %q for the PC/XT and none for the ST", bundled, got, want)
		}
	}
}

// A shelf follows the floppy a core's package declares, not its core ID: a
// core with another ID that declares the writable ST floppy gets an ST
// shelf, and a core whose packages declare no writable floppy has none.
func TestShelfFollowsTheDeclaredFloppy(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	const cloneID = "community.st-clone"
	raw := atariLibraryPackage(t, true, true, true, func(text string) string {
		return strings.ReplaceAll(text, atariStCoreID, cloneID)
	})
	inspection, _, err := f.s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Descriptor.Core.ID != cloneID {
		t.Fatalf("fixture core %q", inspection.Descriptor.Core.ID)
	}
	disk, err := f.s.NewShelfDisk(ctx, cloneID, ShelfNewDisk{Title: "Clone work", PackageID: inspection.PackageID})
	if err != nil {
		t.Fatal(err)
	}
	shelf, err := f.s.DiskShelf(ctx, cloneID)
	if err != nil {
		t.Fatal(err)
	}
	if shelf.Drive != ShelfDriveAtariSt || len(shelf.Disks) != 1 || shelf.Disks[0].GameID != disk.GameID {
		t.Fatalf("clone shelf %+v, want its own ST disk", shelf)
	}
	if st := f.list(t); st.Drive != ShelfDriveAtariSt {
		t.Fatalf("ST shelf drive %q", st.Drive)
	}
	for _, d := range f.list(t).Disks {
		if d.GameID == disk.GameID {
			t.Fatalf("ST shelf lists the clone's disk %+v", d)
		}
	}
	readOnly := atariLibraryPackage(t, true, false, false, func(text string) string {
		return strings.ReplaceAll(text, atariStCoreID, "community.st-readonly")
	})
	if _, _, err := f.s.ImportCorePackage(ctx, int64(len(readOnly)), bytes.NewReader(readOnly)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DiskShelf(ctx, "community.st-readonly"); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("read-only floppy shelf: %v", err)
	}
}

type shelfImportCounter struct {
	*catalog.Store
	imports int
}

func (c *shelfImportCounter) ImportCoreMediaStream(ctx context.Context, size int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	c.imports++
	return c.Store.ImportCoreMediaStream(ctx, size, body)
}

func TestFieldNotesDefaultTitleGetsANewDiskID(t *testing.T) {
	// The catalog disk and the suggested notebook name share a label.
	// Drawing its ID as well would reproduce the immutable template.
	image := blankC64Disk()
	bam := image[c64BAM:]
	copy(bam[144:160], "FIELD NOTES 64\xa0\xa0")
	copy(bam[162:164], "64")
	original := bytes.Clone(image)
	labelC64Disk(image, "Field Notes 64", [2]byte{6, 4})
	if string(bam[162:164]) == "64" {
		t.Fatal("the new notebook reused the catalog disk ID")
	}
	copy(bam[162:164], "64")
	if !bytes.Equal(image, original) {
		t.Fatal("the new disk ID changed other bytes")
	}
}

func TestFieldNotesRequiresTheCatalogDiskAndKeepsEachCopy(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	raw := familyCorePackage(t, "fes.c64", "c64-firmware", 36<<10, true, protocol.C64DiskWriteInterface(), protocol.C64TapeInterface())
	inspection, _, err := f.s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req := ShelfNewDisk{PackageID: inspection.PackageID, Title: "Birds", Contents: protocol.FieldNotes64}
	makeDisk := func() (ShelfDisk, error) { return f.s.NewShelfDisk(ctx, "fes.c64", req) }
	refuse := func() {
		t.Helper()
		if _, err := makeDisk(); apiCode(err) != protocol.CodeUnsupportedOperation {
			t.Fatalf("expected no usable template, got %v", err)
		}
	}
	load := func(id string, data []byte) {
		t.Helper()
		root := t.TempDir()
		addNamedBundledDisk(t, root, "fes.c64", id, data)
		f.s.LoadFirmware(ctx, "", root)
	}
	refuse()
	template := blankC64Disk()
	load(protocol.FieldNotes64, template)
	refuse()
	bam := template[c64BAM:]
	copy(bam[258:], []byte{0x82, 17, 0})
	copy(bam[261:], []byte("NOTES"))
	copy(bam[266:], bytes.Repeat([]byte{0xa0}, 11))
	bam[276] = '2'
	load(protocol.FieldNotes64, template)
	refuse()
	bam[276] = 0xa0
	copy(template[336*256:], []byte{0, 7, 1, 8, 0, 0, 0, 0})
	load("different-disk", template)
	refuse()
	load(protocol.FieldNotes64, template[:len(template)-1])
	refuse()
	load(protocol.FieldNotes64, template)
	source := fmt.Sprintf("%x", sha256.Sum256(template))

	// Each attempt has a fresh volume ID. Refusing the request after
	// importing the image would strand a new D64 on each failed retry.
	counter := &shelfImportCounter{Store: f.store}
	f.s.catalog = counter
	f.kit.healthErr = errors.New("kit offline")
	if _, err := makeDisk(); apiCode(err) != protocol.CodeMiSTerUnavailable {
		t.Fatalf("offline kit: %v", err)
	}
	f.kit.healthErr = nil
	f.kit.inspection = protocol.CoreInspection{
		PackageID: inspection.PackageID, Descriptor: inspection.Descriptor,
		CompatibilityError: &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "identity"},
	}
	if _, err := makeDisk(); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("incompatible kit: %v", err)
	}
	f.kit.inspection = protocol.CoreInspection{}
	if counter.imports != 0 {
		t.Fatalf("rejected notebook creation left %d imports", counter.imports)
	}
	first, err := makeDisk()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := makeDisk(); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("duplicate title accepted: %v", err)
	}
	if counter.imports != 1 {
		t.Fatalf("expected just one notebook import after reconnect, got %d", counter.imports)
	}
	f.s.catalog = f.store
	req.Title = "Plants"
	second, err := makeDisk()
	if err != nil {
		t.Fatal(err)
	}
	if first.MediaID == second.MediaID || first.GameID == second.GameID {
		t.Fatal("notebook copies share an identity")
	}
	// A catalog refresh can change the starter program. Existing notebooks
	// keep their original program and their own saved changes on the kit.
	saved := f.media(t, first.MediaID)
	copy(saved[337*256:], "FESNOTE1")
	id := protocol.MediaRecordIdentity{
		CoreID: "fes.c64", GameID: first.GameID, BaseMediaID: first.MediaID, Unit: protocol.C64DiskUnit,
	}
	f.kit.saved[id] = saved
	revision := savedRevision(saved)
	checkSaved := func() {
		t.Helper()
		shelf, err := f.s.DiskShelf(ctx, "fes.c64")
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range shelf.Disks {
			if d.GameID == first.GameID && d.MediaID == first.MediaID &&
				d.Kept == ShelfKeptChanges && d.KeptRevision == revision {
				return
			}
		}
		t.Fatalf("lost the saved notebook after the catalog changed: %+v", shelf.Disks)
	}
	next := bytes.Clone(template)
	const program = 336 * 256
	next[program+2] = 3
	load(protocol.FieldNotes64, next)
	req.Title = "Trees"
	third, err := makeDisk()
	if err != nil {
		t.Fatal(err)
	}
	if data := f.media(t, third.MediaID); !bytes.Equal(data[program:program+256], next[program:program+256]) {
		t.Fatal("new notebook did not get the refreshed program")
	}
	checkSaved()
	f.s.LoadFirmware(ctx, "", "")
	req.Title = "Flowers"
	refuse()
	checkSaved()
	for _, disk := range []ShelfDisk{first, second} {
		data := f.media(t, disk.MediaID)
		if disk.MediaID == source || !disk.Made || disk.Kept != ShelfKeptNone || len(data) != len(template) {
			t.Fatalf("notebook %+v", disk)
		}
		header := data[c64BAM:]
		if !bytes.Equal(header[144:160], append([]byte(strings.ToUpper(disk.Title)), bytes.Repeat([]byte{0xa0}, 16-len(disk.Title))...)) || header[162] == 0 || header[163] == 0 {
			t.Fatal("label or ID missing")
		}
		copy(header[144:160], bam[144:160])
		copy(header[162:164], bam[162:164])
		if !bytes.Equal(data, template) {
			t.Fatal("copy changed program or directory")
		}
	}
	if !bytes.Equal(template, f.media(t, source)) {
		t.Fatal("source changed")
	}
	st := ShelfNewDisk{PackageID: f.pkg, Title: "Not an ST disk", Contents: protocol.FieldNotes64}
	if _, err := f.s.NewShelfDisk(ctx, "fes.atari-st", st); apiCode(err) != protocol.CodeBadRequest {
		t.Fatal(err)
	}
	pc := ShelfNewDisk{PackageID: f.withPcxt(t, nil), Title: "Not a PC disk", Contents: protocol.FieldNotes64}
	if _, err := f.s.NewShelfDisk(ctx, pcxtCoreID, pc); apiCode(err) != protocol.CodeBadRequest {
		t.Fatal(err)
	}
}

func TestC64ShelfCreatesFresh1541Volume(t *testing.T) {
	ctx := context.Background()
	f := newShelf(t)
	raw := familyCorePackage(t, "fes.c64", "c64-firmware", 36<<10, true,
		protocol.C64DiskWriteInterface(), protocol.C64TapeInterface())
	inspection, _, err := f.s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req := ShelfNewDisk{PackageID: inspection.PackageID, Title: "My BASIC disk 64 extra"}
	disk, err := f.s.NewShelfDisk(ctx, "fes.c64", req)
	if err != nil {
		t.Fatal(err)
	}
	data := f.media(t, disk.MediaID)
	if int64(len(data)) != protocol.C64DiskBytes {
		t.Fatal(len(data))
	}
	bam := data[17*21*256:]
	if !bytes.Equal(bam[:4], []byte{18, 1, 'A', 0}) || string(bam[144:160]) != "MY BASIC DISK 64" || bam[160] != 0xa0 || string(bam[165:167]) != "2A" ||
		!bytes.Equal(bam[256:259], []byte{0, 255, 0}) {
		t.Fatalf("invalid volume or directory %x", bam[:259])
	}
	free := 0
	for track := 1; track <= 35; track++ {
		bits := bam[4*track:][:4]
		n := 0
		for sector := 0; sector < 24; sector++ {
			available := bits[1+sector/8]&(1<<(sector%8)) != 0
			want := sector < 17 || track <= 30 && sector < 18 || track <= 24 && sector < 19 || track <= 17 && sector < 21
			if available != (want && (track != 18 || sector >= 2)) {
				t.Fatalf("track %d sector %d", track, sector)
			}
			if available {
				n++
			}
		}
		if n != int(bits[0]) {
			t.Fatalf("track %d free count", track)
		}
		if track != 18 {
			free += n
		}
	}
	shelf, err := f.s.DiskShelf(ctx, "fes.c64")
	if err != nil || shelf.Drive != ShelfDriveC64 || len(shelf.Disks) != 1 || shelf.Disks[0].MediaID != disk.MediaID || free != 664 {
		t.Fatal(shelf, err, free)
	}
	entry, err := f.s.CoreEntry(ctx, disk.GameID)
	if err != nil {
		t.Fatal(err)
	}
	slots, err := f.s.readCoreEntrySlots(ctx, inspection.Descriptor, entry)
	if err != nil || len(slots) != 1 || !initialC64Disk(inspection.Descriptor, slots[0]) {
		t.Fatal(slots, err)
	}
	defer closeCoreEntryMediaList(slots)
	snapshot, err := snapshotFixedDisk(entry.GameID, slots[0], protocol.C64DiskBytes, protocol.C64DiskInterface())
	if err != nil || !bytes.Equal(snapshot.Bytes, data) || snapshot.BaseMediaID != disk.MediaID {
		t.Fatal("launch image", err)
	}
	req.Contents = ShelfContentsFreeDOS
	if _, err := f.s.NewShelfDisk(ctx, "fes.c64", req); apiCode(err) != protocol.CodeBadRequest {
		t.Fatal(err)
	}
}
