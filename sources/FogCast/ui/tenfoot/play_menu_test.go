package tenfoot

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// choosePlayMenuRow moves to a row of the open play menu and confirms it.
func choosePlayMenuRow(t *testing.T, app *App, id string) {
	t.Helper()
	snap := waitFor(t, app, "play menu", func(s Snapshot) bool { return s.PlayMenu.Open })
	for range snap.PlayMenu.Rows {
		if m := app.Snapshot().PlayMenu; m.Rows[m.Index].ID == id {
			app.HandleCommand(CmdSelect, time.Now())
			return
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	t.Fatalf("play menu has no %q row: %+v", id, snap.PlayMenu.Rows)
}

func playMenuRowIDs(snap Snapshot) string {
	var ids []string
	for _, row := range snap.PlayMenu.Rows {
		ids = append(ids, row.ID)
	}
	return strings.Join(ids, " ")
}

func TestPlayMenuRowsFollowTheMachine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session hostclient.SessionResult
		rows    string
		focus   string
		label   string
		value   string
	}{
		{"console", hostclient.SessionResult{State: "active", Execution: "hardware", CorePackage: &hostclient.SessionCorePackage{}}, "resume stop", playMenuResume, "Back to game", ""},
		{"tape computer", computerTapeDisplaySession(), "resume media stop", playMenuMedia, "Change tape", "Empty"},
		{"cartridge console", cartridgeKitSession(), "resume media stop", playMenuMedia, "Change cartridge", ""},
		{"PC", hostclient.SessionResult{State: "active", Execution: "hardware", CorePackage: pc386SessionPackage(strings.Repeat("a", 64))}, "resume media stop", playMenuMedia, "Change disk or CD", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(nil, 1280, 720)
			t.Cleanup(app.Stop)
			app.mu.Lock()
			app.session, app.roomDuringPlay = tc.session, true
			app.mu.Unlock()
			snap := app.Snapshot()
			if got := playMenuRowIDs(snap); got != tc.rows {
				t.Fatalf("rows = %q, want %q", got, tc.rows)
			}
			row := snap.PlayMenu.Rows[snap.PlayMenu.Index]
			if row.ID != tc.focus || row.Label != tc.label {
				t.Fatalf("selected %+v", row)
			}
			t.Logf("value %q", row.Value)
			if tc.value != "" && row.Value != tc.value {
				t.Fatalf("value = %q, want %q", row.Value, tc.value)
			}
		})
	}
}

// The next disk's row comes in when the library answers. It names the disk in
// the drive, leaves the cursor alone, and puts the disk in and returns to play.
func TestPlayMenuPutsInTheNextDisk(t *testing.T) {
	for name, put := range map[string]func(*testing.T, *App){
		"row":       func(t *testing.T, app *App) { choosePlayMenuRow(t, app, playMenuNext) },
		"Shift+F12": func(_ *testing.T, app *App) { app.HandleCommand(CmdNextDisk, time.Now()) },
	} {
		t.Run(name, func(t *testing.T) { testPlayMenuNextDisk(t, put) })
	}
}

func testPlayMenuNextDisk(t *testing.T, put func(*testing.T, *App)) {
	h, app := startTapeSet(t, hostclient.SetMedia{MediaID: strings.Repeat("2", 64), MediaName: "Game (Tape 2 of 2).tap"})
	app.Press(CmdHome, time.Now())
	app.HandleCommand(CmdDown, time.Now())
	before := app.Snapshot().PlayMenu
	snap := waitFor(t, app, "next tape row", func(s Snapshot) bool { return strings.Contains(playMenuRowIDs(s), playMenuNext) })
	if got := snap.PlayMenu; before.Rows[before.Index].ID != got.Rows[got.Index].ID && before.Rows[before.Index].ID != playMenuNext {
		t.Fatalf("the cursor moved from %+v to %+v", before.Rows[before.Index], got.Rows[got.Index])
	}
	for _, row := range snap.PlayMenu.Rows {
		if row.ID == playMenuMedia && row.Value != "Tape 1 of 2" || row.ID == playMenuNext && row.Label != "Put in tape 2" {
			t.Fatalf("row %+v", row)
		}
	}
	put(t, app)
	waitFor(t, app, "play with tape 2", func(s Snapshot) bool { return !s.Session.ControlsOpen && s.Session.State == "active" })
	app.mu.Lock()
	notice := app.diskNotice
	app.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if notice != "Tape 2 of 2 is in." || h.replaces != 1 {
		t.Fatalf("notice %q after %d changes", notice, h.replaces)
	}
}

// F12 and Guide close the menu from any of its screens; Back goes up one.
func TestPlayMenuCloseAndBack(t *testing.T) {
	_, app := startTapeSet(t, hostclient.SetMedia{MediaID: strings.Repeat("2", 64), MediaName: "Game (Tape 2 of 2).tap"})
	open := func() {
		t.Helper()
		app.Press(CmdHome, time.Now())
		choosePlayMenuRow(t, app, playMenuMedia)
		waitFor(t, app, "picker", func(s Snapshot) bool { return s.TapePicker.Open && !s.PlayMenu.Open })
	}
	open()
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "menu again", func(s Snapshot) bool { return s.PlayMenu.Open })
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "play", func(s Snapshot) bool { return !s.Session.ControlsOpen })
	open()
	app.Press(CmdHome, time.Now())
	waitFor(t, app, "play after Guide", func(s Snapshot) bool { return !s.Session.ControlsOpen && !s.TapePicker.Open })
	open()
	if !app.togglePlayMenu(true, time.Now()) {
		t.Fatal("F12 has no menu")
	}
	waitFor(t, app, "play after F12", func(s Snapshot) bool { return !s.Session.ControlsOpen && !s.TapePicker.Open })
}

// The menu covers only its own window over a running machine, at both sizes.
func TestPlayMenuRender(t *testing.T) {
	scenes := map[string]PlayMenuSnapshot{
		"console": {Open: true, Title: "Rocket Garden", Subtitle: "Dreamcast · still running", Hint: "A Choose  B Back to game  GUIDE Close",
			Rows: []PlayMenuRow{{ID: playMenuResume, Label: "Back to game"}, {ID: playMenuSettings, Label: "Core settings"}, {ID: playMenuStop, Label: "Stop game"}}},
		"computer": {Open: true, Title: "Rocket Garden", Subtitle: "Amiga 500 · still running", Hint: "A Choose  B Back to game  GUIDE Close", Index: 1,
			Status: "That disk does not fit this drive.",
			Rows: []PlayMenuRow{{ID: playMenuResume, Label: "Back to game"}, {ID: playMenuMedia, Label: "Change disk", Value: "DF0: Disk 1 of 2"},
				{ID: playMenuNext, Label: "Put in disk 2", Value: "Shift+F12"}, {ID: playMenuKeyboard, Label: "Keyboard"},
				{ID: playMenuSettings, Label: "Core settings"}, {ID: playMenuStop, Label: "Stop game"}}},
		"long-name": {Open: true, Title: "A very long game title that can not fit on one line", Subtitle: "ZX Spectrum 128 · still running", Hint: "Enter Choose  Esc Back to game  F12 Close", Index: 1,
			Rows: []PlayMenuRow{{ID: playMenuResume, Label: "Back to game"}, {ID: playMenuMedia, Label: "Change tape or disk", Value: "A very long medium name which runs past the row (1987)(Publisher)[a].tzx"}, {ID: playMenuStop, Label: "Stop game"}}},
	}
	for name, menu := range scenes {
		for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size.w, size.h), func(t *testing.T) {
				app := newTestApp(nil, size.w, size.h)
				app.SetTheme(theme.Retro())
				t.Cleanup(app.Stop)
				snap := app.Snapshot()
				snap.Affinity, snap.Prompts = InputGamepad, NewPadPrompts(gfx.PromptPlayStation, nil)
				if name == "long-name" {
					snap.Affinity = InputKeyboard
				}
				snap.Session = SessionSnapshot{State: "active", ControlsOpen: true, OverPlay: true}
				snap.PlayMenu = menu
				panel, ok := playMenuPanel(snap)
				if !ok || panel.Visible != len(menu.Rows) || panel.X < 0 || panel.Y < 0 || panel.X+panel.W > size.w || panel.Y+panel.H > size.h {
					t.Fatalf("panel %+v", panel)
				}
				dev, err := gfx.NewSoftware(size.w, size.h)
				if err != nil {
					t.Fatal(err)
				}
				presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
				img := dev.Framebuffer()
				if got := rgba(img, panel.X+panel.W/2, panel.Y+panel.H/2); got[3] != 255 {
					t.Fatalf("see-through menu: %v", got)
				}
				if got := rgba(img, 20, 20); got[3] == 255 {
					t.Errorf("the menu hides the game: %v", got)
				}
				if output := os.Getenv("FES_ROOM_SCREENSHOT_DIR"); output != "" {
					f, err := os.Create(filepath.Join(output, strings.ReplaceAll(t.Name(), "/", "-")+".png"))
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
					if err := png.Encode(f, img); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}
