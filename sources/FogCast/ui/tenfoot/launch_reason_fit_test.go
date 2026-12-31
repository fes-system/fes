package tenfoot

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// A refused Play shows the host's own words, whole: which BIOS file to put
// in which folder. Not "host API 400 BAD_REQUEST:" in front, and not cut
// off at the box's edge, down to the smallest screen the menu draws.
func TestLaunchFailedBoxShowsTheWholeMissingBIOSText(t *testing.T) {
	var api *protocol.APIError
	if err := fogcast.MissingSystemBIOS(protocol.NeoGeoPlatform); !errors.As(err, &api) {
		t.Fatalf("missing BIOS error %v", err)
	}
	body, err := json.Marshal(map[string]any{"error": map[string]string{"code": "BAD_REQUEST", "message": api.Message}})
	if err != nil {
		t.Fatal(err)
	}
	h := newRoomHost(t)
	h.mu.Lock()
	h.launchStatus = 400
	h.launchBody = string(body)
	h.mu.Unlock()
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)}))
	openOverworldRoom(t, app)
	app.mu.Lock()
	app.kitHost = true
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, time.Now())
	snap := waitFor(t, app, "launch failed", func(s Snapshot) bool { return launchOverlayCopy(s).Failed })

	copy := launchOverlayCopy(snap)
	if copy.Reason != api.Message {
		t.Fatalf("reason %q, want the host's words %q", copy.Reason, api.Message)
	}
	if copy.Phase != "" {
		t.Fatalf("phase line repeats the reason: %q", copy.Phase)
	}
	for _, size := range [][2]int{{1920, 1080}, {1280, 720}, {1024, 600}, {800, 480}} {
		var g Screen
		g.Layout(size[0], size[1])
		snap.Screen = g
		panel, ok := launchOverlayPanel(snap)
		if !ok {
			t.Fatalf("%dx%d: no launch box", size[0], size[1])
		}
		lines := launchOverlayReasonLines(copy.Reason, panel.W)
		if got := strings.Join(lines, " "); got != api.Message {
			t.Fatalf("%dx%d: box shows %q", size[0], size[1], got)
		}
		for _, line := range lines {
			if w := measureLabel(line, launchReasonSize); w > panel.W-40 {
				t.Fatalf("%dx%d: %q is %d wide in %d", size[0], size[1], line, w, panel.W-40)
			}
		}
		// The reason ends above Add BIOS, and the button above the hint.
		button := launchBIOSButton(panel)
		if bottom := panel.Y + 72 + len(lines)*launchReasonStep; bottom > button.Y || button.Y+button.H > panel.Y+panel.H-28 {
			t.Fatalf("%dx%d: reason ends at %d, button %+v, hint at %d", size[0], size[1], bottom, button, panel.Y+panel.H-28)
		}
		if panel.Y+panel.H > g.contentTop()+g.contentHeight() {
			t.Fatalf("%dx%d: box runs off the screen", size[0], size[1])
		}
	}
	checkLaunchBIOSAction(t, app, protocol.NeoGeoPlatform)
}

// Lines are measured in the face labels draw with, so none is cut short
// with "..." when drawn; the last line takes what is left.
func TestWrapLabelFitsTheLabelFace(t *testing.T) {
	text := strings.Repeat("Neo Geo needs your own BIOS ", 12)
	lines := wrapLabel(text, launchReasonSize, 300, 4)
	if len(lines) != 4 {
		t.Fatalf("%d lines: %q", len(lines), lines)
	}
	for _, line := range lines[:3] {
		labelMu.Lock()
		fit := gfx.FitFace(labelFace(launchReasonSize), line, 300)
		labelMu.Unlock()
		if fit != line {
			t.Fatalf("%q is drawn as %q", line, fit)
		}
	}
	if got := strings.Join(lines, " "); got != strings.TrimSpace(text) {
		t.Fatalf("lines lose words: %q", got)
	}
}

// A Play that first changes the game's core package and is refused there
// shows the host's words too, not "host API 400 BAD_REQUEST:" in front.
// Seen on PlayStation with no BIOS, whose Play picks the package first.
func TestRefusedPackageSelectionShowsTheHostsWords(t *testing.T) {
	var api *protocol.APIError
	if err := fogcast.MissingSystemBIOS(protocol.PsxPlatform); !errors.As(err, &api) {
		t.Fatalf("missing BIOS error %v", err)
	}
	body, err := json.Marshal(map[string]any{"error": map[string]string{"code": "BAD_REQUEST", "message": api.Message}})
	if err != nil {
		t.Fatal(err)
	}
	h := newRoomHost(t)
	h.mu.Lock()
	h.selectRefusal = string(body)
	h.mu.Unlock()
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)}))
	openOverworldRoom(t, app)
	app.mu.Lock()
	app.kitHost = true
	app.startLaunchGameWithPackageLocked(hostclient.Game{ID: "snes-mario", Title: "Mario", System: "snes", Launchable: true, State: "available", RootOnline: true},
		strings.Repeat("ab", 32), strings.Repeat("cd", 32))
	app.mu.Unlock()
	snap := waitFor(t, app, "launch failed", func(s Snapshot) bool { return launchOverlayCopy(s).Failed })
	if got := launchOverlayCopy(snap).Reason; got != api.Message {
		t.Fatalf("reason %q, want the host's words %q", got, api.Message)
	}
	checkLaunchBIOSAction(t, app, protocol.PsxPlatform)
}

// The failed game's retry remains underneath the card, including a package
// selection that failed before the host received a launch request.
func checkLaunchBIOSAction(t *testing.T, app *App, system protocol.System) {
	t.Helper()
	snap := app.Snapshot()
	spec, _ := protocol.SystemBIOSFor(system)
	if !strings.Contains(launchOverlayCopy(snap).BIOSAction, "Add BIOS") || snap.LaunchBIOS != string(system) {
		t.Fatalf("no Add BIOS action for %s: %+v", system, launchOverlayCopy(snap))
	}
	saveSettingsShot(t, snap, "launch-"+string(system)+"-bios")
	panel, _ := launchOverlayPanel(snap)
	button := launchBIOSButton(panel)
	now := time.Now()
	for _, press := range []func(){
		func() { app.HandleCommand(CmdSearch, now) },
		func() { app.HandleCommand(CmdDetails, now) },
		func() { app.PointerClick(button.X+4, button.Y+4, now) },
	} {
		press()
		if card := app.Snapshot().FirmwareCard; !card.Open || card.Content.Kicker != spec.Name+" BIOS" {
			t.Fatalf("wrong card: %+v", card)
		}
		app.HandleCommand(CmdSelect, now)
		if p := app.Snapshot().CoreLibrary; !p.Open || !strings.Contains(p.Title, spec.Name) {
			t.Fatalf("Add a file did not reach %s: %+v", spec.Name, p)
		}
		app.HandleCommand(CmdBack, now)
		app.HandleCommand(CmdBack, now)
		if s := app.Snapshot(); s.FirmwareCard.Open || !launchOverlayCopy(s).Failed || s.Launch.GameID != snap.Launch.GameID {
			t.Fatalf("lost retry for %q: %+v", snap.Launch.GameID, s.Launch)
		}
	}
}

func TestLaunchBIOSActionOnlyForKnownMessagesOnTheKit(t *testing.T) {
	for _, spec := range protocol.SystemBIOSes {
		msg := protocol.MissingSystemBIOSMessage(spec.System)
		a := &App{launch: LaunchSnapshot{Phase: "error", ErrorMessage: msg}}
		if a.launchBIOSLocked() != "" {
			t.Fatal("remote launcher offered a kit-only file picker")
		}
		a.kitHost = true
		if got := a.launchBIOSLocked(); got != string(spec.System) {
			t.Errorf("%s matched %q", spec.Name, got)
		}
		a.launch.ErrorMessage += " unrelated error"
		if a.launchBIOSLocked() != "" {
			t.Fatalf("partial match for %q", a.launch.ErrorMessage)
		}
	}
}
