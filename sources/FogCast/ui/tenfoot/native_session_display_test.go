package tenfoot

import (
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestNativeSessionDisplaySurroundAndFocusedOverlayWithoutMenuDisplay(t *testing.T) {
	session := computerTapeDisplaySession()
	session.CorePackage.ActiveInterfaces = session.CorePackage.ActiveInterfaces[1:]
	session.CorePackage.MediaUnits = nil

	var mu sync.Mutex
	var got []protocol.SessionDisplay
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/session":
			writeKitDisplaySession(w, session)
		case "/api/v1/session/display":
			var req protocol.SessionDisplayRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode display request: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			d, ok := req.Display()
			if !ok {
				t.Errorf("invalid display request %#v", req)
				http.Error(w, "invalid", http.StatusBadRequest)
				return
			}
			mu.Lock()
			got = append(got, d)
			mu.Unlock()
			writeKitDisplaySession(w, session)
		case "/api/v1/core-packages/" + session.CorePackage.PackageID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"package_id": session.CorePackage.PackageID,
				"descriptor": map[string]any{"core": map[string]string{"id": "fes.spectrum"}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	app := newTestApp(NewClient(srv.URL, srv.Client()), 1280, 720, 20)
	t.Cleanup(app.Stop)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex([]rooms.Pack{testRoomPack(t, systemRoomID, overlayRoomScript)}), "")
	app.SetKitLocal(&fakeLocalCores{}, &transitionPadFeed{})
	picture := image.Rect(160, 0, 1120, 720)
	app.SetNativeSessionDisplay(true, func() image.Rectangle { return picture })

	app.mu.Lock()
	app.surround = true
	app.applySessionLocked(session)
	app.mu.Unlock()

	waitFor(t, app, "native surround active", func(s Snapshot) bool {
		return s.Surround.Active && s.Surround.Picture == picture
	})
	mu.Lock()
	first := append([]protocol.SessionDisplay(nil), got...)
	mu.Unlock()
	if len(first) != 1 || first[0] != protocol.SessionDisplayShown {
		t.Fatalf("surround requests = %+v, want [%+v]", first, protocol.SessionDisplayShown)
	}

	app.HandleCommand(CmdHome, time.Now())
	waitFor(t, app, "focused overlay room open", func(s Snapshot) bool {
		return s.Room.Open
	})
	app.mu.Lock()
	overlayActive := app.roomOverlayLocked()
	app.mu.Unlock()
	if !overlayActive {
		t.Fatal("roomOverlayLocked() = false, want true while native overlay open")
	}
	mu.Lock()
	afterHome := append([]protocol.SessionDisplay(nil), got...)
	mu.Unlock()
	if len(afterHome) != 2 || afterHome[1] != protocol.SessionDisplayFocused {
		t.Fatalf("requests after CmdHome = %+v, want [Shown, Focused]", afterHome)
	}

	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "surround restored after Back", func(s Snapshot) bool {
		return !s.Room.DuringPlay && s.Surround.Active && s.Surround.Picture == picture
	})

	app.mu.Lock()
	app.surround = false
	app.syncSurroundLocked()
	app.mu.Unlock()
	waitFor(t, app, "surround closed", func(s Snapshot) bool {
		return !s.Surround.Active
	})
	mu.Lock()
	all := append([]protocol.SessionDisplay(nil), got...)
	mu.Unlock()
	if len(all) != 4 || all[3] != protocol.SessionDisplayClosed {
		t.Fatalf("all requests = %+v, want final Closed", all)
	}
}
