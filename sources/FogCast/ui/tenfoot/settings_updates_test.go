package tenfoot

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestSettingsUpdatesThemeChannelAndCatalogOpen(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "tenfoot.json")
	themesDir := filepath.Join(dir, "themes")
	if _, err := theme.InstallTheme(themesDir, "amber", []byte("name = \"Amber\"\nbackground = \"#1a1004\"\nhighlight = \"#ffb000\"\n"), ".toml"); err != nil {
		t.Fatal(err)
	}

	app := newTestApp(nil, 1280, 720)
	app.SetPrefsPath(prefsPath)
	app.SetThemesDir(themesDir)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), "")

	now := time.Now()
	app.mu.Lock()
	app.settingsOpen = true
	app.openSettingsSectionLocked(settingsSectionDisplay)
	app.focusSettingsRowLocked("theme")
	app.mu.Unlock()

	// Cycle default -> paper -> arcade -> night -> retro -> amber (installed).
	for _, want := range []string{theme.NamePaper, theme.NameArcade, theme.NameNight, theme.NameRetro, "Amber"} {
		app.HandleCommand(CmdRight, now)
		if got := app.Snapshot().Theme.Name; got != want {
			t.Fatalf("after theme cycle got %q, want %q", got, want)
		}
	}

	// Unconfirmed preview should not overwrite tenfoot.json until confirmed with CmdSelect.
	if prefs, err := loadTenfootPrefs(prefsPath); err == nil && prefs.Theme == "amber" {
		t.Fatalf("unconfirmed theme preview persisted prematurely: %+v", prefs)
	}
	app.HandleCommand(CmdSelect, now)
	prefs, err := loadTenfootPrefs(prefsPath)
	if err != nil || prefs.Theme != "amber" {
		t.Fatalf("persisted theme = %+v, err=%v", prefs.Theme, err)
	}

	// Open Updates section and verify channel cycling + Get More opening example.catalog.
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionUpdates)
	app.focusSettingsRowLocked("update-channel")
	app.mu.Unlock()

	app.HandleCommand(CmdRight, now)
	prefs, err = loadTenfootPrefs(prefsPath)
	if err != nil || prefs.UpdateChannel != "nightly" {
		t.Fatalf("persisted update_channel = %q, err=%v", prefs.UpdateChannel, err)
	}

	app.mu.Lock()
	app.focusSettingsRowLocked("get-more")
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)

	snap := app.Snapshot()
	if snap.Settings.Open || !snap.Room.Open || snap.Room.ID != "example.catalog" {
		t.Fatalf("after Get More: settings=%v room=%v id=%q", snap.Settings.Open, snap.Room.Open, snap.Room.ID)
	}
}

func TestConfiguredAppWiresCatalogServiceAndAppliesTheme(t *testing.T) {
	dir := t.TempDir()
	feedDir := filepath.Join(dir, "feed")
	if err := os.MkdirAll(feedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	payload := []byte("synthetic-pong-rbf")
	payloadSum := sha256.Sum256(payload)
	payloadHex := hex.EncodeToString(payloadSum[:])
	recipeSum := sha256.Sum256([]byte("fes.pong"))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          "fes.pong",
			Name:        "Pong",
			Description: "Wiring test core",
			Version:     "1.0.0",
			System:      "pong",
		},
		Target: corepackage.Target{
			Platform:           "de10_nano",
			Device:             "5CSEBA6U23I7",
			ProgrammingProfile: "fes-gp-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: payloadHex},
		ABI:     corepackage.Contract{ID: "fes.application", Major: 1, Minor: 0},
		Build: corepackage.Build{
			ID:           payloadHex[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     "0123456789abcdef0123456789abcdef01234567",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	fcoreArchive, fcoreIns, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	fcoreSum := sha256.Sum256(fcoreArchive)
	if err := os.WriteFile(filepath.Join(feedDir, "pong.fcore"), fcoreArchive, 0o644); err != nil {
		t.Fatal(err)
	}

	themeTOML := []byte("name = \"Sunset\"\nbackground = \"#201008\"\nhighlight = \"#ff8844\"\n")
	themeSum := sha256.Sum256(themeTOML)
	if err := os.WriteFile(filepath.Join(feedDir, "sunset.toml"), themeTOML, 0o644); err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   "org.fes.official",
		Channel:       "stable",
		PublishedAt:   "2026-11-30T00:00:00Z",
		Cores: []corecatalog.CoreV2{{
			CoreID:      "fes.pong",
			System:      "pong",
			FamilyID:    "pong",
			Label:       "Pong",
			Description: "Wiring test core",
			CoreClass:   corecatalog.ClassConsole,
			Origin:      corecatalog.OriginFESNative,
			Standing:    corecatalog.StandingTier1,
			Version:     "1.0.0",
			License:     "BSD-2-Clause",
			Compatibility: corecatalog.CompatibilityV2{
				Platform:           "de10_nano",
				ProgrammingProfile: "fes-gp-v1",
				ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			},
			MediaProfile: corecatalog.MediaProfileV2{RequiresMedia: false},
			Artifact: corecatalog.ArtifactV2{
				Kind:      corecatalog.ArtifactFCore,
				URL:       "pong.fcore",
				SHA256:    hex.EncodeToString(fcoreSum[:]),
				Size:      int64(len(fcoreArchive)),
				PackageID: fcoreIns.PackageID,
			},
		}},
		Themes: []corecatalog.ThemeV2{{
			ID:          "sunset",
			Title:       "Sunset",
			Author:      "FES",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Warm sunset theme",
			URL:         "sunset.toml",
			SHA256:      hex.EncodeToString(themeSum[:]),
			Size:        int64(len(themeTOML)),
		}},
	}
	rawIdx, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := corecatalog.SignIndexV2(rawIdx, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, "index.json"), rawIdx, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, "index.json.sig"), []byte(sig), 0o644); err != nil {
		t.Fatal(err)
	}

	var uploaded, selected atomic.Bool
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/capabilities":
			_, _ = w.Write([]byte(`{"platform":"de10_nano","programming_profiles":["fes-gp-v1"],"abis":[{"id":"fes.application","major":1,"minor":0,"interfaces":[]}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/core-selections":
			_, _ = w.Write([]byte(`{"selections":[]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/target/core-selections/fes.pong":
			var req struct {
				PackageID string `json:"package_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PackageID != fcoreIns.PackageID {
				t.Errorf("unexpected target selection body: err=%v pkg=%q", err, req.PackageID)
			}
			selected.Store(true)
			_, _ = fmt.Fprintf(w, `{"core_id":"fes.pong","package_id":%q}`, fcoreIns.PackageID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/core-packages":
			_, _ = w.Write([]byte(`{"packages":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/core-entries":
			_, _ = w.Write([]byte(`{"entries":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-packages":
			body, _ := io.ReadAll(r.Body)
			if string(body) != string(fcoreArchive) {
				t.Errorf("uploaded archive mismatch (%d vs %d bytes)", len(body), len(fcoreArchive))
			}
			uploaded.Store(true)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(fcoreIns)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hostSrv.Close()

	prefsDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(prefsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	prefsPath := filepath.Join(prefsDir, "tenfoot.json")
	sourcesJSON, err := json.Marshal([]catalogSourceFileEntry{{
		ID:           "official",
		Label:        "FES Official",
		BaseURL:      feedDir,
		Channel:      "stable",
		PublicKeyHex: hex.EncodeToString(pub),
		Official:     true,
		Enabled:      true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefsDir, "catalog-sources.json"), sourcesJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	themesDir := filepath.Join(dir, "themes")
	app, err := configuredTestApp(Options{
		APIBase:         hostSrv.URL,
		PrefsPath:       prefsPath,
		ThemesDir:       themesDir,
		RoomsDir:        filepath.Join(dir, "rooms"),
		CatalogCacheDir: filepath.Join(dir, "cache"),
		NoAttract:       true,
		NoAttractSet:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Stop()

	if app.catalogSvc == nil {
		t.Fatal("expected configuredApp to wire catalogSvc")
	}
	ctx := context.Background()
	snap, err := app.catalogSvc.Snapshot(ctx, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Cores) != 1 || snap.Cores[0].CoreID != "fes.pong" || len(snap.Themes) != 1 || snap.Themes[0].ID != "sunset" {
		t.Fatalf("unexpected catalog snapshot: %+v", snap)
	}

	waitJob := func(jobID string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := app.catalogSvc.Snapshot(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, j := range cur.Jobs {
				if j.ID == jobID && j.Phase == "ready" {
					return
				}
				if j.ID == jobID && (j.Phase == "failed" || j.Phase == "canceled") {
					t.Fatalf("job %s failed: %+v", jobID, j)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for job %s", jobID)
	}

	themeJob, err := app.catalogSvc.InstallTheme(ctx, "official", "sunset")
	if err != nil {
		t.Fatalf("InstallTheme: %v", err)
	}
	waitJob(themeJob.ID)
	if err := app.catalogSvc.ApplyTheme(ctx, "sunset"); err != nil {
		t.Fatalf("ApplyTheme: %v", err)
	}
	if got := app.Snapshot().Theme.Name; got != "Sunset" {
		t.Fatalf("active theme = %q, want Sunset", got)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err == nil && prefs.Theme == "sunset" {
		t.Fatalf("unconfirmed catalog theme preview persisted prematurely: %+v", prefs)
	}
	app.HandleCommand(CmdSelect, time.Now())
	prefs, err := loadTenfootPrefs(prefsPath)
	if err != nil || prefs.Theme != "sunset" {
		t.Fatalf("persisted theme = %q, err=%v", prefs.Theme, err)
	}

	coreJob, err := app.catalogSvc.InstallCore(ctx, "official", "fes.pong")
	if err != nil {
		t.Fatalf("InstallCore: %v", err)
	}
	waitJob(coreJob.ID)
	if !uploaded.Load() {
		t.Fatal("expected core upload to POST /api/v1/core-packages")
	}
	if !selected.Load() {
		t.Fatal("expected target core selection via PUT /api/v1/target/core-selections/fes.pong")
	}
}

type fakeUpdatesCatalogSvc struct {
	mu           sync.Mutex
	snap         rooms.CatalogSnapshot
	installed    []string
	forceStarted chan struct{}
	forceRelease chan struct{}
}

func (f *fakeUpdatesCatalogSvc) Snapshot(_ context.Context, force bool) (rooms.CatalogSnapshot, error) {
	f.mu.Lock()
	started := f.forceStarted
	release := f.forceRelease
	if force && release != nil {
		f.forceStarted = nil
		f.forceRelease = nil
		f.mu.Unlock()
		if started != nil {
			close(started)
		}
		<-release
		f.mu.Lock()
	}
	defer f.mu.Unlock()
	// Setup tests advance jobs while the UI still reads the last snapshot.
	snap := f.snap
	snap.Jobs = slices.Clone(snap.Jobs)
	return snap, nil
}

func (f *fakeUpdatesCatalogSvc) InstallCore(_ context.Context, sourceID, coreID string) (rooms.CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "core:"+sourceID+":"+coreID)
	job := rooms.CatalogJobItem{ID: "job-" + coreID, Kind: "core", SourceID: sourceID, TargetID: coreID, Phase: "queued"}
	f.snap.Jobs = append(f.snap.Jobs, job)
	return job, nil
}

func (f *fakeUpdatesCatalogSvc) UpdateCore(ctx context.Context, sourceID, coreID string) (rooms.CatalogJobItem, error) {
	return f.InstallCore(ctx, sourceID, coreID)
}

func (f *fakeUpdatesCatalogSvc) RemoveCore(_ context.Context, _ string) error { return nil }

func (f *fakeUpdatesCatalogSvc) InstallRoom(_ context.Context, sourceID, roomID string) (rooms.CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "room:"+sourceID+":"+roomID)
	job := rooms.CatalogJobItem{ID: "job-" + roomID, Kind: "room", SourceID: sourceID, TargetID: roomID, Phase: "queued"}
	f.snap.Jobs = append(f.snap.Jobs, job)
	return job, nil
}

func (f *fakeUpdatesCatalogSvc) InstallTheme(_ context.Context, sourceID, themeID string) (rooms.CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "theme:"+sourceID+":"+themeID)
	job := rooms.CatalogJobItem{ID: "job-" + themeID, Kind: "theme", SourceID: sourceID, TargetID: themeID, Phase: "queued"}
	f.snap.Jobs = append(f.snap.Jobs, job)
	return job, nil
}

func (f *fakeUpdatesCatalogSvc) ApplyTheme(_ context.Context, _ string) error { return nil }
func (f *fakeUpdatesCatalogSvc) CancelJob(_ context.Context, _ string) bool   { return false }

func TestSettingsUpdatesLiveCountsAndUpdateAllCompatible(t *testing.T) {
	svc := &fakeUpdatesCatalogSvc{
		snap: rooms.CatalogSnapshot{
			Cores: []rooms.CatalogCoreItem{
				{SourceID: "org.fes.official", CoreID: "fes.zx81", Installed: true, UpdateAvailable: true, Status: "ready"},
				{SourceID: "org.fes.official", CoreID: "mister.saturn", Installed: true, UpdateAvailable: true, Status: "needs-software-update"},
			},
			Rooms: []rooms.CatalogPackItem{
				{SourceID: "org.fes.official", ID: "example.console", Installed: true, UpdateAvailable: true},
			},
			Themes: []rooms.CatalogPackItem{
				{SourceID: "org.fes.official", ID: "sunset", Installed: true, UpdateAvailable: true},
			},
		},
	}

	app := newTestApp(nil, 1280, 720)
	app.SetCatalogService(svc)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)

	// Wait for live update count fetch triggered by opening Settings.
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, row := range s.Settings.Rows {
			if row.ID == settingsSectionRowPrefix+settingsSectionUpdates && strings.Contains(row.Value, "3 updates available") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "update-all", now)
	if got := settingsRowByID(t, app, "update-all").Value; !strings.Contains(got, "3 updates ready") {
		t.Fatalf("update-all value = %q, want 3 updates ready", got)
	}
	if got := settingsRowByID(t, app, "systems").Value; !strings.Contains(got, "1 update") {
		t.Fatalf("systems value = %q, want 1 update", got)
	}
	if got := settingsRowByID(t, app, "rooms-installed").Value; !strings.Contains(got, "1 update") {
		t.Fatalf("rooms value = %q, want 1 update", got)
	}
	if got := settingsRowByID(t, app, "themes-installed").Value; !strings.Contains(got, "1 update") {
		t.Fatalf("themes value = %q, want 1 update", got)
	}

	app.HandleCommand(CmdSelect, now)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		n := len(svc.installed)
		svc.mu.Unlock()
		if n == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc.mu.Lock()
	if len(svc.installed) != 3 {
		t.Fatalf("expected 3 compatible updates queued (skipping incompatible saturn), got %v", svc.installed)
	}
	for _, call := range svc.installed {
		if strings.Contains(call, "mister.saturn") {
			t.Fatalf("incompatible core update should not be queued: %v", svc.installed)
		}
	}
	svc.mu.Unlock()

	// Wait for the bulk queueing worker to clear updatesBulkBusy and sync active jobs,
	// then press Select again and verify duplicate jobs are NOT enqueued.
	waitSnapshot(t, app, func(s Snapshot) bool {
		return !s.Settings.Busy
	})
	app.HandleCommand(CmdSelect, now.Add(time.Second))
	time.Sleep(50 * time.Millisecond)
	svc.mu.Lock()
	if len(svc.installed) != 3 {
		svc.mu.Unlock()
		t.Fatalf("second Update all while jobs active should not enqueue duplicates, got %v", svc.installed)
	}
	svc.mu.Unlock()

	// Start a real forced refresh in flight while the UI snapshot lacks active jobs;
	// Update all must wait for the forced refresh before queueing so newly added targets
	// are queued and existing active jobs are never duplicated.
	started := make(chan struct{})
	release := make(chan struct{})
	svc.mu.Lock()
	svc.forceStarted = started
	svc.forceRelease = release
	svc.mu.Unlock()

	app.mu.Lock()
	app.updatesSnap.Jobs = nil
	app.refreshSettingsUpdatesLocked(true)
	app.mu.Unlock()
	<-started

	app.HandleCommand(CmdSelect, now.Add(2*time.Second))
	time.Sleep(30 * time.Millisecond)
	svc.mu.Lock()
	if len(svc.installed) != 3 {
		svc.mu.Unlock()
		close(release)
		t.Fatalf("Update all must wait for in-flight forced refresh, got %v", svc.installed)
	}
	svc.snap.Cores = append(svc.snap.Cores, rooms.CatalogCoreItem{
		SourceID:        "org.fes.official",
		CoreID:          "fes.nes",
		Installed:       true,
		UpdateAvailable: true,
		Status:          "ready",
	})
	svc.mu.Unlock()

	close(release)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return !s.Settings.Busy
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.installed) != 4 || svc.installed[3] != "core:org.fes.official:fes.nes" {
		t.Fatalf("expected only newly discovered fes.nes queued after forced refresh, got %v", svc.installed)
	}
}

func TestSettingsUpdatesExcludesAmbiguousCrossSourceTargets(t *testing.T) {
	svc := &fakeUpdatesCatalogSvc{
		snap: rooms.CatalogSnapshot{
			Cores: []rooms.CatalogCoreItem{
				// Installed artifact already matches org.fes.official -> custom feed mismatch must not overwrite.
				{SourceID: "org.fes.official", CoreID: "fes.shared", Installed: true, UpdateAvailable: false, Status: "ready"},
				{SourceID: "custom.feed", CoreID: "fes.shared", Installed: true, UpdateAvailable: true, Status: "ready"},
				// Competing status across two feeds -> ambiguous, must not silently downgrade from official.
				{SourceID: "org.fes.official", CoreID: "fes.downgrade", Installed: true, UpdateAvailable: true, Status: "needs-software-update"},
				{SourceID: "custom.feed", CoreID: "fes.downgrade", Installed: true, UpdateAvailable: true, Status: "ready"},
			},
			Rooms: []rooms.CatalogPackItem{
				// Both feeds offer updates for same room ID -> ambiguous.
				{SourceID: "org.fes.official", ID: "example.dual", Installed: true, UpdateAvailable: true},
				{SourceID: "custom.feed", ID: "example.dual", Installed: true, UpdateAvailable: true},
			},
			Themes: []rooms.CatalogPackItem{
				// Unambiguous single-source update -> only this 1 item counts and queues.
				{SourceID: "org.fes.official", ID: "sunset", Installed: true, UpdateAvailable: true},
			},
		},
	}

	app := newTestApp(nil, 1280, 720)
	app.SetCatalogService(svc)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, row := range s.Settings.Rows {
			if row.ID == settingsSectionRowPrefix+settingsSectionUpdates && strings.Contains(row.Value, "1 update available") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "update-all", now)
	if got := settingsRowByID(t, app, "update-all").Value; !strings.Contains(got, "1 update ready") {
		t.Fatalf("update-all value = %q, want 1 update ready", got)
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return !s.Settings.Busy
	})

	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.installed) != 1 || svc.installed[0] != "theme:org.fes.official:sunset" {
		t.Fatalf("expected only unambiguous theme:org.fes.official:sunset queued, got %v", svc.installed)
	}
}

func TestSettingsUpdatesSurfacesSourceRefreshFailure(t *testing.T) {
	failPub, failPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	healthyPub, healthyPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	themesDir := filepath.Join(dir, "themes")
	v1Theme := []byte("name = \"Sunset\"\nbackground = \"#120806\"\nhighlight = \"#f08030\"\n")
	if _, err := theme.InstallTheme(themesDir, "sunset", v1Theme, ".toml"); err != nil {
		t.Fatal(err)
	}
	v2Theme := []byte("name = \"Sunset v2\"\nbackground = \"#24100c\"\nhighlight = \"#ff9944\"\n")
	v2Sum := sha256.Sum256(v2Theme)
	healthyFeedDir := filepath.Join(dir, "healthy-feed")
	if err := os.MkdirAll(filepath.Join(healthyFeedDir, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(healthyFeedDir, "blobs", "sunset.toml"), v2Theme, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{
		SchemaVersion: 2,
		PublisherID:   "custom.healthy",
		Channel:       "stable",
		PublishedAt:   "2026-12-02T09:00:00Z",
		Themes: []corecatalog.ThemeV2{{
			ID:          "sunset",
			Title:       "Sunset v2",
			Author:      "Community",
			Version:     "2.0.0",
			MinUIAPI:    1,
			Description: "Updated sunset",
			URL:         "blobs/sunset.toml",
			SHA256:      hex.EncodeToString(v2Sum[:]),
			Size:        int64(len(v2Theme)),
		}},
	}
	rawIdx, _ := json.Marshal(idx)
	sig, err := corecatalog.SignIndexV2(rawIdx, healthyPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(healthyFeedDir, "index.json"), rawIdx, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(healthyFeedDir, "index.json.sig"), []byte(sig), 0o644); err != nil {
		t.Fatal(err)
	}

	var officialHealthy atomic.Bool
	failRawIdx, _ := json.Marshal(corecatalog.IndexV2{
		SchemaVersion: 2,
		PublisherID:   corecatalog.OfficialSourceID,
		Channel:       "stable",
		PublishedAt:   "2026-12-02T09:00:00Z",
	})
	failSig, err := corecatalog.SignIndexV2(failRawIdx, failPriv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !officialHealthy.Load() {
			http.Error(w, "catalog temporarily unavailable", http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/index.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(failRawIdx)
		case "/index.json.sig":
			_, _ = w.Write([]byte(failSig))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr, err := catalogmanager.New(catalogmanager.Config{
		Remote: &corecatalog.RemoteClient{
			HTTPClient:     srv.Client(),
			BlobHTTPClient: srv.Client(),
			CacheDir:       filepath.Join(dir, "cache"),
		},
		ThemesDir: themesDir,
		WorkDir:   filepath.Join(dir, "work"),
		Sources: []corecatalog.Source{{
			ID:        corecatalog.OfficialSourceID,
			Label:     "FES Official",
			BaseURL:   srv.URL,
			Channel:   "stable",
			PublicKey: failPub,
			Official:  true,
			Enabled:   true,
		}, {
			ID:        "custom.healthy",
			Label:     "Healthy Custom",
			BaseURL:   healthyFeedDir,
			Channel:   "stable",
			PublicKey: healthyPub,
			Official:  false,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	app := newTestApp(nil, 1280, 720)
	app.SetCatalogService(&catalogmanager.RoomsAdapter{Manager: mgr})
	now := time.Now()
	app.HandleCommand(CmdSettings, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, row := range s.Settings.Rows {
			if row.ID == settingsSectionRowPrefix+settingsSectionUpdates && strings.Contains(row.Value, "Check failed") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "update-all", now)
	if got := settingsRowByID(t, app, "update-all").Value; !strings.Contains(got, "Catalog check failed") || strings.Contains(got, "Select to install") {
		t.Fatalf("update-all value = %q, want Catalog check failed (must not offer Select to install on partial failure)", got)
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return strings.Contains(s.Settings.Status, "Catalog check failed:") && !s.Settings.Busy
	})
	if jobs := mgr.Jobs(); len(jobs) != 0 {
		t.Fatalf("expected bulk install to be blocked on partial source failure, got jobs=%+v", jobs)
	}

	// Simulate the failing source recovering, then starting a non-forced refresh
	// (such as reopening Settings) and immediately selecting Update all compatible.
	// Even while updatesLoading is true, updateAllCompatibleLocked must force-retry
	// after waiting if the refreshed snapshot still reflects the prior source error.
	officialHealthy.Store(true)
	app.mu.Lock()
	app.refreshSettingsUpdatesLocked(false)
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now.Add(time.Second))
	waitSnapshot(t, app, func(s Snapshot) bool {
		return !s.Settings.Busy && len(mgr.Jobs()) == 1
	})
	if jobs := mgr.Jobs(); len(jobs) != 1 || jobs[0].TargetID != "sunset" {
		t.Fatalf("expected sunset update queued after force-retrying failed source, got jobs=%+v", jobs)
	}
}

func TestSettingsCatalogSourcesLifecyclePersistence(t *testing.T) {
	dir := t.TempDir()
	sourcesPath := filepath.Join(dir, "catalog-sources.json")
	customPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	customKeyHex := hex.EncodeToString(customPub)
	customFeedDir := t.TempDir()

	mgr, err := catalogmanager.New(catalogmanager.Config{
		Sources: []corecatalog.Source{corecatalog.DefaultOfficialSource("stable"), corecatalog.ExperimentalSource()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	app := newTestApp(nil, 1280, 720)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetCatalogService(&fakeUpdatesCatalogSvc{})
	sourcesSvc := &catalogSourcesAdapter{
		mgr:            mgr,
		sourcesPath:    sourcesPath,
		defaultChannel: func() string { return "stable" },
	}
	app.SetCatalogSourcesService(sourcesSvc)
	app.mu.Lock()
	app.catalogSetChannel = sourcesSvc.SetChannel
	app.mu.Unlock()

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionUpdates, now)
	app.HandleCommand(CmdSelect, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionCatalogSources, now)
	app.HandleCommand(CmdSelect, now)

	// Open 3-step OSK wizard from Add catalog source.
	focusSettingsRow(t, app, "add-catalog-source", now)
	app.HandleCommand(CmdSelect, now)
	if snap := app.Snapshot(); !snap.OSK.Open || snap.OSK.Prompt != "Catalog source name" {
		t.Fatalf("step 1 OSK = %+v", snap.OSK)
	}
	app.mu.Lock()
	app.settingsOSKField.Buffer = "Community Arcade"
	app.submitSettingsOSKLocked()
	app.mu.Unlock()

	if snap := app.Snapshot(); !snap.OSK.Open || snap.OSK.Prompt != "Catalog source URL" {
		t.Fatalf("step 2 OSK = %+v", snap.OSK)
	}
	app.mu.Lock()
	app.settingsOSKField.Buffer = customFeedDir
	app.submitSettingsOSKLocked()
	app.mu.Unlock()

	if snap := app.Snapshot(); !snap.OSK.Open || !strings.Contains(snap.OSK.Prompt, "Ed25519") {
		t.Fatalf("step 3 OSK = %+v", snap.OSK)
	}
	app.mu.Lock()
	app.settingsOSKField.Buffer = customKeyHex
	app.submitSettingsOSKLocked()
	app.mu.Unlock()

	if snap := app.Snapshot(); snap.OSK.Open {
		t.Fatalf("expected OSK to close after submitting source key, got status=%q", snap.Settings.Status)
	}
	if got := settingsRowByID(t, app, "catalog-source-community-arcade").Value; !strings.Contains(got, "Enabled") {
		t.Fatalf("added source row = %q", got)
	}

	// Verify atomic persistence to catalog-sources.json with Official: false.
	loaded, err := loadCatalogSources(sourcesPath, "stable")
	if err != nil || len(loaded) != 3 || loaded[1].ID != "community-arcade" || loaded[1].Official || !loaded[1].Enabled {
		t.Fatalf("reloaded sources = %+v, err=%v", loaded, err)
	}

	// Toggle disabled, then test official toggle/channel persistence without pinning official config.
	focusSettingsRow(t, app, "catalog-source-community-arcade", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "catalog-source-community-arcade").Value; !strings.Contains(got, "Disabled") {
		t.Fatalf("after toggle row = %q, want Disabled", got)
	}
	// A pad's Y asks to remove the source, as the row's hint says.
	app.HandleCommand(CommandFromButton(ButtonNorth), now)
	if got := app.Snapshot().Settings.Status; !strings.Contains(got, "again to remove community-arcade") {
		t.Fatalf("after Y status = %q, want the remove question", got)
	}
	focusSettingsRow(t, app, "catalog-source-"+corecatalog.OfficialSourceID, now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "catalog-source-"+corecatalog.OfficialSourceID).Value; !strings.Contains(got, "Disabled") {
		t.Fatalf("expected official source toggle to Disabled, got %q", got)
	}
	rawSources, err := os.ReadFile(sourcesPath)
	if err != nil {
		t.Fatal(err)
	}
	var diskEntries []catalogSourceFileEntry
	if err := json.Unmarshal(rawSources, &diskEntries); err != nil {
		t.Fatal(err)
	}
	if len(diskEntries) != 3 || diskEntries[0].ID != corecatalog.OfficialSourceID || diskEntries[0].BaseURL != "" || diskEntries[0].PublicKeyHex != "" || diskEntries[0].Channel != "" || diskEntries[0].Enabled {
		t.Fatalf("built-in official entry should persist only enabled state, got %+v", diskEntries)
	}
	// Cycle Update channel to nightly and verify catalog-sources.json preserves it across reload.
	app.HandleCommand(CmdBack, now) // Updates
	focusSettingsRow(t, app, "update-channel", now)
	app.HandleCommand(CmdRight, now)
	reloadedCh, err := loadCatalogSources(sourcesPath, "stable")
	if err != nil || len(reloadedCh) != 3 || reloadedCh[1].Channel != "nightly" || reloadedCh[0].BaseURL != corecatalog.OfficialCatalogBaseURL || reloadedCh[0].Enabled {
		t.Fatalf("expected custom source channel=nightly and unpinned official disabled, got %+v (err=%v)", reloadedCh, err)
	}
	reloadedNightly, err := loadCatalogSources(sourcesPath, "nightly")
	if err != nil || reloadedNightly[0].Channel != "nightly" || reloadedNightly[0].Enabled {
		t.Fatalf("expected built-in official source channel to follow defaultChannel, got %+v (err=%v)", reloadedNightly[0], err)
	}

	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionCatalogSources, now)
	app.HandleCommand(CmdSelect, now)
	focusSettingsRow(t, app, "catalog-source-"+corecatalog.OfficialSourceID, now)
	app.HandleCommand(CmdDetails, now)
	if snap := app.Snapshot(); !strings.Contains(snap.Settings.Status, "Built-in source cannot be removed") {
		t.Fatalf("expected official source removal refusal, status=%q", snap.Settings.Status)
	}

	// Two-step remove custom source.
	focusSettingsRow(t, app, "catalog-source-community-arcade", now)
	app.HandleCommand(CmdDetails, now)
	if got := settingsRowByID(t, app, "catalog-source-community-arcade").Value; got != "A again to remove" {
		t.Fatalf("arm confirm = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	loadedAfter, err := loadCatalogSources(sourcesPath, "stable")
	if err != nil || len(loadedAfter) != 2 || loadedAfter[0].ID != corecatalog.OfficialSourceID || loadedAfter[1].ID != corecatalog.ExperimentalSourceID {
		t.Fatalf("expected custom source removed from file, got %+v err=%v", loadedAfter, err)
	}

	// The experimental cores feed is off until its Updates row turns it on. The
	// choice is saved without pinning the feed, and the update channel leaves
	// the feed's own channel alone.
	app.HandleCommand(CmdBack, now) // Updates
	if got := settingsRowByID(t, app, "experimental-cores").Value; got != "Off" {
		t.Fatalf("experimental cores row = %q, want Off", got)
	}
	focusSettingsRow(t, app, "experimental-cores", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "experimental-cores").Value; !strings.HasPrefix(got, "On") {
		t.Fatalf("experimental cores row = %q, want On", got)
	}
	focusSettingsRow(t, app, "update-channel", now)
	app.HandleCommand(CmdRight, now)
	want := corecatalog.ExperimentalSource()
	want.Enabled = true
	loadedOn, err := loadCatalogSources(sourcesPath, "stable")
	if err != nil || len(loadedOn) != 2 || !reflect.DeepEqual(loadedOn[1], want) {
		t.Fatalf("experimental source after a reload = %+v, want %+v (err=%v)", loadedOn, want, err)
	}
	for _, src := range app.catalogSourcesSvc.ListSources() {
		if src.ID == corecatalog.ExperimentalSourceID && (src.Channel != corecatalog.ExperimentalChannel || !src.Enabled) {
			t.Fatalf("running experimental source = %+v", src)
		}
	}
}

func TestThemeChangeTenSecondRevertAndConfirm(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "tenfoot.json")
	if err := saveTenfootPrefs(prefsPath, tenfootPrefs{Theme: theme.NameDefault}); err != nil {
		t.Fatal(err)
	}
	app := newTestApp(nil, 1280, 720)
	app.SetPrefsPath(prefsPath)

	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	app.HandleCommand(CmdSettings, t0)
	focusSettingsRow(t, app, "theme", t0)

	// 1. Cycle to Paper (unconfirmed preview does NOT overwrite tenfoot.json) and revert with CmdBack.
	app.HandleCommand(CmdRight, t0)
	if got := app.Snapshot().Theme.Name; got != theme.NamePaper {
		t.Fatalf("after CmdRight theme = %q, want %q", got, theme.NamePaper)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NameDefault {
		t.Fatalf("unconfirmed preview modified tenfoot.json: got %+v err=%v", prefs.Theme, err)
	}
	if val := settingsRowByID(t, app, "theme").Value; !strings.Contains(val, "A keep  B revert (10s)") {
		t.Fatalf("theme row value = %q, want countdown", val)
	}
	app.HandleCommand(CmdBack, t0.Add(2*time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NameDefault {
		t.Fatalf("after CmdBack revert theme = %q, want %q", got, theme.NameDefault)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NameDefault {
		t.Fatalf("prefs after revert = %+v err=%v", prefs.Theme, err)
	}

	// 2. Cycle to Paper, tick +5s (kept), then tick +10s (auto-reverted).
	t1 := t0.Add(20 * time.Second)
	app.HandleCommand(CmdRight, t1)
	app.Tick(t1.Add(5 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NamePaper {
		t.Fatalf("before deadline theme = %q, want %q", got, theme.NamePaper)
	}
	if val := settingsRowByID(t, app, "theme").Value; !strings.Contains(val, "(5s)") {
		t.Fatalf("mid-countdown row value = %q, want (5s)", val)
	}
	app.Tick(t1.Add(10 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NameDefault {
		t.Fatalf("after 10s expiry theme = %q, want %q", got, theme.NameDefault)
	}

	// 3. Cycle to Paper and confirm with CmdSelect; stays Paper after +15s and persists to tenfoot.json.
	t2 := t0.Add(40 * time.Second)
	app.HandleCommand(CmdRight, t2)
	app.HandleCommand(CmdSelect, t2.Add(1*time.Second))
	app.Tick(t2.Add(15 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NamePaper {
		t.Fatalf("confirmed theme should stay %q after 15s, got %q", theme.NamePaper, got)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NamePaper {
		t.Fatalf("prefs after confirm = %+v err=%v", prefs.Theme, err)
	}
}

func TestCatalogApplyThemeTenSecondConfirmAndRevert(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "tenfoot.json")
	if err := saveTenfootPrefs(prefsPath, tenfootPrefs{Theme: theme.NameDefault}); err != nil {
		t.Fatal(err)
	}
	app := newTestApp(nil, 1280, 720)
	app.SetPrefsPath(prefsPath)

	svc := &catalogmanager.RoomsAdapter{
		ApplyThemeByName: func(name string) error {
			th, err := theme.ResolveWithDir("", name)
			if err != nil {
				return err
			}
			app.mu.Lock()
			app.applyThemePreviewLocked(th, name, app.clockNowLocked())
			app.mu.Unlock()
			return nil
		},
	}

	t0 := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	app.Tick(t0)

	// 1. Apply from catalog outside Settings -> stays Default in tenfoot.json until confirmed; CmdBack reverts.
	if err := svc.ApplyTheme(context.Background(), theme.NamePaper); err != nil {
		t.Fatal(err)
	}
	if got := app.Snapshot().Theme.Name; got != theme.NamePaper {
		t.Fatalf("after ApplyTheme theme = %q, want %q", got, theme.NamePaper)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NameDefault {
		t.Fatalf("unconfirmed catalog preview persisted prematurely: %+v err=%v", prefs.Theme, err)
	}
	app.HandleCommand(CmdBack, t0.Add(2*time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NameDefault {
		t.Fatalf("after CmdBack theme = %q, want %q", got, theme.NameDefault)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NameDefault {
		t.Fatalf("prefs after catalog revert = %q err=%v", prefs.Theme, err)
	}

	// 2. Apply from catalog -> auto-reverts after 10s.
	t1 := t0.Add(20 * time.Second)
	app.Tick(t1)
	if err := svc.ApplyTheme(context.Background(), theme.NamePaper); err != nil {
		t.Fatal(err)
	}
	app.Tick(t1.Add(10 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NameDefault {
		t.Fatalf("after 10s expiry theme = %q, want %q", got, theme.NameDefault)
	}

	// 3. Apply from catalog -> CmdSelect outside Settings confirms and persists beyond 10s.
	t2 := t0.Add(40 * time.Second)
	app.Tick(t2)
	if err := svc.ApplyTheme(context.Background(), theme.NamePaper); err != nil {
		t.Fatal(err)
	}
	app.HandleCommand(CmdSelect, t2.Add(2*time.Second))
	app.Tick(t2.Add(15 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NamePaper {
		t.Fatalf("confirmed catalog theme should stay %q after 15s, got %q", theme.NamePaper, got)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NamePaper {
		t.Fatalf("prefs after catalog confirm = %q err=%v", prefs.Theme, err)
	}

	// 4. Apply from catalog -> PointerClick outside Settings confirms and persists beyond 10s.
	t3 := t0.Add(70 * time.Second)
	app.Tick(t3)
	if err := svc.ApplyTheme(context.Background(), theme.NameArcade); err != nil {
		t.Fatal(err)
	}
	app.PointerClick(640, 360, t3.Add(2*time.Second))
	app.Tick(t3.Add(15 * time.Second))
	if got := app.Snapshot().Theme.Name; got != theme.NameArcade {
		t.Fatalf("pointer-confirmed catalog theme should stay %q after 15s, got %q", theme.NameArcade, got)
	}
	if prefs, err := loadTenfootPrefs(prefsPath); err != nil || prefs.Theme != theme.NameArcade {
		t.Fatalf("prefs after pointer catalog confirm = %q err=%v", prefs.Theme, err)
	}
}

// Settings offers Stable and Nightly. A kit set to Experimental by hand shows
// it and leaves it for Stable.
func TestSettingsDoesNotOfferExperimental(t *testing.T) {
	for from, want := range map[string]string{"stable": "nightly", "nightly": "stable", "experimental": "stable"} {
		for _, cmd := range []Command{CmdLeft, CmdRight, CmdSelect} {
			app := catalogApp()
			app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
			app.SetUpdateChannel(from)
			now := time.Now()
			app.mu.Lock()
			app.settingsOpen = true
			app.openSettingsSectionLocked(settingsSectionUpdates)
			app.focusSettingsRowLocked("update-channel")
			app.mu.Unlock()
			app.HandleCommand(cmd, now)
			if got := app.UpdateChannel(); got != want {
				t.Errorf("command %v from %s = %q, want %q", cmd, from, got, want)
			}
		}
	}
}

// A check started with nothing to update ends on its result.
func TestUpdateCheckEndsOnAResult(t *testing.T) {
	ready := func(id string) rooms.CatalogCoreItem {
		return rooms.CatalogCoreItem{SourceID: "org.fes.official", CoreID: id, Installed: true, UpdateAvailable: true, Status: "ready"}
	}
	for _, tc := range []struct {
		found rooms.CatalogSnapshot
		want  string
	}{
		{rooms.CatalogSnapshot{}, coresUpToDate},
		{rooms.CatalogSnapshot{Cores: []rooms.CatalogCoreItem{ready("fes.zx81")}}, "1 update found. Select again to install it."},
		{rooms.CatalogSnapshot{Cores: []rooms.CatalogCoreItem{ready("fes.zx81"), ready("fes.c64")}}, "2 updates found. Select again to install them."},
		{rooms.CatalogSnapshot{Sources: []rooms.CatalogSourceItem{{ID: "org.fes.official", Error: "no network"}}}, "Catalog check failed: no network"},
		// The experimental cores feed holds back nothing from the others.
		{rooms.CatalogSnapshot{
			Sources: []rooms.CatalogSourceItem{{ID: corecatalog.OfficialSourceID}, {ID: corecatalog.ExperimentalSourceID, Error: "not found"}},
			Cores:   []rooms.CatalogCoreItem{ready("fes.zx81")},
		}, "1 update found. Select again to install it."},
	} {
		svc := &fakeUpdatesCatalogSvc{}
		app := newTestApp(nil, 1280, 720)
		app.client.paired = true // as on a kit: no host settings fetch to fail over the result
		app.SetCatalogService(svc)
		now := time.Now()
		app.HandleCommand(CmdSettings, now)
		focusSettingsRow(t, app, "update-all", now)
		waitSnapshot(t, app, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return app.updatesHaveSnap && !app.updatesLoading
		})
		started, release := make(chan struct{}), make(chan struct{})
		svc.mu.Lock()
		svc.snap, svc.forceStarted, svc.forceRelease = tc.found, started, release
		svc.mu.Unlock()
		app.HandleCommand(CmdSelect, now)
		<-started
		if got := app.Snapshot().Settings.Status; got != checkingForUpdates {
			t.Fatalf("status during the check = %q", got)
		}
		close(release)
		waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Status == tc.want })
	}
}

// The FES software and system image rows end their check on a result too.
func TestSoftwareAndImageChecksEndOnAResult(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	app.SetOSImageService(fakeOSImage{})
	app.mu.Lock()
	app.kitSoftware = &fakeKitSoftware{}
	app.settingsOpen = true
	app.installKitSoftwareLocked()
	started := app.settingsStatus
	app.mu.Unlock()
	if started != checkingKitSoftware {
		t.Fatalf("status during the software check = %q", started)
	}
	status := func(want string) {
		t.Helper()
		waitSnapshot(t, app, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return app.settingsStatus == want
		})
	}
	status("FES software: 0.1.0  ·  Select to install 0.2.0")

	for range 2 { // before and after the first view
		app.mu.Lock()
		app.selectOSImageLocked()
		started, want := app.settingsStatus, ""
		app.mu.Unlock()
		if started != checkingOSImage {
			t.Fatalf("status during the image check = %q", started)
		}
		waitSnapshot(t, app, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			want = "System image: " + app.settingsOSImageValueLocked()
			return app.settingsStatus == want
		})
	}

	app.mu.Lock()
	app.settingsStatus = checkingOSImage
	app.finishCheckLocked(checkingOSImage, "System image", nil, errors.New("no network"))
	got := app.settingsStatus
	app.mu.Unlock()
	if got != "System image check failed: no network" {
		t.Fatalf("failed check = %q", got)
	}
}

// Update all covers cores, rooms and themes. The panel beside the rows says so,
// and names FES software or the system image when they have an update.
func TestUpdateAllSaysWhatItLeavesOut(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	app.SetTheme(theme.Retro())
	app.SetCatalogService(&fakeUpdatesCatalogSvc{})
	app.mu.Lock()
	app.kitSoftware = &fakeKitSoftware{}
	app.osImage = fakeOSImage{}
	app.mu.Unlock()
	openUpdatesSection(t, app, "update-all")
	// Opening the section asks for both views; an answer that comes later
	// would replace the ones set below.
	waitSnapshot(t, app, func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.kitSoftwareHaveView && app.osImageHaveView
	})

	for _, tc := range []struct{ name, software, image, want string }{
		{"current", "current", "current", "It doesn't update FES software or the system image"},
		{"software", "available", "current", "FES software has an update too"},
		{"image", "current", "available", "The system image has an update too"},
		{"both", "available", "available", "FES software and the system image have updates too"},
	} {
		app.mu.Lock()
		app.kitSoftwareHaveView, app.osImageHaveView = true, true
		app.kitSoftwareView = kitSoftwareView{State: tc.software, Version: "0.2.0", RunningVersion: "0.1.0"}
		app.osImageView = OSImageView{State: tc.image, Version: "0.2.0", RunningVersion: "0.1.0"}
		app.mu.Unlock()
		if got := settingsRowByID(t, app, "update-all").Description; !strings.Contains(got, tc.want) {
			t.Errorf("%s: description = %q, want %q in it", tc.name, got, tc.want)
		}
		writeHomeScreenshot(t, app.Snapshot(), "update-all-"+tc.name)
	}
	focusSettingsRow(t, app, "kit-software", time.Now())
	writeHomeScreenshot(t, app.Snapshot(), "update-row-software")
	focusSettingsRow(t, app, "os-image", time.Now())
	writeHomeScreenshot(t, app.Snapshot(), "update-row-image")

	// No row for software or image: nothing to point to.
	app.mu.Lock()
	app.kitSoftware, app.osImage = nil, nil
	app.kitSoftwareHaveView, app.osImageHaveView = false, false
	got := app.settingsUpdateAllDescriptionLocked()
	app.mu.Unlock()
	if strings.Contains(got, "below") {
		t.Errorf("without those rows: %q", got)
	}
}
