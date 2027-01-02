package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cdMachineClient struct {
	*defaultMediaPackageClient
	staged   map[string][]byte
	binding  protocol.LibraryMachineBinding
	older    bool
	loads    int
	inserts  int
	ejects   int
	lastSize int64
}

func (c *cdMachineClient) DiskImage(_ context.Context, sha string) (protocol.DiskImageStatus, error) {
	data, ok := c.staged[sha]
	return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(data)), Staged: ok}, nil
}

func (c *cdMachineClient) StageDiskImage(_ context.Context, sha string, _ int64, r io.Reader) (protocol.DiskImageStatus, error) {
	data, _ := io.ReadAll(r)
	c.staged[sha] = data
	return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func (c *cdMachineClient) LoadLibraryMachineCore(_ context.Context, _ int64, _ io.Reader, id string, b protocol.LibraryMachineBinding) (protocol.Status, error) {
	c.loads++
	c.binding = b
	no := false
	cdState := protocol.MediaUnitEmpty
	if b.CD != nil && !c.older {
		cdState = protocol.MediaUnitReady
	}
	units := []protocol.MediaUnitStatus{
		{Unit: 0, Interface: protocol.AtaDiskInterface(), MinBytes: uint32(protocol.AtaDiskMinBytes), MaxBytes: uint32(protocol.AtaDiskMaxBytes),
			ChunkBytes: protocol.AtaDiskChunkBytes, State: protocol.MediaUnitEmpty, Saveable: &no},
		{Unit: protocol.AtapiCdUnit, Interface: protocol.AtapiCdInterface(), MinBytes: uint32(protocol.AtapiCdMinBytes),
			MaxBytes: uint32(protocol.AtapiCdMaxBytes), ChunkBytes: protocol.AtapiCdSectorBytes, State: cdState, Saveable: &no},
	}
	interfaces := []protocol.RuntimeInterface{}
	for _, i := range []protocol.RuntimeContract{protocol.AtaDiskInterface(), protocol.AtapiCdInterface(),
		protocol.PersistenceWordsInterface(), protocol.Pc386MachineInterface()} {
		interfaces = append(interfaces, protocol.RuntimeInterface{ID: i.ID, Major: i.Major, Minor: i.Minor})
	}
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID: id, Generation: 7, CoreID: "fes.pc386", BuildID: "0123456789abcdef0123456789abcdef", ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		PersistenceMode: "persistent", ActiveInterfaces: interfaces, MediaUnits: units}}
	c.statusResult = status
	return status, nil
}

func (c *cdMachineClient) InsertMedia(_ context.Context, size int64, r io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.inserts++
	c.lastSize = size
	_, _ = io.ReadAll(r)
	status := c.statusResult
	units := append([]protocol.MediaUnitStatus(nil), status.CorePackage.MediaUnits...)
	for i := range units {
		if units[i].Unit == b.Unit {
			units[i].State = protocol.MediaUnitReady
		}
	}
	pkg := *status.CorePackage
	pkg.MediaUnits = units
	status.CorePackage = &pkg
	c.statusResult = status
	return status, nil
}

func (c *cdMachineClient) EjectMedia(_ context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.ejects++
	status := c.statusResult
	units := append([]protocol.MediaUnitStatus(nil), status.CorePackage.MediaUnits...)
	for i := range units {
		if units[i].Unit == b.Unit {
			units[i].State = protocol.MediaUnitEmpty
		}
	}
	pkg := *status.CorePackage
	pkg.MediaUnits = units
	status.CorePackage = &pkg
	c.statusResult = status
	return status, nil
}

func pc386CdPackage(t *testing.T) []byte {
	t.Helper()
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := strings.ReplaceAll(string(manifest), "fes.pong", "fes.pc386")
	m = strings.ReplaceAll(m, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0", "id = \"fes.computer\"\nmajor = 1\nminor = 1")
	m = strings.ReplaceAll(m, "id = \"fes.gamepad\"", "id = \"fes.keyboard.hid\"")
	for _, id := range []string{"fes.audio.pcm-s16-stereo-48k", "fes.mouse.relative", "fes.persistence.words", "fes.pc386.machine",
		"fes.rtc.wall-clock", "fes.memory.hps-ddr", "fes.media.ata-disk", "fes.media.atapi-cd"} {
		m += "\n[[interfaces]]\nid = \"" + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n"
	}
	return corePackageArchiveFixture(t, []byte(m))
}

func TestPc386CdEntryLaunchAndLiveSwap(t *testing.T) {
	for _, older := range []bool{false, true} {
		ctx := context.Background()
		s, base, entry, _ := newCoreEntryLaunchFixture(t, pc386CdPackage(t), "Descent", time.Minute)
		client := &cdMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}, older: older}
		s.targetClients[s.selectedTarget] = client
		iso := bytes.Repeat([]byte{0xcd}, 4096)
		media, _, err := s.ImportCdMedia(ctx, int64(len(iso)), bytes.NewReader(iso))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtapiCdUnit, "", protocol.CDRole, media.MediaID); err != nil {
			t.Fatal(err)
		}
		resp, err := s.Launch(ctx, entry.GameID, nil)
		if client.loads != 1 || client.binding.CD == nil ||
			*client.binding.CD != (protocol.StagedCD{SHA256: media.MediaID, Size: 4096}) ||
			!bytes.Equal(client.staged[media.MediaID], iso) {
			t.Fatalf("older=%v binding=%+v", older, client.binding)
		}
		if older {
			if err == nil || !strings.Contains(err.Error(), "update the FES software") || client.stopCalls == 0 {
				t.Fatalf("older kit: err=%v stops=%d", err, client.stopCalls)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}

		dev := s.libraryDevelopmentMediaBinding(*resp.Status.CorePackage)
		b := protocol.MediaUnitBinding{PackageID: dev.PackageID, Generation: dev.Generation, Unit: protocol.AtapiCdUnit, Target: dev.Target, TargetID: dev.TargetID}
		ejected, err := s.EjectPcCd(ctx, b)
		if err != nil || client.ejects != 1 {
			t.Fatalf("EjectPcCd: err=%v ejects=%d", err, client.ejects)
		}
		if u, ok := protocol.MediaUnit(ejected.CorePackage, protocol.AtapiCdUnit); !ok || u.State != protocol.MediaUnitEmpty {
			t.Fatalf("after eject unit=%+v ok=%v", u, ok)
		}

		disc2 := bytes.Repeat([]byte{0xd2}, 8192)
		m2, _, err := s.ImportCdMedia(ctx, int64(len(disc2)), bytes.NewReader(disc2))
		if err != nil {
			t.Fatal(err)
		}
		inserted, err := s.InsertPcCd(ctx, b, entry.GameID, m2.MediaID)
		if err != nil || client.inserts != 1 || client.lastSize != 8192 {
			t.Fatalf("InsertPcCd: err=%v inserts=%d size=%d", err, client.inserts, client.lastSize)
		}
		if u, ok := protocol.MediaUnit(inserted.CorePackage, protocol.AtapiCdUnit); !ok || u.State != protocol.MediaUnitReady || u.Persistence != nil {
			t.Fatalf("after insert unit=%+v ok=%v", u, ok)
		}
	}
}

func TestTheDisksOfACoreEntryAreCopiedBeforeItsLaunch(t *testing.T) {
	ctx := context.Background()
	s, base, entry, _ := newCoreEntryLaunchFixture(t, pc386CdPackage(t), "Descent", time.Minute)
	client := &preparedDiskClient{cdMachineClient: &cdMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}}}
	s.targetClients[s.selectedTarget] = client
	disk, iso := partitionedImage(1<<20), bytes.Repeat([]byte{0xcd}, 4096)
	hd, _, err := s.ImportHardDiskMedia(ctx, int64(len(disk)), bytes.NewReader(disk))
	if err != nil {
		t.Fatal(err)
	}
	cd, _, err := s.ImportCdMedia(ctx, int64(len(iso)), bytes.NewReader(iso))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PrepareDisc(ctx, entry.GameID); err != nil || client.uploads != 0 {
		t.Fatalf("an entry without disks: %d uploads, %v", client.uploads, err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtaDiskUnit, "", protocol.HardDiskRole, hd.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtapiCdUnit, "", protocol.CDRole, cd.MediaID); err != nil {
		t.Fatal(err)
	}
	client.during = func(size int64) {
		if got := s.DiscProgress(); got != (DiscProgress{GameID: entry.GameID, DoneBytes: size / 2, TotalBytes: size}) {
			t.Errorf("progress halfway through %d bytes: %+v", size, got)
		}
	}
	// The second call finds the copies.
	for range 2 {
		if err := s.PrepareDisc(ctx, entry.GameID); err != nil || client.uploads != 2 || client.loads != 0 {
			t.Fatalf("prepare: %d uploads, %d loads, %v", client.uploads, client.loads, err)
		}
	}
	if got := s.DiscProgress(); got != (DiscProgress{}) {
		t.Fatalf("progress after the copies: %+v", got)
	}
	if !bytes.Equal(client.staged[hd.MediaID], disk) || !bytes.Equal(client.staged[cd.MediaID], iso) {
		t.Fatal("the kit's copies differ from the images")
	}
	// The fixture's status has no hard disk, so only the calls are checked.
	_, _ = s.Launch(ctx, entry.GameID, nil)
	if client.loads != 1 || client.uploads != 2 || client.binding.Disk == nil || client.binding.Disk.SHA256 != hd.MediaID {
		t.Fatalf("launch: %d loads, %d uploads, %+v", client.loads, client.uploads, client.binding)
	}
}

type preparedDiskClient struct {
	*cdMachineClient
	uploads int
	during  func(size int64)
}

func (c *preparedDiskClient) StageDiskImage(ctx context.Context, sha string, size int64, r io.Reader) (protocol.DiskImageStatus, error) {
	c.uploads++
	half := make([]byte, size/2)
	if _, err := io.ReadFull(r, half); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	c.during(size)
	return c.cdMachineClient.StageDiskImage(ctx, sha, size, io.MultiReader(bytes.NewReader(half), r))
}

// A start and the copy before it both say why a partition table stops them.
func TestABadPartitionTableIsNamedAtTheStart(t *testing.T) {
	ctx := context.Background()
	s, base, entry, _ := newCoreEntryLaunchFixture(t, pc386CdPackage(t), "Linux", time.Minute)
	client := &cdMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}}
	s.targetClients[s.selectedTarget] = client
	image := linuxFdiskImage()
	media, _, err := s.ImportHardDiskMedia(ctx, int64(len(image)), bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtaDiskUnit, "", protocol.HardDiskRole, media.MediaID); err != nil {
		t.Fatal(err)
	}
	_, launchErr := s.Launch(ctx, entry.GameID, nil)
	for _, err := range []error{s.PrepareDisc(ctx, entry.GameID), launchErr} {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("error %v", err)
		}
		if message, _ := SafeTargetDiagnostic(apiErr); !strings.Contains(message, "255 heads") || client.loads != 0 || len(client.staged) != 0 {
			t.Fatalf("message %q, %d loads, %d copies", message, client.loads, len(client.staged))
		}
	}
}
