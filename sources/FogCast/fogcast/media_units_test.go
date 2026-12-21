package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type mediaUnitServiceClient struct {
	fakeServiceClient
	inserts, ejects int
	inserted        []byte
	binding         protocol.MediaUnitBinding
	insertErr       error
	// state is reported for unit 0 after each operation.
	after func(state string) protocol.Status
}

func (c *mediaUnitServiceClient) InsertMedia(_ context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.inserts++
	c.binding = b
	c.inserted, _ = io.ReadAll(body)
	if c.insertErr != nil || int64(len(c.inserted)) != size {
		return c.statusResult, errors.Join(c.insertErr, errors.New("insert failed"))
	}
	c.statusResult = c.after("ready")
	return c.statusResult, nil
}

func (c *mediaUnitServiceClient) EjectMedia(_ context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.ejects++
	c.binding = b
	c.statusResult = c.after("empty")
	return c.statusResult, nil
}

func computerSessionStatus(id string, generation uint64, state string) protocol.Status {
	return protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID: id, Generation: generation, ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}, {ID: "fes.media.apple2-floppy", Major: 1}},
		MediaUnits:       []protocol.MediaUnitStatus{{Unit: 0, Interface: protocol.Apple2FloppyInterface(), MinBytes: 143360, MaxBytes: 143360, ChunkBytes: 512, State: state}},
	}}
}

func TestLiveZx81TapeInsertAndEjectUseTheTapeUnit(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tape := []byte("zx81-program")
	media, _, err := store.ImportCoreMediaStream(ctx, int64(len(tape)), bytes.NewReader(tape))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	iface := protocol.Zx81TapeInterface()
	statusForState := func(state string) protocol.Status {
		return protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
			PackageID: id, Generation: 4, ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{{ID: iface.ID, Major: 1}},
			MediaUnits: []protocol.MediaUnitStatus{{Unit: 0, Interface: iface, MinBytes: 1, MaxBytes: 16384,
				ChunkBytes: 512, State: state}},
		}}
	}
	client := &mediaUnitServiceClient{fakeServiceClient: fakeServiceClient{statusResult: statusForState("empty")}, after: statusForState}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.activeExecution = ExecutionFPGANative
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 4, Target: "dev"}
	if _, err := s.ReplaceLiveMedia(ctx, protocol.Zx81TapeUnit, media.MediaID, "maze.p", b); err != nil || client.inserts != 1 || !bytes.Equal(client.inserted, tape) {
		t.Fatalf("insert err=%v calls=%d bytes=%d", err, client.inserts, len(client.inserted))
	}
	if _, err := s.ClearLiveMedia(ctx, protocol.Zx81TapeUnit, b); err != nil || client.ejects != 1 || client.binding.Unit != protocol.Zx81TapeUnit {
		t.Fatalf("eject err=%v calls=%d binding=%+v", err, client.ejects, client.binding)
	}
}

func TestLiveDiskInsertAndEjectUseTheFloppyUnit(t *testing.T) {
	for _, disk := range []struct {
		iface protocol.RuntimeContract
		size  int64
		name  string
	}{{protocol.Apple2FloppyInterface(), protocol.Apple2FloppyBytes, "DOS33.DSK"},
		{protocol.C64DiskInterface(), protocol.C64DiskBytes, "GAME.D64"},
		{protocol.AtariStFloppyInterface(), protocol.AtariStFloppyBytes, "GAME.ST"},
		{protocol.PcxtFloppyInterface(), protocol.PcxtFloppyBytes, "DOS.IMG"}} {
		t.Run(disk.name, func(t *testing.T) { testLiveDiskInsertAndEject(t, disk.iface, disk.size, disk.name) })
	}
}

func TestSameSizeDiskFormatsCannotCrossActiveUnits(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	disk := bytes.Repeat([]byte{0x96}, int(protocol.PcxtFloppyBytes))
	media, _, err := store.ImportCoreMediaStream(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		iface protocol.RuntimeContract
		name  string
	}{
		{protocol.PcxtFloppyInterface(), "disk.st"},
		{protocol.AtariStFloppyInterface(), "disk.img"},
	} {
		status := computerSessionStatus(id, 4, "ready")
		status.CorePackage.ABI.Minor = 1
		status.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{{ID: tc.iface.ID, Major: 1}}
		unit := protocol.MediaUnitStatus{Interface: tc.iface, MinBytes: 368640, MaxBytes: 368640, ChunkBytes: 512, State: "ready"}
		if tc.iface == protocol.AtariStFloppyInterface() {
			unit.MinBytes, unit.MaxBytes = uint32(protocol.AtariStFloppyGeometryMinBytes), uint32(protocol.AtariStFloppyGeometryMaxBytes)
			status.CorePackage.ActiveInterfaces = append(status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.AtariStFloppyGeometryInterface().ID, Major: 1})
		}
		status.CorePackage.MediaUnits = []protocol.MediaUnitStatus{unit}
		client := &mediaUnitServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status}}
		s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
		s.activeExecution = ExecutionFPGANative
		binding := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 4, Target: "dev"}
		if _, err := s.ReplaceLiveMedia(ctx, 0, media.MediaID, tc.name, binding); err == nil || client.inserts != 0 {
			t.Fatalf("%s admitted on %s: err=%v calls=%d", tc.name, tc.iface.ID, err, client.inserts)
		}
	}
}

func testLiveDiskInsertAndEject(t *testing.T, iface protocol.RuntimeContract, size int64, name string) {
	t.Helper()
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	disk := bytes.Repeat([]byte{0x96}, int(size))
	media, _, err := store.ImportCoreMediaStream(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	short, _, err := store.ImportCoreMediaStream(ctx, 1024, bytes.NewReader(disk[:1024]))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	statusForState := func(state string) protocol.Status {
		status := computerSessionStatus(id, 4, state)
		if iface == protocol.PcxtFloppyInterface() {
			status.CorePackage.ABI.Minor = 1
		}
		status.CorePackage.ActiveInterfaces[1] = protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor}
		status.CorePackage.MediaUnits[0] = protocol.MediaUnitStatus{Interface: iface,
			MinBytes: uint32(size), MaxBytes: uint32(size), ChunkBytes: 512, State: state}
		return status
	}
	client := &mediaUnitServiceClient{fakeServiceClient: fakeServiceClient{statusResult: statusForState("empty")},
		after: statusForState}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.activeExecution = ExecutionFPGANative
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 4, Target: "dev"}
	got, err := s.ReplaceLiveMedia(ctx, 0, media.MediaID, name, b)
	if err != nil || client.inserts != 1 || !bytes.Equal(client.inserted, disk) || client.binding.Unit != 0 || client.binding.Generation != 4 {
		t.Fatalf("insert err=%v calls=%d binding=%+v", err, client.inserts, client.binding)
	}
	if unit, ok := protocol.MediaUnit(got.CorePackage, 0); !ok || unit.State != "ready" {
		t.Fatalf("status %+v", got.CorePackage)
	}
	for name, call := range map[string]func() error{
		"wrong size": func() error { _, err := s.ReplaceLiveMedia(ctx, 0, short.MediaID, name, b); return err },
		"prodos":     func() error { _, err := s.ReplaceLiveMedia(ctx, 0, media.MediaID, "game.po", b); return err },
		"stale generation": func() error {
			_, err := s.ReplaceLiveMedia(ctx, 0, media.MediaID, name, protocol.DevelopmentMediaBinding{PackageID: id, Generation: 3, Target: "dev"})
			return err
		},
	} {
		if err := call(); err == nil || client.inserts != 1 {
			t.Fatalf("%s accepted: %v calls=%d", name, err, client.inserts)
		}
	}
	cleared, err := s.ClearLiveMedia(ctx, 0, b)
	if err != nil || client.ejects != 1 || client.binding.Unit != 0 {
		t.Fatalf("eject err=%v calls=%d", err, client.ejects)
	}
	if unit, ok := protocol.MediaUnit(cleared.CorePackage, 0); !ok || unit.State != "empty" {
		t.Fatalf("eject status %+v", cleared.CorePackage)
	}
	// A ZX81 tape name never reaches the disk unit.
	if _, err := s.ReplaceLiveMedia(ctx, 0, media.MediaID, "maze.p", b); err == nil || client.inserts != 1 {
		t.Fatal("tape name inserted into a disk unit")
	}
}

func TestScopedDiskInsertAndEjectReachBoundKitWhenForegroundKitUnavailable(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	disk := bytes.Repeat([]byte{0x96}, 143360)
	media, _, err := store.ImportCoreMediaStream(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	clientA := &mediaUnitServiceClient{fakeServiceClient: fakeServiceClient{healthResult: protocol.Health{APIVersion: "v1"}, statusResult: computerSessionStatus(id, 4, "empty")},
		after: func(state string) protocol.Status { return computerSessionStatus(id, 4, state) }}
	service := &Service{catalog: store, uploadTimeout: time.Second, activeExecution: ExecutionFPGANative,
		selectedTarget: "kit-b", activeTarget: "kit-b", targets: []TargetConfig{{Name: "kit-a", Enabled: true, TargetID: "id-a"}, {Name: "kit-b", Enabled: true, TargetID: "id-b"}},
		targetClients: map[string]serviceClient{"kit-a": clientA, "kit-b": &fakeServiceClient{healthErr: errors.New("B unavailable")}}}
	binding := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 4, Target: "kit-a", TargetID: "id-a"}
	if _, err := service.ReplaceLiveMedia(ctx, protocol.Apple2FloppyUnit, media.MediaID, "DOS33.DSK", binding); err != nil {
		t.Fatalf("insert on bound A: %v", err)
	}
	if _, err := service.ClearLiveMedia(ctx, protocol.Apple2FloppyUnit, binding); err != nil {
		t.Fatalf("eject on bound A: %v", err)
	}
	if clientA.inserts != 1 || clientA.ejects != 1 {
		t.Fatalf("A inserts=%d ejects=%d", clientA.inserts, clientA.ejects)
	}
}

func apple2DiskLaunchFixture(t *testing.T) (*Service, *mediaUnitLaunchClient, catalog.CoreEntry, []byte) {
	return diskLaunchFixture(t, protocol.Apple2FloppyInterface(), protocol.Apple2FloppyBytes)
}

func diskLaunchFixture(t *testing.T, iface protocol.RuntimeContract, size int64) (*Service, *mediaUnitLaunchClient, catalog.CoreEntry, []byte) {
	t.Helper()
	ctx := context.Background()
	archive, firmware := apple2LibraryPackageFixture(t, true, func(s string) string {
		if iface == protocol.AtariStFloppyInterface() {
			return strings.NewReplacer("fes.apple2", "fes.atari-st", "apple2-firmware", "atari-st-firmware",
				"fes.media.apple2-floppy", iface.ID, "fes.expansion.apple2-bus", "fes.expansion.atari-st-bus").Replace(s)
		}
		return s
	})
	s, base, entry, inspection := newCoreEntryLaunchFixture(t, archive, "Apple II", time.Minute)
	client := &mediaUnitLaunchClient{defaultMediaPackageClient: base}
	s.targetClients[s.selectedTarget] = client
	rom, _, err := s.ImportCoreMedia(ctx, int64(len(firmware)), bytes.NewReader(firmware))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, inspection.Descriptor.ROM.ID, "", rom.MediaID); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	base.coreLoad = func(ctx context.Context, inputSize int64, body io.Reader) (protocol.Status, error) {
		staged, err := corepackage.StageROMInput(ctx, root, inputSize, body)
		if err != nil {
			return protocol.Status{}, err
		}
		defer staged.Cleanup()
		status := apple2ActiveStatus(inspection, 9)
		if iface == protocol.AtariStFloppyInterface() {
			status.CorePackage.ActiveInterfaces[1].ID = "fes.expansion.atari-st-bus"
			status.CorePackage.ActiveInterfaces[4] = protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor}
			status.CorePackage.MediaUnits[0] = protocol.MediaUnitStatus{Interface: iface, MinBytes: uint32(size), MaxBytes: uint32(size), ChunkBytes: 512, State: "empty"}
		}
		status.CorePackage.ROMLink = staged.ROMLink
		base.statusResult = status
		return status, nil
	}
	return s, client, entry, bytes.Repeat([]byte{0x5a}, int(size))
}

type mediaUnitLaunchClient struct {
	*defaultMediaPackageClient
	inserts        int
	libraryCalls   int
	libraryBinding protocol.LibraryMediaBinding
	libraryErr     error
	saveCalls      int
	saveErr        error
	inserted       []byte
	fail           bool
}

func (c *mediaUnitLaunchClient) InsertMedia(_ context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.inserts++
	c.inserted, _ = io.ReadAll(body)
	if c.fail {
		return c.statusResult, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "media transfer failed", Phase: "transport"}
	}
	status := c.statusResult
	pkg := *status.CorePackage
	pkg.MediaUnits = append([]protocol.MediaUnitStatus(nil), pkg.MediaUnits...)
	pkg.MediaUnits[0].State = "ready"
	status.CorePackage = &pkg
	c.statusResult = status
	return status, nil
}

func (c *mediaUnitLaunchClient) InsertLibraryMedia(ctx context.Context, size int64, body io.Reader, b protocol.LibraryMediaBinding) (protocol.Status, error) {
	if !b.Valid() {
		return protocol.Status{}, protocol.MediaUnitRequestError()
	}
	c.libraryCalls++
	c.libraryBinding = b
	if c.libraryErr != nil {
		return c.statusResult, c.libraryErr
	}
	return c.InsertMedia(ctx, size, body, b.MediaUnitBinding)
}
func (c *mediaUnitLaunchClient) SaveMedia(context.Context, protocol.MediaUnitBinding) (protocol.Status, error) {
	c.saveCalls++
	if c.saveErr != nil {
		return c.statusResult, c.saveErr
	}
	return c.statusResult, nil
}

func (c *mediaUnitLaunchClient) EjectMedia(context.Context, protocol.MediaUnitBinding) (protocol.Status, error) {
	return c.statusResult, errors.New("unexpected eject")
}

func TestLibraryDiskIsSelectedExactlyAndInsertedAfterStart(t *testing.T) {
	for _, disk := range []struct {
		iface protocol.RuntimeContract
		size  int64
	}{{protocol.Apple2FloppyInterface(), protocol.Apple2FloppyBytes}, {protocol.AtariStFloppyInterface(), protocol.AtariStFloppyBytes}} {
		t.Run(disk.iface.ID, func(t *testing.T) { testLibraryDiskIsSelectedExactlyAndInsertedAfterStart(t, disk.iface, disk.size) })
	}
}

func testLibraryDiskIsSelectedExactlyAndInsertedAfterStart(t *testing.T, iface protocol.RuntimeContract, size int64) {
	t.Helper()
	ctx := context.Background()
	s, client, entry, disk := diskLaunchFixture(t, iface, size)
	short, _, err := s.ImportCoreMedia(ctx, 1024, bytes.NewReader(disk[:1024]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", protocol.DiskRole, short.MediaID); err == nil {
		t.Fatal("short disk selected")
	}
	image, _, err := s.ImportCoreMedia(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "blob", image.MediaID); err == nil {
		t.Fatal("disk selected as startup blob")
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", protocol.DiskRole, image.MediaID); err != nil {
		t.Fatal(err)
	}
	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil || client.inserts != 1 || client.mediaCalls != 0 || !bytes.Equal(client.inserted, disk) {
		t.Fatalf("launch err=%v inserts=%d legacy=%d", err, client.inserts, client.mediaCalls)
	}
	if iface == protocol.AtariStFloppyInterface() {
		if client.libraryCalls != 1 || client.libraryBinding.GameID != entry.GameID || client.libraryBinding.BaseMediaID != image.MediaID {
			t.Fatal("ST library binding not explicit", client.libraryBinding)
		}
	} else if client.libraryCalls != 0 {
		t.Fatal("other disks entered ST persistence")
	}
	if unit, ok := protocol.MediaUnit(response.Status.CorePackage, 0); !ok || unit.State != "ready" ||
		response.Status.GameID == nil || *response.Status.GameID != entry.GameID {
		t.Fatalf("session %+v", response.Status)
	}
}

func TestLibraryDiskInsertFailureStopsTheLaunch(t *testing.T) {
	ctx := context.Background()
	s, client, entry, disk := apple2DiskLaunchFixture(t)
	image, _, err := s.ImportCoreMedia(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", protocol.DiskRole, image.MediaID); err != nil {
		t.Fatal(err)
	}
	client.fail = true
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil || client.inserts != 1 || client.stopCalls == 0 {
		t.Fatalf("failed insert err=%v inserts=%d stops=%d", err, client.inserts, client.stopCalls)
	}
}

func TestLibraryDiskLiveInsertAndSaveKeepIdentityAndImmutableBase(t *testing.T) {
	ctx := context.Background()
	s, client, entry, disk := diskLaunchFixture(t, protocol.AtariStFloppyInterface(), protocol.AtariStFloppyBytes)
	base, _, err := s.ImportCoreMedia(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtariStFloppyUnit, "", protocol.DiskRole, base.MediaID); err != nil {
		t.Fatal(err)
	}
	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil {
		t.Fatal(err)
	}
	dev := s.libraryDevelopmentMediaBinding(*response.Status.CorePackage)
	b := protocol.LibraryMediaBinding{MediaUnitBinding: protocol.MediaUnitBinding{PackageID: dev.PackageID, Generation: dev.Generation, Unit: 0, Target: dev.Target, TargetID: dev.TargetID}, GameID: entry.GameID, BaseMediaID: base.MediaID}
	if _, err = s.InsertLibraryDisk(ctx, b); err != nil || client.libraryCalls != 2 {
		t.Fatal(err, client.libraryCalls)
	}
	wrong := b
	wrong.BaseMediaID = strings.Repeat("a", 64)
	if _, err = s.InsertLibraryDisk(ctx, wrong); err == nil || client.libraryCalls != 2 {
		t.Fatal("wrong selected base dispatched")
	}
	client.statusResult.CorePackage.ActiveInterfaces = append(client.statusResult.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.AtariStFloppyWriteInterface().ID, Major: 1})
	client.statusResult.CorePackage.PersistenceMode = "persistent"
	client.statusResult.CorePackage.MediaUnits[0].Persistence = &protocol.MediaDataStatus{Mode: "persistent", GameID: b.GameID, BaseMediaID: b.BaseMediaID, Revision: strings.Repeat("c", 64)}
	if got, err := s.SaveMedia(ctx, b.MediaUnitBinding); err != nil || client.saveCalls != 1 || got.GameID == nil || *got.GameID != entry.GameID {
		t.Fatal(err, got)
	}
	client.saveErr = &protocol.APIError{Code: protocol.CodeSaveFailed, Message: "publication failed", Phase: "save"}
	if _, err = s.SaveMedia(ctx, b.MediaUnitBinding); err == nil {
		t.Fatal("save failure accepted")
	}
	if client.statusResult.CorePackage.MediaUnits[0].Persistence.GameID != entry.GameID {
		t.Fatal("save failure lost binding")
	}
	store := s.catalog.(coreMediaCatalog)
	_, reader, err := store.OpenCoreMedia(ctx, base.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	actual, _ := io.ReadAll(reader)
	if !bytes.Equal(actual, disk) {
		t.Fatal("catalog base changed")
	}
}
