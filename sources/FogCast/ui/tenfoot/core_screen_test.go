package tenfoot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// coreScreenHost is a room host that also answers the hardware read, as a
// kit host does, with every v1 computer ready and no session.
func coreScreenHost(t *testing.T, games []hostclient.Game) *roomHost {
	t.Helper()
	h := newRoomHost(t)
	h.games = games
	original, err := url.Parse(h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(original)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() == nil {
			http.Error(w, "fixture host unavailable", http.StatusBadGateway)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/hardware" {
			h.mu.Lock()
			state := h.state
			h.mu.Unlock()
			snap := hostclient.HardwareSnapshot{Session: &hostclient.SessionResult{State: state}}
			for _, g := range games {
				if len(g.Media) == 0 {
					snap.Computers = append(snap.Computers, hostclient.ShelfComputer{GameID: g.ID, Title: g.Title, CoreID: g.CoreID, Ready: true})
				}
			}
			_ = json.NewEncoder(w).Encode(snap)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	h.server = server
	return h
}

// The whole route a person takes: Home's Spectrum tile, the core screen it
// opens with Home's own payload, and Start.
func TestHomeFamilyOpensCoreScreenAndStartsAGame(t *testing.T) {
	games := []hostclient.Game{
		homeMachineEntry("spectrum", "fes.spectrum"),
		homeTitleEntry("lunar", "Lunar Courier", "fes.spectrum"),
	}
	h := coreScreenHost(t, games)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{
		SafeAreaPct: DefaultSafeAreaPct, SetupDone: true, FirmwareInfoSeen: []string{"zx81", "spectrum"},
	}); err != nil {
		t.Fatal(err)
	}
	app := startHomeLoungeOn(t, h, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	openKitHomeSystems(t, app)
	focusSystemsTile(t, app, "ZX Spectrum", func(Snapshot) bool { return true })
	app.HandleCommand(CmdSelect, time.Now())
	text := func(s Snapshot) string {
		var b strings.Builder
		for _, op := range s.Room.Frame.Ops {
			b.WriteString(op.Text)
			b.WriteByte('\n')
		}
		return b.String()
	}
	s := waitFor(t, app, "core screen with its games", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == coreRoomID && !s.FirmwareCard.Open && roomHit(s, "game:2").ID != "" &&
			strings.Contains(text(s), "Ready\n")
	})
	for _, want := range []string{"ZX Spectrum 48K\n", "Lunar Courier\n", "1 in your library\n", "A Start this game\n"} {
		if !strings.Contains(text(s), want) {
			t.Fatalf("core screen is missing %q:\n%s", want, text(s))
		}
	}
	if h.launchCount() != 0 {
		t.Fatal("opening the core screen launched a game")
	}
	// Focus starts on the first game, so Confirm starts it.
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "launch", func(Snapshot) bool { return h.launchCount() == 1 })
	h.mu.Lock()
	launch := h.launches[0]
	h.mu.Unlock()
	if !strings.Contains(launch, `"lunar"`) {
		t.Fatalf("launched %s, want the first game", launch)
	}
}

// The system view and its Y menu as the kit draws them, at both kit sizes.
// Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestSystemViewDrawsItsMenu(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		games := []hostclient.Game{
			homeMachineEntry("spectrum", "fes.spectrum"),
			homeTitleEntry("lunar", "Lunar Courier", "fes.spectrum"),
			homeTitleEntry("attic", "Attic Rally", "fes.spectrum"),
		}
		h := coreScreenHost(t, games)
		dir := filepath.Join(t.TempDir(), "launcher")
		if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{
			SafeAreaPct: DefaultSafeAreaPct, SetupDone: true, FirmwareInfoSeen: []string{"zx81", "spectrum"},
		}); err != nil {
			t.Fatal(err)
		}
		app := startHomeLoungeOn(t, h, dir, &fakeLocalCores{cores: homeFixtureCores()}, size.w, size.h, false)
		app.SetTheme(theme.Retro())
		openKitHomeSystems(t, app)
		focusSystemsTile(t, app, "ZX Spectrum", func(Snapshot) bool { return true })
		app.HandleCommand(CmdSelect, time.Now())
		s := waitFor(t, app, "system view", func(s Snapshot) bool {
			return s.Room.Open && s.Room.ID == coreRoomID && !s.FirmwareCard.Open && roomHit(s, "game:2").ID != "" && roomTextHas(s, "Ready")
		})
		writeHomeScreenshot(t, s, "system-view")
		app.HandleCommand(CmdSearch, time.Now())
		s = waitFor(t, app, "system view menu", func(s Snapshot) bool { return roomTextHas(s, "About the 48K") })
		writeHomeScreenshot(t, s, "system-view-menu")
		// Back closes the menu and keeps the system view open.
		app.HandleCommand(CmdBack, time.Now())
		waitFor(t, app, "menu closed", func(s Snapshot) bool {
			return s.Room.Open && s.Room.ID == coreRoomID && !roomTextHas(s, "About the 48K") && roomTextHas(s, "Y Menu")
		})
		menu := usePlayStationPad(app).apply("Y Menu")
		s = waitFor(t, app, "the pad's own glyphs", func(s Snapshot) bool { return roomTextHas(s, menu) && !roomTextHas(s, "Y Menu") })
		writeHomeScreenshot(t, s, "system-view-playstation")
	}
}

// The system view's search as the kit draws it: the field over a long list,
// the on-screen keys, and the results. The launcher's own Y and B drive it.
// Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestSystemViewSearchesItsGames(t *testing.T) {
	names := []string{"Arcade Pool", "Attic Rally", "Canyon Run", "Dust Racer", "Harbour Mail", "Iron Lagoon", "Lunar Courier",
		"Lunar Lander", "Mole Patrol", "Night Ferry", "Orbit Nine", "Paper Kites", "Quartz", "River Lunar", "Skyline", "Tin Robots"}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		games := []hostclient.Game{homeMachineEntry("spectrum", "fes.spectrum")}
		for i, name := range names {
			games = append(games, homeTitleEntry(fmt.Sprintf("title-%d", i), name, "fes.spectrum"))
		}
		h := coreScreenHost(t, games)
		dir := filepath.Join(t.TempDir(), "launcher")
		if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{
			SafeAreaPct: DefaultSafeAreaPct, SetupDone: true, FirmwareInfoSeen: []string{"zx81", "spectrum"},
		}); err != nil {
			t.Fatal(err)
		}
		app := startHomeLoungeOn(t, h, dir, &fakeLocalCores{cores: homeFixtureCores()}, size.w, size.h, false)
		app.SetTheme(theme.Retro())
		openKitHomeSystems(t, app)
		focusSystemsTile(t, app, "ZX Spectrum", func(Snapshot) bool { return true })
		app.HandleCommand(CmdSelect, time.Now())
		s := waitFor(t, app, "system view", func(s Snapshot) bool {
			return s.Room.Open && s.Room.ID == coreRoomID && !s.FirmwareCard.Open && roomHit(s, "game:2").ID != "" && roomTextHas(s, "Ready") && roomTextHas(s, "Search these games")
		})
		writeHomeScreenshot(t, s, "system-view-long")
		app.HandleCommand(CmdSearch, time.Now())
		waitFor(t, app, "menu", func(s Snapshot) bool { return roomTextHas(s, "Search games") })
		app.HandleCommand(CmdSelect, time.Now())
		waitFor(t, app, "the keys", func(s Snapshot) bool { return roomTextHas(s, "DONE") })
		if !app.OSKOpen() {
			t.Fatal("a keyboard's characters are still shortcuts while the keys are up")
		}
		app.TypeText("lunarx", time.Now())
		app.HandleCommand(CmdBack, time.Now())
		s = waitFor(t, app, "results", func(s Snapshot) bool { return roomTextHas(s, "3 found") && roomTextHas(s, "lunar_") })
		writeHomeScreenshot(t, s, "system-view-search")
		app.ConfirmSearch(time.Now())
		s = waitFor(t, app, "results alone", func(s Snapshot) bool { return !roomTextHas(s, "DONE") && roomTextHas(s, "B Clear search") })
		writeHomeScreenshot(t, s, "system-view-results")
		app.HandleCommand(CmdBack, time.Now())
		waitFor(t, app, "every game", func(s Snapshot) bool {
			return s.Room.ID == coreRoomID && roomTextHas(s, "16 in your library") && roomTextHas(s, "B Back")
		})
	}
}
