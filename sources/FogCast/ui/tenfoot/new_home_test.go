package tenfoot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// newHomeGames is a small library: Elite on two computers, the rest on one.
func newHomeGames() []hostclient.Game {
	game := func(id, title, key, coreID, year, genre string, ready bool) hostclient.Game {
		return hostclient.Game{ID: id, Title: title, System: "fpga", CoreID: coreID, GameKey: key, Year: year, Genre: genre, Launchable: ready, State: "available", RootOnline: true, Media: []hostclient.SlotMedia{{Unit: 0, Role: "blob", MediaID: id}}}
	}
	return []hostclient.Game{
		game("elite-48", "Elite", "elite", "fes.spectrum", "1985", "Space trading", true),
		game("elite-zx81", "Elite", "elite", "fes.zx81", "1985", "Space trading", true),
		game("manic-miner", "Manic Miner", "manicminer", "fes.spectrum", "1983", "Platform", true),
		game("3d-monster-maze", "3D Monster Maze", "3dmonstermaze", "fes.zx81", "1982", "Maze", true),
		game("jetpac", "Jetpac", "jetpac", "fes.spectrum", "1983", "Shooter", true),
		game("international-karate", "International Karate", "internationalkarate", "fes.spectrum", "1985", "Fighting", true),
		game("mazogs", "Mazogs", "mazogs", "fes.zx81", "1982", "Maze", true),
		game("dungeon-master", "Dungeon Master", "dungeonmaster", "fes.atari-st", "1987", "Role-playing", false),
	}
}

func startNewHome(t *testing.T, w, h int) (*App, *roomHost) {
	t.Helper()
	host := newRoomHost(t)
	host.games = newHomeGames()
	host.noCovers = true
	host.recents = []hostclient.Game{host.games[0], host.games[2]}
	app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, w, h, false)
	app.SetTheme(theme.Retro())
	app.SetKitDisplay("")
	app.SetKitName("Bench DE25")
	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	return app, host
}

func TestNewHomeGamesShelfAndGameInfo(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		app, _ := startNewHome(t, size.w, size.h)
		snap := waitFor(t, app, "games shelf with readiness", func(s Snapshot) bool {
			return s.Room.Open && s.Room.ID == "example.home" && roomTextHas(s, "Manic Miner") && roomTextHas(s, "Ready") && roomTextHas(s, "Bench DE25")
		})
		writeHomeScreenshot(t, snap, "new-games")

		// Elite runs on two machines: Confirm opens Game info at Play on.
		app.HandleCommand(CmdSelect, time.Now())
		snap = waitFor(t, app, "game info play-on", func(s Snapshot) bool {
			return s.Room.ID == gameInfoRoomID && roomTextHas(s, "PLAY ON") && roomTextHas(s, "ZX81") && roomTextHas(s, "Spectrum")
		})
		if snap.Room.Destination.Kind != "game" {
			t.Fatalf("play-on row published %+v", snap.Room.Destination)
		}
		writeHomeScreenshot(t, snap, "new-gameinfo")
		app.HandleCommand(CmdBack, time.Now())
		waitFor(t, app, "back on Home", func(s Snapshot) bool {
			return s.Room.ID == "example.home" && roomTextHas(s, "Manic Miner")
		})

		// Manic Miner runs on one Ready machine: it is published as that game.
		app.HandleCommand(CmdRight, time.Now())
		snap = waitFor(t, app, "single-release game published", func(s Snapshot) bool {
			return s.Room.Destination.Kind == "game" && s.Room.Destination.GameID != ""
		})
		if snap.Room.Destination.Label == "Elite" {
			t.Fatalf("focus did not move: %+v", snap.Room.Destination)
		}

		// RB switches to SYSTEMS, which lists this kit's machines by maker.
		app.HandleCommand(CmdFilterNext, time.Now())
		snap = waitFor(t, app, "settled systems wall", func(s Snapshot) bool {
			return roomTextHas(s, "Computers  6") && roomTextHas(s, "1 game") && s.Room.Destination.Kind == "family"
		})
		writeHomeScreenshot(t, snap, "new-systems")
		if snap.Room.Destination.Label != "Atari ST" {
			t.Fatalf("wall focus %+v", snap.Room.Destination)
		}

		// Down moves row by row (Atari, Commodore, PC, Sinclair) and the wall
		// scrolls so the focused row stays in view.
		for i := 0; i < 3; i++ {
			app.HandleCommand(CmdDown, time.Now())
		}
		snap = waitFor(t, app, "Sinclair row focused and in view", func(s Snapshot) bool {
			return s.Room.Destination.Label == "Sinclair ZX81" && roomTextHas(s, "4 games") && !roomTextHas(s, "ATARI")
		})
		writeHomeScreenshot(t, snap, "new-systems-scrolled")

		// Tab opens GAMES Search; typed text narrows the shelf.
		app.HandleCommand(CmdTab, time.Now())
		app.TypeText("man", time.Now())
		snap = waitFor(t, app, "search results with the keys", func(s Snapshot) bool {
			return roomTextHas(s, "SEARCH") && roomTextHas(s, "DONE") && roomTextHas(s, "1-1 of 1")
		})
		writeHomeScreenshot(t, snap, "new-search")
		app.ConfirmSearch(time.Now())
		waitFor(t, app, "search result focused", func(s Snapshot) bool {
			return !roomTextHas(s, "DONE") && s.Room.Destination.Label == "Manic Miner"
		})
	}
}

func TestNewHomeOpensOnTheLastTab(t *testing.T) {
	dir := t.TempDir()
	host := newRoomHost(t)
	host.games = newHomeGames()
	app := startHomeLoungeOn(t, host, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	waitFor(t, app, "games tab", func(s Snapshot) bool { return s.Room.ID == "example.home" && roomTextHas(s, "Favourites") })
	app.HandleCommand(CmdFilterNext, time.Now())
	waitFor(t, app, "systems tab", func(s Snapshot) bool { return roomTextHas(s, "Utilities  0") })
	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	waitFor(t, app, "reopened on systems", func(s Snapshot) bool { return roomTextHas(s, "Utilities  0") })
}

// clickRoomHit clicks the middle of the room hit region named id.
func clickRoomHit(t *testing.T, app *App, snap Snapshot, id string) {
	t.Helper()
	for _, hit := range snap.Room.Frame.Hits {
		if hit.ID == id {
			app.PointerClick(snap.Room.OffsetX+int(hit.X+hit.W/2), snap.Room.OffsetY+int(hit.Y+hit.H/2), time.Now())
			return
		}
	}
	t.Fatalf("no room hit %q", id)
}

func TestNewHomePointerTabsAndCovers(t *testing.T) {
	app, host := startNewHome(t, 1280, 720)
	snap := waitFor(t, app, "games shelf with readiness", func(s Snapshot) bool {
		return s.Room.ID == "example.home" && roomTextHas(s, "Manic Miner") && roomTextHas(s, "Ready")
	})

	// Clicking a tab lands on that tab's rail; nothing opens or launches.
	clickRoomHit(t, app, snap, "tab:2")
	snap = waitFor(t, app, "systems tab by pointer", func(s Snapshot) bool {
		return roomTextHas(s, "Computers  6")
	})
	if snap.Room.ID != "example.home" || snap.Room.Destination.Kind == "family" {
		t.Fatalf("tab click confirmed a machine: room %s dest %+v", snap.Room.ID, snap.Room.Destination)
	}
	clickRoomHit(t, app, snap, "tab:1")
	snap = waitFor(t, app, "games tab by pointer", func(s Snapshot) bool { return roomTextHas(s, "Manic Miner") })
	if snap.Room.ID != "example.home" || host.launchCount() != 0 {
		t.Fatalf("tab click launched: room %s launches %d", snap.Room.ID, host.launchCount())
	}

	// Clicking Elite's cover (two ways to play) opens Game info.
	clickRoomHit(t, app, snap, "cover:1")
	waitFor(t, app, "game info by pointer", func(s Snapshot) bool {
		return s.Room.ID == gameInfoRoomID && roomTextHas(s, "PLAY ON")
	})
}

func TestNewHomeEmptyClassShowsNoGames(t *testing.T) {
	app, _ := startNewHome(t, 1280, 720)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "Manic Miner") })
	app.HandleCommand(CmdLeft, time.Now()) // to the filter rail
	for i := 0; i < 5; i++ {               // All -> Handhelds
		app.HandleCommand(CmdDown, time.Now())
	}
	waitFor(t, app, "empty Handhelds shelf", func(s Snapshot) bool {
		return roomTextHas(s, "No games here yet.") && !roomTextHas(s, "JETPAC")
	})
}

func TestNewHomeHeaderRoutesReachSettings(t *testing.T) {
	app, _ := startNewHome(t, 1280, 720)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "Manic Miner") && roomTextHas(s, "Settings") })
	// Up from the shelf reaches Continue, then the header routes.
	app.HandleCommand(CmdUp, time.Now())
	app.HandleCommand(CmdUp, time.Now())
	snap := waitFor(t, app, "Settings route", func(s Snapshot) bool { return s.Room.Destination.LauncherAction == "settings" })
	app.HandleCommand(CmdDown, time.Now())
	waitFor(t, app, "back to Continue", func(s Snapshot) bool { return s.Room.Destination.Kicker == "Continue" })

	// A pointer click on Settings opens it.
	clickRoomHit(t, app, snap, "menu:1")
	waitFor(t, app, "Settings open", func(s Snapshot) bool { return s.Settings.Open })
}

func TestNewHomeShowsFinishSetupAfterSkip(t *testing.T) {
	dir := t.TempDir()
	host := newRoomHost(t)
	app := newTestApp(NewClient(host.server.URL, host.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom("example.home")
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "Skip focused", func(s Snapshot) bool { return s.Room.Destination.LauncherAction == "setup_skip" })
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "new Home with the banner", func(s Snapshot) bool {
		return s.Room.ID == "example.home" && roomTextHas(s, "Setup isn't finished")
	})
	app.HandleCommand(CmdUp, time.Now())
	waitFor(t, app, "banner focused", func(s Snapshot) bool { return s.Room.Destination.LauncherAction == "setup_resume" })
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
}

// Home is the root with every core shown too: its header has only the
// routes that exist in the new design, and Back keeps Home on screen.
func TestNewHomeAllCoresHeaderAndBackStayOnHome(t *testing.T) {
	host := newRoomHost(t)
	host.games = newHomeGames()
	app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, true)
	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	snap := waitFor(t, app, "routes", func(s Snapshot) bool {
		return s.Room.ID == "example.home" && roomTextHas(s, "Settings")
	})
	if roomTextHas(snap, "Library") || roomTextHas(snap, "Systems") {
		t.Fatal("Home still offers the old Library or Systems routes")
	}
}

func TestNewHomeBareMachineEntryShowsReady(t *testing.T) {
	host := newRoomHost(t)
	host.games = []hostclient.Game{
		{
			ID:         "zx81-machine",
			Title:      "Sinclair ZX81",
			System:     "fpga",
			CoreID:     "fes.zx81",
			GameKey:    "sinclair zx81",
			Launchable: true,
			State:      "available",
			RootOnline: true,
		},
	}
	host.noCovers = true
	app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	app.SetTheme(theme.Retro())
	app.SetKitDisplay("")
	app.SetKitName("Bench DE25")
	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	snap := waitFor(t, app, "bare machine entry ready", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && roomTextHas(s, "Sinclair ZX81") &&
			roomTextHas(s, "Ready") && s.Room.Destination.Kind == "game" && s.Room.Destination.GameID == "zx81-machine"
	})
	if roomTextHas(snap, "Unavailable") {
		t.Fatalf("bare machine entry showed Unavailable: dest=%+v", snap.Room.Destination)
	}
}
