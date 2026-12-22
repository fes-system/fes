package tenfoot

import (
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestSettingsControlPanelGridNavigationAndReturn(t *testing.T) {
	app := pairedKitSettingsApp(t)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)

	snap := app.Snapshot()
	if !snap.Settings.Open || snap.Settings.Section != settingsSectionList {
		t.Fatalf("expected control panel root, got %#v", snap.Settings)
	}
	if snap.Settings.Rows[0].ID != settingsSectionRowPrefix+settingsSectionDisplay {
		t.Fatalf("first icon = %q, want display", snap.Settings.Rows[0].ID)
	}
	// Right moves horizontally to Screen FX.
	app.HandleCommand(CmdRight, now)
	if got := app.Snapshot().Settings.Rows[app.Snapshot().Settings.Index].ID; got != settingsSectionRowPrefix+settingsSectionEffects {
		t.Fatalf("after Right = %q, want effects", got)
	}
	// Down moves vertically into Row 1 (Library & System).
	app.HandleCommand(CmdDown, now)
	afterDown := app.Snapshot()
	if afterDown.Settings.Rows[afterDown.Settings.Index].Group != 1 {
		t.Fatalf("after Down expected group 1, got %#v", afterDown.Settings.Rows[afterDown.Settings.Index])
	}
	// Open the focused Row 1 section, then Back restores focus to that icon.
	openedID := afterDown.Settings.Rows[afterDown.Settings.Index].ID
	app.HandleCommand(CmdSelect, now)
	if app.Snapshot().Settings.Section == settingsSectionList {
		t.Fatal("expected section to open on CmdSelect")
	}
	app.HandleCommand(CmdBack, now)
	backSnap := app.Snapshot()
	if backSnap.Settings.Section != settingsSectionList {
		t.Fatalf("expected root after Back, got %q", backSnap.Settings.Section)
	}
	if got := backSnap.Settings.Rows[backSnap.Settings.Index].ID; got != openedID {
		t.Fatalf("focus after Back = %q, want %q", got, openedID)
	}
}

func TestSettingsDisplayModesAndOverridesCascadeAndPersist(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "tenfoot.json")
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.client.paired = true
	app.SetPrefsPath(prefsPath)
	app.SetKitDisplay("kit-0084")
	now := time.Now()

	// By default (flag off), Resolution is read-only and Refresh rate is hidden.
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "resolution", now)
	app.HandleCommand(CmdRight, now)
	if got := settingsRowByID(t, app, "resolution").Value; got != "1280×720" {
		t.Fatalf("gated resolution changed to %q, want fixed 1280×720", got)
	}
	if _, ok := settingsSectionOfRow(app, "refresh-rate"); ok {
		t.Fatal("refresh-rate must be hidden when display modes flag is off")
	}

	// With experimental display modes enabled, Resolution and Refresh rate cycle and override.
	app.SetDisplayModesEnabled(true)
	focusSettingsRow(t, app, "resolution", now)
	app.HandleCommand(CmdRight, now) // auto -> 720p
	app.HandleCommand(CmdRight, now) // 720p -> 1080p
	if got := settingsRowByID(t, app, "resolution").Value; got != "1920×1080" {
		t.Fatalf("default resolution = %q, want 1920×1080", got)
	}
	focusSettingsRow(t, app, "refresh-rate", now)
	app.HandleCommand(CmdRight, now) // auto -> 50hz
	if got := settingsRowByID(t, app, "refresh-rate").Value; got != "50 Hz (PAL)" {
		t.Fatalf("default refresh = %q, want 50 Hz (PAL)", got)
	}

	// Switch to System scope (pc386) and override CRT + refresh rate.
	app.SetSettingsScope(SettingsScopeSystem, "pc386", "")
	focusSettingsRow(t, app, "refresh-rate", now)
	app.HandleCommand(CmdRight, now) // 50hz -> 60hz
	app.HandleCommand(CmdRight, now) // 60hz -> 70hz
	hzRow := settingsRowByID(t, app, "refresh-rate")
	if hzRow.Value != "70 Hz (VGA)" || !hzRow.IsCustom {
		t.Fatalf("pc386 refresh row = %#v", hzRow)
	}
	// Resolution is still inherited from Default.
	resRow := settingsRowByID(t, app, "resolution")
	if resRow.IsCustom || resRow.InheritedFrom != "Default" {
		t.Fatalf("pc386 inherited resolution = %#v", resRow)
	}

	focusSettingsRow(t, app, "cpu-hdmi-crt", now)
	app.HandleCommand(CmdRight, now) // none -> scanlines
	app.HandleCommand(CmdRight, now) // scanlines -> grille
	if got := settingsRowByID(t, app, "cpu-hdmi-crt"); got.Value != "Aperture grille" || !got.IsCustom {
		t.Fatalf("pc386 crt = %#v", got)
	}

	// Switch to Game scope (pc386::doom): inherits 70 Hz & Aperture grille from pc386,
	// then overrides CRT to Off and Surround to Off.
	app.SetSettingsScope(SettingsScopeGame, "pc386", "doom")
	if got := settingsRowByID(t, app, "cpu-hdmi-crt"); got.Value != "Aperture grille" || got.IsCustom || got.InheritedFrom != "386 PC" {
		t.Fatalf("doom inherited crt = %#v", got)
	}
	focusSettingsRow(t, app, "cpu-hdmi-crt", now)
	app.HandleCommand(CmdLeft, now) // grille -> scanlines
	app.HandleCommand(CmdLeft, now) // scanlines -> none (Off)
	if got := settingsRowByID(t, app, "cpu-hdmi-crt"); got.Value != "Off" || !got.IsCustom {
		t.Fatalf("doom custom crt = %#v", got)
	}

	// Verify full cascade resolution across Default, System, and Game.
	defEff := app.EffectiveDisplaySettings("", "")
	sysEff := app.EffectiveDisplaySettings("pc386", "")
	gameEff := app.EffectiveDisplaySettings("pc386", "doom")
	if defEff.DisplayResolution != "1080p" || defEff.DisplayRefresh != "50hz" || defEff.CpuHdmiCRT != "none" {
		t.Fatalf("default effective = %+v", defEff)
	}
	if sysEff.DisplayResolution != "1080p" || sysEff.DisplayRefresh != "70hz" || sysEff.CpuHdmiCRT != "grille" {
		t.Fatalf("system effective = %+v", sysEff)
	}
	if gameEff.DisplayResolution != "1080p" || gameEff.DisplayRefresh != "70hz" || gameEff.CpuHdmiCRT != "none" {
		t.Fatalf("game effective = %+v", gameEff)
	}

	// Verify persistence in tenfoot.json.
	saved, err := loadTenfootPrefs(prefsPath)
	if err != nil {
		t.Fatalf("load tenfoot.json: %v", err)
	}
	if saved.DisplayResolution != "1080p" || saved.DisplayRefresh != "50hz" {
		t.Fatalf("saved display defaults = %+v", saved)
	}
	if saved.Overrides.ScopeCount() != 2 {
		t.Fatalf("saved override scopes = %d, want 2 (%+v)", saved.Overrides.ScopeCount(), saved.Overrides)
	}

	// Reset focused field in Game scope with X (CmdSortCycle): prunes doom override cleanly.
	app.HandleCommand(CmdSortCycle, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-crt"); got.IsCustom || got.Value != "Aperture grille" {
		t.Fatalf("after X reset = %#v", got)
	}
	if app.Snapshot().Settings.OverrideCount != 1 {
		t.Fatalf("override count after prune = %d, want 1", app.Snapshot().Settings.OverrideCount)
	}

	// Open Active Overrides inspector via Y (CmdDetails) on root, then clear pc386 with X.
	app.HandleCommand(CmdBack, now)
	app.HandleCommand(CmdDetails, now)
	ovSnap := app.Snapshot()
	if ovSnap.Settings.Section != settingsSectionOverrides || len(ovSnap.Settings.Rows) != 1 {
		t.Fatalf("overrides view = %#v", ovSnap.Settings)
	}
	app.HandleCommand(CmdSortCycle, now)
	if got := app.Snapshot().Settings.OverrideCount; got != 0 {
		t.Fatalf("override count after clear = %d, want 0", got)
	}
}

func TestSettingsControlPanelRenderSnapshots(t *testing.T) {
	app := pairedKitSettingsApp(t)
	app.SetTheme(theme.Retro())
	app.SetKitName("Kit 0084")
	app.SetDisplayModesEnabled(true)
	app.SetDisplayResolution("1080p")
	app.SetDisplayRefresh("auto")
	app.SetCpuHdmiCRT("crt_full")
	app.SetCpuHdmiScale("bilinear")
	app.SetCpuHdmiMode("beam")
	app.SetSystemOverride("pc386", SettingsOverride{DisplayRefresh: "70hz", CpuHdmiCRT: "grille"})
	app.SetGameOverride("pc386", "DOOM", SettingsOverride{CpuHdmiCRT: "none", Surround: boolPtr(false)})

	now := time.Now()
	app.HandleCommand(CmdSettings, now)

	type scene struct {
		name  string
		setup func()
	}
	scenes := []scene{
		{
			name: "root",
			setup: func() {
				app.SetSettingsScope(SettingsScopeDefault, "", "")
				app.mu.Lock()
				app.settingsSection = settingsSectionList
				app.settingsIndex = 0
				app.mu.Unlock()
			},
		},
		{
			name: "display",
			setup: func() {
				app.SetSettingsScope(SettingsScopeSystem, "pc386", "")
				app.mu.Lock()
				app.settingsSection = settingsSectionDisplay
				app.settingsIndex = 1
				app.mu.Unlock()
			},
		},
		{
			name: "effects",
			setup: func() {
				app.SetSettingsScope(SettingsScopeDefault, "", "")
				app.mu.Lock()
				app.settingsSection = settingsSectionEffects
				app.settingsIndex = 0
				app.mu.Unlock()
			},
		},
		{
			name: "overrides",
			setup: func() {
				app.mu.Lock()
				app.settingsSection = settingsSectionOverrides
				app.settingsIndex = 0
				app.mu.Unlock()
			},
		},
	}

	outDir := strings.TrimSpace(os.Getenv("FES_SETTINGS_SCREENSHOT_DIR"))
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		for _, sc := range scenes {
			t.Run(fmt.Sprintf("%s-%dx%d", sc.name, size[0], size[1]), func(t *testing.T) {
				sc.setup()
				snap := app.Snapshot()
				snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
				snap.Screen.Layout(size[0], size[1])
				lay, ok := settingsControlPanelLayout(snap)
				if !ok {
					t.Fatal("settingsControlPanelLayout returned false")
				}
				if lay.Frame.X < snap.Screen.contentLeft() || lay.Frame.Y < snap.Screen.contentTop() ||
					lay.Frame.X+lay.Frame.W > snap.Screen.Width-snap.Screen.Safe.Right ||
					lay.Frame.Y+lay.Frame.H > snap.Screen.Height-snap.Screen.Safe.Bottom {
					t.Fatalf("layout escapes safe area: %+v", lay.Frame)
				}
				dev, err := gfx.NewSoftware(size[0], size[1])
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
				if outDir != "" {
					if err := os.MkdirAll(outDir, 0o755); err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(outDir, fmt.Sprintf("settings-%s-%dx%d.png", sc.name, size[0], size[1]))
					f, err := os.Create(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := png.Encode(f, dev.Snapshot()); err != nil {
						_ = f.Close()
						t.Fatal(err)
					}
					if err := f.Close(); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestSettingsOverridesApplyToActiveSessionCpuHdmiAndSurround(t *testing.T) {
	app := pairedKitSettingsApp(t)
	app.SetSurround(true)
	app.SetCpuHdmiCRT("none")
	app.SetCpuHdmiScale("bilinear")
	app.SetCpuHdmiMode("beam")

	// Simulate an active DE25 pc386 session where CoreID is "fes.pc386" and GameID is "fpga-pc386".
	sess := cpuHdmiKitSession()
	sess.CorePackage.CoreID = "fes.pc386"
	app.mu.Lock()
	app.session = sess
	app.menuDisplay = &gfx.MenuDisplay{}
	app.mu.Unlock()

	// Without overrides, kit defaults apply: surround on, CRT none.
	app.mu.Lock()
	if !app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("expected default surround offered")
	}
	if eff := app.activeSessionEffectiveSettingsLocked(); eff.CpuHdmiCRT != "none" || !eff.Surround {
		app.mu.Unlock()
		t.Fatalf("default active effective = %+v", eff)
	}
	app.mu.Unlock()

	// Store a system override using Settings' scope key ("pc386"): must match CoreID "fes.pc386".
	app.SetSystemOverride("pc386", SettingsOverride{
		CpuHdmiCRT: "crt_full",
		Surround:   boolPtr(false),
	})
	app.mu.Lock()
	if app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("system surround override=false was ignored by surroundOfferedLocked")
	}
	if eff := app.activeSessionEffectiveSettingsLocked(); eff.CpuHdmiCRT != "crt_full" || eff.Surround {
		app.mu.Unlock()
		t.Fatalf("system override active effective = %+v", eff)
	}
	app.mu.Unlock()

	// Store a game override for "pc386" + "fpga-pc386" overriding CRT to "scanlines" and Surround back to true.
	app.SetGameOverride("pc386", "fpga-pc386", SettingsOverride{
		CpuHdmiCRT: "scanlines",
		Surround:   boolPtr(true),
	})
	app.mu.Lock()
	if !app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("game surround override=true was ignored by surroundOfferedLocked")
	}
	if eff := app.activeSessionEffectiveSettingsLocked(); eff.CpuHdmiCRT != "scanlines" || !eff.Surround {
		app.mu.Unlock()
		t.Fatalf("game override active effective = %+v", eff)
	}
	app.mu.Unlock()
}

func TestSettingsControlPanelRendersAllSevenLibrarySystemTiles(t *testing.T) {
	app := catalogSettingsApp(t)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetAllCores(true)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })

	snap := app.Snapshot()
	snap.Screen.Safe = insetsFromPct(1280, 720, DefaultSafeAreaPct)
	snap.Screen.Layout(1280, 720)
	lay, ok := settingsControlPanelLayout(snap)
	if !ok {
		t.Fatal("settingsControlPanelLayout returned false")
	}
	if len(lay.Tiles) != len(snap.Settings.Rows) {
		t.Fatalf("rendered %d tiles for %d rows (dropped tiles!)", len(lay.Tiles), len(snap.Settings.Rows))
	}
	// Verify the last tile (Attract) is inside the safe area and pointer-clickable.
	lastTile := lay.Tiles[len(lay.Tiles)-1]
	if snap.Settings.Rows[lastTile.Index].ID != settingsSectionRowPrefix+settingsSectionBrowse {
		t.Fatalf("last tile = %q, want section-browse", snap.Settings.Rows[lastTile.Index].ID)
	}
	cx := lastTile.Rect.X + lastTile.Rect.W/2
	cy := lastTile.Rect.Y + lastTile.Rect.H/2
	hit := HitTest(snap, cx, cy)
	if hit.Kind != PointerSettings || hit.Index != lastTile.Index {
		t.Fatalf("pointer hit on 7th tile = %+v, want PointerSettings index %d", hit, lastTile.Index)
	}
}
