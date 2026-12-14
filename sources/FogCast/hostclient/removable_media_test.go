package hostclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func removableSession(contract protocol.RuntimeContract, min, max uint32) SessionResult {
	return SessionResult{ID: "play-a", State: "active", Target: "kit-a", CorePackage: &SessionCorePackage{
		PackageID: strings.Repeat("a", 64), Generation: 9, ABI: SessionCoreABI{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []SessionCoreInterface{{ID: contract.ID, Major: contract.Major, Minor: contract.Minor}},
		MediaUnits:       []protocol.MediaUnitStatus{{Unit: 0, Interface: contract, MinBytes: min, MaxBytes: max, ChunkBytes: 512, State: "empty"}},
	}}
}

func TestRemovableMediaUsesObservedFormatAndBounds(t *testing.T) {
	cases := []struct {
		contract    protocol.RuntimeContract
		min, max    uint32
		name, wrong string
	}{
		{protocol.Zx81TapeInterface(), 1, 16384, "game.p", "game.tap"},
		{protocol.Apple2FloppyInterface(), 143360, 143360, "game.do", "game.d64"},
		{protocol.C64DiskInterface(), 174848, 174848, "game.d64", "game.st"},
		{protocol.AtariStFloppyInterface(), 737280, 737280, "game.st", "game.dsk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := removableSession(tc.contract, tc.min, tc.max).CorePackage
			if !RemovableMediaCapable(p) || !AdmitRemovableMedia(p, tc.name, int64(tc.min)) {
				t.Fatal("valid observed unit refused")
			}
			if AdmitRemovableMedia(p, tc.wrong, int64(tc.min)) || AdmitRemovableMedia(p, tc.name, int64(tc.max)+1) {
				t.Fatal("wrong media admitted")
			}
			p.ActiveInterfaces = nil
			if RemovableMediaCapable(p) {
				t.Fatal("unobserved interface admitted")
			}
		})
	}
}

func TestPcxtFloppyMediaRequiresLiveExtendedIdentity(t *testing.T) {
	prior := removableSession(protocol.PcxtFloppyInterface(), 368640, 368640)
	if RemovableMediaCapable(prior.CorePackage) {
		t.Fatal("PC floppy accepted with 1.0 identity")
	}
	prior.CorePackage.ABI.Minor = 1
	for _, name := range []string{"boot.img", "BOOT.IMA"} {
		if !RemovableMediaCapable(prior.CorePackage) || !AdmitRemovableMedia(prior.CorePackage, name, 368640) {
			t.Fatalf("PC floppy rejected %q", name)
		}
		if AdmitRemovableMedia(prior.CorePackage, name, 368639) || AdmitRemovableMedia(prior.CorePackage, name, 368641) {
			t.Fatal("wrong PC floppy size accepted")
		}
	}
	for _, name := range []string{"disk.st", "disk.d64", "disk.dsk", "../boot.img"} {
		if AdmitRemovableMedia(prior.CorePackage, name, 368640) {
			t.Fatalf("wrong format accepted %q", name)
		}
	}
}

// A Spectrum tape image is converted to the unit's PZX stream on insert, so
// it is bounded as an image, not by the stream's observed limits.
func TestRemovableMediaBoundsSpectrumTapeImages(t *testing.T) {
	p := removableSession(protocol.SpectrumTapeInterface(), uint32(protocol.SpectrumTapeMinBytes), uint32(protocol.SpectrumTapeMaxBytes)).CorePackage
	for _, name := range []string{"game.tzx", "game.tap", "game.pzx", "game.csw"} {
		if !RemovableMediaCapable(p) || !AdmitRemovableMedia(p, name, 1) || !AdmitRemovableMedia(p, name, protocol.SpectrumTapeImageMaxBytes) {
			t.Fatalf("%s image refused", name)
		}
	}
	if AdmitRemovableMedia(p, "game.tzx", protocol.SpectrumTapeImageMaxBytes+1) || AdmitRemovableMedia(p, "game.tzx", 0) ||
		AdmitRemovableMedia(p, "game.p", 1) {
		t.Fatal("wrong tape image admitted")
	}
}

func TestRemovableMediaOffersSnapshotsOnlyWhenPackageSupportsThem(t *testing.T) {
	p := removableSession(protocol.SpectrumTapeInterface(), uint32(protocol.SpectrumTapeMinBytes), uint32(protocol.SpectrumTapeMaxBytes)).CorePackage
	for _, name := range []string{"game.z80", "game.sna", "game.szx"} {
		if AdmitRemovableMedia(p, name, 1) {
			t.Errorf("tape-only package admitted %s", name)
		}
	}
	if !AdmitRemovableMedia(p, "game.tap", 1) {
		t.Fatal("tape-only package refused a TAP image")
	}
	p.ActiveInterfaces = append(p.ActiveInterfaces, SessionCoreInterface{ID: protocol.SpectrumSnapshotInterfaceID, Major: 1})
	for _, name := range []string{"game.z80", "game.sna", "game.szx"} {
		if !AdmitRemovableMedia(p, name, 1) {
			t.Errorf("snapshot-capable package refused %s", name)
		}
	}
}

// A Pentagon's TR-DOS or a +3's disk sits on unit 1 beside the cassette;
// .trd, .scl and .dsk images go there only while that unit is active.
func TestRemovableMediaOffersTrdosDisksOnTheDiskUnit(t *testing.T) {
	s := removableSession(protocol.SpectrumTapeInterface(), uint32(protocol.SpectrumTapeMinBytes), uint32(protocol.SpectrumTapeMaxBytes))
	p := s.CorePackage
	if AdmitRemovableMedia(p, "game.trd", 655360) {
		t.Fatal("TR-DOS disk admitted without a disk unit")
	}
	disk := protocol.SpectrumDiskInterface()
	p.ActiveInterfaces = append(p.ActiveInterfaces, SessionCoreInterface{ID: disk.ID, Major: disk.Major, Minor: disk.Minor})
	p.MediaUnits = append(p.MediaUnits, protocol.MediaUnitStatus{Unit: protocol.SpectrumDiskUnit, Interface: disk,
		MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: "empty"})
	for _, name := range []string{"game.trd", "game.scl"} {
		if !AdmitRemovableMedia(p, name, 655360) || !AdmitRemovableMedia(p, name, protocol.SpectrumDiskImageMaxBytes) {
			t.Fatalf("%s refused", name)
		}
	}
	if AdmitRemovableMedia(p, "game.trd", protocol.SpectrumDiskImageMaxBytes+1) || !AdmitRemovableMedia(p, "game.tzx", 1) {
		t.Fatal("disk bound or cassette admission wrong")
	}
	// A +3's .dsk goes to the same unit; the host checks the system.
	if !AdmitRemovableMedia(p, "game.dsk", 655360) {
		t.Fatal("+3 disk refused on the disk unit")
	}
}

// Without a Spectrum disk unit a .dsk stays an Apple II disk.
func TestRemovableMediaKeepsAppleDisksOffTheSpectrumUnit(t *testing.T) {
	apple := removableSession(protocol.Apple2FloppyInterface(), 143360, 143360)
	if !AdmitRemovableMedia(apple.CorePackage, "game.dsk", 143360) {
		t.Fatal("Apple II .dsk refused")
	}
	tape := removableSession(protocol.SpectrumTapeInterface(), uint32(protocol.SpectrumTapeMinBytes), uint32(protocol.SpectrumTapeMaxBytes))
	if AdmitRemovableMedia(tape.CorePackage, "game.dsk", 143360) {
		t.Fatal(".dsk admitted on a tape-only Spectrum")
	}
}

func TestC64DiskRejectionDoesNotUseZX81TapeWording(t *testing.T) {
	prior := removableSession(protocol.C64DiskInterface(), 174848, 174848)
	client := NewClient("http://127.0.0.1:1", nil)
	_, err := client.ReplaceRemovableMediaForSession(context.Background(), prior, strings.Repeat("b", 64), "tape.p")
	if err == nil || strings.Contains(err.Error(), ".p/.P") || !strings.Contains(err.Error(), ".d64") {
		t.Fatalf("C64 rejection = %v", err)
	}
	if !protocol.LiveMediaNoChange(err) {
		t.Fatal("pre-dispatch disk refusal claimed a media change")
	}
	zx := removableSession(protocol.Zx81TapeInterface(), 1, 16384)
	_, err = client.ReplaceRemovableMediaForSession(context.Background(), zx, strings.Repeat("c", 64), "disk.d64")
	if err == nil || !strings.Contains(err.Error(), ".p/.P") {
		t.Fatalf("ZX81 rejection = %v", err)
	}
}

func TestRemovableMediaKeepsCapturedSessionAndRejectsReplacementReply(t *testing.T) {
	prior := removableSession(protocol.C64DiskInterface(), 174848, 174848)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.Header.Get(protocol.HostSessionIDHeader) != prior.ID {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		b, ok := protocol.DevelopmentMediaHeaders(r.Header)
		if !ok || b.PackageID != prior.CorePackage.PackageID || b.Generation != 9 || b.Target != "kit-a" {
			t.Errorf("binding %+v", b)
		}
		result := prior
		if calls == 2 {
			result.ID = "replacement"
		}
		json.NewEncoder(w).Encode(map[string]any{"id": result.ID, "state": result.State, "target": result.Target, "target_id": result.TargetID, "core_package": result.CorePackage})
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	if _, err := client.ReplaceRemovableMediaForSession(context.Background(), prior, strings.Repeat("b", 64), "disk.d64"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ClearRemovableMediaForSession(context.Background(), prior); err == nil {
		t.Fatal("replacement reply accepted")
	}
	if calls != 2 {
		t.Fatalf("mutation replayed: %d calls", calls)
	}
}
