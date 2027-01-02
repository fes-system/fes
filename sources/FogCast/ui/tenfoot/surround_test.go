package tenfoot

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func surroundPixels(t *testing.T, picture image.Rectangle) *image.RGBA {
	t.Helper()
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: picture}}
	snap.Session.Title, snap.Session.System, snap.Session.PlayMenu = "Mazogs", "ZX81", true
	labels := map[string]gpuTexture{}
	drawSurround(dev, snap, labels)
	destroyTextures(dev, labels)
	return dev.Framebuffer()
}

func rgba(img *image.RGBA, x, y int) [4]uint8 {
	i := img.PixOffset(x, y)
	return [4]uint8{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
}

// The plane blends premultiplied pixels: alpha 0 leaves the machine pixel
// exactly, so the picture must be fully clear and the cabinet opaque.
func TestSurroundCutsTheMachinePictureOutOfAnOpaqueCabinet(t *testing.T) {
	picture := image.Rect(312, 90, 968, 630)
	img := surroundPixels(t, picture)
	for _, p := range []image.Point{{320 + surroundShade, 98 + surroundShade}, {640, 360}, {967 - surroundShade, 629 - surroundShade}} {
		if got := rgba(img, p.X, p.Y); got != [4]uint8{} {
			t.Fatalf("picture pixel %v = %v", p, got)
		}
	}
	// The tube edge darkens the machine picture: premultiplied black.
	if got := rgba(img, 640, picture.Min.Y); got[0] != 0 || got[1] != 0 || got[2] != 0 || got[3] != 112 {
		t.Fatalf("edge shade = %v", got)
	}
	if got := rgba(img, 640, picture.Min.Y+surroundShade); got != [4]uint8{} {
		t.Fatalf("shade reached past its band: %v", got)
	}
	if got := rgba(img, picture.Min.X-surroundBezel/2, 360); got != [4]uint8{8, 8, 10, 255} {
		t.Fatalf("bezel = %v", got)
	}
	for _, p := range []image.Point{{4, 4}, {1275, 715}, {picture.Min.X - surroundBezel, picture.Min.Y - surroundBezel}} {
		if got := rgba(img, p.X, p.Y); got[3] != 255 {
			t.Fatalf("cabinet pixel %v = %v", p, got)
		}
	}
}

// Before the runtime reports where the picture is, or when it fills the
// frame, the surround is fully transparent and the machine shows unchanged.
func TestSurroundWithoutAPictureLeavesTheMachineUncovered(t *testing.T) {
	for _, picture := range []image.Rectangle{{}, image.Rect(0, 0, menudisplay.Width, menudisplay.Height)} {
		img := surroundPixels(t, picture)
		for i := 0; i < len(img.Pix); i += 4 {
			if img.Pix[i]|img.Pix[i+1]|img.Pix[i+2]|img.Pix[i+3] != 0 {
				t.Fatalf("picture %v left a covered pixel at byte %d", picture, i)
			}
		}
	}
}

type revisionPainter struct {
	*gfx.Software
	revisions []uint64
}

func (p *revisionPainter) PresentRevision(revision uint64) {
	p.revisions = append(p.revisions, revision)
}

// A static surround is one complete scene, so FrameCache reuses it instead of
// rasterising the cabinet on every 30 Hz tick.
func TestUnchangedSurroundIsReusedByTheFrameCache(t *testing.T) {
	software, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	painter := &revisionPainter{Software: software}
	cache := gfx.NewFrameCache(painter)
	snap := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: image.Rect(312, 90, 968, 630)}}
	snap.Session.Title, snap.Session.System, snap.Session.PlayMenu = "Mazogs", "ZX81", true
	labels := map[string]gpuTexture{}
	for range 4 {
		drawSurround(cache, snap, labels)
	}
	r := painter.revisions
	if len(r) != 4 || r[3] != r[2] || r[2] != r[1] {
		t.Fatalf("unchanged surround was rasterised again: revisions %v", r)
	}
}

// A failed Stop keeps its parked retry page instead of the cabinet.
func TestSurroundGivesWayToStopAndItsRetry(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	t.Cleanup(app.Stop)
	display, err := gfx.NewMenuDisplayWithPresenter(&countingSessionMenu{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(display.Close)
	app.SetMenuDisplay(display)
	app.mu.Lock()
	defer app.mu.Unlock()
	app.gpuParked, app.sessionDisplay = true, protocol.SessionDisplayShown
	if !app.surroundShownLocked() {
		t.Fatal("shown plane drew no surround")
	}
	app.stopPhase = "stopping"
	if app.surroundShownLocked() {
		t.Fatal("surround hid the stopping page")
	}
	app.stopPhase, app.retryStopLock = "error", true
	if app.surroundShownLocked() {
		t.Fatal("surround hid the failed Stop's retry page")
	}
}

func TestSurroundSettingTogglesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := newTestApp(nil, 1280, 720)
	t.Cleanup(app.Stop)
	app.SetPrefsPath(path)
	app.SetSurround(true)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "surround", now)
	if row := settingsRowByID(t, app, "surround"); row.Value != "On" {
		t.Fatalf("row = %#v", row)
	}
	app.HandleCommand(CmdSelect, now)
	if row := settingsRowByID(t, app, "surround"); row.Value != "Off" {
		t.Fatalf("toggled row = %#v", row)
	}
	got, err := loadTenfootPrefs(path)
	if err != nil || got.Surround == nil || *got.Surround {
		t.Fatalf("prefs = %#v err=%v", got, err)
	}
}

// A machine with nothing to change has the same menu, over its surround.
func TestKitPlayMenuOverTheSurround(t *testing.T) {
	session := computerTapeDisplaySession()
	session.CorePackage.ActiveInterfaces = session.CorePackage.ActiveInterfaces[1:]
	session.CorePackage.MediaUnits = nil
	_, app, _ := newSurroundKit(t, session)
	waitFor(t, app, "surround", func(s Snapshot) bool { return s.Surround.Active })
	app.HandleCommand(CmdHome, time.Now())
	snap := waitFor(t, app, "play menu", func(s Snapshot) bool { return s.PlayMenu.Open })
	if got := playMenuRowIDs(snap); got != "resume stop" {
		t.Fatalf("rows = %q", got)
	}
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "surround after the menu", func(s Snapshot) bool { return !s.Session.ControlsOpen && s.Surround.Active })
}

// Only a running session's kit plane with confirmed launcher focus is an
// overlay; host windows, a shown or closed plane and an uncertain one are not.
func TestRoomOverlayNeedsTheFocusedKitPlaneOfARunningMachine(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	t.Cleanup(app.Stop)
	display, err := gfx.NewMenuDisplayWithPresenter(&countingSessionMenu{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(display.Close)
	app.mu.Lock()
	defer app.mu.Unlock()
	set := func() {
		app.menuDisplay, app.session.State = display, "active"
		app.sessionDisplay, app.sessionDisplayUncertain = protocol.SessionDisplayFocused, false
	}
	set()
	if !app.roomOverlayLocked() {
		t.Fatal("focused kit plane over a running machine is not an overlay")
	}
	for name, change := range map[string]func(){
		"host window":   func() { app.menuDisplay = nil },
		"no session":    func() { app.session.State = "idle" },
		"surround":      func() { app.sessionDisplay = protocol.SessionDisplayShown },
		"closed plane":  func() { app.sessionDisplay = protocol.SessionDisplayClosed },
		"unknown plane": func() { app.sessionDisplayUncertain = true },
	} {
		set()
		change()
		if app.roomOverlayLocked() {
			t.Fatalf("%s drew the room translucently", name)
		}
	}
}

// A kit HIL found the room's "HDMI controls unavailable" notice left behind
// after Stop: Stop drains the shown surround, so its frames fail. Stop never
// raises the notice, and the end of the session clears it.
func TestKitSurroundStopLeavesNoStaleDisplayNotice(t *testing.T) {
	kit, app, display := newSurroundKit(t, computerTapeDisplaySession())
	waitFor(t, app, "surround", func(s Snapshot) bool { return s.Surround.Active })
	prior := computerTapeDisplaySession()
	kit.presenter.set(menudisplay.Status{Session: true, PackageID: prior.CorePackage.PackageID, CoreGeneration: prior.CorePackage.Generation})
	display.Present()
	waitSessionMenuFrame(t, display)
	if display.LastError() == nil {
		t.Fatal("closed plane accepted a surround frame")
	}
	app.mu.Lock()
	app.stopPhase = "stopping"
	app.mu.Unlock()
	app.Tick(time.Now())
	app.mu.Lock()
	stopping := app.roomSessionNotice
	app.stopPhase = ""
	app.mu.Unlock()
	if stopping == sessionDisplayUnavailableNotice {
		t.Fatal("Stop draining the surround raised the display notice")
	}
	app.Tick(time.Now())
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.roomSessionNotice != sessionDisplayUnavailableNotice {
		t.Fatalf("a failing shown plane gave notice %q", app.roomSessionNotice)
	}
	app.applySessionLocked(hostclient.SessionResult{State: "idle"})
	if app.roomSessionNotice != "" {
		t.Fatalf("notice %q outlived the session", app.roomSessionNotice)
	}
}

// A kit HIL looked for the surround setting during play, but Settings stays
// closed while a machine runs. The setting changes between sessions, and the
// next session keeps machine pixels only with input on the machine.
func TestKitSurroundTurnsOffInSettingsBetweenSessions(t *testing.T) {
	kit, app, _ := newSurroundKit(t, computerTapeDisplaySession())
	waitFor(t, app, "surround", func(s Snapshot) bool { return s.Surround.Active })
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	if app.Snapshot().Settings.Open {
		t.Fatal("settings opened over a running machine")
	}
	waitFor(t, app, "play menu", func(s Snapshot) bool { return s.PlayMenu.Open })
	app.HandleCommand(CmdBack, now)
	waitFor(t, app, "play", func(s Snapshot) bool { return s.Surround.Active })
	app.mu.Lock()
	app.applySessionLocked(hostclient.SessionResult{State: "idle"})
	app.mu.Unlock()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "surround", now)
	app.HandleCommand(CmdSelect, now)
	if row := settingsRowByID(t, app, "surround"); row.Value != "Off" {
		t.Fatalf("toggled row = %#v", row)
	}
	app.HandleCommand(CmdBack, now)
	next := computerTapeDisplaySession()
	next.ID += "-next"
	app.mu.Lock()
	app.applySessionLocked(next)
	app.mu.Unlock()
	for i := 0; i < 5; i++ {
		app.Tick(time.Now())
	}
	if got := kit.requests(); len(got) != 3 {
		t.Fatalf("the next session asked for the display: %+v", got)
	}
	if snap := app.Snapshot(); snap.Surround.Active || !snap.GPUParked || !app.ForwardsPlayHID() || !app.coreOwnsPadInput() {
		t.Fatalf("next session: surround=%v parked=%v", snap.Surround.Active, snap.GPUParked)
	}
}

func TestPausedGameNamesTheButtonOnThePadInUse(t *testing.T) {
	for _, test := range []struct {
		button string
		family gfx.PromptFamily
		want   string
	}{
		{"l", gfx.PromptPlayStation, "Paused, press L1 to continue"},
		{"l", gfx.PromptXbox, "Paused, press LB to continue"},
		{"x", gfx.PromptPlayStation, "Paused, press Square to continue"},
	} {
		snap := Snapshot{Affinity: InputGamepad, Prompts: NewPadPrompts(test.family, nil)}
		snap.Surround.Paused = test.button
		if got := gfx.PromptWords(snap.pauseHint()); got != test.want {
			t.Errorf("%s: %q, want %q", test.button, got, test.want)
		}
	}
}

// The message covers the middle of the picture and nothing else, also when
// the picture fills the frame.
func TestPausedGameShowsItsMessageOverThePicture(t *testing.T) {
	for _, picture := range []image.Rectangle{image.Rect(370, 0, 910, 720), image.Rect(0, 0, menudisplay.Width, menudisplay.Height), {}} {
		dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
		if err != nil {
			t.Fatal(err)
		}
		snap := Snapshot{Affinity: InputGamepad, Prompts: NewPadPrompts(gfx.PromptPlayStation, nil)}
		snap.Surround = SurroundSnapshot{Active: true, Picture: picture, Paused: "l"}
		labels := map[string]gpuTexture{}
		drawSurround(dev, snap, labels)
		img := dev.Framebuffer()
		if got := rgba(img, 640, 330); got[3] != 255 {
			t.Errorf("picture %v: no message, pixel %v", picture, got)
		}
		for _, y := range []int{200, 500} {
			if got := rgba(img, 640, y); got != [4]uint8{} {
				t.Errorf("picture %v: pixel at %d is covered: %v", picture, y, got)
			}
		}
		if folder := os.Getenv("FES_PAUSE_SHOT"); folder != "" && !picture.Empty() {
			file, err := os.Create(filepath.Join(folder, "pause.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(file, img); err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
		}
		destroyTextures(dev, labels)
	}
}

// The notice covers a strip at the bottom of the machine picture and leaves
// the rest of the picture showing the machine.
func TestSurroundNoticeKeepsThePictureClear(t *testing.T) {
	picture := image.Rect(160, 0, 1120, 720)
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]gpuTexture{}
	drawSurround(dev, Snapshot{Surround: SurroundSnapshot{Active: true, Machine: "amiga", Picture: picture, Notice: "Disk 2 of 2 is in."}}, labels)
	defer destroyTextures(dev, labels)
	img := dev.Framebuffer()
	if p := rgba(img, 640, 648); p[3] != 255 {
		t.Fatalf("no notice: %v", p)
	}
	for _, at := range []image.Point{{640, 360}, {640, 600}, {200, 670}, {640, 710}} {
		if p := rgba(img, at.X, at.Y); p[3] != 0 {
			t.Fatalf("the notice covers the machine at %v: %v", at, p)
		}
	}
	if out := os.Getenv("NOTICE_PNG"); out != "" {
		f, _ := os.Create(out)
		_ = png.Encode(f, img)
		f.Close()
	}
}

// The case names Select as the pad in hand marks it. A DualSense prints no
// word on that button, so its own mark stands there and never "CREATE".
// The surround names the button that opens the menu on the pad in hand: Guide,
// or a held Select on a pad without one.
func TestSurroundNamesTheMenuButton(t *testing.T) {
	for _, tc := range []struct {
		family gfx.PromptFamily
		none   bool
		want   string
	}{
		{gfx.PromptPlayStation, false, "PS"},
		{gfx.PromptDualShock4, false, "PS"},
		{gfx.PromptGeneric, false, "GUIDE"},
		{gfx.PromptGeneric, true, "SELECT"},
		{gfx.PromptDualShock4, true, "SHARE"},
	} {
		app := newTestApp(nil, 1280, 720)
		display, err := gfx.NewMenuDisplayWithPresenter(&countingSessionMenu{})
		if err != nil {
			t.Fatal(err)
		}
		app.SetMenuDisplay(display)
		app.SetPadInfo(7, PadInfo{Family: tc.family, Player: 1, NoGuide: tc.none})
		app.mu.Lock()
		app.session.State, app.session.CorePackage = "active", nil
		got := app.surroundPadLocked("amiga")
		app.mu.Unlock()
		app.Stop()
		display.Close()
		if gfx.PromptWords(got.Menu) != tc.want || got.Hold != tc.none {
			t.Errorf("family %d without guide %v shows %q hold %v, want %q", tc.family, tc.none, gfx.PromptWords(got.Menu), got.Hold, tc.want)
		}
	}
}

// A machine with no case art of its own still says how to open the menu, also
// beside a 4:3 picture.
func TestPlainSurroundNamesTheMenuButton(t *testing.T) {
	draw := func(picture image.Rectangle, menu, open bool) *image.RGBA {
		t.Helper()
		dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
		if err != nil {
			t.Fatal(err)
		}
		snap := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: picture, Pad: SurroundPad{Menu: "PS"}}}
		snap.Session.PlayMenu, snap.Session.ControlsOpen = menu, open
		labels := map[string]gpuTexture{}
		drawSurround(dev, snap, labels)
		destroyTextures(dev, labels)
		return dev.Framebuffer()
	}
	for _, tc := range []struct {
		picture image.Rectangle
		want    bool
	}{
		{image.Rect(160, 0, 1120, 720), true},
		{image.Rect(312, 90, 968, 630), true},
		{image.Rect(139, 0, 1141, 720), false},
	} {
		plain := draw(tc.picture, false, false)
		shown := draw(tc.picture, true, false)
		if got := string(shown.Pix) != string(plain.Pix); got != tc.want {
			t.Errorf("picture %v: hint %v, want %v", tc.picture, got, tc.want)
		}
		if string(draw(tc.picture, true, true).Pix) != string(plain.Pix) {
			t.Errorf("picture %v: hint stays under the open menu", tc.picture)
		}
		for y := 0; y < 720; y += 4 {
			if x := tc.picture.Min.X - surroundBezel; rgba(shown, x, y) != rgba(plain, x, y) || rgba(shown, tc.picture.Min.X, y) != rgba(plain, tc.picture.Min.X, y) {
				t.Fatalf("picture %v: hint reaches the bezel at y %d", tc.picture, y)
			}
		}
	}
}
