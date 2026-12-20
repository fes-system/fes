package tenfoot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

type testPreferenceStore struct {
	data              []byte
	readErr, writeErr error
	reads, writeCalls int
}

func (s *testPreferenceStore) ReadPreferences() ([]byte, error) {
	s.reads++
	return bytes.Clone(s.data), s.readErr
}

func (s *testPreferenceStore) WritePreferences(data []byte) error {
	s.writeCalls++
	if s.writeErr != nil {
		return s.writeErr
	}
	s.data = bytes.Clone(data)
	return nil
}

type queuedPreferenceStore struct {
	data  []byte
	state PreferenceSaveState
}

func (s *queuedPreferenceStore) ReadPreferences() ([]byte, error) { return bytes.Clone(s.data), nil }
func (s *queuedPreferenceStore) WritePreferences(data []byte) error {
	s.data = bytes.Clone(data)
	s.state.Pending = true
	return ErrPreferencesPending
}
func (s *queuedPreferenceStore) PreferenceSaveState() PreferenceSaveState { return s.state }

func TestPreferenceStoreQueuedSettingsShowPendingAndFailure(t *testing.T) {
	store := &queuedPreferenceStore{data: []byte(`{"layout":"grid"}`)}
	app := catalogApp(8)
	if err := app.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	app.settingsOpen = true
	app.HandleCommand(CmdLayoutCycle, app.lastInput)
	if app.prefsWriteWarned || !strings.Contains(app.Snapshot().Settings.Hint, "Settings waiting to save") {
		t.Fatal("queued save reported as failed or durable")
	}
	store.state = PreferenceSaveState{}
	if strings.Contains(app.Snapshot().Settings.Hint, "Settings waiting") {
		t.Fatal("completed save still pending")
	}
	store.state = PreferenceSaveState{Pending: true, Failed: true}
	if !strings.Contains(app.Snapshot().Settings.Hint, "Settings not saved") {
		t.Fatal("asynchronous save failure hidden")
	}
}

func TestPreferenceStoreRestoresAndPersists(t *testing.T) {
	const guid = "0300cb231f08000001e4000010010000"
	initial := tenfootPrefs{
		SafeAreaPct: 0.08, Layout: "shelf", AttractEnabled: boolPtr(false),
		Home: "rooms", HomeRoom: " arcade ", PinnedRooms: []string{"arcade", " arcade ", "", "computers"},
		ReducedMotion: true, Surround: boolPtr(false), Theme: "preserved-theme", UpdateChannel: "experimental",
		Controllers: map[string]inputmap.Profile{guid: {Preset: inputmap.PresetSwapAB}},
	}
	data, err := encodeTenfootPrefs(initial)
	if err != nil {
		t.Fatal(err)
	}
	store := &testPreferenceStore{data: data}
	app := catalogApp(8)
	path := filepath.Join(t.TempDir(), "unused.json")
	app.SetPrefsPath(path)
	if err = app.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	if app.safeAreaPct != 0.08 || app.grid.Mode != LayoutShelf || !app.attractDisabled || app.attractPrefEnabled ||
		!app.homeRooms || app.homeRoom != "arcade" || !app.reducedMotion || app.surround || strings.Join(app.pinnedRooms, ",") != "arcade,computers" {
		t.Fatalf("stored settings were not applied: safe=%v layout=%v attract=%v home=%v/%q motion=%v surround=%v pins=%v",
			app.safeAreaPct, app.grid.Mode, app.attractDisabled, app.homeRooms, app.homeRoom, app.reducedMotion, app.surround, app.pinnedRooms)
	}
	if ch := app.UpdateChannel(); ch != "experimental" {
		t.Fatalf("update channel = %q, want the stored experimental", ch)
	}
	app.pinnedRooms = nil
	app.loadPinnedRoomsLocked()
	if len(app.pinnedRooms) != 2 {
		t.Fatalf("home did not read store: %v", app.pinnedRooms)
	}
	app.ConfigureAttract(false, true)
	if app.attractPrefEnabled {
		t.Fatal("forced attract configuration ignored stored preference")
	}
	if remap, err := savedRemap(app, guid); err != nil || remap == nil {
		t.Fatalf("controller profile did not read store: %v %v", remap, err)
	}
	app.HandleCommand(CmdLayoutCycle, app.lastInput)
	if store.writeCalls != 1 {
		t.Fatalf("writes = %d", store.writeCalls)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("store write touched preference path: %v", err)
	}
	restored := newTestApp(nil, 1280, 720, 10)
	if err = restored.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	if restored.grid.Mode != LayoutList || restored.safeAreaPct != 0.08 || !restored.reducedMotion || restored.surround {
		t.Fatalf("recreated App did not restore updated settings: mode=%v safe=%v motion=%v surround=%v", restored.grid.Mode, restored.safeAreaPct, restored.reducedMotion, restored.surround)
	}
	prefs, err := decodeTenfootPrefs(store.data)
	if err != nil || prefs.Theme != initial.Theme || len(prefs.Controllers) != 1 {
		t.Fatalf("saving layout discarded unrelated preferences: %#v %v", prefs, err)
	}
}

func TestPreferenceStoreRejectsFailedLoadAndLateInstall(t *testing.T) {
	app := newTestApp(platformFixtureClient(), 1280, 720, 10)
	app.SetLayout(LayoutShelf)
	readFailure := errors.New("storage unavailable")
	if err := app.SetPreferenceStore(&testPreferenceStore{readErr: readFailure}); !errors.Is(err, readFailure) {
		t.Fatalf("read failure = %v", err)
	}
	for _, malformed := range []string{"", " ", "null", "[]", `{"layout":`, `{"layout":true}`} {
		if err := app.SetPreferenceStore(&testPreferenceStore{data: []byte(malformed)}); err == nil {
			t.Fatalf("malformed record accepted: %q", malformed)
		}
		if app.preferenceStore != nil || app.grid.Mode != LayoutShelf {
			t.Fatal("failed load changed App")
		}
	}
	app.Start(context.Background())
	defer app.Stop()
	store := &testPreferenceStore{data: []byte(`{}`)}
	if err := app.SetPreferenceStore(store); err == nil || store.reads != 0 {
		t.Fatalf("late install error=%v reads=%d", err, store.reads)
	}
}

func TestPreferenceStoreWriteFailureLeavesSavedRecord(t *testing.T) {
	var warning bytes.Buffer
	stateWarnMu.Lock()
	oldWriter := stateWarnWriter
	stateWarnWriter = &warning
	stateWarnMu.Unlock()
	t.Cleanup(func() {
		stateWarnMu.Lock()
		stateWarnWriter = oldWriter
		stateWarnMu.Unlock()
	})
	store := &testPreferenceStore{data: []byte(`{"safe_area_pct":0.08,"layout":"grid"}`), writeErr: errors.New("flush failed")}
	app := catalogApp(8)
	if err := app.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	app.HandleCommand(CmdLayoutCycle, app.lastInput)
	if store.writeCalls != 1 || !strings.Contains(warning.String(), "flush failed") {
		t.Fatalf("write attempts=%d warning=%q", store.writeCalls, warning.String())
	}
	restored := newTestApp(nil, 1280, 720, 10)
	if err := restored.SetPreferenceStore(store); err != nil || restored.grid.Mode != LayoutGrid {
		t.Fatalf("failed write changed saved settings: layout=%v error=%v", restored.grid.Mode, err)
	}
	store.data = []byte(`invalid`)
	app.HandleCommand(CmdLayoutCycle, app.lastInput)
	if store.writeCalls != 1 {
		t.Fatal("unreadable existing preferences were overwritten")
	}
}

func TestPreferenceStoreRestoresExtendedFieldsAndFactoryResets(t *testing.T) {
	const guid = "0300cb231f08000001e4000010010000"
	initial := tenfootPrefs{
		SafeAreaPct:      0.08,
		Layout:           "shelf",
		AttractEnabled:   boolPtr(false),
		Theme:            theme.NameNight,
		UpdateChannel:    "nightly",
		Home:             "rooms",
		HomeRoom:         "computers",
		PinnedRooms:      []string{"arcade"},
		ReducedMotion:    true,
		Surround:         boolPtr(false),
		AllCores:         true,
		KitName:          "Bench Kit",
		FirmwareInfoSeen: []string{"amiga", "pc386"},
		SetupDone:        true,
		SetupSkipped:     []string{"folders"},
		Controllers:      map[string]inputmap.Profile{guid: {Preset: inputmap.PresetSwapAB}},
	}
	data, err := encodeTenfootPrefs(initial)
	if err != nil {
		t.Fatal(err)
	}
	runResetCheck := func(t *testing.T, store PreferenceStore, readBack func() ([]byte, error)) {
		t.Helper()
		app := catalogApp(8)
		unusedDir := t.TempDir()
		prefsPath := filepath.Join(unusedDir, "tenfoot.json")
		drivesPath := filepath.Join(unusedDir, "drives.json")
		if err := os.WriteFile(prefsPath, []byte(`{"sentinel":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(drivesPath, []byte(`{"sentinel":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		app.SetPrefsPath(prefsPath)
		if err := app.SetPreferenceStore(store); err != nil {
			t.Fatal(err)
		}
		if !app.allCores || !app.setup.done || !app.setup.loaded || len(app.setup.skipped) != 1 || app.setup.skipped[0] != "folders" ||
			app.updateChannel != "nightly" || app.themeSpec != theme.NameNight || app.theme.Name != theme.NameNight ||
			!app.firmwareCardSeen["amiga"] || !app.firmwareCardSeen["pc386"] {
			t.Fatalf("extended preferences not restored: allCores=%v setup=%+v ch=%q theme=%q/%q fw=%v",
				app.allCores, app.setup, app.updateChannel, app.themeSpec, app.theme.Name, app.firmwareCardSeen)
		}

		genBefore := app.PadProfileGeneration()
		app.mu.Lock()
		app.factoryResetLocked()
		app.mu.Unlock()

		if app.settingsStatus != "" || app.PadProfileGeneration() <= genBefore || len(app.padProfiles) != 0 {
			t.Fatalf("factory reset failed: settingsStatus=%q status=%q gen=%d->%d profiles=%d", app.settingsStatus, app.status, genBefore, app.PadProfileGeneration(), len(app.padProfiles))
		}
		if app.safeAreaPct != DefaultSafeAreaPct || app.grid.Mode != LayoutGrid || app.allCores || app.reducedMotion || !app.surround ||
			len(app.pinnedRooms) != 0 || app.setup.done || len(app.firmwareCardSeen) != 0 || app.themeSpec != "" || app.kitName != "Bench Kit" {
			t.Fatalf("unexpected post-reset App state: safe=%v layout=%v allCores=%v motion=%v surround=%v pins=%v setup=%+v fw=%v themeSpec=%q kitName=%q",
				app.safeAreaPct, app.grid.Mode, app.allCores, app.reducedMotion, app.surround, app.pinnedRooms, app.setup, app.firmwareCardSeen, app.themeSpec, app.kitName)
		}
		if _, err := os.Stat(prefsPath); err != nil {
			t.Fatalf("PreferenceStore reset touched prefsPath: %v", err)
		}
		if _, err := os.Stat(drivesPath); err != nil {
			t.Fatalf("PreferenceStore reset touched drivesPath: %v", err)
		}
		raw, err := readBack()
		if err != nil {
			t.Fatal(err)
		}
		saved, err := decodeTenfootPrefs(raw)
		if err != nil {
			t.Fatal(err)
		}
		if saved.KitName != "Bench Kit" || saved.SetupDone || saved.AllCores || len(saved.Controllers) != 0 || saved.SafeAreaPct != DefaultSafeAreaPct {
			t.Fatalf("unexpected saved reset prefs: %+v", saved)
		}
	}

	t.Run("sync store", func(t *testing.T) {
		store := &testPreferenceStore{data: data}
		runResetCheck(t, store, func() ([]byte, error) { return store.data, nil })
	})
	t.Run("queued store", func(t *testing.T) {
		store := &queuedPreferenceStore{data: data}
		runResetCheck(t, store, func() ([]byte, error) { return store.data, nil })
	})
}
