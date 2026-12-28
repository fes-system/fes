package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type defaultMediaPackageClient struct {
	*packageLibraryClient
	mediaCalls    int
	mediaBody     []byte
	mediaBinding  protocol.DevelopmentMediaBinding
	mediaStatus   protocol.Status
	mediaErr      error
	mediaDeadline time.Time
}

func (c *defaultMediaPackageClient) LoadDevelopmentMedia(ctx context.Context, _ int64, body io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	c.mediaDeadline, _ = ctx.Deadline()
	c.mediaCalls++
	c.mediaBody, _ = io.ReadAll(body)
	c.mediaBinding = binding
	return c.mediaStatus, c.mediaErr
}

func colecoLibraryPackageFixture(t *testing.T) []byte {
	return colecoLibraryPackageContractsFixture(t, "fes.simple-computer", "")
}

func colecoLibraryPackageContractsFixture(t *testing.T, abi, interfaces string) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	manifest, err := os.ReadFile(base + "manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	manifest = bytes.Replace(manifest, []byte(`id = "fes.pong"`), []byte(`id = "fes.coleco"`), 1)
	manifest = bytes.Replace(manifest, []byte(`name = "FES Pong"`), []byte(`name = "FES ColecoVision"`), 1)
	manifest = bytes.Replace(manifest, []byte(`id = "fes.simple-game"`), []byte(`id = "`+abi+`"`), 1)
	manifest = bytes.Replace(manifest, []byte(`id = "fes.gamepad"`), []byte(`id = "fes.media.blob"`), 1)
	manifest = append(manifest, []byte(interfaces)...)
	payload, err := os.ReadFile(base + "payloads/fes-fixture.rbf")
	if err != nil {
		t.Fatal(err)
	}
	return testCorePackageArchive(t, manifest, payload)
}

// slottedLibraryPackageFixture is a format-6 MiSTer port with a slot for each
// type of cartridge it takes.
func slottedLibraryPackageFixture(t *testing.T) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	manifest, err := os.ReadFile(base + "manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"format = 2", "format = 6"},
		{`id = "fes.pong"`, `id = "mister.colecovision"`},
		{`id = "fes.simple-game"`, `id = "fes.mister-shell"`},
		{`id = "fes.video.fixed-720p60"`, `id = "fes.media.blob-stream"`},
		{`id = "fes.gamepad"`, `id = "fes.media.blob"`},
	} {
		manifest = bytes.Replace(manifest, []byte(change[0]), []byte(change[1]), 1)
	}
	for i, extension := range []string{".col", ".sg"} {
		manifest = append(manifest, fmt.Sprintf(`
[[media.slots]]
id = "cartridge%d"
kind = "cartridge"
transport = "mister-ioctl"
target_index = %d
required = false
hot_swap = false
writable = false
extensions = [%q]
min_bytes = 1
max_bytes = 1048576
`, i, i+1, extension)...)
	}
	payload, err := os.ReadFile(base + "payloads/fes-fixture.rbf")
	if err != nil {
		t.Fatal(err)
	}
	return testCorePackageArchive(t, manifest, payload)
}

func testCorePackageArchive(t *testing.T, manifest, payload []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, entry := range []struct {
		name string
		data []byte
	}{{"manifest.toml", manifest}, {"core.rbf", payload}} {
		header := make([]byte, 512)
		copy(header, entry.name)
		copy(header[100:], "0000644\x00")
		copy(header[108:], "0000000\x00")
		copy(header[116:], "0000000\x00")
		copy(header[124:], fmt.Sprintf("%011o\x00", len(entry.data)))
		copy(header[136:], "00000000000\x00")
		copy(header[148:], "        ")
		header[156] = '0'
		copy(header[257:], "ustar\x00")
		copy(header[263:], "00")
		sum := 0
		for _, value := range header {
			sum += int(value)
		}
		copy(header[148:], fmt.Sprintf("%06o\x00 ", sum))
		out.Write(header)
		out.Write(entry.data)
		out.Write(make([]byte, (512-len(entry.data)%512)%512))
	}
	out.Write(make([]byte, 1024))
	return out.Bytes()
}

func newCoreEntryLaunchFixture(t *testing.T, raw []byte, title string, uploadDeadline ...time.Duration) (*Service, *defaultMediaPackageClient, catalog.CoreEntry, corepackage.Inspection) {
	return newCoreEntryLaunchFixtureAt(t, t.TempDir(), raw, title, uploadDeadline...)
}

func newInstalledPackageFixtureAt(t *testing.T, root string, raw []byte, uploadDeadline ...time.Duration) (*Service, *defaultMediaPackageClient, corepackage.Inspection) {
	t.Helper()
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, root+"/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	packages, err := corepackage.NewStore(root + "/packages")
	if err != nil {
		t.Fatal(err)
	}
	base := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}
	client := &defaultMediaPackageClient{packageLibraryClient: base}
	uploadTimeout := 10 * time.Second
	if len(uploadDeadline) != 0 {
		uploadTimeout = uploadDeadline[0]
	}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: uploadTimeout}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	inspection, created, err := s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil || !created {
		t.Fatalf("import: %v new=%v", err, created)
	}
	base.inspection = protocol.CoreInspection{PackageID: inspection.PackageID, Descriptor: inspection.Descriptor, Compatible: true}
	return s, client, inspection
}

func newCoreEntryLaunchFixtureAt(t *testing.T, root string, raw []byte, title string, uploadDeadline ...time.Duration) (*Service, *defaultMediaPackageClient, catalog.CoreEntry, corepackage.Inspection) {
	t.Helper()
	s, client, inspection := newInstalledPackageFixtureAt(t, root, raw, uploadDeadline...)
	ctx := context.Background()
	entry, err := s.CreateCoreEntry(ctx, title, inspection.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Descriptor.ABI.ID == "fes.simple-computer" {
		media := []byte("library media fixture")
		asset, _, err := s.ImportCoreMedia(ctx, int64(len(media)), bytes.NewReader(media))
		if err != nil {
			t.Fatal(err)
		}
		entry, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "blob", asset.MediaID)
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, client, entry, inspection
}

func coreEntryActiveStatus(inspection corepackage.Inspection, generation uint64, media bool) protocol.Status {
	coreID := inspection.Descriptor.Core.ID
	interfaces := []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1}}
	if media {
		interfaces = append(interfaces, protocol.RuntimeInterface{ID: "fes.media.blob", Major: 1})
	}
	return protocol.Status{
		State: protocol.StateActive, Development: true, ObservedCore: &coreID,
		CorePackage: &protocol.CorePackageStatus{
			PackageID: inspection.PackageID, Generation: generation,
			ABI:     protocol.RuntimeContract{ID: inspection.Descriptor.ABI.ID, Major: uint16(inspection.Descriptor.ABI.Major), Minor: uint16(inspection.Descriptor.ABI.Minor)},
			BuildID: inspection.Descriptor.Build.ID, ActiveInterfaces: interfaces,
			Gamepad: !media,
		},
	}
}

func TestLaunchCoreEntryLoadsSelectedMedia(t *testing.T) {
	ctx := context.Background()
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, colecoLibraryPackageFixture(t), "Coleco Graphics I")
	active := coreEntryActiveStatus(inspection, 7, true)
	client.mediaStatus = active
	client.coreLoad = func(_ context.Context, _ int64, _ io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}

	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	want := []byte("library media fixture")
	wantBinding := protocol.DevelopmentMediaBinding{PackageID: entry.PackageID, Generation: 7, Target: "dev"}
	if client.mediaCalls != 1 || !bytes.Equal(client.mediaBody, want) || client.mediaBinding != wantBinding {
		t.Fatalf("media calls=%d body=%d binding=%+v, want one exact upload binding=%+v", client.mediaCalls, len(client.mediaBody), client.mediaBinding, wantBinding)
	}
	if response.Status.GameID == nil || *response.Status.GameID != entry.GameID || response.Status.System == nil || *response.Status.System != catalog.CorePlatform {
		t.Fatalf("response status = %+v", response.Status)
	}
}

func TestLaunchCoreEntryWithoutMediaRemainsPackageOnly(t *testing.T) {
	ctx := context.Background()
	raw := libraryPackageFixture(t, "0.1.0")
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, raw, "FES Pong")
	active := coreEntryActiveStatus(inspection, 4, false)
	client.coreLoad = func(_ context.Context, _ int64, _ io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}

	if _, err := s.Launch(ctx, entry.GameID, nil); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if client.mediaCalls != 0 {
		t.Fatalf("media calls = %d, want 0", client.mediaCalls)
	}
}

func TestLaunchCoreEntryStopsAfterSelectedMediaFailure(t *testing.T) {
	ctx := context.Background()
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, colecoLibraryPackageFixture(t), "Coleco Graphics I")
	active := coreEntryActiveStatus(inspection, 8, true)
	client.mediaStatus = active
	client.mediaErr = errors.New("diagnostic media rejected")
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	client.coreLoad = func(_ context.Context, _ int64, _ io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}

	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil {
		t.Fatal("Launch succeeded after selected media failure")
	}
	if client.mediaCalls != 1 || client.stopCalls != 1 {
		t.Fatalf("media calls=%d stop calls=%d, want one each", client.mediaCalls, client.stopCalls)
	}
	if s.activeExecution != "" {
		t.Fatalf("active execution = %q after media failure cleanup", s.activeExecution)
	}
}

func TestLaunchCoreEntryReclassifiesSelectedMediaFailureAfterConfirmedStop(t *testing.T) {
	ctx := context.Background()
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, colecoLibraryPackageFixture(t), "Coleco Graphics I")
	active := coreEntryActiveStatus(inspection, 10, true)
	client.mediaStatus = active
	client.mediaErr = &protocol.APIError{Code: protocol.CodeBusy, Message: "diagnostic media rejected", Phase: "admission"}
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	client.coreLoad = func(_ context.Context, _ int64, _ io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}

	response, err := s.Launch(ctx, entry.GameID, nil)
	if err == nil {
		t.Fatal("Launch succeeded after selected media failure")
	}
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Phase != "recovery" {
		t.Fatalf("media failure = %v, want recovery-classified API error", err)
	}
	if response.Status.State != protocol.StateIdle || response.Status.CorePackage != nil || response.Status.GameID != nil || response.Status.System != nil {
		t.Fatalf("response status = %+v, want confirmed idle status", response.Status)
	}
}

func TestLaunchCoreEntryMarksRecoveryWhenSelectedMediaCleanupFails(t *testing.T) {
	ctx := context.Background()
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, colecoLibraryPackageFixture(t), "Coleco Graphics I")
	active := coreEntryActiveStatus(inspection, 9, true)
	client.mediaStatus = active
	client.mediaErr = errors.New("diagnostic media rejected")
	client.stopResult = active
	client.stopErr = errors.New("target stop unavailable")
	client.coreLoad = func(_ context.Context, _ int64, _ io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}

	response, err := s.Launch(ctx, entry.GameID, nil)
	if err == nil {
		t.Fatal("Launch succeeded after selected media and cleanup failures")
	}
	if client.mediaCalls != 1 || client.stopCalls != 1 {
		t.Fatalf("media calls=%d stop calls=%d, want one each", client.mediaCalls, client.stopCalls)
	}
	if s.plays[s.selectedTarget].packageRejection == nil || response.Status.LastError == nil || response.Status.LastError.Phase != "recovery" {
		t.Fatalf("launch did not publish recovery marker: status=%+v rejection=%v", response.Status, s.plays[s.selectedTarget].packageRejection)
	}
	status, statusErr := s.Status(ctx)
	if statusErr != nil || status.LastError == nil || status.LastError.Phase != "recovery" || status.GameID != nil || status.System != nil {
		t.Fatalf("status hid pending recovery: %+v %v", status, statusErr)
	}

	client.stopErr = nil
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	if status, err = s.Stop(ctx); err != nil || status.State != protocol.StateIdle || s.plays[s.selectedTarget].packageRejection != nil {
		t.Fatalf("recovery retry: %+v %v rejection=%v", status, err, s.plays[s.selectedTarget].packageRejection)
	}
}

func TestSavedZx81BlobRoleUsesTheCassetteUnit(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	body := []byte("saved-zx81")
	media, _, err := store.ImportCoreMediaStream(ctx, int64(len(body)), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	descriptor := corepackage.Descriptor{ABI: corepackage.Contract{ID: "fes.computer", Major: 1},
		Interfaces: []corepackage.Interface{{ID: "fes.media.zx81-tape", Major: 1, Required: true}}}
	s := &Service{catalog: store}
	for _, role := range []string{"blob", protocol.CassetteRole} {
		opened, err := s.readCoreEntrySlots(ctx, descriptor, catalog.CoreEntry{Media: []catalog.SlotMedia{{Unit: protocol.Zx81TapeUnit, Role: role, MediaID: media.MediaID}}})
		if err != nil || len(opened) != 1 || opened[0].unit == nil || *opened[0].unit != protocol.Zx81TapeUnit || opened[0].size != int64(len(body)) {
			t.Fatalf("role %s: %+v %v", role, opened, err)
		}
		if err := opened[0].Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// pcxtLaunchBody launches a PC/XT title and returns what the host sent the
// kit. The fake kit refuses the load, so nothing runs.
func pcxtLaunchBody(t *testing.T, boot []byte) ([]byte, catalog.CoreEntry) {
	t.Helper()
	s, client, entry, _ := newCoreEntryLaunchFixture(t, pcxtShelfPackage(t, true), "PC/XT")
	if boot != nil {
		root := t.TempDir()
		addBundledDisk(t, root, pcxtCoreID, boot)
		s.LoadFirmware(context.Background(), root, "")
	}
	var body []byte
	client.coreLoad = func(_ context.Context, _ int64, r io.Reader) (protocol.Status, error) {
		body, _ = io.ReadAll(r)
		return protocol.Status{}, errors.New("test kit loads nothing")
	}
	_, _ = s.Launch(context.Background(), entry.GameID, nil)
	if body == nil {
		t.Fatal("nothing was sent to the kit")
	}
	return body, entry
}

func TestPcxtTitleWithoutADiskStartsFromTheBundledFreeDOSDisk(t *testing.T) {
	boot := freeDOSLike(t)
	body, entry := pcxtLaunchBody(t, boot)
	staged, err := corepackage.StagePcxtInitialInput(context.Background(), t.TempDir(), body)
	if err != nil {
		t.Fatalf("the launch carried no initial disk: %v", err)
	}
	defer staged.Cleanup()
	disk, err := os.ReadFile(staged.InitialMedia.Path)
	if err != nil || !bytes.Equal(disk, boot) {
		t.Fatalf("initial disk is not the bundled one: %v", err)
	}
	// What the computer writes is kept for this title against the bundled image.
	if staged.InitialMedia.GameID != entry.GameID || staged.InitialMedia.BaseMediaID != fmt.Sprintf("%x", sha256.Sum256(boot)) {
		t.Fatalf("binding %+v", staged.InitialMedia)
	}
	// Nothing about the title was saved: the default stays derived.
	if entry.HasMedia() {
		t.Fatal("fixture title has a disk")
	}
}

func TestPcxtTitleWithoutADiskOrABundledOneStartsEmpty(t *testing.T) {
	body, _ := pcxtLaunchBody(t, nil)
	if _, err := corepackage.StagePcxtInitialInput(context.Background(), t.TempDir(), body); err == nil {
		t.Fatal("a launch with no disk to give carried an initial disk")
	}
}

// The kit answers a diskless PC/XT launch with the bundled disk in drive A,
// bound to the title, and the host accepts that as the launch it asked for.
func TestPcxtTitleWithoutADiskLaunchesOnTheBundledFreeDOSDisk(t *testing.T) {
	boot := freeDOSLike(t)
	bootID := fmt.Sprintf("%x", sha256.Sum256(boot))
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, pcxtShelfPackage(t, true), "PC/XT")
	root := t.TempDir()
	addBundledDisk(t, root, pcxtCoreID, boot)
	s.LoadFirmware(context.Background(), root, "")
	active := func(base string) protocol.Status {
		status := coreEntryActiveStatus(inspection, 3, false)
		cp := status.CorePackage
		cp.CoreID, cp.PersistenceMode = pcxtCoreID, "persistent"
		cp.ActiveInterfaces = []protocol.RuntimeInterface{{ID: protocol.PcxtFloppyInterface().ID, Major: 1}, {ID: protocol.PcxtFloppyWriteInterface().ID, Major: 1}}
		cp.MediaUnits = []protocol.MediaUnitStatus{{
			Unit: protocol.PcxtFloppyUnit, Interface: protocol.PcxtFloppyInterface(), MinBytes: 368640, MaxBytes: 368640, ChunkBytes: 512,
			State: protocol.MediaUnitReady, Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: entry.GameID, BaseMediaID: base, Revision: "absent"},
		}}
		return status
	}
	for _, tc := range []struct {
		name, base string
		ok         bool
	}{
		{"bound to the bundled disk", bootID, true},
		{"bound to another disk", strings.Repeat("e", 64), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := active(tc.base)
			client.coreLoad = func(_ context.Context, _ int64, r io.Reader) (protocol.Status, error) {
				_, _ = io.Copy(io.Discard, r)
				client.statusResult = status
				return status, nil
			}
			client.statusResult = protocol.Status{State: protocol.StateIdle}
			response, err := s.Launch(context.Background(), entry.GameID, nil)
			if tc.ok && (err != nil || response.Status.GameID == nil || *response.Status.GameID != entry.GameID) {
				t.Fatalf("Launch: %+v %v", response.Status, err)
			}
			if !tc.ok && err == nil {
				t.Fatal("a kit holding another disk was accepted as this launch")
			}
			_, _ = s.Stop(context.Background())
		})
	}
}
