package hostapi_test

import (
	"context"
	"net/http"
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
