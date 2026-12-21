package tenfoot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"

	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const homeRoomScript = `
loads = 0
function load()
  loads = loads + 1
end
function on_input(cmd)
  if cmd == "sort" then rooms.open("nested") return true end
  return false
end
function draw()
  gfx.rect(0, 0, 10, 10, "#fff")
end
`

const homeFromNestedScript = `
function on_input(cmd)
  if cmd == "filter_next" then rooms.home() return true end
  return false
end
function draw()
  gfx.rect(0, 0, 10, 10, "#fff")
end
`

func TestHomeRoomOpensAsRootAndHomeClearsStack(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "main-menu", homeRoomScript),
		testRoomPack(t, "nested", homeFromNestedScript),
	})
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(index, "")
	app.SetHomeRooms(true)
	app.SetHomeRoom("main-menu")
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	now := time.Now()

	snap := waitFor(t, app, "home room root", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "main-menu" && len(s.Room.Parents) == 0
	})
	if snap.Room.Err != "" {
		t.Fatalf("room err %q", snap.Room.Err)
	}
	app.mu.Lock()
	root := app.room
	loads := luaGlobalNumber(app, "loads")
	app.mu.Unlock()
	if root == nil || loads != 1 {
		t.Fatalf("root load loads=%v", loads)
	}

	app.HandleCommand(CmdSortCycle, now)
	waitFor(t, app, "nested", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "nested" && len(s.Room.Parents) == 1 && s.Room.Parents[0] == "main-menu"
	})
	app.HandleCommand(CmdBack, now)
	waitFor(t, app, "back to home room", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "main-menu" && len(s.Room.Parents) == 0
	})
	app.mu.Lock()
	same := app.room == root
	loads = luaGlobalNumber(app, "loads")
	app.mu.Unlock()
	if !same || loads != 1 {
		t.Fatalf("back reloaded the home room same=%v loads=%v", same, loads)
	}

	app.HandleCommand(CmdBack, now)
	app.mu.Lock()
	same = app.room == root
	app.mu.Unlock()
	if snap = app.Snapshot(); !same || !snap.Room.Open || snap.Room.ID != "main-menu" {
		t.Fatalf("back at home root left Home: same=%v room=%+v", same, snap.Room)
	}

	app.HandleCommand(CmdSortCycle, now)
	waitFor(t, app, "nested again", func(s Snapshot) bool { return s.Room.ID == "nested" })
	app.mu.Lock()
	root = app.roomStack[0]
	app.mu.Unlock()
	app.HandleCommand(CmdHome, now)
	waitFor(t, app, "home clears stack", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "main-menu" && len(s.Room.Parents) == 0
	})
	app.mu.Lock()
	same = app.room == root
	stack := len(app.roomStack)
	app.mu.Unlock()
	if !same || stack != 0 {
		t.Fatalf("home did not restore the root room same=%v stack=%d", same, stack)
	}

	app.HandleCommand(CmdSortCycle, now)
	waitFor(t, app, "nested for rooms.home", func(s Snapshot) bool { return s.Room.ID == "nested" })
	app.HandleCommand(CmdFilterNext, now)
	waitFor(t, app, "rooms.home", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "main-menu" && len(s.Room.Parents) == 0
	})
}

func TestHomeRoomLibraryIgnoresHomeRoom(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "main-menu", homeRoomScript),
	})
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(index, "")
	app.SetHomeRooms(false)
	app.SetHomeRoom("main-menu")
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "library", func(s Snapshot) bool { return len(s.Games) == 2 && !s.Loading })
	snap := app.Snapshot()
	if snap.Room.Open {
		t.Fatal("library start opened a room")
	}
	time.Sleep(50 * time.Millisecond)
	if n := countUIPosts(h.uiPostsSnapshot(), "ui.home_room_fallback"); n != 0 {
		t.Fatalf("library mode emitted %d fallbacks", n)
	}
	app.HandleCommand(CmdHome, time.Now())
	if snap = app.Snapshot(); snap.Room.Open {
		t.Fatal("the diagnostic bare library opened a room for Home")
	}
}

func TestHomeRoomFallbackOpensBuiltInHomeAndDiagnostic(t *testing.T) {
	for _, id := range []string{systemRoomID, hardwareRoomID} {
		t.Run(id, func(t *testing.T) {
			assertHomeRoomFallback(t, id, "internal setup", rooms.NewIndex([]rooms.Pack{
				testRoomPack(t, id, homeRoomScript),
				testRoomPack(t, defaultHomeID, homeRoomScript),
			}))
		})
	}
	t.Run("missing", func(t *testing.T) {
		assertHomeRoomFallback(t, "zz-missing-home", "missing", rooms.NewIndex([]rooms.Pack{
			testRoomPack(t, defaultHomeID, homeRoomScript),
		}))
	})
	t.Run("invalid id", func(t *testing.T) {
		assertHomeRoomFallback(t, "ZZ-Bad", "invalid id", rooms.NewIndex([]rooms.Pack{
			testRoomPack(t, defaultHomeID, homeRoomScript),
		}))
	})
	t.Run("invalid pack", func(t *testing.T) {
		bad := rooms.Pack{Manifest: rooms.Manifest{ID: "zz-invalid-pack", Title: "Broken pack"}, Err: errors.New("broken manifest")}
		assertHomeRoomFallback(t, "zz-invalid-pack", "invalid", rooms.NewIndex([]rooms.Pack{
			testRoomPack(t, defaultHomeID, homeRoomScript),
			bad,
		}))
	})
	t.Run("open failed", func(t *testing.T) {
		ghost := rooms.Pack{Manifest: rooms.Manifest{ID: "zz-ghost-open", Title: "Ghost room"}}
		assertHomeRoomFallback(t, "zz-ghost-open", "open failed", rooms.NewIndex([]rooms.Pack{ghost, testRoomPack(t, defaultHomeID, homeRoomScript)}))
	})
}

func assertHomeRoomFallback(t *testing.T, id, reason string, index *rooms.Index) {
	t.Helper()
	h := newRoomHost(t)
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(index, "")
	app.SetHomeRooms(true)
	app.SetHomeRoom(id)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	snap := waitFor(t, app, "built-in Home", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == defaultHomeID
	})
	if strings.Contains(snap.Status, id) || strings.Contains(snap.Room.Err, id) || strings.Contains(snap.LoadErr, id) {
		t.Fatalf("tv text leaked %q status=%q err=%q load=%q", id, snap.Status, snap.Room.Err, snap.LoadErr)
	}
	ev := waitForUIPost(t, h, "ui.home_room_fallback")
	if ev.Detail["room"] != id || ev.Detail["reason"] != reason {
		t.Fatalf("diagnostic %+v want room=%s reason=%s", ev.Detail, id, reason)
	}
	for i := 0; i < 8; i++ {
		app.Tick(time.Now())
	}
	time.Sleep(40 * time.Millisecond)
	if n := countUIPosts(h.uiPostsSnapshot(), "ui.home_room_fallback"); n != 1 {
		t.Fatalf("fallback events %d, want one per start", n)
	}
}

func TestHomeRoomSurvivesPrefsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{
		SafeAreaPct: DefaultSafeAreaPct,
		Layout:      "grid",
		Home:        "rooms",
		HomeRoom:    "main-menu",
	}); err != nil {
		t.Fatal(err)
	}
	app := newTestApp(nil, 1280, 720, 10)
	app.SetPrefsPath(path)
	app.SetHomeRooms(true)
	app.SetSafeAreaPct(0.05)
	app.mu.Lock()
	app.persistPrefsLocked("safe-area")
	app.mu.Unlock()
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.HomeRoom != "main-menu" || got.Home != "rooms" {
		t.Fatalf("prefs after save %+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"home_room": "main-menu"`) {
		t.Fatalf("json dropped home_room: %s", raw)
	}
}

func TestHomeRoomFlagPrefEnvPrecedence(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "")
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{
		SafeAreaPct: DefaultSafeAreaPct,
		Layout:      "grid",
		Home:        "rooms",
		HomeRoom:    "from-pref",
	}); err != nil {
		t.Fatal(err)
	}
	opts := Options{PrefsPath: path}.normalized()
	if opts.HomeRoom != "from-pref" || opts.Home != "rooms" {
		t.Fatalf("pref %#v", opts.HomeRoom)
	}
	opts = Options{PrefsPath: path, HomeRoom: "from-flag"}.normalized()
	if opts.HomeRoom != "from-flag" {
		t.Fatalf("flag %#v", opts.HomeRoom)
	}
	t.Setenv("FOGCAST_HOME_ROOM", "from-env")
	opts = Options{PrefsPath: path}.normalized()
	if opts.HomeRoom != "from-pref" {
		t.Fatalf("pref should beat env, got %#v", opts.HomeRoom)
	}
	opts = Options{PrefsPath: filepath.Join(t.TempDir(), "missing.json")}.normalized()
	if opts.HomeRoom != "from-env" {
		t.Fatalf("env fallback %#v", opts.HomeRoom)
	}
	opts = Options{PrefsPath: path, HomeRoom: "from-flag"}.normalized()
	if opts.HomeRoom != "from-flag" {
		t.Fatalf("flag should beat env %#v", opts.HomeRoom)
	}
}

func TestConfiguredAppAppliesHomeRoom(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "from-env")
	t.Setenv("FOGCAST_THEME", "")
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	opts := Options{
		APIBase:   "http://127.0.0.1:9",
		PrefsPath: path,
		Home:      "rooms",
		HomeRoom:  "main-menu",
		Theme:     "default",
		Width:     1280,
		Height:    720,
	}.normalized()
	app, err := configuredTestApp(opts)
	if err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if !app.homeRooms || app.homeRoom != "main-menu" {
		t.Fatalf("homeRooms=%v homeRoom=%q", app.homeRooms, app.homeRoom)
	}
}

// Home is rooms on every backend. A saved "library" from the old Settings
// switch is not read; only an explicit -home library (diagnostics) keeps it.
func TestHomeIsRoomsUnlessDiagnosticFlag(t *testing.T) {
	for _, tc := range []struct {
		name, saved, flag string
		set               bool
		want              string
	}{
		{name: "unset", want: "rooms"},
		{name: "saved library", saved: "library", want: "rooms"},
		{name: "flag rooms", flag: "rooms", set: true, want: "rooms"},
		{name: "flag library", flag: "library", set: true, want: "library"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tenfoot.json")
			if err := saveTenfootPrefs(path, tenfootPrefs{Home: tc.saved}); err != nil {
				t.Fatal(err)
			}
			opts := Options{PrefsPath: path, Home: tc.flag, HomeSet: tc.set}.normalized()
			if opts.Home != tc.want {
				t.Fatalf("home = %q, want %q", opts.Home, tc.want)
			}
		})
	}
}

func TestKitHomeDefaultOpensAndBackKeepsReleaseHome(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "")
	h := newRoomHost(t)
	opts := Options{GFX: "menu-display", Home: "rooms", HomeSet: true, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}.normalized()
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(opts.PrefsPath)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(opts.HomeRoom)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "kit Home root", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == defaultHomeID && s.Room.Err == ""
	})
	app.HandleCommand(CmdBack, time.Now())
	snap := app.Snapshot()
	if !snap.Room.Open || snap.Room.ID != defaultHomeID {
		t.Fatalf("Back must keep release Home open: room=%v id=%q", snap.Room.Open, snap.Room.ID)
	}
}

func TestKitHomeAllCoresBackKeepsHome(t *testing.T) {
	h := newRoomHost(t)
	opts := Options{GFX: "menu-display", Home: "rooms", HomeSet: true, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}.normalized()
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(opts.PrefsPath)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(opts.HomeRoom)
	app.SetAllCores(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "kit Home root", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == defaultHomeID && s.Room.Err == ""
	})
	app.HandleCommand(CmdBack, time.Now())
	snap := app.Snapshot()
	if !snap.Room.Open || snap.Room.ID != defaultHomeID {
		t.Fatalf("Back with all cores shown must keep Home: room=%v id=%q", snap.Room.Open, snap.Room.ID)
	}
}

// The initial launcher inventory succeeds, but the home room's independent
// read races startup. A later successful read must populate the same room.
type startupRoomCores struct {
	fakeLocalCores
	listMu    sync.Mutex
	listCalls int
}

func (f *startupRoomCores) List(ctx context.Context) ([]localcores.Core, error) {
	f.listMu.Lock()
	f.listCalls++
	call := f.listCalls
	f.listMu.Unlock()
	if call == 2 {
		return nil, localcores.ErrUnavailable
	}
	return f.fakeLocalCores.List(ctx)
}
func TestConfiguredInstalledHomeRecoversStartupList(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "")
	h := newRoomHost(t)
	// Setup is done, so the kit opens Home rather than first-run setup.
	prefs := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(prefs, tenfootPrefs{SafeAreaPct: DefaultSafeAreaPct, SetupDone: true}); err != nil {
		t.Fatal(err)
	}
	// Pong is held back from v1, so the fixture lists all cores.
	opts := Options{GFX: "menu-display", APIBase: h.server.URL, Home: "rooms", HomeSet: true, AllCores: true, PrefsPath: prefs}.normalized()
	app, err := configuredTestApp(opts)
	if err != nil {
		t.Fatal(err)
	}
	cores := &startupRoomCores{fakeLocalCores: fakeLocalCores{cores: []localcores.Core{{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Launchable: true}}}}
	app.SetKitLocal(cores, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	openKitHomeSystems(t, app)
	snap := focusSystemsTile(t, app, "Pong", func(s Snapshot) bool {
		return s.Room.Destination.Availability == rooms.AvailReady
	})
	// The retried kit list is what makes Pong's family Ready.
	if d := snap.Room.Destination; d.Label != "Pong" || d.Availability != rooms.AvailReady {
		t.Fatalf("destination %+v", d)
	}
	cores.listMu.Lock()
	defer cores.listMu.Unlock()
	if cores.listCalls < 3 {
		t.Fatalf("startup read was not retried: %d", cores.listCalls)
	}
}

// A kit that boots on Library has no resolved home room. Switching to Rooms
// in Settings must open the kit Home on confirm, before the process
// restarts, without storing that implicit id as home_room.
func TestThemeDefaultsToRetro(t *testing.T) {
	t.Setenv("FOGCAST_THEME", "")
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if got := (Options{PrefsPath: path}).normalized().Theme; got != theme.NameRetro {
		t.Fatalf("default theme %q", got)
	}
	if err := saveTenfootPrefs(path, tenfootPrefs{Theme: theme.NameDefault}); err != nil {
		t.Fatal(err)
	}
	if got := (Options{PrefsPath: path}).normalized().Theme; got != theme.NameDefault {
		t.Fatalf("saved theme %q", got)
	}
}

// Search on the GAMES Home takes a keyboard's text: Tab opens it, typed
// characters reach the room instead of acting as shortcuts, and Enter ends
// it.
func TestKitHomeSearchTakesTypedText(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "")
	h := newRoomHost(t)
	opts := Options{GFX: "menu-display", Home: "rooms", HomeSet: true, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}.normalized()
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(opts.PrefsPath)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(opts.HomeRoom)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "kit Home root", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == defaultHomeID && s.Room.Err == ""
	})
	if app.OSKOpen() {
		t.Fatal("Home takes typed text before Search opens")
	}
	app.HandleCommand(CmdTab, time.Now())
	if !app.OSKOpen() {
		t.Fatal("Tab on Home did not open Search for typed text")
	}
	app.TypeText("hq", time.Now())
	waitFor(t, app, "typed text in the search field", func(s Snapshot) bool { return roomTextHas(s, "hq") })
	app.SearchBackspace(time.Now())
	waitFor(t, app, "backspace in the search field", func(s Snapshot) bool { return !roomTextHas(s, "hq") && roomTextHas(s, "h") })
	app.ConfirmSearch(time.Now())
	if app.OSKOpen() {
		t.Fatal("Enter did not end Search's typing")
	}
	if snap := app.Snapshot(); !snap.Room.Open || snap.Room.ID != defaultHomeID {
		t.Fatalf("Search left Home: %+v", snap.Room)
	}
}

// Back never strands the kit in the old Library: Back on the fallback
// picker, and Back in a Library with no room to return to, both go Home.
// With no room on screen (Home failed to open), Back tries Home again.
func TestBackWithNoRoomGoesHome(t *testing.T) {
	t.Setenv("FOGCAST_HOME_ROOM", "")
	h := newRoomHost(t)
	opts := Options{GFX: "menu-display", Home: "rooms", HomeSet: true, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}.normalized()
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(opts.PrefsPath)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(opts.HomeRoom)
	app.SetAllCores(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "kit Home root", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == defaultHomeID && s.Room.Err == ""
	})
	app.mu.Lock()
	app.closeAllRoomsLocked()
	app.mu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	if snap := app.Snapshot(); !snap.Room.Open || snap.Room.ID != defaultHomeID {
		t.Fatalf("Back with no room did not go Home: room=%v id=%q", snap.Room.Open, snap.Room.ID)
	}
}
