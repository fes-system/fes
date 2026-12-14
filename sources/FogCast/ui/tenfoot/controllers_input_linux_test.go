package tenfoot

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

func TestProfileEditReachesAnAttachedPadOnceItsButtonsAreUp(t *testing.T) {
	app := controllersApp(t)
	in := &nativeInput{fd: 7, kind: InputGamepad, player: 0, info: PadInfo{GUID: testPadGUID}}
	ins := &nativeInputs{devices: []*nativeInput{in}, padProfile: app.padProfile}
	press := remoteinput.Event{Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: remoteinput.ButtonA}

	// Swap A / B from the page while the pad still holds the button that
	// chose it.
	now := time.Now()
	for _, cmd := range []Command{CmdDown, CmdDown, CmdDown, CmdLeft, CmdLeft} {
		app.HandleCommand(cmd, now)
	}
	in.setButton(uint16(ButtonSouth), CmdSelect, true)
	app.HandleCommand(CmdSelect, now)
	ins.syncProfiles(app)
	if in.remap != nil {
		t.Fatal("the profile changed under a held button")
	}
	in.setButton(uint16(ButtonSouth), CmdSelect, false)
	ins.syncProfiles(app)
	if in.remap == nil || in.remap.Apply(press).Code != remoteinput.ButtonB {
		t.Fatal("the saved profile did not reach the pad")
	}

	// Reset takes it off again.
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	ins.syncProfiles(app)
	if in.remap != nil {
		t.Fatal("reset left the pad remapped")
	}
}

// A profile may send one control from several buttons, including the d-pad.
// The control stays held until the last of them comes up.
func TestButtonsSharingAControlHoldItUntilTheLastIsUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	prefs := tenfootPrefs{Controllers: map[string]inputmap.Profile{
		testPadGUID: {Bindings: map[string]string{"x": "a", "dpad-up": "a"}},
	}}
	if err := saveTenfootPrefs(path, prefs); err != nil {
		t.Fatal(err)
	}
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	app.SetPrefsPath(path)
	remap, err := savedRemap(app, testPadGUID)
	if err != nil || remap == nil {
		t.Fatalf("profile sharing a control was refused: %v", err)
	}
	in := &nativeInput{fd: 7, player: 0, info: PadInfo{GUID: testPadGUID}, remap: remap}
	now := time.Now()
	want := func(step string, events ...remoteinput.Action) {
		t.Helper()
		if len(feed.events) != len(events) {
			t.Fatalf("%s: events = %+v, want %d", step, feed.events, len(events))
		}
		for i, action := range events {
			if e := feed.events[i]; e.Code != remoteinput.ButtonA || e.Action != action {
				t.Fatalf("%s: event %d = %+v", step, i, e)
			}
		}
		_, held := app.playPadHeld[padKey{0, remoteinput.ButtonA}]
		if want := len(events)%2 == 1; held != want {
			t.Fatalf("%s: A held = %v, want %v", step, held, want)
		}
	}
	in.button(app, ButtonWest, 1, now) // X sends A.
	want("X down", remoteinput.ActionPress)
	in.button(app, ButtonSouth, 1, now)
	in.localHat(app, 17, -1, now) // Up sends A.
	want("A and up down", remoteinput.ActionPress)
	in.button(app, ButtonWest, 0, now)
	in.button(app, ButtonSouth, 0, now)
	want("X and A up, up still held", remoteinput.ActionPress)
	in.localHat(app, 17, 0, now)
	want("all up", remoteinput.ActionPress, remoteinput.ActionRelease)

	// A port release lets everything go, so nothing is left counted.
	in.button(app, ButtonWest, 1, now)
	in.button(app, ButtonSouth, 1, now)
	app.mu.Lock()
	releasePortLocked(app, in)
	app.mu.Unlock()
	if len(in.padSent) != 0 || len(in.padHeld) != 0 {
		t.Fatalf("port release left holds: sent=%v held=%v", in.padSent, in.padHeld)
	}
}

// A release comes up as what the button pressed, even if the pad's profile
// changed while it was held.
func TestPadReleaseFollowsWhatTheButtonPressed(t *testing.T) {
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	swap, err := inputmap.NewRemapper(inputmap.Profile{Preset: "swap-ab"})
	if err != nil {
		t.Fatal(err)
	}
	in := &nativeInput{fd: 7, player: 0, remap: swap}
	now := time.Now()
	in.button(app, ButtonSouth, 1, now)
	in.remap = nil
	in.button(app, ButtonSouth, 0, now)
	if len(feed.events) != 2 || feed.events[0].Code != remoteinput.ButtonB || feed.events[1].Code != remoteinput.ButtonB ||
		feed.events[1].Action != remoteinput.ActionRelease {
		t.Fatalf("events = %+v, want B down then B up", feed.events)
	}
}

// While the page maps a pad, its raw controls go to the mapping, not to
// menus. Reading starts once the press that chose Map step by step is up,
// and a key still down when mapping ends comes up unseen.
func TestLearningPadIsReadRaw(t *testing.T) {
	app := controllersApp(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	pad := superFamicomPad(map[uint16]controller.Range{0: {Min: 0, Max: 255}, 1: {Min: 0, Max: 255}})
	in := &nativeInput{fd: fd, kind: InputGamepad, player: 0, device: pad, mapper: controller.NewMapper(pad),
		info: PadInfo{GUID: testPadGUID}}
	ins := &nativeInputs{devices: []*nativeInput{in}, padProfile: app.padProfile}
	app.SetPadInfo(fd, PadInfo{Name: "USB Gamepad", GUID: testPadGUID, Player: 2})
	now := time.Now()
	app.mu.Lock()
	app.showControllerPadLocked(fd)
	app.startLearnLocked(now)
	app.mu.Unlock()
	poll := func(events ...[]byte) {
		t.Helper()
		for _, e := range events {
			writer.Write(e)
		}
		if _, err := ins.poll(app, now); err != nil {
			t.Fatal(err)
		}
	}
	in.setButton(uint16(ButtonSouth), CmdSelect, true)
	poll()
	if in.learner != nil {
		t.Fatal("read raw while the pad still held a menu button")
	}
	in.setButton(uint16(ButtonSouth), CmdSelect, false)
	poll()
	if in.learner == nil {
		t.Fatal("not read raw once the pad was idle")
	}
	// Up on the d-pad axis, then the DB's B key (290 is b2).
	poll(nativeTestEvent(3, 1, 0), nativeTestEvent(3, 1, 128), nativeTestEvent(1, 290, 1))
	learn := app.Snapshot().Controllers.Learn
	if learn.Rows[0].Source != "Axis 2 −" || learn.Rows[1].Source != "Button 3" || learn.Step != 2 {
		t.Fatalf("learn: %+v", learn)
	}
	if len(in.controls) != 0 || len(in.padHeld) != 0 {
		t.Fatalf("raw input reached menus: %v %v", in.controls, in.padHeld)
	}
	app.HandleCommand(CmdBack, now)
	poll()
	if in.learner != nil {
		t.Fatal("still read raw after mapping ended")
	}
	if _, ok := in.mapper.Map(1, 290, 0); ok {
		t.Fatal("the key held through the end of mapping came up")
	}
}

// Mapping can start while this poll is draining the pad's events. The raw
// learner must take over as soon as the button that started mapping is up.
func TestLearnerRouteRefreshesDuringPoll(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}

	app := newTestApp(nil, 1280, 720, 100)
	app.SetPadInfo(fd, PadInfo{Name: "USB Gamepad", GUID: testPadGUID, Player: 1})
	app.mu.Lock()
	app.settingsOpen = true
	app.controllers = controllersState{open: true, pad: fd, focus: controllersFocusLearn}
	app.mu.Unlock()
	if got := app.Snapshot().Controllers.Focus; got != controllersFocusLearn {
		t.Fatalf("controller focus = %d, want mapping button %d", got, controllersFocusLearn)
	}

	device := controller.Device{Keys: make([]byte, 96)}
	for _, code := range []uint16{304, 305} {
		device.Keys[code/8] |= 1 << uint(code%8)
	}
	in := &nativeInput{fd: fd, kind: InputGamepad, player: 0, device: device,
		mapper: controller.NewMapper(device), info: PadInfo{GUID: testPadGUID}}
	ins := &nativeInputs{devices: []*nativeInput{in}, kindOf: func(int) InputKind { return InputGamepad }}
	now := time.Now()
	for _, event := range [][]byte{
		nativeTestEvent(1, 304, 1), // A selects Map step by step.
		nativeTestEvent(1, 304, 0), // Its release lets the learner take over.
		nativeTestEvent(1, 305, 1), // B is a raw mapping source, not menu Back.
	} {
		if _, err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ins.poll(app, now); err != nil {
		t.Fatal(err)
	}

	controllers := app.Snapshot().Controllers
	learn := controllers.Learn
	if !learn.Open || learn.Step != 1 {
		t.Fatalf("queued B escaped the learner route: open=%v step=%d", learn.Open, learn.Step)
	}
}

// A saved step-by-step mapping replaces the pad's own once it is idle.
func TestSavedMappingReachesAnAttachedPad(t *testing.T) {
	app := controllersApp(t)
	pad := superFamicomPad(map[uint16]controller.Range{0: {Min: 0, Max: 255}, 1: {Min: 0, Max: 255}})
	in := &nativeInput{fd: 7, kind: InputGamepad, player: 0, device: pad, mapper: controller.NewMapper(pad),
		info: PadInfo{GUID: testPadGUID}}
	ins := &nativeInputs{devices: []*nativeInput{in}, padProfile: app.padProfile}
	app.mu.Lock()
	ok := app.savePadProfileLocked(testPadGUID, inputmap.Profile{Mapping: "dpup:b0,dpdown:b1,dpleft:b2,dpright:b3,a:b9,b:b8"})
	app.mu.Unlock()
	if !ok {
		t.Fatal("not saved")
	}
	ins.syncProfiles(app)
	if !in.mapper.Learned() || in.remap != nil {
		t.Fatalf("mapper learned %v remap %v", in.mapper.Learned(), in.remap)
	}
	if e, ok := in.mapper.Map(1, 297, 1); !ok || e.Code != remoteinput.ButtonA {
		t.Fatalf("b9: %+v %v", e, ok)
	}
	app.mu.Lock()
	app.savePadProfileLocked(testPadGUID, inputmap.Profile{})
	app.mu.Unlock()
	ins.syncProfiles(app)
	if in.mapper.Learned() {
		t.Fatal("reset left the mapping")
	}
}

// A mapping can put a button on an axis or a lone hat direction. Those
// reach the machine as buttons, pressed and released, like any key.
func TestPadButtonsOnAxesReachACore(t *testing.T) {
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	pad := superFamicomPad(map[uint16]controller.Range{0: {Min: 0, Max: 255}, 1: {Min: 0, Max: 255},
		2: {Min: 0, Max: 255}, 16: {Min: -1, Max: 1}, 17: {Min: -1, Max: 1}})
	pad.Abs = []byte{0x07, 0, 0x03, 0, 0, 0, 0, 0}
	mapper, err := controller.NewLearnedMapper(pad, "dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:b3,a:b1,b:b2,rightshoulder:a2")
	if err != nil {
		t.Fatal(err)
	}
	in := &nativeInput{fd: fd, kind: InputGamepad, player: 0, device: pad, mapper: mapper}
	ins := &nativeInputs{devices: []*nativeInput{in}}
	for _, e := range [][]byte{nativeTestEvent(3, 2, 255), nativeTestEvent(3, 2, 0),
		nativeTestEvent(3, 16, -1), nativeTestEvent(3, 16, 0)} {
		writer.Write(e)
	}
	if _, err := ins.poll(app, time.Now()); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		code   remoteinput.Code
		action remoteinput.Action
	}{
		{remoteinput.ButtonR, remoteinput.ActionPress}, {remoteinput.ButtonR, remoteinput.ActionRelease},
		{remoteinput.ButtonDPadLeft, remoteinput.ActionPress}, {remoteinput.ButtonDPadLeft, remoteinput.ActionRelease},
	}
	if len(feed.events) != len(want) {
		t.Fatalf("events = %+v", feed.events)
	}
	for i, w := range want {
		if e := feed.events[i]; e.Code != w.code || e.Action != w.action {
			t.Fatalf("event %d = %+v, want %v %v", i, e, w.code, w.action)
		}
	}
}

// A stick that has moved the menus and come back home holds nothing, so
// mapping can start on that pad.
func TestLearningStartsAfterTheStickComesHome(t *testing.T) {
	app := controllersApp(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	pad := superFamicomPad(map[uint16]controller.Range{0: {Min: 0, Max: 255}, 1: {Min: 0, Max: 255}})
	in := &nativeInput{fd: fd, kind: InputGamepad, player: 0, device: pad, mapper: controller.NewMapper(pad),
		info: PadInfo{GUID: testPadGUID}}
	ins := &nativeInputs{devices: []*nativeInput{in}, padProfile: app.padProfile}
	app.SetPadInfo(fd, PadInfo{Name: "USB Gamepad", GUID: testPadGUID, Player: 2})
	now := time.Now()
	writer.Write(nativeTestEvent(3, 0, 0))
	writer.Write(nativeTestEvent(3, 0, 128))
	if _, err := ins.poll(app, now); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.showControllerPadLocked(fd)
	app.startLearnLocked(now)
	app.mu.Unlock()
	if _, err := ins.poll(app, now); err != nil {
		t.Fatal(err)
	}
	if in.learner == nil {
		t.Fatalf("not read raw after the stick came home: axes %v", in.axes)
	}
}

func TestNativePadSelectStartOpensSettingsWhenNoGuide(t *testing.T) {
	app := newTestApp(nil, 1280, 720, 100)
	pad := superFamicomPad(nil)
	in := &nativeInput{
		fd:            7,
		kind:          InputGamepad,
		player:        0,
		device:        pad,
		mapper:        controller.NewMapper(pad),
		settingsCombo: true,
		info:          PadInfo{Name: "USB gamepad", GUID: "0300cb231f08000001e4000010010000", NoGuide: true, Player: 1},
	}
	if !in.info.NoGuide {
		t.Fatal("test fixture expected NoGuide=true")
	}
	ins := &nativeInputs{devices: []*nativeInput{in}, padProfile: app.padProfile}
	ins.publishPads(app)
	now := time.Now()

	// Start then Select opens Settings cleanly without quitting.
	in.button(app, ButtonStart, 1, now)
	if ins.applyButtons(app, now) {
		t.Fatal("lone Start must not quit when Select+Start Settings chord is enabled")
	}
	in.button(app, ButtonBack, 1, now)
	if ins.applyButtons(app, now) {
		t.Fatal("Select+Start quit instead of opening Settings")
	}
	if !app.SettingsOpen() {
		t.Fatal("Start -> Select did not open Settings")
	}
	in.button(app, ButtonStart, 0, now)
	in.button(app, ButtonBack, 0, now)
	if ins.applyButtons(app, now) {
		t.Fatal("releasing chord quit")
	}

	// Select then Start closes Settings without cycling layout.
	layoutBefore := app.Snapshot().Grid.Mode
	in.button(app, ButtonBack, 1, now)
	_ = ins.applyButtons(app, now)
	if got := app.Snapshot().Grid.Mode; got != layoutBefore {
		t.Fatalf("pressing Select with Settings chord enabled cycled layout eagerly: got %v, want %v", got, layoutBefore)
	}
	in.button(app, ButtonStart, 1, now)
	if ins.applyButtons(app, now) {
		t.Fatal("Select -> Start quit instead of closing Settings")
	}
	if app.SettingsOpen() {
		t.Fatal("Select -> Start did not close Settings")
	}
	if got := app.Snapshot().Grid.Mode; got != layoutBefore {
		t.Fatalf("Select -> Start chord changed layout from %v to %v", layoutBefore, got)
	}
	in.button(app, ButtonBack, 0, now)
	in.button(app, ButtonStart, 0, now)
	_ = ins.applyButtons(app, now)
	if in.menuChordFired || in.menuSelectDown || in.menuSelectPending || in.menuStartDown || in.menuStartPending {
		t.Fatalf("stale chord state remained after release: %+v", in)
	}
	if got := app.Snapshot().Grid.Mode; got != layoutBefore {
		t.Fatalf("unwinding Select -> Start changed layout from %v to %v", layoutBefore, got)
	}

	// A solo Select tap waits until release, then cycles layout normally.
	in.button(app, ButtonBack, 1, now)
	_ = ins.applyButtons(app, now)
	if got := app.Snapshot().Grid.Mode; got != layoutBefore {
		t.Fatalf("solo Select cycled layout before release: got %v, want %v", got, layoutBefore)
	}
	in.button(app, ButtonBack, 0, now)
	_ = ins.applyButtons(app, now)
	if got := app.Snapshot().Grid.Mode; got == layoutBefore {
		t.Fatalf("solo Select release did not cycle layout from %v", layoutBefore)
	}

	// A solo Start tap waits until release, then produces CmdQuit on desktop.
	in.button(app, ButtonStart, 1, now)
	if ins.applyButtons(app, now) {
		t.Fatal("solo Start quit before release")
	}
	in.button(app, ButtonStart, 0, now)
	if !ins.applyButtons(app, now) {
		t.Fatal("solo Start release did not quit on desktop")
	}
}

func TestPortlessPadSettingsChordBlockedDuringActiveSession(t *testing.T) {
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	in := &nativeInput{fd: 9, kind: InputGamepad, player: noLocalPlayer, settingsCombo: true}
	ins := &nativeInputs{devices: []*nativeInput{in}}
	now := time.Now()

	in.button(app, ButtonBack, 1, now)
	in.button(app, ButtonStart, 1, now)
	_ = ins.applyButtons(app, now)
	if app.SettingsOpen() || len(in.controls) != 0 || len(feed.events) != 0 {
		t.Fatalf("portless Settings chord acted during gameplay: settings=%v controls=%v feed=%+v",
			app.SettingsOpen(), in.controls, feed.events)
	}
	in.button(app, ButtonBack, 0, now)
	in.button(app, ButtonStart, 0, now)
	_ = ins.applyButtons(app, now)

	app.mu.Lock()
	app.session.State = "idle"
	app.mu.Unlock()
	in.button(app, ButtonBack, 1, now)
	in.button(app, ButtonStart, 1, now)
	_ = ins.applyButtons(app, now)
	if !app.SettingsOpen() {
		t.Fatal("portless Settings chord did not open Settings in idle menu")
	}
}
