package tenfoot

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func coreOptionTargets() []coreoptions.Target {
	schema := coreoptions.Schema{Layout: "machine.v1", Options: []coreoptions.Option{
		{Key: "port", Label: "I/O port", Group: "Audio", Help: "Match the port in the game.", Default: "a",
			Choices: []coreoptions.Choice{{ID: "a", Label: "220h", Value: 0x220}, {ID: "b", Label: "240h", Value: 0x240}, {ID: "c", Label: "260h", Value: 0x260}}},
	}}
	disk := strings.Repeat("a", 64)
	return []coreoptions.Target{
		{CoreID: "other", CoreName: "Other", GameID: "solo", Title: "Standalone", Schema: schema},
		{CoreID: "pc", CoreName: "Personal computer", GameID: "one", Title: "One", DiskID: disk, DiskName: "Work.img", Schema: schema},
		{CoreID: "pc", CoreName: "Personal computer", GameID: "two", Title: "Two", DiskID: disk, DiskName: "Work.img", Schema: schema},
	}
}

func TestCoreOptionsPanelCascadeAndReset(t *testing.T) {
	targets := coreOptionTargets()
	store := &testPreferenceStore{data: []byte(`{"kit_name":"Cabinet","menu_sounds":true}`)}
	open := func() *App {
		a := pairedKitSettingsApp(t)
		if err := a.SetPreferenceStore(store); err != nil {
			t.Fatal(err)
		}
		instance, err := rooms.New(testRoomPack(t, "core-profile-test", "function draw() end"), rooms.Options{Width: 1280, Height: 720})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(instance.Close)
		a.SetCoreOptions(func() []coreoptions.Target { return targets })
		a.room = instance
		a.roomDetail = hostclient.Game{ID: "two", Title: "Two", CoreID: "pc"}
		a.HandleCommand(CmdSettings, time.Now())
		focusSettingsRow(t, a, coreOptionPrefix+"port", time.Now())
		return a
	}
	app := open()
	press := func(c Command) { app.HandleCommand(c, time.Now()) }
	expect := func(value, inherited string) {
		t.Helper()
		r := settingsRowByID(t, app, coreOptionPrefix+"port")
		if r.Value != value || r.InheritedFrom != inherited || r.IsCustom != (inherited == "") || r.Badge != "Audio" || !strings.Contains(r.Description, "Match the port") {
			t.Fatalf("option %v, want %s inherited from %q", r, value, inherited)
		}
	}
	if got := settingsRowByID(t, app, coreOptionTitleRow).Value; got != "Two" {
		t.Fatalf("did not open on focused game: %s", got)
	}
	expect("220h", "Default")
	press(CmdFilterNext) // Game -> Core
	press(CmdRight)
	expect("240h", "")
	press(CmdFilterNext) // Core -> Hard disk
	if got := settingsRowByID(t, app, coreOptionScopeRow).Value; !strings.Contains(got, "Work.img") {
		t.Fatalf("hard disk missing from scope: %s", got)
	}
	expect("240h", "Core")
	press(CmdSelect)
	expect("260h", "")
	press(CmdFilterNext) // Hard disk -> Game
	expect("260h", "Hard disk")
	press(CmdRight)
	expect("220h", "")
	if !strings.Contains(app.Snapshot().Settings.Hint, "X reset") {
		t.Fatal("missing reset hint")
	}
	app = open()
	expect("220h", "")
	press(CmdFilterPrev)
	if r := settingsRowByID(t, app, coreOptionPrefix+"port"); !strings.Contains(r.Description, "220h") {
		t.Fatal("editing disk should explain game's different launch value")
	}
	press(CmdFilterNext)
	press(CmdSortCycle)
	expect("260h", "Hard disk")
	press(CmdUp)
	press(CmdUp)
	press(CmdLeft) // One shares the disk
	expect("260h", "Hard disk")
	press(CmdUp)
	press(CmdRight) // Other core
	expect("220h", "Default")
	press(CmdDown)
	press(CmdDown)
	press(CmdRight)
	if got := settingsRowByID(t, app, coreOptionScopeRow).Value; got != "This game" {
		t.Fatalf("offered disk scope for a standalone entry: %q", got)
	}
	prefs, err := decodeTenfootPrefs(store.data)
	if err != nil || prefs.KitName != "Cabinet" || !prefs.MenuSounds || len(prefs.CoreOptions) != 2 {
		t.Fatalf("unrelated prefs lost or override not pruned: %s (%v)", store.data, err)
	}
}

func TestCoreOptionsPanelRefreshAndSaveErrors(t *testing.T) {
	app := pairedKitSettingsApp(t)
	store := &testPreferenceStore{data: []byte("{}"), writeErr: errors.New("volume full")}
	if err := app.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	var targets []coreoptions.Target
	app.SetCoreOptions(func() []coreoptions.Target { return targets })
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	if strings.Contains(settingsLabels(app.Snapshot()), "Core settings") {
		t.Fatal("empty editor exposed")
	}
	leaveSettings(t, app, now)
	targets = coreOptionTargets()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, coreOptionPrefix+"port", now)
	app.HandleCommand(CmdLeft, now)
	if s := app.Snapshot().Settings; !strings.Contains(s.Status, "volume full") || s.Rows[s.Index].IsCustom {
		t.Fatalf("write failure did not restore previous value: %+v", s)
	}
	leaveSettings(t, app, now)
	pending := &queuedPreferenceStore{data: store.data}
	if err := app.SetPreferenceStore(pending); err != nil {
		t.Fatal(err)
	}
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, coreOptionPrefix+"port", now)
	app.HandleCommand(CmdLeft, now)
	if s := app.Snapshot().Settings; !strings.Contains(s.Hint, "waiting to save") || !s.Rows[s.Index].IsCustom || s.Rows[s.Index].Value != "260h" {
		t.Fatalf("queued write should be applied and marked pending: %+v", s)
	}
}

func TestCoreOptionsGameInfoShortcut(t *testing.T) {
	app, _ := startNewHome(t, 1280, 720)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "Manic Miner") && roomTextHas(s, "Ready") })
	app.HandleCommand(CmdSelect, time.Now())
	info := waitFor(t, app, "selected release", func(s Snapshot) bool {
		return s.Room.ID == gameInfoRoomID && s.Room.Destination.GameID != ""
	})
	target := coreOptionTargets()[0]
	target.GameID = info.Room.Destination.GameID
	target.Title = "Selected release"
	app.SetCoreOptions(func() []coreoptions.Target { return []coreoptions.Target{target} })
	app.HandleCommand(CmdSettings, time.Now())
	if s := app.Snapshot().Settings; s.Section != settingsSectionCoreOptions || settingsRowByID(t, app, coreOptionScopeRow).Value != "This game" {
		t.Fatalf("Settings did not open on this release: %+v", s)
	}
	app.HandleCommand(CmdBack, time.Now())
	if s := app.Snapshot().Settings; !s.Open || s.Section != settingsSectionList {
		t.Fatal("shortcut lost the rest of Settings")
	}
	app.HandleCommand(CmdBack, time.Now())
	app.HandleCommand(CmdDown, time.Now())
	waitFor(t, app, "another release", func(s Snapshot) bool {
		return s.Room.Destination.GameID != "" && s.Room.Destination.GameID != target.GameID
	})
	app.HandleCommand(CmdSettings, time.Now())
	if s := app.Snapshot().Settings; !s.Open || s.Section != settingsSectionList {
		t.Fatal("shortcut opened for a release with no options")
	}
}

// A port's settings come from its own menu, never from its catalog record.
func TestCorePageOpensLocallyDiscoveredSettings(t *testing.T) {
	app := pairedKitSettingsApp(t)
	var targets []coreoptions.Target
	app.SetCoreOptions(func() []coreoptions.Target { return targets })
	app.mu.Lock()
	has := app.coreHasSettingsLocked()
	app.mu.Unlock()
	port := coreOptionTargets()[0]
	port.CoreID, port.CoreName, port.GameID, port.Title = "mister.pce", "PC Engine", "demo", "Demo Game"
	if has(port.CoreID) {
		t.Fatal("settings offered before the port's menu is known")
	}
	targets = append(coreOptionTargets(), port)
	if !has(port.CoreID) || has("no.such") {
		t.Fatal("wrong cores offer settings")
	}
	app.mu.Lock()
	app.openCoreSettingsLocked(port.CoreID, port.GameID, port.Title)
	app.mu.Unlock()
	if s := app.Snapshot().Settings; !s.Open || s.Section != settingsSectionCoreOptions ||
		settingsRowByID(t, app, coreOptionCoreRow).Value != "PC Engine" || settingsRowByID(t, app, coreOptionTitleRow).Value != "Demo Game" {
		t.Fatalf("not the port's settings: %+v", s)
	}
}
