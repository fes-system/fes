package fogcast

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cartridgeLaunchClient struct {
	*mediaUnitLaunchClient
}

func (c *cartridgeLaunchClient) InsertMedia(_ context.Context, _ int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	c.inserts++
	if b.Unit != 1 || !protocol.ROMLoadReady(c.statusResult.CorePackage, 60088) {
		return c.statusResult, protocol.MediaUnitRequestError()
	}
	data, err := io.ReadAll(body)
	c.inserted = data
	c.statusResult.CorePackage.MediaUnits[1].State = protocol.MediaUnitReady
	return c.statusResult, err
}

func TestROMLoadLibraryCartridgeBeforeRemovable(t *testing.T) {
	ctx := t.Context()
	desc := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "fes.test-cart", Name: "Cartridge", Description: "Cartridge and disk", Version: "1.0.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-core-v2"},
		ABI:    corepackage.Contract{ID: "fes.core", Major: 2},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.scanout", Major: 1, Required: true},
			{ID: "fes.storage.rom-load", Major: 1, Required: true},
			{ID: "fes.storage.removable", Major: 1, Required: true},
		},
		Build: corepackage.Build{ID: strings.Repeat("a", 32), Repository: "https://example.invalid/test.git", Revision: strings.Repeat("b", 40), RecipeSHA256: strings.Repeat("c", 64), Toolchain: "quartus-pro 26.3"},
		Media: &corepackage.MediaDeclaration{Slots: []corepackage.MediaSlotDescriptor{
			{ID: "trace", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, MinBytes: 8, MaxBytes: 65536, Extensions: []string{".sst"}},
			{ID: "disk", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, MinBytes: 8, MaxBytes: 65536},
		}},
	}
	raw, _, err := corepackage.BuildFormat6Archive(desc, []byte("test-rbf"))
	if err != nil {
		t.Fatal(err)
	}
	s, base, entry, insp := newCoreEntryLaunchFixture(t, raw, "Test ROM load")
	c := &cartridgeLaunchClient{&mediaUnitLaunchClient{defaultMediaPackageClient: base}}
	s.targetClients[s.selectedTarget] = c
	rom, disk := bytes.Repeat([]byte{0x5a}, 60088), bytes.Repeat([]byte{0x7d}, 512)
	for i, b := range [][]byte{rom, disk} {
		media, _, e := s.ImportCoreMedia(ctx, int64(len(b)), bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, uint8(i), "", desc.Media.Slots[i].Kind, media.MediaID); e != nil {
			t.Fatal(e)
		}
	}
	calls := 0
	base.coreLoad = func(ctx context.Context, n int64, r io.Reader) (protocol.Status, error) {
		calls++
		data, e := io.ReadAll(r)
		if e != nil || n != int64(len(data)) || c.inserts != 0 {
			t.Fatal("launch framing", e)
		}
		archive, cart, e := corepackage.RetainROMLoadInput(ctx, data)
		if e != nil || archive.Inspection().PackageID != insp.PackageID || !bytes.Equal(rom, cart) {
			t.Fatalf("missing cartridge at launch: %v", e)
		}
		status := coreEntryActiveStatus(insp, 7, false)
		p := status.CorePackage
		p.CoreID = insp.Descriptor.Core.ID
		p.PersistenceMode = "volatile"
		p.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.video.scanout", Major: 1}, {ID: "fes.storage.rom-load", Major: 1}, {ID: "fes.storage.removable", Major: 1}}
		p.MediaUnits = []protocol.MediaUnitStatus{
			{Unit: 0, Interface: protocol.StorageRomLoadInterface(), MinBytes: 8, MaxBytes: 65536, ChunkBytes: 512, State: protocol.MediaUnitReady},
			{Unit: 1, Interface: protocol.StorageRemovableInterface(), MinBytes: 8, MaxBytes: 65536, ChunkBytes: 512, State: protocol.MediaUnitEmpty},
		}
		c.statusResult = status
		return status, nil
	}
	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil || calls != 1 || c.inserts != 1 || c.mediaCalls != 0 || !bytes.Equal(c.inserted, disk) {
		t.Fatalf("launch %v, loads %d, live inserts %d, streams %d", err, calls, c.inserts, c.mediaCalls)
	}
	p := response.Status.CorePackage
	if !protocol.ROMLoadReady(p, int64(len(rom))) || p.MediaUnits[1].State != protocol.MediaUnitReady {
		t.Fatalf("unexpected media: %+v", p)
	}
	p.MediaUnits[0].State = protocol.MediaUnitEmpty
	if (coreLoadSource{romLoadSize: int64(len(rom))}).matchesLoadedIdentity(p) {
		t.Fatal("accepted empty cartridge after an upload")
	}
}
