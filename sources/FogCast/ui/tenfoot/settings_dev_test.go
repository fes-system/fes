package tenfoot

import (
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/kitdev"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// devModeApp is a kit's own screen on Home, with a kit host that keeps
// developer mode in store.
func devModeApp(t *testing.T, store *kitdev.Store) *App {
	t.Helper()
	return devModeAppSized(t, store, 1280, 720)
}

// devModeAppSized is devModeApp on a screen of the given size.
func devModeAppSized(t *testing.T, store *kitdev.Store, width, height int) *App {
	t.Helper()
	host := newRoomHost(t)
	host.games = newHomeGames()
	mux := http.NewServeMux()
	mux.Handle("/", host.server.Config.Handler)
	if store != nil {
		mux.Handle("/api/v1/kit/dev-mode", hostapi.KitDevModeHandler(store))
	} else {
		mux.Handle("/api/v1/kit/dev-mode", http.NotFoundHandler())
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), width, height)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom("example.home")
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetKitDisplay("")
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == "example.home" && roomTextHas(s, "Settings") })
	return app
}

func readDevModeNow(app *App) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.dev.readAt = time.Time{}
}

func openAboutRow(t *testing.T, app *App) SettingsRow {
	t.Helper()
	app.mu.Lock()
	app.openSettingsLocked()
	app.openSettingsSectionLocked(settingsSectionAbout)
	app.mu.Unlock()
	return settingsRowByID(t, app, devModeRow)
}

func TestDeveloperModeOffersTheKitAndHomeHoldsIt(t *testing.T) {
	user := filepath.Join(t.TempDir(), "dev-user")
	store := kitdev.New(filepath.Join(t.TempDir(), "dev-mode.json"), user)
	app := devModeApp(t, store)
	waitFor(t, app, "developer mode read", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.dev.supported
	})
	if snap := app.Snapshot(); roomTextHas(snap, "Hold kit") {
		t.Fatal("Home offers a hold outside developer mode")
	}

	if row := openAboutRow(t, app); row.Value != "Off" {
		t.Fatalf("developer mode starts %q", row.Value)
	}
	pressNetworkRow(t, app, devModeRow, CmdSelect, time.Now())
	waitFor(t, app, "developer mode on", func(Snapshot) bool { return settingsRowByID(t, app, devModeRow).Value != "Off" })
	app.mu.Lock()
	app.closeSettingsLocked()
	app.mu.Unlock()
	snap := waitFor(t, app, "Hold kit", func(s Snapshot) bool { return roomTextHas(s, "Hold kit") && roomTextHas(s, "Open to tests") })
	writeHomeScreenshot(t, snap, "dev-open")

	if err := os.WriteFile(user, []byte("lander\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readDevModeNow(app)
	snap = waitFor(t, app, "the pool job", func(s Snapshot) bool { return roomTextHas(s, "In use by lander") })
	clickRoomHit(t, app, snap, "menu:1")
	snap = waitFor(t, app, "held after the job", func(s Snapshot) bool {
		return roomTextHas(s, "Release kit") && roomTextHas(s, "In use by lander, then yours")
	})
	writeHomeScreenshot(t, snap, "dev-held-busy")
	if st, err := store.State(); err != nil || !st.Hold {
		t.Fatalf("hold not saved: %+v %v", st, err)
	}
	if err := os.Remove(user); err != nil {
		t.Fatal(err)
	}
	readDevModeNow(app)
	snap = waitFor(t, app, "held", func(s Snapshot) bool { return roomTextHas(s, "Held for you") })
	writeHomeScreenshot(t, snap, "dev-held")
	clickRoomHit(t, app, snap, "menu:1")
	waitFor(t, app, "released", func(s Snapshot) bool { return roomTextHas(s, "Hold kit") && roomTextHas(s, "Open to tests") })
	if st, err := store.State(); err != nil || st.Hold || !st.Enabled {
		t.Fatalf("release not saved: %+v %v", st, err)
	}
}

func TestDeveloperModeIsAbsentOnAnOlderKitHost(t *testing.T) {
	app := devModeApp(t, nil)
	waitFor(t, app, "no developer mode", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.dev.unsupported
	})
	app.mu.Lock()
	app.openSettingsLocked()
	app.openSettingsSectionLocked(settingsSectionAbout)
	app.mu.Unlock()
	for _, row := range app.Snapshot().Settings.Rows {
		if row.ID == devModeRow {
			t.Fatal("an older kit host shows developer mode")
		}
	}
}

// A kit shows the rows only some cores need while an installed core needs
// them, and its developer tools only in developer mode.
func TestSettingsHidesWhatNoInstalledCoreUses(t *testing.T) {
	t.Setenv("FES_SOFTWARE_BUNDLE_ID", "sha256:0123456789abcdef0123")
	store := kitdev.New(filepath.Join(t.TempDir(), "dev-mode.json"), filepath.Join(t.TempDir(), "dev-user"))
	app := devModeApp(t, store)
	waitFor(t, app, "developer mode and cores read", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.dev.supported && app.localInstallKnown
	})
	app.HandleCommand(CmdSettings, time.Now())
	for _, id := range []string{"pc-midi-synth", "video-profile", settingsSectionRowPrefix + settingsSectionEffects, "target", "add-target", settingsSectionRowPrefix + settingsSectionDiagnostics, "resolution", "versions"} {
		if section, ok := settingsSectionOfRow(app, id); ok {
			t.Errorf("%s shows in %s", id, section)
		}
	}
	if _, ok := settingsSectionOfRow(app, "update-versions"); !ok {
		t.Error("versions missing from Updates")
	}

	// A core installed since the last inventory read shows its settings
	// once Settings opens again.
	app.mu.Lock()
	fake := app.localCores.(*fakeLocalCores)
	app.dev.state.Enabled = true
	app.mu.Unlock()
	fake.mu.Lock()
	fake.cores = append(fake.cores, localcores.Core{CoreID: "fes.pc386", PackageID: "pc386-pkg", CPUPicture: true, MIDI: true})
	fake.mu.Unlock()
	app.mu.Lock()
	app.openSettingsLocked()
	app.mu.Unlock()
	waitFor(t, app, "settings reread what the cores use", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.localUses.midi
	})
	for _, id := range []string{"pc-midi-synth", settingsSectionRowPrefix + settingsSectionEffects, settingsSectionRowPrefix + settingsSectionDiagnostics} {
		if _, ok := settingsSectionOfRow(app, id); !ok {
			t.Errorf("%s missing with a core that uses it, in developer mode", id)
		}
	}
}

func TestDeveloperModeNamesSSHOnlyWhereItSwitchesIt(t *testing.T) {
	for _, on := range []bool{false, true} {
		if s := devModeStatus("linux", on); !strings.Contains(s, "SSH") {
			t.Errorf("Linux, on=%t: %q", on, s)
		}
		if s := devModeStatus("tamago", on); strings.Contains(s, "SSH") {
			t.Errorf("FesOS, on=%t: %q", on, s)
		}
	}
}
