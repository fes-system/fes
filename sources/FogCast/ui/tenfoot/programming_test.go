package tenfoot

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func programmingSession(machine string) hostclient.SessionResult {
	s := machineDisplaySession()
	p := s.CorePackage
	p.CoreID = "fes." + machine
	p.MediaUnits = nil
	p.ActiveInterfaces = append(p.ActiveInterfaces[1:],
		hostclient.SessionCoreInterface{ID: "fes.capture.de25-native", Major: 1},
		hostclient.SessionCoreInterface{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3})
	return s
}

func programmingTestApp(a *App) {
	a.SetNativeSessionDisplay(true, nil)
	a.SetGuestKeyTap(func(context.Context, string, uint64, uint8, uint8) error { return nil })
	a.SetProgrammingKeyboard(func(id, pkg string, gen uint64) image.Rectangle {
		if id == "fes.c64" {
			return image.Rect(256, 0, 1024, 544)
		}
		if id == "fes.zx81" {
			return image.Rect(280, 0, 1000, 540)
		}
		return image.Rect(320, 0, 960, 480)
	}, func(string, uint64) (held, pressed, last [9]uint16) { return })
}

func TestProgrammingToggleReturnsInputAndPersistsByCore(t *testing.T) {
	for _, machine := range []string{"spectrum", "zx81", "c64"} {
		t.Run(machine, func(t *testing.T) {
			prior := programmingSession(machine)
			_, app, _ := newSurroundKit(t, prior)
			programmingTestApp(app)
			store := &queuedPreferenceStore{data: []byte(`{"surround":false,"kit_name":"Study"}`)}
			if err := app.SetPreferenceStore(store); err != nil {
				t.Fatal(err)
			}
			app.mu.Lock()
			app.syncSurroundLocked()
			app.mu.Unlock()
			waitFor(t, app, "no surround", func(s Snapshot) bool { return !s.Surround.Active && app.coreOwnsPadInput() })
			for i := 0; i < 2; i++ {
				app.HandleCommand(CmdHome, time.Now())
				choosePlayMenuRow(t, app, playMenuKeyboard)
				waitFor(t, app, "keyboard", func(s Snapshot) bool { return s.GuestKeyboard.ProgrammingAvailable })
				s := app.Snapshot()
				if s.GuestKeyboard.Machine != machine || s.GuestKeyboard.ProgrammingEnabled != (i == 1) || s.Programming.Machine != "" {
					t.Fatalf("focused keyboard %+v, dock %+v", s.GuestKeyboard, s.Programming)
				}
				app.HandleCommand(CommandFromKey("f"), time.Now())
				waitFor(t, app, "input returned", func(s Snapshot) bool {
					return s.GuestKeyboard.Machine == "" && !s.Session.ControlsOpen && s.Surround.Active == (i == 0)
				})
				s = app.Snapshot()
				if !app.coreOwnsPadInput() || !app.ForwardsPlayHID() || (s.Programming.Machine == machine) != (i == 0) {
					t.Fatalf("lost machine input or wrong dock after toggle %+v", s.Programming)
				}
				reloaded := catalogApp()
				if err := reloaded.SetPreferenceStore(store); err != nil {
					t.Fatal(err)
				}
				if reloaded.surround || reloaded.kitName != "Study" || len(reloaded.programming.enabled) != 1-i ||
					reloaded.programming.enabled[prior.CorePackage.CoreID] != (i == 0) {
					t.Fatalf("bad persisted preferences %s", store.data)
				}
			}
		})
	}
}

func TestSpectrumProgrammingShortcutFromF12(t *testing.T) {
	prior := programmingSession("spectrum")
	p := prior.CorePackage
	media := plus3SessionPackage(p.PackageID, "empty", "empty")
	p.MediaUnits = media.MediaUnits
	p.ActiveInterfaces = append(p.ActiveInterfaces, media.ActiveInterfaces...)
	_, app, _ := newSurroundKit(t, prior)
	programmingTestApp(app)
	app.NoteInput(InputKeyboard, 1)
	waitFor(t, app, "playing", func(s Snapshot) bool { return s.Surround.Active && s.Session.PlayMenu })
	for _, action := range []string{"F Programming", "F Full screen"} {
		for _, down := range []bool{true, false} {
			if !app.HandlePlayHIDScancode("f12", hidKeyboardF12, down, time.Now()) {
				t.Fatal("F12 forwarded")
			}
		}
		choosePlayMenuRow(t, app, playMenuMedia)
		waitFor(t, app, "drive picker", func(s Snapshot) bool { return machineMediaPanel(s) && !s.TapePicker.Busy })
		s := app.Snapshot()
		if !strings.Contains(s.TapePicker.Hint, "S stop game") {
			t.Fatalf("no Stop hint on drive picker: %q", s.TapePicker.Hint)
		}
		if got := s.TapePicker.KeyboardHint; got != "X Keyboard → "+action {
			t.Fatalf("drive shortcut %q", got)
		}
		s.Screen = Screen{Width: 690, Height: 390}
		panel, _ := tapePickerPanel(s)
		b := s.keyboardShortcutRect(panel)
		if b.X < panel.X+200 || !b.contains(panel.X+panel.W-25, panel.Y+25) {
			t.Fatalf("shortcut overlaps title or misses header: %+v", b)
		}
		app.HandleCommand(CommandFromKey("x"), time.Now())
		s = app.Snapshot()
		if !strings.Contains(s.GuestKeyboard.hints(s), action) {
			t.Fatalf("keyboard hints %q", s.GuestKeyboard.hints(s))
		}
		app.HandleCommand(CommandFromKey("tab"), time.Now())
		waitFor(t, app, "media via Tab", func(s Snapshot) bool { return machineMediaPanel(s) && s.GuestKeyboard.Machine == "" })
		app.HandleCommand(CommandFromKey("x"), time.Now())
		app.HandleCommand(CommandFromKey("f"), time.Now())
		waitFor(t, app, "playing again", func(s Snapshot) bool {
			return s.Surround.Active && !s.Session.ControlsOpen && (s.Programming.Machine != "") == (action == "F Programming")
		})
	}
}

func TestProgrammingPadFromMediaPicker(t *testing.T) {
	for _, machine := range []string{"zx81", "c64"} {
		t.Run(machine, func(t *testing.T) {
			prior := programmingSession(machine)
			media := computerTapeDisplaySession().CorePackage
			if machine == "c64" {
				media = machineDisplaySession().CorePackage
			}
			prior.CorePackage.MediaUnits = media.MediaUnits
			prior.CorePackage.ActiveInterfaces = append(prior.CorePackage.ActiveInterfaces, media.ActiveInterfaces[0])
			_, app, _ := newSurroundKit(t, prior)
			programmingTestApp(app)
			app.SetSurround(false)
			app.NoteInput(InputGamepad, 1)
			waitFor(t, app, "playing", func(s Snapshot) bool { return !s.Surround.Active && app.coreOwnsPadInput() })
			for _, enabled := range []bool{true, false} {
				app.HandleCommand(CmdHome, time.Now())
				choosePlayMenuRow(t, app, playMenuMedia)
				waitFor(t, app, "media picker", func(s Snapshot) bool {
					return s.TapePicker.KeyboardHint != "" && !s.TapePicker.Busy
				})
				s := app.Snapshot()
				want := "X Keyboard → Y Programming"
				if !enabled {
					want = "X Keyboard → Y Full screen"
				}
				if got := s.TapePicker.KeyboardHint; got != want {
					t.Fatalf("pad shortcut %q, want %q", got, want)
				}
				// The 1541 panel draws the X shortcut in its header.
				if machine == "c64" {
					if !machineMediaPanel(s) || s.TapePicker.Medium != "d64" {
						t.Fatal("expected the 1541 picker")
					}
				} else {
					withKeys, _ := tapePickerPanel(s)
					s.TapePicker.KeyboardHint = ""
					withoutKeys, _ := tapePickerPanel(s)
					l := retroLookFor(s)
					if withKeys.FooterH-withoutKeys.FooterH != l.step(firmwareCardText, l.pal.bodyFace) {
						t.Fatal("no room for the keyboard shortcut below the picker controls")
					}
				}
				// Native multi-input sends X and Y as the x and i menu keys.
				app.HandleCommand(CommandFromKey("x"), time.Now())
				waitFor(t, app, "keyboard", func(s Snapshot) bool { return s.GuestKeyboard.ProgrammingAvailable })
				app.HandleCommand(CommandFromKey("i"), time.Now())
				waitFor(t, app, machine+" typing", func(s Snapshot) bool {
					return !s.Session.ControlsOpen && s.GuestKeyboard.Machine == "" &&
						(s.Programming.Machine == machine) == enabled && app.ForwardsPlayHID()
				})
			}
		})
	}
}

func TestProgrammingKeyboardPulseAndBinding(t *testing.T) {
	a := catalogApp()
	programmingTestApp(a)
	a.session = programmingSession("spectrum")
	a.sessionDisplayBinding = a.session
	a.programming.enabled = map[string]bool{"fes.spectrum": true}
	p := a.session.CorePackage
	chord := [9]uint16{1: 1 << 3, 8: guestCtrlBit}
	var held, last, pressed [9]uint16
	last, pressed = chord, chord
	a.programming.keys = func(id string, gen uint64) ([9]uint16, [9]uint16, [9]uint16) {
		if id != p.PackageID || gen != p.Generation {
			t.Fatal("wrong key source")
		}
		edge := pressed
		pressed = [9]uint16{}
		return held, edge, last
	}
	now := time.Now()
	sample := func(ms int) ProgrammingKeyboard {
		s := Snapshot{Surround: SurroundSnapshot{Active: true}}
		a.programmingSnapshotLocked(&s, now.Add(time.Duration(ms)*time.Millisecond))
		return s.Programming
	}
	if sample(0).Pressed != chord || sample(40).Pressed != chord || sample(140).Pressed != ([9]uint16{}) || sample(150).Last != chord {
		t.Fatal("complete tap lost, stuck or erased")
	}
	held, pressed = chord, chord
	if sample(160).Held != chord || sample(500).Held != chord {
		t.Fatal("hold expired")
	}
	a.sessionDisplayBinding.ID += "-stale"
	if sample(510).Machine != "" {
		t.Fatal("stale dock")
	}
	a.sessionDisplayBinding = a.session
	a.nativeSessionDisplay = false
	if sample(520).Machine != "" {
		t.Fatal("non-native dock")
	}
	a.nativeSessionDisplay = true
	p.ActiveInterfaces = p.ActiveInterfaces[:len(p.ActiveInterfaces)-1]
	if sample(530).Machine != "" {
		t.Fatal("dock without DE25 scanout")
	}
}

func TestProgrammingZX81Keyboard(t *testing.T) {
	k := newGuestKeyboard("zx81")
	k.ProgrammingAvailable = true
	if k.title() != "ZX81" || !strings.Contains(k.hints(Snapshot{Affinity: InputKeyboard}), "F Program") {
		t.Fatal("no ZX81 keyboard hint")
	}
	k.command(CmdFilterNext)
	k.command(CmdFilterPrev)
	k.focus(3, 8)
	if key, mods := k.command(CmdSelect); key != 0x37 || mods != guestShiftBit {
		t.Fatalf("ZX81 full stop %x modifiers %x", key, mods)
	}
	k.focus(2, 9)
	if key, mods := k.command(CmdSelect); key != 0x28 || mods != 0 {
		t.Fatal("ZX81 newline")
	}
	if k.hints(Snapshot{}) == "" || k.message(Snapshot{}) == "" {
		t.Fatal("missing help")
	}
}

func TestRunningProgrammingToggleKeepsGuestFocus(t *testing.T) {
	_, app, _ := newSurroundKit(t, programmingSession("spectrum"))
	if app.ToggleRunningProgramming() {
		t.Fatal("toggle without compositor")
	}
	programmingTestApp(app)
	waitFor(t, app, "playing", func(s Snapshot) bool { return s.Surround.Active && app.coreOwnsPadInput() })
	for _, want := range []string{"spectrum", ""} {
		if !app.ToggleRunningProgramming() {
			t.Fatal("running shortcut refused")
		}
		waitFor(t, app, "toggle", func(s Snapshot) bool {
			return s.Programming.Machine == want && !s.Session.ControlsOpen && app.coreOwnsPadInput()
		})
	}
}

func TestProgrammingHintSurvivesMouse(t *testing.T) {
	k := GuestKeyboard{Machine: "spectrum", ProgrammingAvailable: true}
	if !strings.Contains(k.hints(Snapshot{Affinity: InputMouse}), "F Programming") {
		t.Fatal("lost programming hint")
	}
}

func TestProgrammingShortcutPhysicalSource(t *testing.T) {
	_, app, _ := newSurroundKit(t, programmingSession("spectrum"))
	programmingTestApp(app)
	waitFor(t, app, "playing", func(s Snapshot) bool { return s.Surround.Active && app.coreOwnsPadInput() })
	now := time.Now()
	app.consumeSuppressedPlayKeyFrom(3, "ctrl", 0xe0, true)
	app.consumeSuppressedPlayKeyFrom(4, "alt", 0xe2, true)
	if app.playProgrammingShortcut(3, "f12") {
		t.Fatal("combined different keyboards")
	}
	app.consumeSuppressedPlayKeyFrom(3, "alt", 0xe6, true)
	for _, down := range []bool{true, true, false} {
		if !app.handlePlayHIDScancode(3, "f12", hidKeyboardF12, down, now) {
			t.Fatal("F12 escaped")
		}
	}
	waitFor(t, app, "one toggle", func(s Snapshot) bool { return s.Programming.Machine == "spectrum" && app.coreOwnsPadInput() })
}
