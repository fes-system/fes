package tenfoot

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

func guideApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(nil, 1280, 720)
	a.SetPrefsPath(filepath.Join(t.TempDir(), "prefs.json"))
	a.SetPadInfo(7, PadInfo{Name: "Xbox Wireless Controller", GUID: testPadGUID, Family: gfx.PromptXbox, Player: 1})
	a.AttachInput(InputGamepad, 7)
	a.roomDuringPlay = true
	a.session = hostclient.SessionResult{State: "active", System: "Arcade", CorePackage: &hostclient.SessionCorePackage{CoreID: "mister.cps2", Gamepad: true, PadActions: map[string]string{
		"x": "Light punch", "y": "Medium punch", "l": "Heavy punch", "a": "Light kick", "b": "Medium kick", "r": "Heavy kick", "start": "Start",
	}}}
	a.resolvedSessionTitle = "Street Fighter Alpha 2"
	a.resolvedSessionGameID = "arcade-sfa2"
	a.session.GameID = "arcade-sfa2"
	a.HandleCommand(CmdFilterNext, time.Now())
	return a
}

func TestPadGuideLiveButtons(t *testing.T) {
	a := guideApp(t)
	a.NotePadButton(7, remoteinput.ButtonX, true)
	s := a.Snapshot()
	if !s.PadGuide.Pad.Open || len(s.PadGuide.Pad.Rows) != 8 {
		t.Fatalf("missing guide: %+v", s.PadGuide)
	}
	if row := s.PadGuide.Pad.Rows[6]; !row.Pressed || row.Target != "LIGHT PUNCH" {
		t.Fatalf("expected live mapping: %+v", row)
	}
	a.NotePadButton(7, remoteinput.ButtonX, false)
	if a.Snapshot().PadGuide.Pad.Rows[6].Pressed {
		t.Fatal("release lost")
	}
	a.HandleCommand(CmdBack, time.Now())
	if a.Snapshot().PadGuide.Pad.Open || !a.roomDuringPlay {
		t.Fatal("Back should only dismiss the controls")
	}
}

// The menu's Controls row opens the same page as the right shoulder, and Back
// returns to that row.
func TestPlayMenuControlsRowOpensThePadGuide(t *testing.T) {
	a := guideApp(t)
	a.HandleCommand(CmdBack, time.Now())
	if got := playMenuRowIDs(a.Snapshot()); got != "resume controls stop" {
		t.Fatalf("rows = %q", got)
	}
	choosePlayMenuRow(t, a, playMenuControls)
	if g := a.Snapshot().PadGuide.Pad; !g.Open || g.Player != 1 {
		t.Fatalf("Controls opened %+v", g)
	}
	a.HandleCommand(CmdBack, time.Now())
	s := a.Snapshot()
	if s.PadGuide.Pad.Open || !s.PlayMenu.Open || s.PlayMenu.Rows[s.PlayMenu.Index].ID != playMenuControls {
		t.Fatalf("Back from the controls left %+v", s.PlayMenu)
	}
}

func TestPadGuideHonoursRemapsAndTracksThePlayer(t *testing.T) {
	a := guideApp(t)
	a.padProfilesLocked()[testPadGUID] = inputmap.Profile{Preset: inputmap.PresetSwapAB}
	a.NotePadButton(7, remoteinput.ButtonA, true)
	x := a.Snapshot().PadGuide.Pad
	if !x.Rows[5].Pressed || x.Rows[5].Target != "MEDIUM KICK" || x.Rows[4].Target != "LIGHT KICK" {
		t.Fatalf("remap lost: %+v", x.Rows)
	}
	a.SetPadInfo(9, PadInfo{Player: 2, Name: "DualSense", Family: gfx.PromptPlayStation})
	a.NotePadButton(9, remoteinput.ButtonA, true)
	y := a.Snapshot().PadGuide.Pad
	if y.Player != 2 || y.Rows[5].Target != "LIGHT KICK" || !y.Rows[5].Pressed || y.Rows[5].Glyph == x.Rows[5].Glyph {
		t.Fatalf("second pad did not take focus: %+v", y)
	}
	a.NotePadButton(9, remoteinput.ButtonA, false)
	if x.Rows[5].Target != "MEDIUM KICK" || !x.Rows[5].Pressed {
		t.Fatal("snapshot changed on a later frame")
	}
}

func TestPadGuideIsScopedToTheRunningRoom(t *testing.T) {
	a := guideApp(t)
	a.session.CorePackage.PadActions = nil
	a.session.CorePackage.CoreID = "mister.snes"
	s := a.Snapshot()
	if s.PadGuide.CoreLabels || s.PadGuide.Pad.Rows[5].Target != "A" {
		t.Fatal("missing fallback when no action names are advertised")
	}
	a.HandleCommand(CmdFilterNext, time.Now())
	if a.Snapshot().PadGuide.Hint == "" {
		t.Fatal("closed guide lost its shortcut")
	}
	a.session.CorePackage.CoreID = "fes.amiga-600"
	if a.Snapshot().PadGuide.Hint != "" {
		t.Fatal("stole the computer controls")
	}
	a.session.CorePackage.CoreID = "mister.snes"
	a.roomDuringPlay = false
	if a.Snapshot().PadGuide.Hint != "" {
		t.Fatal("overlaid live game")
	}
	a.HandleCommand(CmdFilterNext, time.Now())
	if a.padGuideOpen {
		t.Fatal("a game shoulder opened the launcher")
	}
}

func TestPadGuideKitMenuKeepsCoreInputSeparate(t *testing.T) {
	a, feed, _, closed := kitSelectFixture(t, 0)
	now := time.Now()
	a.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now)
	a.Tick(now.Add(sessionSetupHold))
	waitFor(t, a, "live hardware menu", func(s Snapshot) bool { return s.Session.ControlsOpen })
	a.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(2*sessionSetupHold))
	// The shared kit fixture opens a tape room. Keep its live plane and
	// replace the guest's keyboard capabilities with a console gamepad.
	a.mu.Lock()
	a.session.GameID = "fpga-snes"
	a.session.CoreKeyboard = false
	a.session.CorePackage.Gamepad = true
	a.session.CorePackage.CoreID = "mister.snes"
	a.session.CorePackage.ActiveInterfaces = []hostclient.SessionCoreInterface{{ID: "fes.gamepad", Major: 1}, {ID: "fes.video.session-display", Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}}
	a.mu.Unlock()
	before := len(feed.snapshot())
	a.HandleCommand(CommandFromButton(ButtonRightShoulder), now.Add(3*sessionSetupHold))
	if !a.Snapshot().PadGuide.Pad.Open {
		t.Fatal("right shoulder did not open controls")
	}
	for _, code := range []remoteinput.Code{remoteinput.ButtonA, remoteinput.ButtonX, remoteinput.ButtonDPadLeft} {
		for _, down := range []bool{true, false} {
			a.HandleLocalPad(padButton(code, down), now.Add(4*sessionSetupHold))
		}
	}
	if closed.Load() != 0 || len(feed.snapshot()) != before {
		t.Fatal("the guide delivered test presses to the guest")
	}
	a.HandleCommand(CmdBack, now.Add(5*sessionSetupHold))
	if !a.Snapshot().Session.ControlsOpen || a.Snapshot().PadGuide.Pad.Open {
		t.Fatal("lost the original room")
	}
}

func TestWritePlayingPadGuide(t *testing.T) {
	dir := os.Getenv("FES_PAD_GUIDE")
	if dir == "" {
		t.Skip("set FES_PAD_GUIDE to render a controller")
	}
	write := func(name string, app *App) {
		snap := app.Snapshot()
		dev, err := gfx.NewSoftware(snap.Screen.Width, snap.Screen.Height)
		if err != nil {
			t.Fatal(err)
		}
		drawFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{})
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, dev.Framebuffer()); err != nil {
			t.Fatal(err)
		}
	}

	a := guideApp(t)
	a.NotePadButton(7, remoteinput.ButtonX, true)
	a.NotePadButton(7, remoteinput.ButtonDPadRight, true)
	write("arcade", a)
	a.session.GameID = "snes-super-mario-world"
	a.session.System = "SNES"
	a.resolvedSessionTitle = "Super Mario World"
	a.resolvedSessionGameID = a.session.GameID
	a.session.CorePackage.CoreID = "mister.snes"
	a.session.CorePackage.PadActions = map[string]string{"a": "B", "b": "A", "x": "Y", "y": "X", "r": "R", "l": "L", "select": "Select", "start": "Start"}
	a.SetPadInfo(9, PadInfo{Name: "DualSense Wireless Controller", GUID: "050000004c050000e60c000000810000", Family: gfx.PromptPlayStation, Player: 2})
	a.NotePadButton(9, remoteinput.ButtonA, true)
	a.AttachInput(InputGamepad, 9)
	write("console", a)
}
