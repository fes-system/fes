package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// placeOn names the top bar place on screen.
func placeOn(s Snapshot) string {
	switch {
	case s.Settings.Open && s.Settings.Section == settingsSectionList:
		return rooms.PlaceSettings
	case s.Room.ID == catalogRoomID:
		return rooms.PlaceCatalog
	case s.Room.ID == defaultHomeID && roomTextHas(s, "Favourites"):
		return rooms.PlaceGames
	case s.Room.ID == defaultHomeID && roomTextHas(s, "Utilities"):
		return rooms.PlaceSystems
	}
	return ""
}

func startTopBar(t *testing.T, w, h int, catalog bool) (press func(...Command), at func(string) Snapshot, app *App) {
	t.Helper()
	app, _ = startNewHome(t, w, h)
	if catalog {
		svc := &catalogRenderSvc{}
		svc.snap = rooms.CatalogSnapshot{Cores: []rooms.CatalogCoreItem{
			{SourceID: "org.fes.official", CoreID: "fes.zx81", Label: "Sinclair ZX81", Description: "The 1981 home computer.", CoreClass: "computer", Origin: "fes-native", Standing: "stable", Version: "1.4.0", Size: 3 << 20, Status: "ready", Installed: true},
			{SourceID: "org.fes.official", CoreID: "fes.spectrum", Label: "ZX Spectrum 48K", Description: "Sinclair's colour home computer.", CoreClass: "computer", Origin: "fes-native", Standing: "stable", Version: "1.2.0", Size: 4 << 20, Status: "ready"},
		}}
		app.SetCatalogService(svc)
	}
	app.mu.Lock()
	app.homeRoom = defaultHomeID
	app.openRoomLocked(defaultHomeID)
	app.mu.Unlock()
	press = func(cmds ...Command) {
		for _, cmd := range cmds {
			app.HandleCommand(cmd, time.Now())
		}
	}
	at = func(place string) Snapshot {
		t.Helper()
		return waitFor(t, app, place+" on screen", func(s Snapshot) bool { return placeOn(s) == place })
	}
	return press, at, app
}

// L1/R1 step through GAMES, SYSTEMS, Get More and Settings from each of them,
// both ways round. Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestTopBarStepsThroughEveryPlace(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		press, at, app := startTopBar(t, size.w, size.h, true)
		at(rooms.PlaceGames)
		for _, place := range []string{rooms.PlaceSystems, rooms.PlaceCatalog, rooms.PlaceSettings, rooms.PlaceGames} {
			press(CmdFilterNext)
			s := at(place)
			if place == rooms.PlaceCatalog {
				s = waitFor(t, app, "catalog rows", func(s Snapshot) bool { return roomTextHas(s, "Sinclair ZX81") })
			}
			writeHomeScreenshot(t, s, "top-bar-"+place)
		}
		for _, place := range []string{rooms.PlaceSettings, rooms.PlaceCatalog, rooms.PlaceSystems, rooms.PlaceGames} {
			press(CmdFilterPrev)
			at(place)
		}
	}
}

func TestTopBarPlacesStandOnHome(t *testing.T) {
	press, at, app := startTopBar(t, 1280, 720, true)
	at(rooms.PlaceGames)
	press(CmdFilterNext)
	at(rooms.PlaceSystems)
	press(CmdFilterNext)
	at(rooms.PlaceCatalog)
	press(CmdBack)
	at(rooms.PlaceSystems)

	press(CmdFilterNext)
	at(rooms.PlaceCatalog)
	press(CmdFilterNext)
	at(rooms.PlaceSettings)
	press(CmdBack)
	at(rooms.PlaceSystems)

	// Settings opened over Get More steps back onto the same page.
	press(CmdFilterNext)
	at(rooms.PlaceCatalog)
	app.mu.Lock()
	page := app.room
	app.mu.Unlock()
	press(CmdSettings)
	at(rooms.PlaceSettings)
	press(CmdFilterPrev)
	at(rooms.PlaceCatalog)
	app.mu.Lock()
	kept := app.room == page && len(app.roomStack) == 1
	app.mu.Unlock()
	if !kept {
		t.Fatal("Get More was opened again rather than kept")
	}
}

func TestTopBarWithoutACatalog(t *testing.T) {
	press, at, _ := startTopBar(t, 1280, 720, false)
	at(rooms.PlaceGames)
	press(CmdFilterPrev)
	at(rooms.PlaceSettings)
	press(CmdFilterPrev)
	at(rooms.PlaceSystems)
}

func TestTopBarTakesClicks(t *testing.T) {
	press, at, app := startTopBar(t, 1280, 720, true)
	at(rooms.PlaceGames)
	for _, place := range []string{rooms.PlaceSystems, rooms.PlaceCatalog, rooms.PlaceGames} {
		press(CmdSettings)
		s := at(rooms.PlaceSettings)
		lay, _ := settingsControlPanelLayout(s)
		for _, item := range lay.TopBar {
			if item.Place == place {
				app.PointerClick(item.Rect.X+item.Rect.W/2, item.Rect.Y+item.Rect.H/2, time.Now())
			}
		}
		at(place)
	}
}

// Up from the top row of tiles reaches the scope bar, where Left/Right pick
// the scope. A section keeps L1/R1 for its own scope.
func TestSettingsScopeBarTakesFocus(t *testing.T) {
	press, at, app := startTopBar(t, 1280, 720, true)
	press(CmdSettings)
	at(rooms.PlaceSettings)
	press(CmdDown, CmdUp)
	if s := app.Snapshot().Settings; s.ScopeFocus || s.Index != 0 {
		t.Fatalf("Up from the lower row: index %d, scope focus %v", s.Index, s.ScopeFocus)
	}
	press(CmdUp, CmdRight)
	s := app.Snapshot()
	if !s.Settings.ScopeFocus || s.Settings.ScopeKind == SettingsScopeDefault {
		t.Fatalf("Up then Right left the scope at %q, focus %v", s.Settings.ScopeLabel, s.Settings.ScopeFocus)
	}
	writeHomeScreenshot(t, s, "top-bar-settings-scope")
	press(CmdLeft, CmdDown, CmdSelect)
	s = app.Snapshot()
	if s.Settings.ScopeKind != SettingsScopeDefault || s.Settings.Section != settingsSectionDisplay {
		t.Fatalf("Left, Down, Confirm: scope %q in %q", s.Settings.ScopeLabel, s.Settings.Section)
	}
	press(CmdFilterNext)
	s = app.Snapshot()
	if s.Settings.Section != settingsSectionDisplay || s.Settings.ScopeKind == SettingsScopeDefault {
		t.Fatalf("RB in Display: scope %q in %q", s.Settings.ScopeLabel, s.Settings.Section)
	}
	writeHomeScreenshot(t, s, "top-bar-settings-display")
}
