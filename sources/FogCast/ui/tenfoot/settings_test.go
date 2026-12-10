package tenfoot

import (
	"encoding/json"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/theme"
)

func appSettingsCommitState(app *App) (idleSeconds int, hydrated bool) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.attractIdleSeconds, app.settingsHydrated
}

func TestTenfootPrefsAttractRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "FogCast", "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, Layout: "grid", AttractEnabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if prefsAttractEnabled(got) {
		t.Fatalf("attract should be off: %#v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"attract_enabled": false`) {
		t.Fatalf("json = %s", raw)
	}
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, Layout: "shelf"}); err != nil {
		t.Fatal(err)
	}
	got, err = loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if !prefsAttractEnabled(got) {
		t.Fatalf("missing attract_enabled should default on: %#v", got)
	}
}

func TestOptionsNormalizedLoadsThemePref(t *testing.T) {
	t.Setenv("FOGCAST_THEME", "")
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, Layout: "grid", Theme: "arcade"}); err != nil {
		t.Fatal(err)
	}
	opts := Options{PrefsPath: path}.normalized()
	if opts.Theme != "arcade" {
		t.Fatalf("pref theme %q", opts.Theme)
	}
	opts = Options{PrefsPath: path, Theme: "night"}.normalized()
	if opts.Theme != "night" {
		t.Fatalf("flag override %q", opts.Theme)
	}
	t.Setenv("FOGCAST_THEME", "night")
	opts = Options{PrefsPath: path}.normalized()
	if opts.Theme != "arcade" {
		t.Fatalf("prefs should beat env, got %q", opts.Theme)
	}
	opts = Options{PrefsPath: filepath.Join(t.TempDir(), "missing.json")}.normalized()
	if opts.Theme != "night" {
		t.Fatalf("env fallback %q", opts.Theme)
	}
}

func TestAppSetThemeAppearsInSnapshot(t *testing.T) {
	app := newTestApp(nil, 1280, 720, 10)
	if app.Snapshot().Theme.Name != theme.NameDefault {
		t.Fatalf("default %+v", app.Snapshot().Theme)
	}
	app.SetTheme(theme.Arcade())
	if !app.Snapshot().Theme.Equal(theme.Arcade()) {
		t.Fatalf("arcade %+v", app.Snapshot().Theme)
	}
}

func TestOptionsNormalizedLoadsAttractPref(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, Layout: "grid", AttractEnabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	opts := Options{PrefsPath: path}.normalized()
	if !opts.NoAttract || opts.NoAttractSet {
		t.Fatalf("pref off = %#v", opts)
	}
	opts = Options{PrefsPath: path, NoAttract: true, NoAttractSet: true}.normalized()
	if !opts.NoAttract || !opts.NoAttractSet {
		t.Fatalf("flag override = %#v", opts)
	}
}

func TestOptionsNormalizedEnvOverridesAttractPref(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, AttractEnabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOGCAST_TENFOOT_NO_ATTRACT", "1")
	opts := Options{PrefsPath: path}.normalized()
	if !opts.NoAttract || !opts.NoAttractSet {
		t.Fatalf("env override = %#v", opts)
	}
}

func catalogSettingsApp(t *testing.T, n int) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa", "world", "europe", "japan"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, n)
	app.games = make([]hostclient.Game, n)
	for i := 0; i < n; i++ {
		app.games[i] = hostclient.Game{ID: "g" + strconv.Itoa(i), Title: "Game"}
	}
	app.grid.SetCount(n)
	return app
}

func TestAppSettingsOverlayOpenCloseAndLocalPrefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := catalogSettingsApp(t, 8)
	app.SetPrefsPath(path)
	app.SetSafeAreaPct(0.05)
	app.ConfigureAttract(false, false)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	if !app.SettingsOpen() {
		t.Fatal("settings should open")
	}
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	snap := app.Snapshot()
	var listed []string
	for _, row := range snap.Settings.Rows {
		listed = append(listed, row.Label)
	}
	if !snap.Settings.Open || snap.Settings.Title != "Settings" || snap.Settings.Index != 0 || strings.Join(listed, ", ") != "Games folders, Firmware, Display & sound, Network, Updates, Storage, About & help" {
		t.Fatalf("snapshot = %#v", snap.Settings)
	}
	focusSettingsRow(t, app, "safe-area", now)
	if snap := app.Snapshot(); snap.Settings.Title != "Display & sound" || !strings.HasPrefix(snap.Settings.Hint, "Display & sound") {
		t.Fatalf("section = %#v", snap.Settings)
	}
	app.HandleCommand(CmdRight, now)
	if app.Snapshot().SafeAreaPct < 0.054 {
		t.Fatalf("safe-area = %v", app.Snapshot().SafeAreaPct)
	}
	focusSettingsRow(t, app, "layout", now)
	app.HandleCommand(CmdRight, now)
	if app.Snapshot().Grid.Mode != LayoutShelf {
		t.Fatalf("layout = %s", app.Snapshot().Grid.Mode)
	}
	focusSettingsRow(t, app, "attract", now)
	app.HandleCommand(CmdSelect, now)
	if app.Snapshot().Attract.Active {
		t.Fatal("attract started while settings open")
	}
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Layout != "shelf" || prefsAttractEnabled(got) {
		t.Fatalf("prefs = %#v", got)
	}
	if got.SafeAreaPct < 0.054 {
		t.Fatalf("safe-area pref = %v", got.SafeAreaPct)
	}
	app.HandleCommand(CmdBack, now)
	if snap := app.Snapshot(); !snap.Settings.Open || snap.Settings.Title != "Settings" || snap.Settings.Rows[snap.Settings.Index].ID != settingsSectionRowPrefix+settingsSectionBrowse {
		t.Fatalf("east should return to the list on the section it left: %#v", snap.Settings)
	}
	app.HandleCommand(CmdBack, now)
	if app.SettingsOpen() {
		t.Fatal("east should close")
	}
	app.HandleCommand(CmdSettings, now)
	app.HandleCommand(CmdSettings, now)
	if app.SettingsOpen() {
		t.Fatal("guide toggle should close")
	}
}

func TestAppSettingsDoesNotArmAttract(t *testing.T) {
	app := catalogSettingsApp(t, 3)
	app.attractIdle = 20 * time.Millisecond
	app.attractIdleReady = true
	app.lastInput = time.Unix(0, 0)
	app.HandleCommand(CmdSettings, time.Unix(1, 0))
	if !app.SettingsOpen() {
		t.Fatal("open")
	}
	app.Tick(time.Unix(1, 0).Add(time.Second))
	if app.Snapshot().Attract.Active {
		t.Fatal("attract ran while settings open")
	}
}

func TestAppSettingsEastDiscardsHostDrafts(t *testing.T) {
	var mu sync.Mutex
	var patches int
	idle := 60
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": idle,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}, {"name": "spare"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			patches++
			mu.Unlock()
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if v, ok := body["attract_idle_seconds"].(float64); ok {
				idle = int(v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": idle,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}, {"name": "spare"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 8)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "idle").Value != "75s" {
		t.Fatalf("draft = %q", settingsRowByID(t, app, "idle").Value)
	}
	leaveSettings(t, app, now)
	mu.Lock()
	gotPatches := patches
	mu.Unlock()
	if gotPatches != 0 {
		t.Fatalf("east patched %d times", gotPatches)
	}
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	if settingsRowByID(t, app, "idle").Value != "60s" {
		t.Fatalf("draft leaked = %q", settingsRowByID(t, app, "idle").Value)
	}
}

func TestAppSettingsPatchIdleRegionsAndTarget(t *testing.T) {
	var mu sync.Mutex
	state := map[string]any{
		"attract_idle_seconds": 60,
		"preferred_regions":    []string{"usa", "world", "europe", "japan"},
		"selected_target":      "dev",
		"targets":              []map[string]any{{"name": "dev", "enabled": true, "agent_configured": true}, {"name": "spare", "enabled": false, "agent_configured": false}},
		"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/snes"}},
		"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
	}
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/games" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}},
			})
			return
		}
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			mu.Lock()
			_ = json.NewEncoder(w).Encode(state)
			mu.Unlock()
			return
		}
		if r.Method != http.MethodPatch {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		for k, v := range body {
			state[k] = v
		}
		_ = json.NewEncoder(w).Encode(state)
		mu.Unlock()
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 8)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy && strings.Contains(snap.Status, "idle 75s")
	})
	if idle, _ := appSettingsCommitState(app); idle != 75 {
		t.Fatalf("attract idle not hydrated: %d", idle)
	}
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy
	})
	focusSettingsRow(t, app, "target", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy && strings.Contains(snap.Status, "target spare")
	})
	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("bodies = %#v", got)
	}
	if got[0] != `{"attract_idle_seconds":75}` || !strings.Contains(got[1], `"preferred_regions"`) || got[2] != `{"selected_target":"spare"}` {
		t.Fatalf("bodies = %#v", got)
	}
}

func TestAppSettingsPatchKeepsPriorOnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}, {"name": "spare"}},
			})
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"SESSION_ACTIVE","message":"selected target cannot change while a session is active"}}`)
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 8)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "target", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy && strings.Contains(snap.Status, "selected target cannot change")
	})
	if settingsRowByID(t, app, "target").Value != "dev" {
		t.Fatalf("target reverted = %q", settingsRowByID(t, app, "target").Value)
	}
}

func TestAppSettingsAttractFlagOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := catalogSettingsApp(t, 4)
	app.SetPrefsPath(path)
	app.ConfigureAttract(true, true)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "attract", now)
	if settingsRowByID(t, app, "attract").Value != "Off (flag)" {
		t.Fatalf("value = %q", settingsRowByID(t, app, "attract").Value)
	}
	app.HandleCommand(CmdSelect, now)
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if prefsAttractEnabled(got) {
		t.Fatalf("toggle should persist off: %#v", got)
	}
	if !app.attractDisabled {
		t.Fatal("flag must keep attract disabled")
	}
}

func TestAppLayoutCycleAndSafeAreaWorkWithSettingsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := catalogApp(6)
	app.SetPrefsPath(path)
	app.SetSafeAreaPct(0.05)
	app.HandleCommand(CmdLayoutCycle, time.Now())
	app.HandleCommand(CmdSafeAreaIn, time.Now())
	if app.Snapshot().Grid.Mode != LayoutShelf {
		t.Fatalf("mode = %s", app.Snapshot().Grid.Mode)
	}
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Layout != "shelf" || got.SafeAreaPct < 0.054 {
		t.Fatalf("prefs = %#v", got)
	}
}

func TestPersistLayoutKeepsAttractPref(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, Layout: "grid", AttractEnabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	app := catalogApp(4)
	app.SetPrefsPath(path)
	app.HandleCommand(CmdLayoutCycle, time.Now())
	got, err := loadTenfootPrefs(path)
	if err != nil {
		t.Fatal(err)
	}
	if prefsAttractEnabled(got) || got.Layout != "shelf" {
		t.Fatalf("prefs = %#v", got)
	}
}

func TestTogglePreferredRegionKeepsOne(t *testing.T) {
	t.Parallel()
	got, ok := togglePreferredRegion([]string{"usa"}, "usa")
	if ok || strings.Join(got, ",") != "usa" {
		t.Fatalf("removed last: %v %#v", ok, got)
	}
	got, ok = togglePreferredRegion([]string{"usa", "japan"}, "usa")
	if !ok || strings.Join(got, ",") != "japan" {
		t.Fatalf("toggle off = %v %#v", ok, got)
	}
	got, ok = togglePreferredRegion([]string{"usa"}, "japan")
	if !ok || strings.Join(got, ",") != "usa,japan" {
		t.Fatalf("toggle on = %v %#v", ok, got)
	}
}

func TestAttractForcedOnlyWhenDisabled(t *testing.T) {
	t.Parallel()
	if (Options{NoAttract: false, NoAttractSet: true}).attractForced() {
		t.Fatal("explicit -no-attract=false must not force attract off")
	}
	if !(Options{NoAttract: true, NoAttractSet: true}).attractForced() {
		t.Fatal("flag/env disable must force attract off")
	}
	if (Options{NoAttract: true, NoAttractSet: false}).attractForced() {
		t.Fatal("saved pref off is not a CLI force")
	}
}

func TestOptionsNormalizedExplicitFalseOverridesSavedOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.05, AttractEnabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	opts := Options{PrefsPath: path, NoAttract: false, NoAttractSet: true}.normalized()
	if opts.NoAttract || !opts.NoAttractSet || opts.attractForced() {
		t.Fatalf("explicit false = %#v", opts)
	}
	app := newTestApp(nil, 1280, 720, 4)
	app.SetPrefsPath(path)
	app.ConfigureAttract(opts.NoAttract, opts.attractForced())
	if app.attractDisabled || app.attractForcedOff || !app.attractPrefEnabled {
		t.Fatalf("runtime = disabled=%v forced=%v pref=%v", app.attractDisabled, app.attractForcedOff, app.attractPrefEnabled)
	}
}

func TestAppSettingsCloseIgnoresFailedGetStatus(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings" {
			close(started)
			<-release
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"SETTINGS_UNAVAILABLE","message":"library settings are unavailable"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	app.status = "browse ready"
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	select {
	case <-started:
	case <-time.After(testwait.Timeout):
		t.Fatal("GET did not start")
	}
	leaveSettings(t, app, now)
	if app.SettingsOpen() {
		t.Fatal("should close")
	}
	close(release)
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(app.Snapshot().Status, "settings failed") {
			t.Fatalf("closed overlay adopted GET error: %q", app.Snapshot().Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if app.Snapshot().Status != "browse ready" {
		t.Fatalf("status = %q", app.Snapshot().Status)
	}
}

func TestAppSettingsPatchAppliesAfterClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			close(started)
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 75,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-started:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	leaveSettings(t, app, now)
	if app.SettingsOpen() {
		t.Fatal("should close")
	}
	close(release)
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		if idle, _ := appSettingsCommitState(app); idle == 75 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	idle, _ := appSettingsCommitState(app)
	t.Fatalf("idle after close = %d", idle)
}

func TestAppSettingsIdlePatchInvalidatesAttractFetch(t *testing.T) {
	attractStarted := make(chan struct{})
	attractRelease := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/attract":
			close(attractStarted)
			<-attractRelease
			_ = json.NewEncoder(w).Encode(map[string]any{"idle_seconds": 5, "items": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 75,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	app.mu.Lock()
	app.startAttractFetchLocked(false)
	app.mu.Unlock()
	select {
	case <-attractStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("attract GET did not start")
	}
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		idle, _ := appSettingsCommitState(app)
		return !snap.Settings.Busy && idle == 75
	})
	close(attractRelease)
	time.Sleep(50 * time.Millisecond)
	if idle, _ := appSettingsCommitState(app); idle != 75 {
		t.Fatalf("stale attract GET overwrote idle: %d", idle)
	}
}

func TestAppSettingsStalePatchDoesNotClearNewBusy(t *testing.T) {
	firstStarted := make(chan struct{})
	firstRelease := make(chan struct{})
	secondStarted := make(chan struct{})
	secondRelease := make(chan struct{})
	var mu sync.Mutex
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			n++
			id := n
			mu.Unlock()
			raw, _ := io.ReadAll(r.Body)
			idle := 75
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if v, ok := body["attract_idle_seconds"].(float64); ok {
				idle = int(v)
			}
			if id == 1 {
				close(firstStarted)
				<-firstRelease
			} else {
				close(secondStarted)
				<-secondRelease
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": idle,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-firstStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("first PATCH did not start")
	}
	leaveSettings(t, app, now)
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-secondStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("second PATCH did not start")
	}
	if !app.Snapshot().Settings.Busy {
		t.Fatal("new save should be busy")
	}
	close(firstRelease)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := app.Snapshot()
		if !snap.Settings.Busy {
			t.Fatal("stale PATCH cleared the new save busy flag")
		}
		if settingsRowByID(t, app, "idle").Value != "90s" {
			t.Fatalf("stale PATCH overwrote draft: %q", settingsRowByID(t, app, "idle").Value)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(secondRelease)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		idle, _ := appSettingsCommitState(app)
		return !snap.Settings.Busy && idle == 90
	})
}

func TestClampSettingsIdleAllowsHostMinimum(t *testing.T) {
	t.Parallel()
	if got := clampSettingsIdle(1); got != 1 {
		t.Fatalf("1 = %d", got)
	}
	if got := clampSettingsIdle(4); got != 4 {
		t.Fatalf("4 = %d", got)
	}
	if got := clampSettingsIdle(0); got != minSettingsIdleSeconds {
		t.Fatalf("0 = %d", got)
	}
	if got := clampSettingsIdle(-12); got != minSettingsIdleSeconds {
		t.Fatalf("negative = %d", got)
	}
	if minSettingsIdleSeconds != 1 {
		t.Fatalf("floor = %d want 1", minSettingsIdleSeconds)
	}
}

func TestAppSettingsLeftOnLowIdleDoesNotJumpToFive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 3,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "3s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdLeft, now)
	if got := settingsRowByID(t, app, "idle").Value; got != "1s" {
		t.Fatalf("left from 3s = %q, want 1s (not 5s)", got)
	}
}

func TestAppSettingsRehydratesAfterSaveCompletesDuringReopen(t *testing.T) {
	var mu sync.Mutex
	idle := 60
	var gets, patches int
	getRelease := make(chan struct{})
	patchStarted := make(chan struct{})
	patchRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-getRelease:
		default:
			close(getRelease)
		}
		select {
		case <-patchRelease:
		default:
			close(patchRelease)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			gets++
			n := gets
			current := idle
			mu.Unlock()
			if n >= 2 {
				<-getRelease
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			patches++
			mu.Unlock()
			close(patchStarted)
			<-patchRelease
			mu.Lock()
			idle = 75
			current := idle
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-patchStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	leaveSettings(t, app, now)
	app.HandleCommand(CmdSettings, now)
	deadline := time.Now().Add(testwait.Timeout)
	for {
		mu.Lock()
		n := gets
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reopen GET did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(patchRelease)
	deadline = time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		if idle, _ := appSettingsCommitState(app); idle == 75 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if idle, _ := appSettingsCommitState(app); idle != 75 {
		t.Fatalf("PATCH did not apply idle, got %d", idle)
	}
	close(getRelease)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		_, hydrated := appSettingsCommitState(app)
		return snap.Settings.Open && !snap.Settings.Loading && hydrated && settingsRowByID(t, app, "idle").Value == "75s"
	})
	if got := settingsRowByID(t, app, "idle").Value; got == "—" {
		t.Fatal("overlay stayed unhydrated")
	}
}

func TestAppSettingsStaleReopenGetRefreshesWhenPatchCompletes(t *testing.T) {
	var mu sync.Mutex
	idle := 60
	var gets int
	patchStarted := make(chan struct{})
	patchRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-patchRelease:
		default:
			close(patchRelease)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			gets++
			current := idle
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			close(patchStarted)
			<-patchRelease
			mu.Lock()
			idle = 75
			current := idle
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-patchStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	leaveSettings(t, app, now)
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		n := gets
		mu.Unlock()
		return n >= 2 && snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	close(patchRelease)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		idle, hydrated := appSettingsCommitState(app)
		return snap.Settings.Open && !snap.Settings.Loading && hydrated && idle == 75 && settingsRowByID(t, app, "idle").Value == "75s"
	})
}

func TestAppSettingsStaleReopenGetKeepsNewerLocalDraft(t *testing.T) {
	var mu sync.Mutex
	idle := 60
	var gets int
	patchStarted := make(chan struct{})
	patchRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-patchRelease:
		default:
			close(patchRelease)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			gets++
			current := idle
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			close(patchStarted)
			<-patchRelease
			mu.Lock()
			idle = 75
			current := idle
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": current,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-patchStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	leaveSettings(t, app, now)
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		n := gets
		mu.Unlock()
		return n >= 2 && snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "60s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdRight, now)
	if got := settingsRowByID(t, app, "idle").Value; got != "90s" {
		t.Fatalf("local draft = %q", got)
	}
	close(patchRelease)
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		idle, _ := appSettingsCommitState(app)
		if idle == 75 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if idle, _ := appSettingsCommitState(app); idle != 75 {
		t.Fatalf("PATCH did not apply idle, got %d", idle)
	}
	if got := settingsRowByID(t, app, "idle").Value; got != "90s" {
		t.Fatalf("newer local draft overwritten = %q", got)
	}
}

func TestAppSettingsPreservesHostIdleAboveTenMinutes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 3600,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && settingsRowByID(t, app, "idle").Value == "3600s"
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "idle").Value != "3615s" {
		t.Fatalf("right from 3600 = %q", settingsRowByID(t, app, "idle").Value)
	}
}

func TestAppSettingsBusyBlocksHostRowEdits(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			close(started)
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 75,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-started:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "idle").Value != "75s" {
		t.Fatalf("busy edit = %q", settingsRowByID(t, app, "idle").Value)
	}
	close(release)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy
	})
}

func TestAppSettingsRegionPatchReloadsCatalog(t *testing.T) {
	var mu sync.Mutex
	var games int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games":
			mu.Lock()
			games++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}},
			})
		case r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa", "world", "europe", "japan"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return len(snap.Games) >= 1 && !snap.Loading
	})
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "regions", now)
	mu.Lock()
	before := games
	mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return games > before
	})
}

// settingsSectionOfRow names the section listing a row, without moving.
func settingsSectionOfRow(app *App, id string) (string, bool) {
	app.mu.Lock()
	defer app.mu.Unlock()
	was := app.settingsSection
	defer func() { app.settingsSection = was }()
	sections := []string{settingsSectionList}
	for section := range settingsSectionTitles {
		sections = append(sections, section)
	}
	for _, section := range sections {
		app.settingsSection = section
		for _, row := range app.settingsRowsLocked() {
			if row.ID == id {
				return section, true
			}
		}
	}
	return "", false
}

// focusSettingsRow walks to a row the way a pad does: Back to the section
// list, Select into the row's section (through About & help for
// Diagnostics), then Down to the row.
func focusSettingsRow(t *testing.T, app *App, id string, now time.Time) {
	t.Helper()
	section, ok := settingsSectionOfRow(app, id)
	if !ok {
		t.Fatalf("settings row %q is in no section", id)
	}
	down := func(want string) {
		t.Helper()
		for i := 0; i < 64; i++ {
			snap := app.Snapshot()
			if snap.Settings.Open && snap.Settings.Index >= 0 && snap.Settings.Index < len(snap.Settings.Rows) && snap.Settings.Rows[snap.Settings.Index].ID == want {
				return
			}
			app.HandleCommand(CmdDown, now)
		}
		t.Fatalf("settings row %q not found: %#v", want, app.Snapshot().Settings.Rows)
	}
	for i := 0; i < 4; i++ {
		app.mu.Lock()
		at := app.settingsSection
		app.mu.Unlock()
		if at == settingsSectionList {
			break
		}
		app.HandleCommand(CmdBack, now)
	}
	var path []string
	for s := section; s != settingsSectionList; s = settingsSectionParent(s) {
		path = append([]string{s}, path...)
	}
	if section == settingsSectionBrowse {
		// Library & rooms is listed with Show all cores.
		app.SetAllCores(true)
	}
	for _, s := range path {
		down(settingsSectionRowPrefix + s)
		app.HandleCommand(CmdSelect, now)
	}
	down(id)
}

// leaveSettings presses Back until Settings closes: each press goes up one
// level, and Back on the section list closes.
func leaveSettings(t *testing.T, app *App, now time.Time) {
	t.Helper()
	for i := 0; i < 4 && app.SettingsOpen(); i++ {
		app.HandleCommand(CmdBack, now)
	}
	if app.SettingsOpen() {
		t.Fatal("Back did not close Settings")
	}
}

// settingsRowByID finds a row in whichever section lists it.
func settingsRowByID(t *testing.T, app *App, id string) SettingsRow {
	t.Helper()
	section, ok := settingsSectionOfRow(app, id)
	if !ok {
		t.Fatalf("settings row %q is in no section", id)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	was := app.settingsSection
	app.settingsSection = section
	defer func() { app.settingsSection = was }()
	for _, row := range app.settingsRowsLocked() {
		if row.ID == id {
			return row
		}
	}
	return SettingsRow{}
}

func TestAppSettingsListsLibrariesFromGet(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev"}},
			"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
			"systems":              []map[string]any{{"id": "snes", "label": "SNES"}, {"id": "nes", "label": "NES"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.LibraryCount == 1
	})
	snap := app.Snapshot()
	if settingsRowByID(t, app, "idle").Value != "60s" || settingsRowByID(t, app, "target").Value != "dev" {
		t.Fatalf("host rows = %#v", snap.Settings.Rows)
	}
	if row := settingsRowByID(t, app, "library-0"); row.Label != "SNES" || row.Value != "/library/snes" {
		t.Fatalf("library row = %#v", row)
	}
}

func TestAppSettingsAddEditRemoveLibrariesAndPatch(t *testing.T) {
	var mu sync.Mutex
	state := map[string]any{
		"attract_idle_seconds": 60,
		"preferred_regions":    []string{"usa"},
		"selected_target":      "dev",
		"targets":              []map[string]any{{"name": "dev"}},
		"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
		"systems":              []map[string]any{{"id": "snes", "label": "SNES"}, {"id": "nes", "label": "NES"}},
	}
	var patches []string
	var games int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/games":
			mu.Lock()
			games++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}},
			})
		case r.URL.Path != "/api/v1/library/settings":
			http.NotFound(w, r)
		case r.Method == http.MethodGet:
			mu.Lock()
			_ = json.NewEncoder(w).Encode(state)
			mu.Unlock()
		case r.Method == http.MethodPatch:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			patches = append(patches, string(raw))
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if _, ok := body["attract_idle_seconds"]; ok {
				t.Errorf("libraries patch included idle: %s", raw)
			}
			if _, ok := body["targets"]; ok {
				t.Errorf("libraries patch included targets: %s", raw)
			}
			if _, ok := body["selected_target"]; ok {
				t.Errorf("libraries patch included selected_target: %s", raw)
			}
			for k, v := range body {
				state[k] = v
			}
			_ = json.NewEncoder(w).Encode(state)
			mu.Unlock()
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() || app.Snapshot().OSK.Prompt != "Library path" {
		t.Fatalf("path OSK = %#v", app.Snapshot().OSK)
	}
	app.HandleCommand(CmdBack, now)
	app.TypeText("/library/snes-2", now)
	app.ConfirmSearch(now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.OSK.Open && snap.Settings.Open && settingsRowByID(t, app, "library-0").Value == "/library/snes-2"
	})
	focusSettingsRow(t, app, "add-library", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() {
		t.Fatal("add should open path OSK")
	}
	addedIndex := app.Snapshot().Settings.Index
	if app.Snapshot().Settings.Rows[addedIndex].ID != "library-1" {
		t.Fatalf("new library index = %d %#v", addedIndex, app.Snapshot().Settings.Rows)
	}
	app.HandleCommand(CmdRight, now)
	if app.Snapshot().Settings.Index != addedIndex {
		t.Fatalf("path OSK moved settings index: %d", app.Snapshot().Settings.Index)
	}
	app.TypeText("/library/nes", now)
	app.ConfirmSearch(now)
	focusSettingsRow(t, app, "library-1", now)
	if settingsRowByID(t, app, "library-1").Label != "NES" {
		app.HandleCommand(CmdRight, now)
	}
	if settingsRowByID(t, app, "library-1").Label != "NES" {
		t.Fatalf("want NES, got %#v", settingsRowByID(t, app, "library-1"))
	}
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSortCycle, now)
	if app.Snapshot().Settings.LibraryCount != 1 {
		t.Fatalf("remove draft = %d %#v", app.Snapshot().Settings.LibraryCount, app.Snapshot().Settings.Rows)
	}
	focusSettingsRow(t, app, "save-libraries", now)
	mu.Lock()
	gamesBefore := games
	mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return !snap.Settings.Busy && len(patches) == 1 && games > gamesBefore
	})
	mu.Lock()
	got := append([]string(nil), patches...)
	gamesAfter := games
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("patches = %#v", got)
	}
	if got[0] != `{"libraries":[{"id":"","system":"nes","root":"/library/nes"}]}` && got[0] != `{"libraries":[{"id":"snes","system":"nes","root":"/library/nes"}]}` {
		if !strings.Contains(got[0], `"libraries"`) || strings.Contains(got[0], "/library/snes") || strings.Contains(got[0], "attract_idle") {
			t.Fatalf("libraries-only body = %q", got[0])
		}
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got[0]), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 {
		t.Fatalf("patch keys = %#v", body)
	}
	libs, _ := body["libraries"].([]any)
	if len(libs) != 1 {
		t.Fatalf("libraries = %#v", body["libraries"])
	}
	row, _ := libs[0].(map[string]any)
	if row["system"] != "nes" || row["root"] != "/library/nes" {
		t.Fatalf("saved row = %#v", row)
	}
	if gamesAfter <= gamesBefore {
		t.Fatal("catalog did not refresh after library save")
	}
	if settingsRowByID(t, app, "idle").Value != "60s" || settingsRowByID(t, app, "target").Value != "dev" {
		t.Fatalf("other rows collided: %#v", app.Snapshot().Settings.Rows)
	}
}

func TestAppSettingsLibraryOSKDoesNotStealIdleAndTarget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev"}, {"name": "spare"}},
			"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/snes"}},
			"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() {
		t.Fatal("osk")
	}
	app.HandleCommand(CmdLayoutCycle, now)
	if app.Snapshot().Grid.Mode != LayoutGrid {
		t.Fatalf("layout changed while path OSK open: %s", app.Snapshot().Grid.Mode)
	}
	app.HandleCommand(CmdBack, now)
	app.HandleCommand(CmdBack, now)
	if app.OSKOpen() {
		t.Fatal("empty B should close path OSK")
	}
	if !app.SettingsOpen() {
		t.Fatal("settings should stay open")
	}
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "idle").Value != "75s" {
		t.Fatalf("idle = %q", settingsRowByID(t, app, "idle").Value)
	}
	focusSettingsRow(t, app, "target", now)
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "target").Value != "spare" {
		t.Fatalf("target = %q", settingsRowByID(t, app, "target").Value)
	}
}

func TestAppSettingsFailedIdleKeepsLibraryDraft(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
				"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
				"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":{"code":"SESSION_ACTIVE","message":"settings cannot change while a session is active"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.TypeText("/library/snes-draft", now)
	app.ConfirmSearch(now)
	if got := settingsRowByID(t, app, "library-0").Value; got != "/library/snes-draft" {
		t.Fatalf("draft = %q", got)
	}
	focusSettingsRow(t, app, "idle", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return !snap.Settings.Busy && strings.Contains(snap.Status, "settings cannot change")
	})
	if got := settingsRowByID(t, app, "idle").Value; got != "60s" {
		t.Fatalf("idle reverted = %q", got)
	}
	if got := settingsRowByID(t, app, "library-0").Value; got != "/library/snes-draft" {
		t.Fatalf("library draft wiped = %q", got)
	}
	if got := settingsRowByID(t, app, "save-libraries").Value; got != "A save" {
		t.Fatalf("save row = %q", got)
	}
}

func TestAppSettingsStaleLibrarySaveKeepsNewerDraft(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
				"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
				"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			close(started)
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev"}},
				"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
				"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
			})
		case r.URL.Path == "/api/v1/games":
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.TypeText("/library/first", now)
	app.ConfirmSearch(now)
	focusSettingsRow(t, app, "save-libraries", now)
	app.HandleCommand(CmdSelect, now)
	select {
	case <-started:
	case <-time.After(testwait.Timeout):
		t.Fatal("PATCH did not start")
	}
	leaveSettings(t, app, now)
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.TypeText("/library/second", now)
	app.ConfirmSearch(now)
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if settingsRowByID(t, app, "library-0").Value != "/library/second" {
			t.Fatalf("stale save overwrote draft: %q", settingsRowByID(t, app, "library-0").Value)
		}
		if settingsRowByID(t, app, "save-libraries").Value != "A save" {
			t.Fatalf("stale save cleared dirty: %q", settingsRowByID(t, app, "save-libraries").Value)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAppSettingsListsTargetsFromGet(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets": []map[string]any{
				{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true, "agent": "secret"},
				{"name": "spare", "address": "", "enabled": false, "agent_configured": false},
			},
			"libraries": []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
			"systems":   []map[string]any{{"id": "snes", "label": "SNES"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 2
	})
	if settingsRowByID(t, app, "target").Value != "dev" {
		t.Fatalf("selected = %q", settingsRowByID(t, app, "target").Value)
	}
	if got := settingsRowByID(t, app, "target-0-name"); got.Value != "dev" || strings.Contains(got.Value, "secret") {
		t.Fatalf("name = %#v", got)
	}
	if settingsRowByID(t, app, "target-0-address").Value != "http://192.0.2.10:8182" {
		t.Fatalf("address = %#v", settingsRowByID(t, app, "target-0-address"))
	}
	if settingsRowByID(t, app, "target-0-enabled").Value != "On" {
		t.Fatalf("enabled = %#v", settingsRowByID(t, app, "target-0-enabled"))
	}
	if settingsRowByID(t, app, "target-0-agent").Value != "stored" {
		t.Fatalf("agent = %#v", settingsRowByID(t, app, "target-0-agent"))
	}
	if settingsRowByID(t, app, "target-1-agent").Value != "not set" {
		t.Fatalf("spare agent = %#v", settingsRowByID(t, app, "target-1-agent"))
	}
	if settingsRowByID(t, app, "library-0").Value != "/library/snes" {
		t.Fatalf("library regress = %#v", settingsRowByID(t, app, "library-0"))
	}
	for _, row := range app.Snapshot().Settings.Rows {
		if strings.Contains(row.Value, "secret") || strings.Contains(row.Label, "secret") {
			t.Fatalf("secret echoed: %#v", row)
		}
	}
}

func TestAppSettingsAddEditRemoveTargetsAndPatch(t *testing.T) {
	var mu sync.Mutex
	state := map[string]any{
		"attract_idle_seconds": 60,
		"preferred_regions":    []string{"usa"},
		"selected_target":      "dev",
		"targets": []map[string]any{
			{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true},
			{"name": "spare", "address": "", "enabled": false, "agent_configured": false},
		},
		"libraries": []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
		"systems":   []map[string]any{{"id": "snes", "label": "SNES"}},
	}
	var patches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/games":
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}}})
		case r.URL.Path != "/api/v1/library/settings":
			http.NotFound(w, r)
		case r.Method == http.MethodGet:
			mu.Lock()
			_ = json.NewEncoder(w).Encode(state)
			mu.Unlock()
		case r.Method == http.MethodPatch:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			patches = append(patches, string(raw))
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if _, ok := body["libraries"]; ok {
				t.Errorf("targets patch included libraries: %s", raw)
			}
			if _, ok := body["attract_idle_seconds"]; ok {
				t.Errorf("targets patch included idle: %s", raw)
			}
			for k, v := range body {
				state[k] = v
			}
			if rawTargets, ok := body["targets"].([]any); ok {
				encoded := make([]map[string]any, 0, len(rawTargets))
				for _, item := range rawTargets {
					row, _ := item.(map[string]any)
					out := map[string]any{
						"name":             row["name"],
						"address":          row["address"],
						"enabled":          row["enabled"],
						"agent_configured": false,
					}
					if agent, ok := row["agent"].(string); ok && agent != "" {
						out["agent_configured"] = true
					} else if row["name"] == "dev" && row["agent"] == nil {
						out["agent_configured"] = true
					}
					encoded = append(encoded, out)
				}
				state["targets"] = encoded
			}
			_ = json.NewEncoder(w).Encode(state)
			mu.Unlock()
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 2
	})
	focusSettingsRow(t, app, "target-0-address", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() || app.Snapshot().OSK.Prompt != "Target address" {
		t.Fatalf("address OSK = %#v", app.Snapshot().OSK)
	}
	app.HandleCommand(CmdBack, now)
	app.TypeText("http://192.0.2.11:8182", now)
	app.ConfirmSearch(now)
	if settingsRowByID(t, app, "target-0-address").Value != "http://192.0.2.11:8182" {
		t.Fatalf("address draft = %q", settingsRowByID(t, app, "target-0-address").Value)
	}
	focusSettingsRow(t, app, "target-1-enabled", now)
	app.HandleCommand(CmdSelect, now)
	if settingsRowByID(t, app, "target-1-enabled").Value != "On" {
		t.Fatalf("enabled toggle = %q", settingsRowByID(t, app, "target-1-enabled").Value)
	}
	focusSettingsRow(t, app, "target-1-enabled", now)
	app.HandleCommand(CmdSelect, now)
	focusSettingsRow(t, app, "target-0-agent", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() || app.Snapshot().OSK.Prompt != "Agent password" || !app.Snapshot().OSK.Masked {
		t.Fatalf("agent OSK = %#v", app.Snapshot().OSK)
	}
	app.TypeText("s3cret", now)
	if app.Snapshot().OSK.Buffer != "••••••" {
		t.Fatalf("agent echo = %q", app.Snapshot().OSK.Buffer)
	}
	app.ConfirmSearch(now)
	if settingsRowByID(t, app, "target-0-agent").Value != "will set" {
		t.Fatalf("agent draft = %q", settingsRowByID(t, app, "target-0-agent").Value)
	}
	if strings.Contains(settingsRowByID(t, app, "target-0-agent").Value, "s3cret") {
		t.Fatal("agent plaintext in row")
	}
	focusSettingsRow(t, app, "add-target", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() || app.Snapshot().OSK.Prompt != "Target name" {
		t.Fatalf("add name OSK = %#v", app.Snapshot().OSK)
	}
	app.HandleCommand(CmdBack, now)
	app.TypeText("kit-2", now)
	app.ConfirmSearch(now)
	if app.Snapshot().Settings.TargetCount != 3 {
		t.Fatalf("add draft = %d", app.Snapshot().Settings.TargetCount)
	}
	focusSettingsRow(t, app, "target-1-name", now)
	app.HandleCommand(CmdSortCycle, now)
	if app.Snapshot().Settings.TargetCount != 2 {
		t.Fatalf("remove draft = %d %#v", app.Snapshot().Settings.TargetCount, app.Snapshot().Settings.Rows)
	}
	focusSettingsRow(t, app, "save-targets", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return !snap.Settings.Busy && len(patches) == 1
	})
	mu.Lock()
	got := patches[0]
	mu.Unlock()
	var body map[string]any
	if err := json.Unmarshal([]byte(got), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["libraries"]; ok {
		t.Fatalf("targets save included libraries: %s", got)
	}
	targets, _ := body["targets"].([]any)
	if len(targets) != 2 {
		t.Fatalf("targets = %s", got)
	}
	first, _ := targets[0].(map[string]any)
	if first["name"] != "dev" || first["address"] != "http://192.0.2.11:8182" || first["enabled"] != true {
		t.Fatalf("dev row = %#v", first)
	}
	if first["agent"] != "s3cret" {
		t.Fatalf("dirty agent omitted/wrong: %#v", first)
	}
	second, _ := targets[1].(map[string]any)
	if second["name"] != "kit-2" {
		t.Fatalf("added row = %#v", second)
	}
	if _, ok := second["agent"]; ok {
		t.Fatalf("untouched new agent included: %#v", second)
	}
	if settingsRowByID(t, app, "library-0").Value != "/library/snes" {
		t.Fatalf("libraries collided: %#v", app.Snapshot().Settings.Rows)
	}
}

func TestAppSettingsClearTargetAgentOmitsUntouched(t *testing.T) {
	var mu sync.Mutex
	var patches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets": []map[string]any{
					{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true},
					{"name": "spare", "address": "", "enabled": false, "agent_configured": false},
				},
			})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		patches = append(patches, string(raw))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "spare",
			"targets": []map[string]any{
				{"name": "dev", "address": "", "enabled": false, "agent_configured": false},
				{"name": "spare", "address": "http://192.0.2.11:8182", "enabled": true, "agent_configured": true},
			},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 2
	})
	focusSettingsRow(t, app, "target-0-enabled", now)
	app.HandleCommand(CmdSelect, now)
	focusSettingsRow(t, app, "target-0-address", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.ConfirmSearch(now)
	if settingsRowByID(t, app, "target-0-address").Value != "(empty)" {
		t.Fatalf("address = %q", settingsRowByID(t, app, "target-0-address").Value)
	}
	focusSettingsRow(t, app, "target-0-agent", now)
	app.HandleCommand(CmdRight, now)
	if settingsRowByID(t, app, "target-0-agent").Value != "will clear" {
		t.Fatalf("clear = %q", settingsRowByID(t, app, "target-0-agent").Value)
	}
	focusSettingsRow(t, app, "target", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return !snap.Settings.Busy && len(patches) == 1
	})
	mu.Lock()
	got := patches[0]
	mu.Unlock()
	if !strings.Contains(got, `"agent":""`) {
		t.Fatalf("missing clear: %s", got)
	}
	if !strings.Contains(got, `"selected_target":"spare"`) {
		t.Fatalf("missing selected: %s", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got), &body); err != nil {
		t.Fatal(err)
	}
	targets, _ := body["targets"].([]any)
	second, _ := targets[1].(map[string]any)
	if _, ok := second["agent"]; ok {
		t.Fatalf("untouched spare agent: %#v", second)
	}
}

func TestAppSettingsSelectedTargetCareWhileSessionActive(t *testing.T) {
	var patches int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPatch {
			patches++
			http.Error(w, "should not patch", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets": []map[string]any{
				{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true},
				{"name": "spare", "address": "", "enabled": false, "agent_configured": false},
			},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 2
	})
	app.session.State = "active"
	focusSettingsRow(t, app, "target", now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	if !strings.Contains(app.Snapshot().Status, "session is active") {
		t.Fatalf("status = %q", app.Snapshot().Status)
	}
	if settingsRowByID(t, app, "target").Value != "dev" {
		t.Fatalf("selected = %q", settingsRowByID(t, app, "target").Value)
	}
	focusSettingsRow(t, app, "target-0-enabled", now)
	app.HandleCommand(CmdSelect, now)
	if settingsRowByID(t, app, "target-0-enabled").Value != "On" {
		t.Fatalf("disabled selected: %q", settingsRowByID(t, app, "target-0-enabled").Value)
	}
	focusSettingsRow(t, app, "target-0-name", now)
	app.HandleCommand(CmdSortCycle, now)
	if app.Snapshot().Settings.TargetCount != 2 {
		t.Fatalf("removed selected: %d", app.Snapshot().Settings.TargetCount)
	}
	focusSettingsRow(t, app, "target-0-agent", now)
	app.HandleCommand(CmdSelect, now)
	if app.OSKOpen() {
		t.Fatal("agent OSK opened on selected while session active")
	}
	if patches != 0 {
		t.Fatalf("patched %d times", patches)
	}
}

func TestAppSettingsLibraryPatchStillOmitsTargets(t *testing.T) {
	var mu sync.Mutex
	var patches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/games" {
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{{ID: "g0", Title: "Game", Launchable: true}}})
			return
		}
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets":              []map[string]any{{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true}},
				"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes"}},
				"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
			})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		patches = append(patches, string(raw))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true}},
			"libraries":            []map[string]any{{"id": "snes", "system": "snes", "root": "/library/snes-2"}},
			"systems":              []map[string]any{{"id": "snes", "label": "SNES"}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.TypeText("/library/snes-2", now)
	app.ConfirmSearch(now)
	focusSettingsRow(t, app, "save-libraries", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return !snap.Settings.Busy && len(patches) == 1
	})
	mu.Lock()
	got := patches[0]
	mu.Unlock()
	if strings.Contains(got, `"targets"`) || strings.Contains(got, "selected_target") {
		t.Fatalf("libraries patch leaked targets: %s", got)
	}
	if !strings.Contains(got, `"libraries"`) {
		t.Fatalf("missing libraries: %s", got)
	}
}

func TestAppSettingsRemoveSelectedTargetPicksReplacement(t *testing.T) {
	var mu sync.Mutex
	var patches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"attract_idle_seconds": 60,
				"preferred_regions":    []string{"usa"},
				"selected_target":      "dev",
				"targets": []map[string]any{
					{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true},
					{"name": "spare", "address": "", "enabled": false, "agent_configured": false},
				},
			})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		patches = append(patches, string(raw))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "spare",
			"targets":              []map[string]any{{"name": "spare", "address": "", "enabled": false, "agent_configured": false}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 2
	})
	focusSettingsRow(t, app, "target-0-name", now)
	app.HandleCommand(CmdSortCycle, now)
	if app.Snapshot().Settings.TargetCount != 1 {
		t.Fatalf("remove = %d", app.Snapshot().Settings.TargetCount)
	}
	if settingsRowByID(t, app, "target").Value != "spare" {
		t.Fatalf("selected after remove = %q", settingsRowByID(t, app, "target").Value)
	}
	focusSettingsRow(t, app, "save-targets", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return !snap.Settings.Busy && len(patches) == 1
	})
	mu.Lock()
	got := patches[0]
	mu.Unlock()
	if !strings.Contains(got, `"selected_target":"spare"`) {
		t.Fatalf("missing replacement selected: %s", got)
	}
	if strings.Contains(got, `"name":"dev"`) {
		t.Fatalf("removed target still in patch: %s", got)
	}
}

func TestAppSettingsCancelAddTargetDoesNotMarkDirty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/settings" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attract_idle_seconds": 60,
			"preferred_regions":    []string{"usa"},
			"selected_target":      "dev",
			"targets":              []map[string]any{{"name": "dev", "address": "http://192.0.2.10:8182", "enabled": true, "agent_configured": true}},
		})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Open && !snap.Settings.Loading && snap.Settings.TargetCount == 1
	})
	focusSettingsRow(t, app, "add-target", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() {
		t.Fatal("add OSK")
	}
	app.HandleCommand(CmdBack, now)
	app.HandleCommand(CmdBack, now)
	if app.OSKOpen() {
		t.Fatal("cancel should close OSK")
	}
	if app.Snapshot().Settings.TargetCount != 1 {
		t.Fatalf("cancel left draft: %d", app.Snapshot().Settings.TargetCount)
	}
	if settingsRowByID(t, app, "save-targets").Value != "saved" {
		t.Fatalf("cancel marked dirty: %q", settingsRowByID(t, app, "save-targets").Value)
	}
}

func TestPrepareIdentityPreservesUnsavedTargetEdits(t *testing.T) {
	app := newTestApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 0)
	app.settingsOpen = true
	app.settingsHydrated = true
	app.settingsSection = settingsSectionNetwork
	app.focusSettingsRowLocked("prepare-target")
	app.hostSettings = hostclient.LibrarySettings{SelectedTarget: "dev", Targets: []hostclient.LibraryTarget{{Name: "dev"}}}
	app.settingsDraftTarget = "renamed"
	app.settingsDraftTargets = []settingsTargetDraft{{OriginalName: "dev", Name: "renamed"}}
	app.settingsTargetsDirty = true
	app.HandleCommand(CmdSelect, time.Now())
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.settingsBusy || app.settingsStatus != "save target edits before preparing identity" {
		t.Fatalf("busy=%v status=%q", app.settingsBusy, app.settingsStatus)
	}
	if !app.settingsTargetsDirty || app.settingsDraftTargets[0].Name != "renamed" || app.settingsDraftTarget != "renamed" {
		t.Fatal("preparation discarded target draft")
	}
}

// #800: the kit launcher listener 404s GET /api/v1/library/settings, so a
// paired launcher must not fetch it or report "settings failed".
func TestAppSettingsPairedLauncherSkipsHostSettings(t *testing.T) {
	var settingsGets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" {
			settingsGets.Add(1)
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.client.paired = true
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	snap := app.Snapshot()
	if !snap.Settings.Open || snap.Settings.Loading || snap.Settings.Status != "" {
		t.Fatalf("settings = %#v", snap.Settings)
	}
	// A paired kit serves no host settings, so their rows are left out.
	for _, id := range []string{"idle", "regions", "video-profile", "target", "add-library"} {
		if _, ok := settingsSectionOfRow(app, id); ok {
			t.Fatalf("paired launcher lists host row %q", id)
		}
	}
	focusSettingsRow(t, app, "reduced-motion", now)
	app.HandleCommand(CmdSelect, now)
	time.Sleep(50 * time.Millisecond)
	snap = app.Snapshot()
	if !snap.ReducedMotion || strings.Contains(snap.Status, "settings failed") || strings.Contains(snap.Settings.Status, "settings failed") {
		t.Fatalf("local pref or status wrong: motion=%v status=%q settings=%q", snap.ReducedMotion, snap.Status, snap.Settings.Status)
	}
	if n := settingsGets.Load(); n != 0 {
		t.Fatalf("paired launcher requested host settings %d times", n)
	}
}

// -api-host wraps the client in configuredApp. That wrap must keep the
// paired launcher, or Settings fetches host settings and shows "settings failed".
func TestConfiguredAppAPIHostKeepsPairedSettings(t *testing.T) {
	settingsHit := make(chan struct{}, 1)
	var sessionHost atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			select {
			case settingsHit <- struct{}{}:
			default:
			}
			http.NotFound(w, r)
		case "/api/v1/session":
			sessionHost.Store(r.Host)
			_, _ = io.WriteString(w, `{"state":"idle"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	const apiHost = "127.0.0.1:8789"
	app, err := configuredTestApp(Options{
		GFX:       "software",
		APIBase:   server.URL,
		APIToken:  "launcher-token",
		TargetID:  "kit-a",
		APIHost:   apiHost,
		PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json"),
		Width:     1280,
		Height:    720,
		MaxGames:  4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if app.client == nil || !app.client.paired {
		t.Fatal("-api-host dropped the paired launcher")
	}

	app.HandleCommand(CmdSettings, time.Now())
	snap := app.Snapshot()
	if !snap.Settings.Open || snap.Settings.Loading || snap.Settings.Status != "" {
		t.Fatalf("settings = %#v", snap.Settings)
	}
	select {
	case <-settingsHit:
		t.Fatal("paired launcher with -api-host requested host settings")
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := app.client.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := sessionHost.Load().(string); got != apiHost {
		t.Fatalf("Host = %q, want %s", got, apiHost)
	}
	select {
	case <-settingsHit:
		t.Fatal("settings request arrived after the session read")
	default:
	}
}
