package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
)

// A games folder added outside Settings (setup's games screen, Add games) is
// offered by a picker that is open on its places: the update test's F12 on an
// Atari ST listed only the ZX81 folder read when Settings last opened.
func TestPickerOffersGamesFoldersAddedOutsideSettings(t *testing.T) {
	zx, st := t.TempDir(), t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(hostclient.LibrarySettings{Libraries: []hostclient.LibraryRoot{
			{ID: "zx81", System: "zx81", Root: zx},
			{ID: "atari-st", System: "atari-st", Root: st},
		}})
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	has := func(path string) bool {
		for _, row := range app.firmwarePickerRows {
			if row.Path == path {
				return true
			}
		}
		return false
	}
	app.mu.Lock()
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "zx81", System: "zx81", Root: zx}}
	app.firmwarePickerOpen = true
	app.showFirmwarePickerRootsLocked("")
	if !has(zx) || has(st) {
		app.mu.Unlock()
		t.Fatalf("first listing = %+v", app.firmwarePickerRows)
	}
	app.mu.Unlock()
	deadline := time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		ok := has(st) && has(zx)
		app.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the Atari ST folder never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
