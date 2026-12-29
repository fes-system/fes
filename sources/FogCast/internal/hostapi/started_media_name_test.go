package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

// startedEntryService is a host whose launch is a core entry with a named
// disk in unit 0.
type startedEntryService struct {
	fakeService
	entry catalog.CoreEntry
}

func (s *startedEntryService) CoreEntry(_ context.Context, id string) (catalog.CoreEntry, error) {
	if id != s.entry.GameID {
		return catalog.CoreEntry{}, catalog.ErrCoreEntryNotFound
	}
	return s.entry, nil
}

// A game started with a disk names it in the session, as a disk inserted
// during play does, so the menu over play shows "Inserted: st-one.st".
func TestALaunchedEntryNamesTheMediaItStartedWith(t *testing.T) {
	packageID, gameID := strings.Repeat("a", 64), "fpga-st-one-a9a5787109a1"
	active := protocol.Status{State: protocol.StateActive, Development: true, GameID: &gameID, CorePackage: &protocol.CorePackageStatus{
		PackageID: packageID, Generation: 4,
		ABI:              protocol.RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.media.blob", Major: 1}},
	}}
	service := &startedEntryService{
		fakeService: fakeService{
			execution: fogcast.ExecutionFPGANative,
			game:      catalog.Game{ID: gameID, Kind: catalog.SourceKindCorePackage},
			status:    active,
			launch:    protocol.CachedLaunchResponse{Status: active},
			stopped:   protocol.Status{State: protocol.StateIdle},
		},
		entry: catalog.CoreEntry{GameID: gameID, PackageID: packageID,
			Media: []catalog.SlotMedia{{Unit: 0, Role: protocol.DiskRole, MediaID: strings.Repeat("b", 64), Name: "st-one.st"}}},
	}
	handler := hostapi.New(service)
	if out := launchSession(t, handler, gameID); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"media_name":"st-one.st"`) {
		t.Fatalf("launch = %d %s", out.Code, out.Body.String())
	}
	if out := serve(t, handler, http.MethodGet, "/api/v1/session"); !strings.Contains(out.Body.String(), `"media_name":"st-one.st"`) {
		t.Fatalf("session = %s", out.Body.String())
	}
	// Another package's play names nothing.
	service.status.CorePackage = &protocol.CorePackageStatus{PackageID: strings.Repeat("c", 64), Generation: 5}
	if out := serve(t, handler, http.MethodGet, "/api/v1/session"); strings.Contains(out.Body.String(), `"media_name"`) {
		t.Fatalf("changed session kept the name: %s", out.Body.String())
	}
}

type startedLiveMediaService struct {
	liveMediaService
	entry catalog.CoreEntry
}

func (s *startedLiveMediaService) CoreEntry(_ context.Context, id string) (catalog.CoreEntry, error) {
	if id != s.entry.GameID {
		return catalog.CoreEntry{}, catalog.ErrCoreEntryNotFound
	}
	return s.entry, nil
}

// Ejecting the disk a game started with keeps the name of the tape it also
// started with: a change to one drive leaves the other drives' names.
func TestEjectingOneStartedMediumKeepsTheOthersName(t *testing.T) {
	packageID, gameID := strings.Repeat("a", 64), "fpga-spectrum-two-a9a5787109a1"
	tape, disk := protocol.SpectrumTapeInterface(), protocol.SpectrumDiskInterface()
	active := protocol.Status{State: protocol.StateActive, Development: true, GameID: &gameID, CorePackage: &protocol.CorePackageStatus{
		PackageID: packageID, Generation: 5,
		ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{
			{ID: tape.ID, Major: tape.Major, Minor: tape.Minor},
			{ID: disk.ID, Major: disk.Major, Minor: disk.Minor},
		},
		MediaUnits: []protocol.MediaUnitStatus{
			{Unit: protocol.SpectrumTapeUnit, Interface: tape, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
			{Unit: protocol.SpectrumDiskUnit, Interface: disk, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
		},
	}}
	service := &startedLiveMediaService{
		liveMediaService: liveMediaService{fakeService: fakeService{
			execution:     fogcast.ExecutionFPGANative,
			game:          catalog.Game{ID: gameID, Kind: catalog.SourceKindCorePackage},
			status:        active,
			launch:        protocol.CachedLaunchResponse{Status: active},
			stopped:       protocol.Status{State: protocol.StateIdle},
			sessionTarget: "dev",
		}},
		entry: catalog.CoreEntry{GameID: gameID, PackageID: packageID, Media: []catalog.SlotMedia{
			{Unit: protocol.SpectrumTapeUnit, Role: protocol.CassetteRole, MediaID: strings.Repeat("b", 64), Name: "game.tzx"},
			{Unit: protocol.SpectrumDiskUnit, Role: protocol.DiskRole, MediaID: strings.Repeat("c", 64), Name: "disc.dsk"},
		}},
	}
	handler := hostapi.New(service)
	if out := launchSessionOn(t, handler, gameID, "dev"); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"media_names":{"0":"game.tzx","1":"disc.dsk"}`) {
		t.Fatalf("launch = %d %s", out.Code, out.Body.String())
	}
	var session struct{ ID, Target, TargetID string }
	if err := json.Unmarshal(serve(t, handler, http.MethodGet, "/api/v1/session").Body.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("session: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/session/live-media/clear", strings.NewReader(`{"unit":1}`))
	r.Host = "127.0.0.1"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(protocol.HostSessionIDHeader, session.ID)
	protocol.DevelopmentMediaBinding{PackageID: packageID, Generation: 5, Target: session.Target, TargetID: session.TargetID}.SetHeaders(r.Header)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"media_names":{"0":"game.tzx"}`) {
		t.Fatalf("eject = %d %s", w.Code, w.Body.String())
	}
}
