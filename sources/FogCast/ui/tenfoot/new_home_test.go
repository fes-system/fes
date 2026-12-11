package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// newHomeGames is a small library: Elite on two computers, the rest on one.
func newHomeGames() []hostclient.Game {
	game := func(id, title, key, coreID, year, genre string, ready bool) hostclient.Game {
		return hostclient.Game{ID: id, Title: title, System: "fpga", CoreID: coreID, GameKey: key, Year: year, Genre: genre, Launchable: ready, State: "available", RootOnline: true, MediaID: id}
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
			return roomTextHas(s, "Computers  3") && roomTextHas(s, "SINCLAIR") && roomTextHas(s, "4 games") && s.Room.Destination.Kind == "family"
		})
		writeHomeScreenshot(t, snap, "new-systems")
		if snap.Room.Destination.Label != "Atari ST" {
			t.Fatalf("wall focus %+v", snap.Room.Destination)
		}

		// Down moves to the next maker's row.
		app.HandleCommand(CmdDown, time.Now())
		waitFor(t, app, "Sinclair row focused", func(s Snapshot) bool { return s.Room.Destination.Label == "Sinclair ZX81" })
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
