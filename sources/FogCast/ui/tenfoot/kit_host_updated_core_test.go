package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Get More updated the ZX81 after the menu read the kit's inventory, so the
// first Play names the old package and the host refuses it as stale. The
// same press starts the game with the package installed now, instead of
// asking for a second press.
func TestKitHostStartsAFolderGameWithTheUpdatedCore(t *testing.T) {
	oldPackage, newPackage := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var mu sync.Mutex
	var prepared []string
	launched := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/local-core-entry":
			var req struct {
				PackageIDs []string `json:"package_ids"`
				GameID     string   `json:"game_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			prepared = append(prepared, req.PackageIDs[0])
			mu.Unlock()
			if req.PackageIDs[0] != newPackage {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"STALE_REVISION","message":"the package is no longer selected"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "fes.zx81", PackageID: newPackage})
		case "/api/v1/games/prepared":
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Guess Number", State: "available", RootOnline: true, Launchable: true})
		case "/api/v1/session/launch":
			var req struct {
				GameID string `json:"game_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			launched <- req.GameID
			_, _ = w.Write([]byte(`{"state":"active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.mu.Lock()
	app.localCores = &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.zx81", PackageID: newPackage}}}
	app.localInstalled = map[string]string{"fes.zx81": oldPackage}
	app.localInstallKnown = true
	app.startKitHostEntryLocked([]string{oldPackage}, "guess-number", "Guess Number", false, false, protocol.KitHostModel{})
	app.mu.Unlock()
	select {
	case gameID := <-launched:
		mu.Lock()
		defer mu.Unlock()
		if gameID != "prepared" || len(prepared) != 2 || prepared[0] != oldPackage || prepared[1] != newPackage {
			t.Fatalf("launched %q after preparing %v", gameID, prepared)
		}
	case <-time.After(testwait.Timeout):
		t.Fatalf("the first press did not start the game; status=%q", app.Snapshot().Status)
	}
}
