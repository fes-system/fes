package tenfoot

import (
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const nasGames = "/run/fogcast/shares/nas/Games"

func placesHost() *fakeFolderHostServer {
	return &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-nes", System: "nes", Root: nasGames + "/NES"},
				{ID: "root-snes", System: "snes", Root: nasGames + "/SNES"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "nes", Label: "NES"}, {ID: "snes", Label: "SNES"}},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-nes", System: "nes", State: "done", Games: 1200},
			{RootID: "root-snes", System: "snes", State: "done", Games: 4000},
		}},
		places: &hostclient.GamesPlaces{
			Places: []hostclient.GamesPlace{
				{Path: "/media/fat/games", Fixed: true, State: "ready"},
				{Path: nasGames, State: "ready", Files: 5260, Systems: []hostclient.GamesPlaceSystem{
					{System: "nes", Path: "NES", Files: 1200, RootID: "root-nes"},
					{System: "snes", Path: "SNES", Files: 4000, RootID: "root-snes"},
					{System: "snes", Path: "Translations", Files: 12},
				}, Left: []hostclient.GamesPlaceLeft{
					{Path: "Few", Files: 3, Types: []string{".7z"}},
					{Path: "Mixed", Files: 57, Types: []string{".zip"}},
				}},
			},
			Offers: []string{"/run/fogcast/usb/0123/Roms"},
		},
	}
}

func openPlacesApp(t *testing.T, fh *fakeFolderHostServer) *App {
	t.Helper()
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-test")
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == defaultHomeID })
	return app
}

func settingsRowIDs(s Snapshot) []string {
	var ids []string
	for _, row := range s.Settings.Rows {
		ids = append(ids, row.ID)
	}
	return ids
}

// focusPlacesRow moves Down to a row of the open page.
func focusPlacesRow(t *testing.T, app *App, id string, now time.Time) {
	t.Helper()
	for range 32 {
		if s := app.Snapshot().Settings; s.Rows[s.Index].ID == id {
			return
		}
		app.HandleCommand(CmdDown, now)
	}
	t.Fatalf("row %q not found: %v", id, settingsRowIDs(app.Snapshot()))
}

func (f *fakeFolderHostServer) placeCall(t *testing.T, app *App, want string) {
	t.Helper()
	waitFor(t, app, want, func(s Snapshot) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return !s.Settings.Loading && slices.Contains(f.placeCalls, want)
	})
	waitFor(t, app, "saved", func(s Snapshot) bool { return s.Settings.Status != "saving" })
}

// Settings › Games folders lists the places FES looks through, a folder worth
// making one and what it could not sort, before the folders of each system.
func TestSettingsGamesFoldersListPlaces(t *testing.T) {
	fh := placesHost()
	app := openPlacesApp(t, fh)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitFor(t, app, "Settings", func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	place, offer := placeRow+":"+nasGames, placeOfferRow+":/run/fogcast/usb/0123/Roms"
	mixed, few := leftRow+":"+nasGames+"/Mixed", leftRow+":"+nasGames+"/Few"
	want := []string{settingsAddGamesID, placeRow + ":/media/fat/games", place, offer, mixed, few, "library-0", "library-1", "rescan-folders"}
	snap := waitFor(t, app, "the places", func(s Snapshot) bool { return slices.Equal(settingsRowIDs(s), want) })
	saveSettingsShot(t, snap, "games-places")
	for id, value := range map[string]string{place: "2 systems · 5260 files", mixed: "Not sorted · 57 files (.zip)"} {
		if row := settingsRowByID(t, app, id); row.Value != value {
			t.Errorf("%s = %q, want %q", id, row.Value, value)
		}
	}

	// The card's own folder can be rescanned but not removed.
	focusPlacesRow(t, app, want[1], now)
	app.HandleCommand(CmdSelect, now)
	if ids := settingsRowIDs(app.Snapshot()); ids[2] != placeScanRow+":/media/fat/games" || ids[3] != place {
		t.Fatalf("the card's choices: %v", ids)
	}
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, `POST /scan {"path":"/media/fat/games"}`)

	focusPlacesRow(t, app, place, now)
	app.HandleCommand(CmdSelect, now)
	saveSettingsShot(t, app.Snapshot(), "games-place-choices")
	focusPlacesRow(t, app, placeRemoveRow+":"+nasGames, now)
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, "DELETE ?path="+strings.ReplaceAll(nasGames, "/", "%2F"))

	focusPlacesRow(t, app, offer, now)
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, `POST {"path":"/run/fogcast/usb/0123/Roms"}`)

	focusPlacesRow(t, app, few, now)
	app.HandleCommand(CmdSelect, now)
	focusPlacesRow(t, app, leftIgnoreRow+":"+nasGames+"/Few", now)
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, `POST /ignore {"path":"`+nasGames+`/Few"}`)

	// A picks nothing until Left or Right has picked a system.
	focusPlacesRow(t, app, mixed, now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdLeft, now)
	if row := settingsRowByID(t, app, leftSystemRow+":"+nasGames+"/Mixed"); row.Value != "‹ SNES ›" {
		t.Fatalf("system = %q", row.Value)
	}
	saveSettingsShot(t, app.Snapshot(), "games-left-system")
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "the folder", func(s Snapshot) bool {
		return slices.Contains(settingsRowIDs(s), "library-2") && s.Settings.Status == ""
	})
	fh.mu.Lock()
	defer fh.mu.Unlock()
	if len(fh.patchBodies) != 1 || fh.settings.Libraries[2].System != "snes" || fh.settings.Libraries[2].Root != nasGames+"/Mixed" {
		t.Fatalf("saved %v", fh.patchBodies)
	}
}

// Folders that FES adds while the page is open show without leaving it.
func TestSettingsGamesFoldersFollowAPlace(t *testing.T) {
	fh := placesHost()
	fh.places.Places[1].State = "listing"
	app := openPlacesApp(t, fh)
	app.mu.Lock()
	app.openRoomGamesFoldersLocked()
	app.mu.Unlock()
	waitFor(t, app, "a place being listed", func(s Snapshot) bool {
		return slices.ContainsFunc(s.Settings.Rows, func(r SettingsRow) bool { return r.Value == "Looking: 5260 files so far" })
	})
	fh.mu.Lock()
	fh.settings.Libraries = append(slices.Clone(fh.settings.Libraries), hostclient.LibraryRoot{ID: "root-t", System: "snes", Root: nasGames + "/Translations"})
	fh.places.Places[1].State, fh.places.Places[1].Systems[2].RootID = "ready", "root-t"
	fh.mu.Unlock()
	waitFor(t, app, "the new folder", func(s Snapshot) bool { return slices.Contains(settingsRowIDs(s), "library-2") })
	// FES looks again and drops one, all between two polls: the place is
	// ready both times.
	fh.mu.Lock()
	fh.settings.Libraries = slices.Clone(fh.settings.Libraries)[:2]
	fh.places.Places[1].Systems = slices.Clone(fh.places.Places[1].Systems)[:2]
	fh.mu.Unlock()
	waitFor(t, app, "the folder gone", func(s Snapshot) bool { return !slices.Contains(settingsRowIDs(s), "library-2") })
}

// A system's page opens its own part: who picks the folders, the folders, one
// found but not used, and one more. Leaving goes back to the page.
func TestSystemPageOpensItsGamesFolders(t *testing.T) {
	fh := placesHost()
	app := openPlacesApp(t, fh)
	now := time.Now()
	app.mu.Lock()
	app.openRoomGamesFoldersLocked("snes")
	app.mu.Unlock()
	auto, found, add := folderAutoRow+":snes", folderFoundRow+":snes:"+nasGames+"/Translations", folderAddRow+":snes"
	snap := waitFor(t, app, "the system's folders", func(s Snapshot) bool {
		return slices.Equal(settingsRowIDs(s), []string{auto, "library-1", found, add})
	})
	saveSettingsShot(t, snap, "games-folders-system")
	focusPlacesRow(t, app, auto, now)
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, `PUT /systems/snes {"automatic":false}`)
	if row := settingsRowByID(t, app, auto); row.Value != "‹ Only the ones I pick ›" {
		t.Fatalf("row = %+v", row)
	}
	app.HandleCommand(CmdSelect, now)
	fh.placeCall(t, app, `PUT /systems/snes {"automatic":true}`)

	focusPlacesRow(t, app, found, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "the folder", func(s Snapshot) bool {
		return slices.Contains(settingsRowIDs(s), "library-2") && s.Settings.Status == ""
	})

	focusPlacesRow(t, app, add, now)
	app.HandleCommand(CmdSelect, now)
	shot := waitFor(t, app, "games screen", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.ID == gamesPlacesRoomID && roomTextHas(s, "ADD A FOLDER FOR SNES")
	})
	saveSettingsShot(t, shot, "games-folder-add")
	app.HandleCommand(CmdBack, now)
	waitFor(t, app, "the system's folders again", func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && slices.Contains(settingsRowIDs(s), add) && !slices.Contains(settingsRowIDs(s), "library-0")
	})
	app.HandleCommand(CmdBack, now)
	if s := app.Snapshot(); s.Settings.Open || s.Room.ID != defaultHomeID {
		t.Fatalf("Back left Settings %v on %s", s.Settings.Open, s.Room.ID)
	}
}
