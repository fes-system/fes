package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestCoreSettingsShowAndChangeTheRunningPortsMenu(t *testing.T) {
	var mu sync.Mutex
	region := uint(0)
	refuse, offline := false, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/core-options" {
			http.NotFound(w, r)
			return
		}
		var req protocol.CoreOptionsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if offline || req.Set != nil && refuse {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if req.Set != nil && req.Set.ID == 70 {
			region = req.Set.Value
		}
		options := []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: region, NextLaunch: true}}
		if region == 1 {
			// A setting that shows only in PAL, ahead of the one in use.
			options = append([]protocol.CoreOption{{ID: 20, Page: "Video", Label: "Border", Values: []string{"Off", "On"}, Disabled: true}}, options...)
		}
		_ = json.NewEncoder(w).Encode(protocol.CoreOptions{Options: options})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	listed := func() bool {
		for _, row := range app.Snapshot().Settings.Rows {
			if row.ID == settingsSectionRowPrefix+settingsSectionCoreOptions {
				return true
			}
		}
		return false
	}
	if listed() {
		t.Fatal("Core settings listed with no game running")
	}
	app.mu.Lock()
	app.session = hostclient.SessionResult{ID: "s", State: "active", GameID: "g", Target: "kit-a", TargetID: "target-a",
		CorePackage: &hostclient.SessionCorePackage{PackageID: strings.Repeat("b", 64), Generation: 15,
			ABI: hostclient.SessionCoreABI{ID: "fes.mister-shell", Major: 1, Minor: 7}}}
	app.mu.Unlock()
	if !listed() {
		t.Fatal("Core settings not listed for a MiSTer port")
	}
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionCoreOptions)
	app.mu.Unlock()
	rowsAre := func(want string) func(Snapshot) bool {
		return func(snap Snapshot) bool {
			var got []string
			for _, row := range snap.Settings.Rows {
				got = append(got, row.Label+"="+row.Value)
			}
			return strings.Join(got, " ") == want
		}
	}
	waitSnapshot(t, app, rowsAre("Region=NTSC"))
	if row := app.Snapshot().Settings.Rows[0]; !strings.Contains(row.Description, "next time a game starts") {
		t.Fatalf("a setting that waits for the next launch says %q", row.Description)
	}
	app.HandleCommand(CmdRight, now)
	waitSnapshot(t, app, rowsAre("Border=Off Region=PAL"))
	// The row in use stays in use when another appears above it.
	if snap := app.Snapshot().Settings; snap.Rows[snap.Index].Label != "Region" {
		t.Fatalf("focus moved to %+v", snap.Rows[snap.Index])
	}
	waitIdle := func() {
		waitSnapshot(t, app, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return !app.coreOptions.busy
		})
	}
	waitIdle()
	// A greyed setting takes no choice.
	app.HandleCommand(CmdUp, now)
	app.HandleCommand(CmdRight, now)
	app.mu.Lock()
	busy := app.coreOptions.busy
	app.mu.Unlock()
	if busy {
		t.Fatal("a greyed setting was sent to the core")
	}
	app.HandleCommand(CmdDown, now)
	mu.Lock()
	refuse = true
	mu.Unlock()
	app.HandleCommand(CmdLeft, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return strings.HasPrefix(snap.Settings.Status, "Core settings: ") && rowsAre("Border=Off Region=PAL")(snap)
	})
	waitIdle()
	// A failed refresh must not offer a stale cartridge's controls.
	mu.Lock()
	offline = true
	mu.Unlock()
	app.mu.Lock()
	app.refreshCoreOptionsLocked()
	app.mu.Unlock()
	waitSnapshot(t, app, rowsAre("Core settings=unavailable"))
	// The next game's settings are its own.
	waitIdle()
	app.mu.Lock()
	app.session.CorePackage = nil
	app.mu.Unlock()
	if !rowsAre("Core settings=no game running")(app.Snapshot()) {
		t.Fatalf("rows=%+v", app.Snapshot().Settings.Rows)
	}
}

func TestLiveCoreSettingsGameOverridesAndBack(t *testing.T) {
	// Exercise CmdSettings with an already-active port. The portal sends
	// only the current game identity, regardless of what the shelf selected.
	const gameID = "kit-release-7"
	id := uint(70)
	var mu sync.Mutex
	one := uint(1)
	option := protocol.CoreOption{ID: id, Label: "Palette", Page: "Video", Values: []string{"Normal", "Arcade", "Soft"}, Value: 1, CoreValue: &one}
	var writes []protocol.CoreOptionsRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.CoreOptionsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Valid() {
			t.Errorf("bad settings request: %+v %v", req, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if req.Set != nil {
			writes = append(writes, req)
			if req.Set.ID != id || req.GameID != "" && req.GameID != gameID {
				t.Errorf("wrong target: %+v", req)
			}
			value := &req.Set.Value
			if req.Reset {
				value = nil
			}
			if req.GameID == gameID {
				option.GameValue = value
			} else {
				option.CoreValue = value
			}
			option.Value = 0
			if option.CoreValue != nil {
				option.Value = *option.CoreValue
			}
			if option.GameValue != nil {
				option.Value = *option.GameValue
			}
		}
		_ = json.NewEncoder(w).Encode(protocol.CoreOptions{GameID: gameID, Options: []protocol.CoreOption{option}})
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	t.Cleanup(a.Stop)
	a.SetRooms(rooms.NewIndex([]rooms.Pack{testRoomPack(t, systemRoomID, activeSetupIdentityScript)}), "")
	a.mu.Lock()
	a.session = hostclient.SessionResult{State: "active", ID: "running", GameID: "shelf-entry", Target: "kit", TargetID: "test-kit",
		CorePackage: &hostclient.SessionCorePackage{CoreID: "mister.test", PackageID: strings.Repeat("c", 64), Generation: 22, ABI: hostclient.SessionCoreABI{ID: "fes.mister-shell", Major: 1}}}
	a.gpuParked = true
	a.mu.Unlock()
	press := func(cmd Command) { a.HandleCommand(cmd, time.Now()) }
	press(CmdSettings)
	if a.Snapshot().Settings.Open {
		t.Fatal("opened while display was parked")
	}
	press(CmdHome) // Guide opens the system workbench.
	if s := a.Snapshot(); !s.Room.DuringPlay || !strings.Contains(roomFooterStatus(s), "Core settings") {
		t.Fatalf("no settings shortcut on the running system: %q", roomFooterStatus(s))
	}
	press(CommandFromButton(ButtonWest))
	expect := func(scope, value, source string) {
		t.Helper()
		waitSnapshot(t, a, func(s Snapshot) bool {
			p := s.Settings
			return p.Open && p.LiveCore && len(p.Rows) == 2 && p.Rows[0].Value == scope &&
				p.Rows[1].Value == value && p.Rows[1].InheritedFrom == source && p.Rows[1].IsCustom == (source == "")
		})
	}
	expect("This game", "Arcade", "Core")
	snap := a.Snapshot()
	if got := liveCoreOptionTitle(snap); got != gameID {
		t.Fatalf("inspector targets %q instead of the current cartridge", got)
	}
	snap.Room.Destination.Candidates = []hostclient.Game{{ID: gameID, Title: "New cartridge"}}
	if got := liveCoreOptionTitle(snap); got != "New cartridge" {
		t.Fatalf("inspector didn't resolve the current title: %q", got)
	}
	press(CmdDown)
	press(CmdLeft) // Pin zero so it can override a non-zero core choice.
	expect("This game", "Normal", "")
	press(CmdFilterPrev)
	expect("Core", "Arcade", "")
	press(CmdRight) // Edit the hidden parent independently.
	expect("Core", "Soft", "")
	press(CmdFilterNext)
	expect("This game", "Normal", "")
	press(CmdSortCycle)
	expect("This game", "Soft", "Core")
	press(CmdBack)
	if s := a.Snapshot(); s.Settings.Open || !s.Room.DuringPlay {
		t.Fatal("Back did not return to the running system workbench")
	}
	press(CmdSettings)
	expect("This game", "Soft", "Core")
	press(CmdBack)
	press(CmdHome)
	if s := a.Snapshot(); s.Room.DuringPlay || !s.GPUParked || s.Session.State != "active" {
		t.Fatal("Guide did not return to the game")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 3 || writes[0].GameID != gameID || writes[0].Set.Value != 0 || writes[0].Reset ||
		writes[1].GameID != "" || writes[1].Set.Value != 2 || !writes[2].Reset || writes[2].GameID != gameID {
		t.Fatalf("wrong scope or reset: %+v", writes)
	}
}

// A port's page opens the settings its menu last showed, without a game
// running. Back returns to the page.
func TestCorePageOpensAStoppedPortsSettings(t *testing.T) {
	var mu sync.Mutex
	menu := []protocol.CoreOption{}
	var last protocol.SavedCoreOptionsRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/core-options" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		var req protocol.SavedCoreOptionsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CoreID != "mister.pce" || req.GameID != "demo" {
			t.Errorf("request %+v %v", req, err)
		}
		if req.Set != nil {
			last = req
			value := req.Set.Value
			if req.SetGame {
				menu[0].GameValue = &value
			} else {
				menu[0].CoreValue = &value
			}
		}
		_ = json.NewEncoder(w).Encode(protocol.CoreOptions{Options: menu, GameID: req.GameID})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	t.Cleanup(app.Stop)
	e, ok, err := app.coreInfo.Get("fes.zx81")
	if err != nil || !ok {
		t.Fatal(err)
	}
	port := e.Core
	port.CoreID, port.Origin = "mister.pce", corecatalog.OriginMiSTerPort
	port.Source = &corecatalog.SourceV2{Repo: "https://github.com/fes-system/pce", Commit: strings.Repeat("a", 40),
		UpstreamRepo: "https://github.com/MiSTer-devel/TurboGrafx16_MiSTer", UpstreamCommit: strings.Repeat("b", 40)}
	if err := app.coreInfo.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: port}); err != nil {
		t.Fatal(err)
	}
	has := app.coreHasSettingsLocked()
	if !has("mister.pce") || has("fes.pong") || has("no.such") {
		t.Fatal("wrong cores offer settings")
	}
	open := func() {
		app.mu.Lock()
		defer app.mu.Unlock()
		app.openCoreSettingsLocked("mister.pce", "demo", "Demo Game")
	}
	open()
	waitFor(t, app, "the hint to play once", func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Rows[len(s.Settings.Rows)-1].Value == "play a game on this core once"
	})
	app.HandleCommand(CmdBack, time.Now())
	if app.Snapshot().Settings.Open {
		t.Fatal("Back went to the Control Panel, not the core's page")
	}
	mu.Lock()
	menu = []protocol.CoreOption{{ID: 70, Label: "Console", Values: []string{"PC Engine", "SuperGrafx"}}}
	mu.Unlock()
	open()
	row := func(s Snapshot, label string) string {
		for _, r := range s.Settings.Rows {
			if r.Label == label {
				return r.Value
			}
		}
		return ""
	}
	snap := waitFor(t, app, "the kept menu", func(s Snapshot) bool { return row(s, "Console") == "PC Engine" && row(s, "Scope") == "Core" })
	if snap.Settings.LiveCore {
		t.Fatal("a stopped port is shown as running")
	}
	app.HandleCommand(CmdDown, time.Now())
	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "the core's choice", func(s Snapshot) bool { return row(s, "Console") == "SuperGrafx" })
	app.HandleCommand(CmdFilterNext, time.Now())
	waitFor(t, app, "the game's scope", func(s Snapshot) bool { return row(s, "Scope") == "This game" })
	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "the game's choice", func(s Snapshot) bool { return row(s, "Console") == "PC Engine" })
	mu.Lock()
	defer mu.Unlock()
	if !last.SetGame || last.Set.Value != 0 {
		t.Fatalf("last change %+v", last)
	}
}
