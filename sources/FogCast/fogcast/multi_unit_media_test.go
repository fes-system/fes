package fogcast

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type multiUnitClient struct {
	fakeServiceClient
	state   protocol.Status
	inserts []protocol.MediaUnitBinding
	ejects  []protocol.MediaUnitBinding
}

func (c *multiUnitClient) Status(context.Context) (protocol.Status, error) {
	return c.state, nil
}

func (c *multiUnitClient) setUnitState(unit uint8, state string) {
	units := protocol.CloneMediaUnits(c.state.CorePackage.MediaUnits)
	for i := range units {
		if units[i].Unit == unit {
			units[i].State = state
		}
	}
	pkg := *c.state.CorePackage
	pkg.MediaUnits = units
	c.state.CorePackage = &pkg
}

func (c *multiUnitClient) InsertMedia(_ context.Context, _ int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	if _, err := io.ReadAll(body); err != nil {
		return protocol.Status{}, err
	}
	c.inserts = append(c.inserts, b)
	c.setUnitState(b.Unit, protocol.MediaUnitReady)
	return c.state, nil
}

func (c *multiUnitClient) EjectMedia(_ context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.ejects = append(c.ejects, b)
	c.setUnitState(b.Unit, protocol.MediaUnitEmpty)
	return c.state, nil
}

func (c *multiUnitClient) InsertMediaWithSave(ctx context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	return c.InsertMedia(ctx, size, body, b)
}

func (c *multiUnitClient) EjectMediaWithSave(ctx context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	return c.EjectMedia(ctx, b)
}

func minimalPlus3DSK() []byte {
	hdr := make([]byte, 256)
	copy(hdr, "EXTENDED CPC DSK File\r\nDisk-Info\r\n")
	hdr[0x30], hdr[0x31] = 1, 1 // 1 cylinder, 1 side
	trackInfo := make([]byte, 256)
	copy(trackInfo, "Track-Info\r\n")
	trackInfo[0x10], trackInfo[0x11], trackInfo[0x13] = 0, 0, 2
	trackInfo[0x14], trackInfo[0x15], trackInfo[0x16], trackInfo[0x17] = 2, 1, 0x4e, 0xe5
	sec := trackInfo[0x18:]
	sec[0], sec[1], sec[2], sec[3] = 0, 0, 1, 2
	sec[6], sec[7] = 0x00, 0x02 // 512 bytes
	track := append(trackInfo, make([]byte, 512)...)
	hdr[0x34] = byte(len(track) / 256)
	return append(hdr, track...)
}

func minimalTZX() []byte {
	// ZXTape! header + single standard-speed data block (19-byte Spectrum header).
	block := append([]byte{0x00}, make([]byte, 18)...)
	tzx := append([]byte("ZXTape!\x1a"), 1, 20, 0x10, 0xe8, 0x03, byte(len(block)), 0)
	return append(tzx, block...)
}

func TestSpectrumPlus3TapeAndDiskUnitsAreIndependent(t *testing.T) {
	ctx := context.Background()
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
	pkgStore, err := corepackage.NewStore(filepath.Join(t.TempDir(), "packages"))
	if err != nil {
		t.Fatal(err)
	}
	ins, _, err := pkgStore.Import(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	catStore, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = catStore.Close() })
	tzxBytes := minimalTZX()
	dskBytes := minimalPlus3DSK()
	tapeMedia, _, err := catStore.ImportCoreMediaStream(ctx, int64(len(tzxBytes)), bytes.NewReader(tzxBytes))
	if err != nil {
		t.Fatal(err)
	}
	diskMedia, _, err := catStore.ImportCoreMediaStream(ctx, int64(len(dskBytes)), bytes.NewReader(dskBytes))
	if err != nil {
		t.Fatal(err)
	}
	tapeIf := protocol.SpectrumTapeInterface()
	diskIf := protocol.SpectrumDiskInterface()
	client := &multiUnitClient{
		state: protocol.Status{
			State: protocol.StateActive, Development: true,
			CorePackage: &protocol.CorePackageStatus{
				PackageID: ins.PackageID, Generation: 4,
				ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1},
				ActiveInterfaces: []protocol.RuntimeInterface{
					{ID: tapeIf.ID, Major: tapeIf.Major, Minor: tapeIf.Minor},
					{ID: diskIf.ID, Major: diskIf.Major, Minor: diskIf.Minor},
					{ID: protocol.SpectrumDiskPlus3InterfaceID, Major: 1},
				},
				MediaUnits: []protocol.MediaUnitStatus{
					{Unit: protocol.SpectrumTapeUnit, Interface: tapeIf, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty},
					{Unit: protocol.SpectrumDiskUnit, Interface: diskIf, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty},
				},
			},
		},
	}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, catStore, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = pkgStore
	s.activeExecution = ExecutionFPGANative
	b := protocol.DevelopmentMediaBinding{PackageID: ins.PackageID, Generation: 4, Target: "dev"}

	unitState := func(st protocol.Status, unit uint8) string {
		t.Helper()
		u, ok := protocol.MediaUnit(st.CorePackage, unit)
		if !ok {
			t.Fatalf("missing unit %d in %+v", unit, st.CorePackage.MediaUnits)
		}
		return u.State
	}

	// Cross-unit rejections: extension never overrides explicit unit.
	if _, err := s.ReplaceLiveMedia(ctx, protocol.SpectrumTapeUnit, diskMedia.MediaID, "disc.dsk", b); err == nil || !protocol.LiveMediaNoChange(err) || len(client.inserts) != 0 {
		t.Fatalf(".dsk on tape unit 0: err=%v inserts=%d", err, len(client.inserts))
	}
	if _, err := s.ReplaceLiveMedia(ctx, protocol.SpectrumDiskUnit, tapeMedia.MediaID, "game.tzx", b); err == nil || !protocol.LiveMediaNoChange(err) || len(client.inserts) != 0 {
		t.Fatalf(".tzx on disk unit 1: err=%v inserts=%d", err, len(client.inserts))
	}
	if _, err := s.ClearLiveMedia(ctx, 2, b); err == nil || !protocol.LiveMediaNoChange(err) || len(client.ejects) != 0 {
		t.Fatalf("eject non-existent unit 2: err=%v ejects=%d", err, len(client.ejects))
	}

	// Mount tape on unit 0 and disk on unit 1; both stay mounted.
	st, err := s.ReplaceLiveMedia(ctx, protocol.SpectrumTapeUnit, tapeMedia.MediaID, "game.tzx", b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitReady || unitState(st, 1) != protocol.MediaUnitEmpty {
		t.Fatalf("insert tape: err=%v status=%+v", err, st.CorePackage)
	}
	st, err = s.ReplaceLiveMedia(ctx, protocol.SpectrumDiskUnit, diskMedia.MediaID, "disc.dsk", b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitReady || unitState(st, 1) != protocol.MediaUnitReady {
		t.Fatalf("insert disk: err=%v status=%+v", err, st.CorePackage)
	}

	// Eject disk (unit 1) leaves tape (unit 0) ready.
	st, err = s.ClearLiveMedia(ctx, protocol.SpectrumDiskUnit, b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitReady || unitState(st, 1) != protocol.MediaUnitEmpty {
		t.Fatalf("eject disk: err=%v status=%+v", err, st.CorePackage)
	}

	// Re-insert disk, then eject tape (unit 0) leaves disk (unit 1) ready.
	if _, err := s.ReplaceLiveMedia(ctx, protocol.SpectrumDiskUnit, diskMedia.MediaID, "disc.dsk", b); err != nil {
		t.Fatalf("re-insert disk: %v", err)
	}
	st, err = s.ClearLiveMedia(ctx, protocol.SpectrumTapeUnit, b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitEmpty || unitState(st, 1) != protocol.MediaUnitReady {
		t.Fatalf("eject tape: err=%v status=%+v", err, st.CorePackage)
	}
}

func TestPC386ClearLiveMediaTargetsExplicitDriveAndRefusesHDD(t *testing.T) {
	ctx := context.Background()
	id := strings.Repeat("a", 64)
	noSave := false
	ataIf := protocol.AtaDiskInterface()
	floppyIf := protocol.PcFloppyInterface()
	client := &multiUnitClient{
		state: protocol.Status{
			State: protocol.StateActive, Development: true,
			CorePackage: &protocol.CorePackageStatus{
				PackageID: id, Generation: 7,
				ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
				ActiveInterfaces: []protocol.RuntimeInterface{
					{ID: ataIf.ID, Major: ataIf.Major, Minor: ataIf.Minor},
					{ID: floppyIf.ID, Major: floppyIf.Major, Minor: floppyIf.Minor},
				},
				MediaUnits: []protocol.MediaUnitStatus{
					{
						Unit: protocol.AtaDiskUnit, Interface: ataIf,
						MinBytes: uint32(protocol.AtaDiskMinBytes), MaxBytes: uint32(protocol.AtaDiskMaxBytes),
						ChunkBytes: protocol.AtaDiskChunkBytes, State: protocol.MediaUnitReady, Saveable: &noSave,
						Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: "dos", BaseMediaID: strings.Repeat("b", 64), Revision: strings.Repeat("c", 64)},
					},
					{
						Unit: protocol.PcFloppyUnitA, Interface: floppyIf,
						MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes),
						ChunkBytes: protocol.ComputerMediaChunkBytes, State: protocol.MediaUnitReady, Saveable: &noSave,
					},
					{
						Unit: protocol.PcFloppyUnitB, Interface: floppyIf,
						MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes),
						ChunkBytes: protocol.ComputerMediaChunkBytes, State: protocol.MediaUnitReady, Saveable: &noSave,
					},
				},
			},
		},
	}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, nil, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.activeExecution = ExecutionFPGANative
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 7, Target: "dev"}

	unitState := func(st protocol.Status, unit uint8) string {
		t.Helper()
		u, ok := protocol.MediaUnit(st.CorePackage, unit)
		if !ok {
			t.Fatalf("missing unit %d", unit)
		}
		return u.State
	}

	// Fixed HDD (unit 0) cannot be ejected.
	if _, err := s.ClearLiveMedia(ctx, protocol.AtaDiskUnit, b); err == nil || !protocol.LiveMediaNoChange(err) || len(client.ejects) != 0 {
		t.Fatalf("eject ATA HDD accepted: err=%v ejects=%d", err, len(client.ejects))
	}

	// Eject A: (unit 1) leaves HDD (0) and B: (2) ready.
	st, err := s.ClearLiveMedia(ctx, protocol.PcFloppyUnitA, b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitReady || unitState(st, 1) != protocol.MediaUnitEmpty || unitState(st, 2) != protocol.MediaUnitReady {
		t.Fatalf("eject A:: err=%v units=%+v", err, st.CorePackage.MediaUnits)
	}

	// Eject B: (unit 2) leaves HDD (0) ready.
	st, err = s.ClearLiveMedia(ctx, protocol.PcFloppyUnitB, b)
	if err != nil || unitState(st, 0) != protocol.MediaUnitReady || unitState(st, 1) != protocol.MediaUnitEmpty || unitState(st, 2) != protocol.MediaUnitEmpty {
		t.Fatalf("eject B:: err=%v units=%+v", err, st.CorePackage.MediaUnits)
	}
}
