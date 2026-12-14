package tenfoot

import (
	"encoding/json"
	"image/color"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// homeAttractHost is coreScreenHost with an attract playlist of one cover.
func homeAttractHost(t *testing.T, games []hostclient.Game) *roomHost {
	t.Helper()
	h := coreScreenHost(t, games)
	handle := strings.Repeat("cd", 32)
	pngBytes := mustPNG(t, 32, 16, color.RGBA{R: 20, G: 120, B: 200, A: 255})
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
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/attract":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"idle_seconds": 1,
				"items": []map[string]any{{
					"game_id": "lunar", "title": "Lunar Courier", "platform": "fpga", "cover": handle,
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/presentation/artwork/"+handle:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	h.server = server
	return h
}

// Home is a room, so attract must run over it when it sits at the root of
// the room stack, and stay off over any room opened from it.
func TestAttractRunsOverHomeRoomOnly(t *testing.T) {
	games := []hostclient.Game{
		homeMachineEntry("spectrum", "fes.spectrum"),
		homeTitleEntry("lunar", "Lunar Courier", "fes.spectrum"),
	}
	h := homeAttractHost(t, games)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{
		SafeAreaPct: DefaultSafeAreaPct, SetupDone: true, FirmwareInfoSeen: []string{"zx81", "spectrum"},
	}); err != nil {
		t.Fatal(err)
	}
	app := startHomeLoungeOn(t, h, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	waitFor(t, app, "kit Home", homeFamilySettled)

	armAttractSoon(app)
	waitFor(t, app, "attract over Home", func(s Snapshot) bool {
		app.Tick(time.Now())
		return s.Attract.Active && s.Attract.Title == "Lunar Courier" && s.Attract.Image != nil
	})
	app.HandleCommand(CmdFilterNext, time.Now())
	s := app.Snapshot()
	if s.Attract.Active {
		t.Fatal("attract still showing after input")
	}
	if !s.Room.Open || s.Room.ID != defaultHomeID {
		t.Fatalf("dismissing attract left room %q open=%v", s.Room.ID, s.Room.Open)
	}
	// The dismissing press is eaten: Home is still on GAMES.
	waitFor(t, app, "Home drawn again", func(s Snapshot) bool { return homeFamilySettled(s) && !s.Attract.Active })
	if roomTextHas(app.Snapshot(), "Utilities") {
		t.Fatal("the press that dismissed attract also switched Home's tab")
	}

	// A system view opened from Home keeps attract off.
	openKitHomeSystems(t, app)
	focusSystemsTile(t, app, "ZX Spectrum", func(Snapshot) bool { return true })
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "core screen", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == coreRoomID })
	armAttractSoon(app)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		app.Tick(time.Now())
		if app.Snapshot().Attract.Active {
			t.Fatal("attract ran over the system view")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
