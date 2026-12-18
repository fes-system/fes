package tenfoot

import (
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/ui/theme"
)

type memPrefStore struct{ data []byte }

func (m *memPrefStore) ReadPreferences() ([]byte, error) { return m.data, nil }
func (m *memPrefStore) WritePreferences(data []byte) error {
	m.data = append([]byte(nil), data...)
	return nil
}

func TestSetInstalledThemesRestoresAndCyclesWithoutThemesDir(t *testing.T) {
	items, err := theme.ListInstalledFS(fstest.MapFS{
		"amber.toml": {Data: []byte("name = \"CRT Amber\"\nbackground = \"#1a1004\"\nhighlight = \"#ffb000\"\n")},
	})
	if err != nil {
		t.Fatalf("ListInstalledFS: %v", err)
	}
	app := NewApp(NewClient("http://127.0.0.1:0", nil), 1280, 720, 100)
	app.SetInstalledThemes(items)
	if err := app.SetPreferenceStore(&memPrefStore{data: []byte(`{"theme":"amber"}`)}); err != nil {
		t.Fatalf("SetPreferenceStore: %v", err)
	}
	app.mu.Lock()
	restoredName := app.theme.Name
	summary := app.settingsThemesSummaryLocked()
	app.cycleThemeLocked(1)
	nextSpec := app.themeSpec
	app.mu.Unlock()
	if restoredName != "CRT Amber" {
		t.Fatalf("restored theme.Name = %q, want %q", restoredName, "CRT Amber")
	}
	if summary != "CRT Amber  ·  5 available" {
		t.Fatalf("settingsThemesSummaryLocked = %q, want %q", summary, "CRT Amber  ·  5 available")
	}
	if nextSpec == "" || nextSpec == "amber" {
		t.Fatalf("cycleThemeLocked kept %q, expected next theme", nextSpec)
	}
}
