package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

func promptWords(p PadPrompts, hint string) string { return gfx.PromptWords(p.apply(hint)) }

func TestPadPromptsFollowTheFamily(t *testing.T) {
	t.Parallel()
	hint := "LB/RB platform  X sort  hold X filter  Y search  hold A view  SELECT layout  hold B home  GUIDE settings"
	for family, want := range map[gfx.PromptFamily]string{
		gfx.PromptXbox:        "LBRB platform  X sort  hold X filter  Y search  hold A view  VIEW layout  hold B home  GUIDE settings",
		gfx.PromptPlayStation: "L1R1 platform  Square sort  hold Square filter  Triangle search  hold Cross view  Create layout  hold Circle home  PS settings",
		gfx.PromptDualShock4:  "L1R1 platform  Square sort  hold Square filter  Triangle search  hold Cross view  SHARE layout  hold Circle home  PS settings",
		gfx.PromptDualShock3:  "L1R1 platform  Square sort  hold Square filter  Triangle search  hold Cross view  SELECT layout  hold Circle home  PS settings",
		gfx.PromptNintendo:    "LR platform  Y sort  hold Y filter  X search  hold B view  - layout  hold A home  HOME settings",
		gfx.PromptGeneric:     "LR platform  left button sort  hold left button filter  top button search  hold bottom button view  SELECT layout  hold right button home  GUIDE settings",
	} {
		if got := promptWords(NewPadPrompts(family, nil), hint); got != want {
			t.Errorf("%v:\n got %q\nwant %q", family, got, want)
		}
	}
}

// A hint names the control; the glyph is the button that sends it.
func TestPadPromptsFollowTheSavedProfile(t *testing.T) {
	t.Parallel()
	swap, err := inputmap.NewRemapper(inputmap.Profile{Preset: inputmap.PresetSwapAB})
	if err != nil {
		t.Fatal(err)
	}
	if got := promptWords(NewPadPrompts(gfx.PromptNintendo, swap), "A select  B back"); got != "A select  B back" {
		t.Errorf("Nintendo pad with A and B swapped shows %q", got)
	}
	if got := promptWords(NewPadPrompts(gfx.PromptPlayStation, swap), "A select  B back"); got != "Circle select  Cross back" {
		t.Errorf("PlayStation pad with A and B swapped shows %q", got)
	}
	// X sends A as well; the button that still sends A keeps the prompt.
	// Nothing sends X any more, so that prompt stays a word.
	both, err := inputmap.NewRemapper(inputmap.Profile{Bindings: map[string]string{"x": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := promptWords(NewPadPrompts(gfx.PromptPlayStation, both), "A select  X sort"); got != "Cross select  X sort" {
		t.Errorf("x bound to a shows %q", got)
	}
	// Only Y sends A.
	moved, err := inputmap.NewRemapper(inputmap.Profile{Bindings: map[string]string{"a": "c", "y": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := promptWords(NewPadPrompts(gfx.PromptXbox, moved), "A select"); got != "Y select" {
		t.Errorf("y bound to a shows %q", got)
	}
}

func TestPadPromptsLeaveProseAlone(t *testing.T) {
	t.Parallel()
	p := NewPadPrompts(gfx.PromptPlayStation, nil)
	for hint, want := range map[string]string{
		"A choose  B return to session  ·  Stop to play another cartridge": "Cross choose  Circle return to session  ·  Stop to play another cartridge",
		"D-pad move  ·  A select  ·  B back":                               "D-pad move  ·  Cross select  ·  Circle back",
		"Press A button on another pad":                                    "Press A button on another pad",
		"A choose  ·  Arrows / D-pad move":                                 "Cross choose  ·  Arrows / D-pad move",
		"LEFT/RIGHT screenshots  START quit":                               "LEFT/RIGHT screenshots  OPTIONS quit",
	} {
		if got := promptWords(p, hint); got != want {
			t.Errorf("%q\n got %q\nwant %q", hint, got, want)
		}
	}
	if got := PadPrompts(nil).apply("A select"); got != "A select" {
		t.Errorf("no prompts changed the hint to %q", got)
	}
}

func TestHeaderHintUsesTheAffinityPadsGlyphs(t *testing.T) {
	t.Parallel()
	app := newTestApp(nil, 1280, 720)
	app.SetPadInfo(7, PadInfo{Family: gfx.PromptPlayStation})
	app.AttachInput(InputGamepad, 7)
	words := app.Snapshot()
	words.Prompts = nil
	snap := app.Snapshot()
	if snap.HeaderHint() == words.HeaderHint() || gfx.PromptWords(snap.HeaderHint()) == snap.HeaderHint() {
		t.Fatalf("pad hint %q has no glyphs", snap.HeaderHint())
	}
	app.AttachInput(InputKeyboard, 1)
	if snap := app.Snapshot(); snap.HeaderHint() != gfx.PromptWords(snap.HeaderHint()) {
		t.Fatalf("keyboard hint %q has glyphs", snap.HeaderHint())
	}
	app.NoteInput(InputGamepad, 7)
	app.DetachInput(InputGamepad, 7)
	app.AttachInput(InputGamepad, 7)
	if snap := app.Snapshot(); snap.Prompts != nil {
		t.Fatal("a detached pad's glyphs outlived it")
	}
}

// usePlayStationPad attaches a PlayStation pad, uses it and returns its glyphs.
func usePlayStationPad(app *App) PadPrompts {
	app.SetPadInfo(9, PadInfo{Family: gfx.PromptPlayStation})
	app.AttachInput(InputGamepad, 9)
	app.NoteInput(InputGamepad, 9)
	return NewPadPrompts(gfx.PromptPlayStation, nil)
}

func TestSettingsRowsUseThePadsGlyphs(t *testing.T) {
	app := pairedKitSettingsApp(t)
	app.HandleCommand(CmdSettings, time.Now())
	pad := usePlayStationPad(app)
	app.mu.Lock()
	app.settingsConfirm = "factory-reset"
	rows := app.settingsAboutRowsLocked()
	app.mu.Unlock()
	for _, row := range rows {
		if row.ID == "factory-reset" {
			if want := pad.apply("A again to erase"); row.Value != want {
				t.Fatalf("factory reset asks %q, want %q", row.Value, want)
			}
			return
		}
	}
	t.Fatal("no factory reset row")
}

// Home's footer draws the pad in use, and changes when another pad is used.
// Home names pad buttons whatever was used last, so a keyboard or mouse that
// connects or is used, or a pad that goes to sleep, leaves the last pad's.
func TestRoomFooterFollowsThePadInUse(t *testing.T) {
	app, _ := startNewHome(t, 1280, 720)
	app.SetPadInfo(7, PadInfo{Family: gfx.PromptXbox})
	app.AttachInput(InputGamepad, 7)
	usePlayStationPad(app)
	footer := func(family gfx.PromptFamily) func(Snapshot) bool {
		hint := NewPadPrompts(family, nil).apply("A Choose  Y Info  X A-Z  LB/RB Menu")
		return func(s Snapshot) bool { return s.Room.ID == "example.home" && roomTextHas(s, hint) }
	}
	app.NoteInput(InputGamepad, 9)
	writeHomeScreenshot(t, waitFor(t, app, "PlayStation footer", footer(gfx.PromptPlayStation)), "hints-playstation")
	app.NoteInput(InputGamepad, 7)
	waitFor(t, app, "Xbox footer", footer(gfx.PromptXbox))
	app.NoteInput(InputKeyboard, 1)
	app.AttachInput(InputMouse, 2)
	app.DetachInput(InputGamepad, 9)
	app.DetachInput(InputGamepad, 7)
	later := time.Now().Add(300 * time.Millisecond)
	waitFor(t, app, "Xbox footer without the pad", func(s Snapshot) bool { return time.Now().After(later) && footer(gfx.PromptXbox)(s) })
	usePlayStationPad(app)
	waitFor(t, app, "PlayStation footer again", footer(gfx.PromptPlayStation))
	app.AttachInput(InputKeyboard, 3)
	later = time.Now().Add(300 * time.Millisecond)
	waitFor(t, app, "PlayStation footer with a keyboard", func(s Snapshot) bool { return time.Now().After(later) && footer(gfx.PromptPlayStation)(s) })
}

func TestPadPromptsOutliveKeyboardUseAndSleep(t *testing.T) {
	t.Parallel()
	app := newTestApp(nil, 1280, 720)
	check := func(when string, want gfx.PromptFamily) {
		t.Helper()
		app.mu.Lock()
		got := app.padHintLocked("A again to erase")
		app.mu.Unlock()
		if w := NewPadPrompts(want, nil).apply("A again to erase"); got != w {
			t.Fatalf("%s: %q, want %q", when, gfx.PromptWords(got), gfx.PromptWords(w))
		}
	}
	app.SetPadInfo(7, PadInfo{Family: gfx.PromptXbox, Player: 1})
	app.AttachInput(InputGamepad, 7)
	usePlayStationPad(app)
	app.AttachInput(InputKeyboard, 1)
	check("keyboard connected", gfx.PromptPlayStation)
	app.DetachInput(InputGamepad, 9)
	check("pad in use asleep", gfx.PromptXbox)
	app.DetachInput(InputGamepad, 7)
	check("every pad asleep", gfx.PromptXbox)
	app.DetachInput(InputGamepad, 1) // the evdev loop drops a node as every kind
	check("keyboard gone", gfx.PromptXbox)
	app.SetPadInfo(11, PadInfo{Family: gfx.PromptPlayStation})
	check("new pad attached, unused", gfx.PromptPlayStation)
}
