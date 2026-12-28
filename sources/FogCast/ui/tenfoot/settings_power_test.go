package tenfoot

import (
	"image/png"
	"io"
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

// powerApp is a kit's own menu with Settings › Power open. Each request to
// restart or shut down is sent on the channel and answered by answer.
func powerApp(t *testing.T, w, h int, answer http.HandlerFunc) (*App, chan string) {
	t.Helper()
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/kit/power" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		requests <- string(body)
		answer(w, r)
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), w, h)
	app.managedKitSoftware = true
	app.SetKitDisplay("")
	app.SetTheme(theme.Retro())
	app.HandleCommand(CmdSettings, time.Now())
	// The host settings read ends with a status line of its own.
	waitFor(t, app, "host settings", func(s Snapshot) bool { return !s.Settings.Loading })
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionPower)
	app.mu.Unlock()
	return app, requests
}

func accepted(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, `{"accepted":true}`)
}

func TestSettingsPowerAsksTwiceThenCoversTheMenu(t *testing.T) {
	saved := make(chan struct{})
	app, requests := powerApp(t, 1280, 720, func(w http.ResponseWriter, r *http.Request) {
		<-saved
		accepted(w, r)
	})
	now := time.Now()

	// Moving to the other row takes the question back.
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, settingsPowerRestart).Value; got != "A again to restart" {
		t.Fatalf("restart row = %q", got)
	}
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	if app.Snapshot().PowerAction != "" || settingsRowByID(t, app, settingsPowerShutDown).Value != "A again to shut down" {
		t.Fatalf("one press on Shut down: %+v", app.Snapshot().Settings.Rows)
	}
	app.HandleCommand(CmdSelect, now)
	if got := <-requests; got != `{"action":"shutdown"}` {
		t.Fatalf("request = %s", got)
	}
	// Nothing leaves the power screen, and a second press asks for nothing.
	for _, cmd := range []Command{CmdBack, CmdHome, CmdSettings, CmdSelect, CmdSelect} {
		app.HandleCommand(cmd, now)
	}
	if snap := app.Snapshot(); snap.PowerAction != settingsPowerShutDown || !snap.Settings.Open || len(requests) != 0 {
		t.Fatalf("power action %q, settings open %v, %d more requests", snap.PowerAction, snap.Settings.Open, len(requests))
	}
	// Only a finished save lets the player switch the power off.
	if _, text := powerScreenText(app.Snapshot().PowerAction); strings.Contains(strings.Join(text, " "), "Wait a minute") {
		t.Fatalf("screen while the game is saved: %q", text)
	}
	close(saved)
	waitFor(t, app, "the all clear", func(s Snapshot) bool { return s.PowerAction == powerActionOff })
	if _, text := powerScreenText(powerActionOff); !strings.Contains(text[0], "Wait a minute") {
		t.Fatalf("screen after the save: %q", text)
	}
}

func TestSettingsPowerSaysWhyItDidNotRestart(t *testing.T) {
	app, _ := powerApp(t, 1280, 720, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"SAVE_FAILED","message":"save failed"}}`)
	})
	app.HandleCommand(CmdSelect, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "the reason", func(s Snapshot) bool {
		return s.PowerAction == "" && s.Settings.Status == "FES didn't restart. Your game couldn't be saved."
	})
}

func TestSettingsPowerIsOnlyOnTheMachinesOwnMenu(t *testing.T) {
	app := pairedKitSettingsApp(t)
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, id := range app.settingsSectionsLocked() {
		if id == settingsSectionPower {
			t.Fatal("a paired launcher offers Power")
		}
	}
}

func TestPowerScreenRenders(t *testing.T) {
	for _, size := range [][2]int{{1280, 720}, {720, 480}} {
		app, _ := powerApp(t, size[0], size[1], accepted)
		shoot := func(name string) {
			dev, err := gfx.NewSoftware(size[0], size[1])
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			presentFrame(dev, app.Snapshot(), map[string]gpuTexture{}, map[string]gpuTexture{}, false)
			out := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR"))
			if out == "" {
				return
			}
			file, err := os.Create(filepath.Join(out, "power-"+name+"-"+map[int]string{1280: "720p", 720: "480p"}[size[0]]+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := png.Encode(file, dev.Snapshot()); err != nil {
				t.Fatal(err)
			}
		}
		app.HandleCommand(CmdDown, time.Now())
		app.HandleCommand(CmdSelect, time.Now())
		shoot("confirm")
		for _, action := range []string{settingsPowerRestart, settingsPowerShutDown, powerActionOff} {
			app.mu.Lock()
			app.powerAction = action
			app.mu.Unlock()
			shoot(action)
		}
		app.mu.Lock()
		app.powerAction = ""
		app.mu.Unlock()
		app.HandleCommand(CmdBack, time.Now())
		shoot("panel")
	}
}
