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
		// The reason starts under the title at y+72 and ends above the hint.
		if bottom := panel.Y + 72 + len(lines)*launchReasonStep; bottom > panel.Y+panel.H-28 {
			t.Fatalf("%dx%d: %d lines end at %d, hint at %d", size[0], size[1], len(lines), bottom, panel.Y+panel.H-28)
		}
		if panel.Y+panel.H > g.contentTop()+g.contentHeight() {
			t.Fatalf("%dx%d: box runs off the screen", size[0], size[1])
		}
	}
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
	app.startLaunchGameWithPackageLocked(hostclient.Game{ID: "snes-mario", Title: "Mario", System: "snes", Launchable: true, State: "available", RootOnline: true},
		strings.Repeat("ab", 32), strings.Repeat("cd", 32))
	app.mu.Unlock()
	snap := waitFor(t, app, "launch failed", func(s Snapshot) bool { return launchOverlayCopy(s).Failed })
	if got := launchOverlayCopy(snap).Reason; got != api.Message {
		t.Fatalf("reason %q, want the host's words %q", got, api.Message)
	}
}
