package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/shared"
)

// pointerApp is a launcher with no room open.
func pointerApp() *App {
	return newTestApp(nil, 1280, 720)
}

func TestPointerOSKPageClickReturnsToLetters(t *testing.T) {
	t.Parallel()
	app := pointerApp()
	now := time.Now()
	app.mu.Lock()
	app.settingsOpen = true
	app.openKitNameOSKLocked()
	app.mu.Unlock()
	if !app.OSKOpen() {
		t.Fatal("kit name should open the on-screen keyboard")
	}
	clickOSKKey(t, app, "page", now)
	if app.Snapshot().OSK.Page != shared.OSKPageSymbols {
		t.Fatalf("123 click page = %d", app.Snapshot().OSK.Page)
	}
	_, keys, ok := oskLayout(app.Snapshot())
	if !ok {
		t.Fatal("symbols osk")
	}
	var doneKey oskKeyRect
	for _, key := range keys {
		if key.ID == "done" {
			doneKey = key
			break
		}
	}
	if doneKey.ID == "" {
		t.Fatal("symbols done")
	}
	app.PointerMove(doneKey.X+doneKey.W/2, doneKey.Y+doneKey.H/2, now)
	if app.Snapshot().OSK.Page != shared.OSKPageSymbols {
		t.Fatalf("hover done jumped to page %d", app.Snapshot().OSK.Page)
	}
	clickOSKKey(t, app, "page", now)
	if app.Snapshot().OSK.Page != shared.OSKPageLetters {
		t.Fatalf("ABC click page = %d", app.Snapshot().OSK.Page)
	}
}

func clickOSKKey(t *testing.T, app *App, id string, now time.Time) {
	t.Helper()
	_, keys, ok := oskLayout(app.Snapshot())
	if !ok {
		t.Fatal("osk layout")
	}
	for _, key := range keys {
		if key.ID == id {
			app.PointerClick(key.X+key.W/2, key.Y+key.H/2, now)
			return
		}
	}
	t.Fatalf("osk key %q not found", id)
}

func TestPointerMoveDismissesAttract(t *testing.T) {
	t.Parallel()
	app := pointerApp()
	app.attractActive = true
	now := time.Now()
	app.PointerMove(400, 300, now)
	if app.AttractActive() {
		t.Fatal("mouse move should dismiss attract")
	}
}

func TestMediaReturnDoesNotExposeHiddenRoomTargets(t *testing.T) {
	snap := Snapshot{Screen: testDrawGrid(), Room: RoomSnapshot{Open: true}, Session: SessionSnapshot{State: "active", MediaSelector: true, ControlsOpen: true}}
	for _, point := range [][2]int{{10, 10}, {640, 360}, {1270, 710}} {
		if hit := HitTest(snap, point[0], point[1]); hit.Kind != PointerNone {
			t.Fatalf("hidden UI received pointer: %+v", hit)
		}
	}
}
