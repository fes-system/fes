package tenfoot

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// The host says why a game can't start on the chosen core. The launch box
// shows all of it, without the HTTP status and error code around it, and retry
// prepares the same game on the same core. Seen with a WHDLoad game on an
// Amiga 500: the status line cut the text after "BAD_REQUEST".
func TestKitHostRefusalShowsInTheLaunchBox(t *testing.T) {
	const reason = "WHDLoad games need an Amiga with Kickstart 2.0 or newer, such as the Amiga 1200."
	var asked atomic.Int32
	h := newRoomHost(t)
	rest := h.server.Config.Handler
	h.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/local-core-entry" {
			rest.ServeHTTP(w, r)
			return
		}
		asked.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"BAD_REQUEST","message":"` + reason + `","phase":"admission"}}`))
	})
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)}))
	openOverworldRoom(t, app)
	app.mu.Lock()
	app.kitHost = true
	app.startKitHostEntryLocked([]string{strings.Repeat("a", 64)}, "amiga-1943", "1943", false, false, protocol.KitHostModel{})
	app.mu.Unlock()
	failed := func(s Snapshot) bool { return launchOverlayCopy(s).Failed }
	copy := launchOverlayCopy(waitFor(t, app, "refusal", failed))
	if copy.Reason != reason || copy.Title != "1943" {
		t.Fatalf("box = %+v", copy)
	}
	app.mu.Lock()
	app.handleLaunchOverlayLocked(CmdSelect)
	app.mu.Unlock()
	waitFor(t, app, "second refusal", func(s Snapshot) bool { return asked.Load() == 2 && failed(s) })
	app.mu.Lock()
	app.handleLaunchOverlayLocked(CmdBack)
	app.mu.Unlock()
	if launchOverlayVisible(app.Snapshot()) {
		t.Fatal("Back leaves the box open")
	}
}
