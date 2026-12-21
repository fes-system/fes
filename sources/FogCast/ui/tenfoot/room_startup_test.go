package tenfoot

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// Drive the real startup path and Lua watchdog with a controllable tick clock.
func startupSetup(t *testing.T, pack rooms.Pack) *homeRecoverFixture {
	t.Helper()
	h := newRoomHost(t)
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.roomBudget = rooms.DefaultBudget()
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex([]rooms.Pack{pack}), "")
	app.SetFirstRun(true)
	app.SetHomeRooms(true)
	app.SetHomeRoom("main-menu")
	t.Cleanup(func() { app.mu.Lock(); defer app.mu.Unlock(); app.closeAllRoomsLocked() })
	app.mu.Lock()
	app.showHomeLocked()
	app.mu.Unlock()
	return &homeRecoverFixture{t: t, app: app, now: time.Now().Add(time.Second)}
}

func TestStartupSetupRetriesDrawOnFreshVM(t *testing.T) {
	pack := testRoomPack(t, "example.setup-controllers", spinningRoomScript)
	f := startupSetup(t, pack)
	f.tick(0)
	failed := f.room()
	if !errors.Is(failed.Err(), rooms.ErrBudget) {
		t.Fatalf("expected a real watchdog failure, got %v", failed.Err())
	}
	snap := f.app.Snapshot()
	if !snap.Room.Starting || snap.Room.Err != "" || snap.Room.Destination.Set() || snap.HeaderHint() != "" {
		t.Fatalf("leaked failed room or controls: %+v hint=%q", snap.Room, snap.HeaderHint())
	}
	labels := map[string]gpuTexture{}
	presentFrame(gfx.NewRecorder(), snap, map[string]gpuTexture{}, labels, false)
	if len(labels) != 1 {
		t.Fatalf("expected only the startup label, got %d labels", len(labels))
	}
	for _, label := range labels {
		if label.labelSource != "Starting FES…" {
			t.Fatalf("unexpected startup label %q", label.labelSource)
		}
	}
	f.app.HandleCommand(CmdSelect, f.now)
	f.tick(249 * time.Millisecond)
	f.wantSame(failed, "waiting")
	// Simulate the transient stall clearing on the next load.
	pack.FS.(fstest.MapFS)["main.lua"].Data = []byte(`function draw()
		assert(room.setup.step == 1)
		gfx.clear("#123456")
	end`)
	f.tick(time.Millisecond)
	snap = f.app.Snapshot()
	if f.room() == failed || snap.Room.Starting || snap.Room.Err != "" || !snap.Room.Frame.HasClear ||
		snap.Room.Frame.Clear != gfx.RGB(0x12, 0x34, 0x56) || f.app.setup.done {
		t.Fatalf("expected a fresh setup frame on the retry tick: %+v", snap.Room)
	}
}

func TestStartupSetupPersistentTimeout(t *testing.T) {
	f := startupSetup(t, testRoomPack(t, "example.setup-controllers", spinningRoomScript))
	f.tick(0)
	for _, delay := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second} {
		failed := f.room()
		f.tick(delay - time.Millisecond)
		f.wantSame(failed, "before backoff")
		if !f.app.Snapshot().Room.Starting {
			t.Fatal("expected startup screen while waiting")
		}
		f.tick(time.Millisecond)
		if f.room() == failed || !errors.Is(f.room().Err(), rooms.ErrBudget) {
			t.Fatal("expected a fresh attempt at the deadline")
		}
	}
	if snap := f.app.Snapshot(); snap.Room.Starting || !strings.Contains(snap.Room.Err, "budget") {
		t.Fatalf("persistent failure stayed hidden: %+v", snap.Room)
	}
	failed := f.room()
	f.tick(time.Minute)
	f.wantSame(failed, "exhausted retries")
}

func TestStartupSetupDeadlineAndNavigation(t *testing.T) {
	t.Run("settings cannot extend grace", func(t *testing.T) {
		f := startupSetup(t, testRoomPack(t, "example.setup-controllers", spinningRoomScript))
		f.tick(0)
		failed := f.room()
		f.app.HandleCommand(CmdSettings, f.now)
		f.tick(time.Second)
		f.wantSame(failed, "settings open")
		f.tick(3 * time.Second)
		f.app.HandleCommand(CmdSettings, f.now)
		f.tick(0)
		f.wantSame(failed, "expired")
		if snap := f.app.Snapshot(); snap.Room.Starting || snap.Room.Err == "" {
			t.Fatal("expired retry still hidden")
		}
	})
	t.Run("back cancels", func(t *testing.T) {
		f := startupSetup(t, testRoomPack(t, "example.setup-controllers", spinningRoomScript))
		f.tick(0)
		f.app.HandleCommand(CmdBack, f.now)
		f.tick(time.Second)
		if snap := f.app.Snapshot(); snap.Room.Open || !snap.RoomPicker.Open {
			t.Fatal("startup retry took over after Back")
		}
	})
	t.Run("input ends grace", func(t *testing.T) {
		f := startupSetup(t, testRoomPack(t, "example.setup-controllers", failingHomeScript))
		f.tick(0)
		f.app.HandleCommand(CmdSortCycle, f.now)
		f.tick(0)
		if snap := f.app.Snapshot(); snap.Room.Starting || !strings.Contains(snap.Room.Err, "budget") {
			t.Fatal("timeout after input was hidden")
		}
	})
}

func TestStartupSetupLoadTimeoutThenScriptError(t *testing.T) {
	pack := testRoomPack(t, "example.setup-controllers", "function load() while true do end end")
	f := startupSetup(t, pack)
	if snap := f.app.Snapshot(); !snap.Room.Starting || snap.Room.Err != "" || strings.Contains(snap.Status, "budget") {
		t.Fatalf("load failure leaked before first tick: %+v status=%q", snap.Room, snap.Status)
	}
	pack.FS.(fstest.MapFS)["main.lua"].Data = []byte(`function load() error("boom") end`)
	f.tick(0)
	if snap := f.app.Snapshot(); snap.Room.Starting || !strings.Contains(snap.Room.Err, "boom") {
		t.Fatalf("script error hidden: %+v", snap.Room)
	}
	failed := f.room()
	f.tick(time.Minute)
	f.wantSame(failed, "script errors are final")
}

func TestStartupInstalledSetupRetainsSelectedRevision(t *testing.T) {
	root := t.TempDir()
	installedTestRoom(t, root, "example.setup-controllers", "Previous", "function draw() end")
	selected := installedTestRoom(t, root, "example.setup-controllers", "Selected", spinningRoomScript)
	f := startupSetup(t, selected)
	if snap := f.app.Snapshot(); !snap.Room.Starting || snap.Room.Title != "Selected" {
		t.Fatalf("installed trial did not enter startup recovery: %+v", snap.Room)
	}
	f.tick(0)
	if f.room().Revision() != selected.Revision || !f.app.Snapshot().Room.Starting {
		t.Fatal("startup retry lost the installed setup step selection")
	}
}

func TestStartupSetupNoTimeForAnotherRetry(t *testing.T) {
	f := startupSetup(t, testRoomPack(t, "example.setup-controllers", spinningRoomScript))
	f.now = f.app.roomStartup.until.Add(-100 * time.Millisecond)
	f.tick(0)
	if snap := f.app.Snapshot(); snap.Room.Starting || !strings.Contains(snap.Room.Err, "budget") {
		t.Fatal("timeout hidden without time for another attempt")
	}
}

func TestStartupScreenMatchesSetupPalette(t *testing.T) {
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Retro(), theme.Night(), theme.Arcade()} {
		snap := Snapshot{Grid: testDrawGrid(), Theme: th, Room: RoomSnapshot{Open: true, Starting: true}}
		rec := gfx.NewRecorder()
		drawRoom(rec, snap, nil, map[string]gpuTexture{}, map[string]struct{}{})
		if th.Name == theme.NameDefault {
			th = theme.Paper()
		}
		if len(rec.Calls) != 2 || rec.Calls[0].Op != "Clear" || rec.Calls[0].Color != th.SofaBackground ||
			rec.Calls[1].Op != "DrawMask" || rec.Calls[1].Color != th.Text {
			t.Errorf("%s startup frame: %+v", snap.Theme.Name, rec.Calls)
		}
	}
}
