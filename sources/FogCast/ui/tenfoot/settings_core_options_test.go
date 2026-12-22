package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCoreSettingsShowAndChangeTheRunningPortsMenu(t *testing.T) {
	var mu sync.Mutex
	region := uint(0)
	refuse := false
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
		if req.Set != nil && refuse {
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
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 1)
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
	// The next game's settings are its own.
	waitIdle()
	app.mu.Lock()
	app.session.CorePackage = nil
	app.mu.Unlock()
	if !rowsAre("Core settings=no game running")(app.Snapshot()) {
		t.Fatalf("rows=%+v", app.Snapshot().Settings.Rows)
	}
}
