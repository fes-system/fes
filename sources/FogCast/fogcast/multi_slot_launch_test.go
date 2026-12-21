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

type recordingMultiUnitClient struct {
	*defaultMediaPackageClient
	active     protocol.Status
	order      []uint8
	payloads   map[uint8][]byte
	failUnit   *uint8
	insertErr  error
}

func (c *recordingMultiUnitClient) InsertMedia(_ context.Context, _ int64, r io.Reader, binding protocol.MediaUnitBinding) (protocol.Status, error) {
	c.order = append(c.order, binding.Unit)
	data, _ := io.ReadAll(r)
	if c.payloads == nil {
		c.payloads = map[uint8][]byte{}
	}
	c.payloads[binding.Unit] = data
	if c.failUnit != nil && *c.failUnit == binding.Unit {
		return protocol.Status{}, c.insertErr
	}
	pkg := *c.active.CorePackage
	units := append([]protocol.MediaUnitStatus(nil), pkg.MediaUnits...)
	for i := range units {
		if units[i].Unit == binding.Unit {
			units[i].State = protocol.MediaUnitReady
		}
	}
	pkg.MediaUnits = units
	c.active.CorePackage = &pkg
	c.statusResult = c.active
	return c.active, nil
}

func (c *recordingMultiUnitClient) EjectMedia(_ context.Context, _ protocol.MediaUnitBinding) (protocol.Status, error) {
	return c.active, nil
}

func spectrumPlus3MultiSlotPackage(t *testing.T) []byte {
	t.Helper()
	archive, _ := apple2LibraryPackageFixture(t, false, func(s string) string {
		s = strings.Replace(s, `id = "fes.apple2"`, `id = "fes.spectrum-plus3"`, 1)
		oldBlock := `[[interfaces]]
id = "fes.media.apple2-floppy"
major = 1
minor = 0
required = true`
		newBlock := `[[interfaces]]
id = "fes.media.spectrum-tape"
major = 2
minor = 0
required = true

[[interfaces]]
id = "` + protocol.SpectrumDiskInterface().ID + `"
major = 1
minor = 0
required = true

[[interfaces]]
id = "` + protocol.SpectrumDiskPlus3InterfaceID + `"
major = 1
minor = 0
required = true`
		return strings.Replace(s, oldBlock, newBlock, 1)
	})
	return archive
}

func TestSpectrumPlus3MultiSlotLaunchDeliversTapeAndDisk(t *testing.T) {
	ctx := context.Background()
	archive := spectrumPlus3MultiSlotPackage(t)
	s, base, entry, inspection := newCoreEntryLaunchFixture(t, archive, "Spectrum +3 Combo", time.Minute)
	tapeIf := protocol.SpectrumTapeInterface()
	diskIf := protocol.SpectrumDiskInterface()
	no := false
	active := protocol.Status{
		State: protocol.StateActive, Development: true,
		CorePackage: &protocol.CorePackageStatus{
			PackageID: inspection.PackageID, Generation: 5,
			CoreID: inspection.Descriptor.Core.ID, BuildID: inspection.Descriptor.Build.ID,
			ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: tapeIf.ID, Major: tapeIf.Major, Minor: tapeIf.Minor},
				{ID: diskIf.ID, Major: diskIf.Major, Minor: diskIf.Minor},
				{ID: protocol.SpectrumDiskPlus3InterfaceID, Major: 1},
			},
			MediaUnits: []protocol.MediaUnitStatus{
				{Unit: protocol.SpectrumTapeUnit, Interface: tapeIf, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &no},
				{Unit: protocol.SpectrumDiskUnit, Interface: diskIf, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &no},
			},
		},
	}
	client := &recordingMultiUnitClient{defaultMediaPackageClient: base, active: active}
	client.coreLoad = func(context.Context, int64, io.Reader) (protocol.Status, error) {
		client.statusResult = active
		return active, nil
	}
	s.targetClients[s.selectedTarget] = client

	tzxBytes := minimalTZX()
	dskBytes := minimalPlus3DSK()
	tapeMedia, _, err := s.ImportCoreMedia(ctx, int64(len(tzxBytes)), bytes.NewReader(tzxBytes))
	if err != nil {
		t.Fatal(err)
	}
	diskMedia, _, err := s.ImportCoreMedia(ctx, int64(len(dskBytes)), bytes.NewReader(dskBytes))
	if err != nil {
		t.Fatal(err)
	}
	// Select unit 1 first, then unit 0, to verify launch delivers in ascending unit order.
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.SpectrumDiskUnit, "", protocol.DiskRole, diskMedia.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.SpectrumTapeUnit, "", protocol.CassetteRole, tapeMedia.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Launch(ctx, entry.GameID, nil); err != nil {
		t.Fatalf("multi-slot launch failed: %v", err)
	}
	if len(client.order) != 2 || client.order[0] != protocol.SpectrumTapeUnit || client.order[1] != protocol.SpectrumDiskUnit {
		t.Fatalf("delivery order = %v, want [%d %d]", client.order, protocol.SpectrumTapeUnit, protocol.SpectrumDiskUnit)
	}
	if len(client.payloads[protocol.SpectrumTapeUnit]) == 0 || len(client.payloads[protocol.SpectrumDiskUnit]) == 0 {
		t.Fatalf("missing delivered payload: tape=%d disk=%d", len(client.payloads[protocol.SpectrumTapeUnit]), len(client.payloads[protocol.SpectrumDiskUnit]))
	}

	// Unit 1 delivery failure triggers stop/recovery cleanup.
	failUnit := protocol.SpectrumDiskUnit
	client.order = nil
	client.failUnit = &failUnit
	client.insertErr = errors.New("disk unit rejected")
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	client.stopCalls = 0
	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil {
		t.Fatal("launch succeeded despite unit 1 failure")
	}
	if len(client.order) != 2 || client.stopCalls != 1 {
		t.Fatalf("expected tape+disk attempt and 1 stop recovery, order=%v stops=%d", client.order, client.stopCalls)
	}
}

type allMediaMachineClient struct {
	*defaultMediaPackageClient
	staged  map[string][]byte
	binding protocol.LibraryMachineBinding
	loads   int
}

func (c *allMediaMachineClient) DiskImage(_ context.Context, sha string) (protocol.DiskImageStatus, error) {
	data, ok := c.staged[sha]
	return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(data)), Staged: ok}, nil
}

func (c *allMediaMachineClient) StageDiskImage(_ context.Context, sha string, _ int64, r io.Reader) (protocol.DiskImageStatus, error) {
	data, _ := io.ReadAll(r)
	c.staged[sha] = data
	return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func (c *allMediaMachineClient) LoadLibraryMachineCore(_ context.Context, _ int64, _ io.Reader, id string, b protocol.LibraryMachineBinding) (protocol.Status, error) {
	c.loads++
	c.binding = b
	no := false
	units := []protocol.MediaUnitStatus{
		{Unit: protocol.AtaDiskUnit, Interface: protocol.AtaDiskInterface(), MinBytes: uint32(protocol.AtaDiskMinBytes), MaxBytes: uint32(protocol.AtaDiskMaxBytes), ChunkBytes: protocol.AtaDiskChunkBytes, State: protocol.MediaUnitEmpty, Saveable: &no},
		{Unit: protocol.PcFloppyUnitA, Interface: protocol.PcFloppyInterface(), MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &no},
		{Unit: protocol.PcFloppyUnitB, Interface: protocol.PcFloppyInterface(), MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &no},
		{Unit: protocol.AtapiCdUnit, Interface: protocol.AtapiCdInterface(), MinBytes: uint32(protocol.AtapiCdMinBytes), MaxBytes: uint32(protocol.AtapiCdMaxBytes), ChunkBytes: protocol.AtapiCdSectorBytes, State: protocol.MediaUnitEmpty, Saveable: &no},
	}
	if b.Disk != nil {
		units[0].State = protocol.MediaUnitReady
		units[0].Persistence = &protocol.MediaDataStatus{Mode: "persistent", GameID: b.GameID, BaseMediaID: b.Disk.SHA256, Revision: "absent"}
	}
	for _, f := range b.Floppies {
		units[f.Unit].State = protocol.MediaUnitReady
		units[f.Unit].Persistence = &protocol.MediaDataStatus{Mode: "persistent", GameID: b.GameID, BaseMediaID: f.SHA256, Revision: "absent"}
	}
	if b.CD != nil {
		units[3].State = protocol.MediaUnitReady
	}
	interfaces := []protocol.RuntimeInterface{}
	for _, iface := range []protocol.RuntimeContract{protocol.AtaDiskInterface(), protocol.PcFloppyInterface(), protocol.AtapiCdInterface(), protocol.PersistenceWordsInterface(), protocol.Pc386MachineInterface()} {
		interfaces = append(interfaces, protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor})
	}
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID: id, Generation: 9, CoreID: "fes.pc386", BuildID: "0123456789abcdef0123456789abcdef",
		ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		PersistenceMode: "persistent", ActiveInterfaces: interfaces, MediaUnits: units,
	}}
	c.statusResult = status
	return status, nil
}

func pc386AllMediaPackage(t *testing.T) []byte {
	t.Helper()
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := strings.ReplaceAll(string(manifest), "fes.pong", "fes.pc386")
	m = strings.ReplaceAll(m, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0", "id = \"fes.computer\"\nmajor = 1\nminor = 1")
	m = strings.ReplaceAll(m, "id = \"fes.gamepad\"", "id = \"fes.keyboard.hid\"")
	for _, id := range []string{"fes.audio.pcm-s16-stereo-48k", "fes.mouse.relative", "fes.persistence.words", "fes.pc386.machine",
		"fes.rtc.wall-clock", "fes.memory.hps-ddr", "fes.media.ata-disk", "fes.media.pc-floppy", "fes.media.atapi-cd"} {
		m += "\n[[interfaces]]\nid = \"" + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n"
	}
	return corePackageArchiveFixture(t, []byte(m))
}

func TestPc386MultiSlotLaunchStagesHDDFloppyABAndCD(t *testing.T) {
	ctx := context.Background()
	s, base, entry, _ := newCoreEntryLaunchFixture(t, pc386AllMediaPackage(t), "Full PC386", time.Minute)
	client := &allMediaMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}}
	s.targetClients[s.selectedTarget] = client

	hddBytes := partitionedImage(1 << 20)
	floppyABytes := bytes.Repeat([]byte{0x14}, 1474560)
	floppyBBytes := bytes.Repeat([]byte{0x12}, 1228800)
	cdBytes := bytes.Repeat([]byte{0xcd}, 4096)

	hdd, _, err := s.ImportHardDiskMedia(ctx, int64(len(hddBytes)), bytes.NewReader(hddBytes))
	if err != nil {
		t.Fatal(err)
	}
	floppyA, _, err := s.ImportCoreMedia(ctx, int64(len(floppyABytes)), bytes.NewReader(floppyABytes))
	if err != nil {
		t.Fatal(err)
	}
	floppyB, _, err := s.ImportCoreMedia(ctx, int64(len(floppyBBytes)), bytes.NewReader(floppyBBytes))
	if err != nil {
		t.Fatal(err)
	}
	cd, _, err := s.ImportCdMedia(ctx, int64(len(cdBytes)), bytes.NewReader(cdBytes))
	if err != nil {
		t.Fatal(err)
	}

	// Drive mismatch must be rejected on both A: and B:.
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.PcFloppyUnitA, "", protocol.FloppyRole, floppyB.MediaID); err == nil || !strings.Contains(err.Error(), "drive A: cannot read this disk; put it in B:") {
		t.Fatalf("expected 1.2M rejected on A:, got %v", err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.PcFloppyUnitB, "", protocol.FloppyRole, floppyA.MediaID); err == nil || !strings.Contains(err.Error(), "drive B: cannot read this disk; put it in A:") {
		t.Fatalf("expected 1.44M rejected on B:, got %v", err)
	}

	// Populate all four slots independently.
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtaDiskUnit, "", protocol.HardDiskRole, hdd.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.PcFloppyUnitA, "", protocol.FloppyRole, floppyA.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.PcFloppyUnitB, "", protocol.FloppyRole, floppyB.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtapiCdUnit, "", protocol.CDRole, cd.MediaID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Launch(ctx, entry.GameID, nil); err != nil {
		t.Fatalf("full pc386 launch failed: %v", err)
	}
	if client.loads != 1 || client.binding.Disk == nil || client.binding.Disk.SHA256 != hdd.MediaID {
		t.Fatalf("HDD not staged: loads=%d binding=%+v", client.loads, client.binding)
	}
	if len(client.binding.Floppies) != 2 ||
		client.binding.Floppies[0].Unit != protocol.PcFloppyUnitA || client.binding.Floppies[0].SHA256 != floppyA.MediaID ||
		client.binding.Floppies[1].Unit != protocol.PcFloppyUnitB || client.binding.Floppies[1].SHA256 != floppyB.MediaID {
		t.Fatalf("floppies not staged in A:/B: order: %+v", client.binding.Floppies)
	}
	if client.binding.CD == nil || client.binding.CD.SHA256 != cd.MediaID {
		t.Fatalf("CD not staged: %+v", client.binding.CD)
	}
	for _, want := range []struct {
		id   string
		data []byte
	}{{hdd.MediaID, hddBytes}, {floppyA.MediaID, floppyABytes}, {floppyB.MediaID, floppyBBytes}, {cd.MediaID, cdBytes}} {
		if !bytes.Equal(client.staged[want.id], want.data) {
			t.Fatalf("staged bytes mismatch for %s", want.id)
		}
	}
}
