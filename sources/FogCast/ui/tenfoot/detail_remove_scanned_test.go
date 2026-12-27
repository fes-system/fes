package tenfoot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// On the kit, a scanned game's Remove deletes its file through the kit host;
// elsewhere a scanned game offers no removal.
func TestDetailRemoveDeletesScannedGameOnlyOnTheKit(t *testing.T) {
	paths := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			paths <- r.URL.Path
			fmt.Fprint(w, `{"game_id":"sms-sonic"}`)
			return
		}
		if r.URL.Path == "/api/v1/games" {
			fmt.Fprint(w, `{"games":[]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	app := removeTestApp(t, NewClient(server.URL, server.Client()))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.ctx = ctx
	app.roomDetail = hostclient.Game{ID: "sms-sonic", Title: "Sonic", System: "sms"}
	app.mu.Lock()
	if app.startDetailRemovalLocked() {
		app.mu.Unlock()
		t.Fatal("desktop launcher offered to delete a scanned game")
	}
	app.kitDisplay = true
	if !app.handleRoomDetailLocked(CmdSortCycle) || app.detailRemoveID != "sms-sonic" || !app.detailSnapshotLocked().RemoveDeletesFile {
		app.mu.Unlock()
		t.Fatal("kit did not offer to delete the scanned game's file")
	}
	app.handleRoomDetailLocked(CmdSelect)
	app.mu.Unlock()
	select {
	case path := <-paths:
		if path != "/api/v1/games/sms-sonic" {
			t.Fatalf("deleted %q", path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("delete was not requested")
	}
}

func TestDetailRemoveScannedGameErrors(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusConflict:            "FES is busy, or the file changed. Stop play or rescan, then retry.",
		http.StatusBadRequest:          "This game shares files with another. Remove it from a computer.",
		http.StatusInternalServerError: "Couldn't delete the game. Please retry.",
	} {
		if got := detailRemoveError(&hostclient.HTTPStatusError{StatusCode: status}, true); got != want {
			t.Errorf("%d: %q", status, got)
		}
	}
}
