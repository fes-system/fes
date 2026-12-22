package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// Back from a nested room shows the parent's own line, not the child's.
func TestParentRoomShowsItsStatusAfterNestedRoom(t *testing.T) {
	h := newRoomHost(t)
	app := newRoomApp(t, h, rooms.NewIndex(rooms.Examples()))
	app.mu.Lock()
	app.openRoomLocked("example.core")
	app.mu.Unlock()
	parent := waitRoom(t, app, "example.core").Status

	app.mu.Lock()
	app.openNestedRoomLocked("example.hardware", "")
	app.mu.Unlock()
	child := waitRoom(t, app, "example.hardware").Status
	if child == parent {
		t.Fatalf("nested room kept the parent's line %q", parent)
	}
	app.mu.Lock()
	app.leaveRoomLocked()
	app.mu.Unlock()
	snap := waitRoom(t, app, "example.core")
	if snap.Status != parent {
		t.Fatalf("status after Back = %q, want the parent's %q", snap.Status, parent)
	}
}
