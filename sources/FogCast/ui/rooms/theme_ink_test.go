package rooms

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestRoomInkKeepsReadableColoursAndReplacesTheRest(t *testing.T) {
	script := `
		function load()
			local th = room.theme
			store.set("ink", {
				text_on_background = room.ink(th.text, "background"),
				on_background = th.on_background,
				text_on_raised = room.ink(th.text, "raised"),
				on_black = room.ink("#101010", "#000000"),
				dim_on_black = room.ink("#101010", "#000000", true),
				on_teal = room.ink(th.text, "#20a0a0"),
				on_teal_ramp = room.ink(th.text, {"#165656", "#20a0a0"}),
			})
		end
		function draw() gfx.clear("#000000") end
	`
	for _, tc := range []struct {
		th                             theme.Theme
		textOnBackground, textOnRaised string
	}{
		// Default's text is for its light panels, so on its dark background
		// another of its colours stands in; Retro's white reads there but
		// not on its grey panels.
		{theme.Default(), "#ecf0f8", "#243631"},
		{theme.Retro(), "#f0f0fa", "#080810"},
	} {
		r := newRoom(t, memPack(t, "test.ink", script, nil), Options{Width: 640, Height: 360, Theme: tc.th})
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		stepUntil(t, r, func(Frame) bool { return r.store.values["ink"] != nil || r.Err() != nil })
		got := r.store.values["ink"].(map[string]any)
		if got["text_on_background"] != tc.textOnBackground || got["on_background"] != tc.textOnBackground || got["text_on_raised"] != tc.textOnRaised {
			t.Fatalf("%s: %+v", tc.th.Name, got)
		}
		if got["on_black"] == "#101010" || got["dim_on_black"] == "#101010" {
			t.Fatalf("%s: near-black kept on black: %+v", tc.th.Name, got)
		}
		if tc.th.Name == "retro" {
			// Retro's white misses 4.5:1 on its teal box art alone, but a
			// title that also spans the darker band above keeps white,
			// which reads best across both.
			if got["on_teal"] != "#080810" || got["on_teal_ramp"] != "#f0f0fa" {
				t.Fatalf("box-art ink: %+v", got)
			}
		}
		r.Close()
	}
}

// textContrastFailures lists text whose colour does not reach min against
// the last opaque rectangle (or the frame clear when no rect/image covers it)
// drawn under it. Text over an image (cover art, gradients, selection bars) is
// not judged here, nor the blinking ▶ beside a focus ring: it is the ring's
// colour and sits on whatever is beside it.
func textContrastFailures(f Frame, min float64) []string {
	var out []string
	for i, op := range f.Ops {
		if op.Kind != OpText || op.Text == "" || op.Text == "▶" {
			continue
		}
		x, y := op.X+2, op.Y+2
		switch op.Align {
		case "right":
			if op.MaxW > 0 {
				x = op.X + float32(op.MaxW) - 2
			} else {
				x = op.X - 2
			}
		case "center":
			x = op.X + float32(op.MaxW)/2
		}
		covered := false
		for j := i - 1; j >= 0; j-- {
			under := f.Ops[j]
			if under.Kind != OpRect && under.Kind != OpImage {
				continue
			}
			if x < under.X || y < under.Y || x >= under.X+under.W || y >= under.Y+under.H {
				continue
			}
			covered = true
			if under.Kind == OpRect && under.Color.A == 255 {
				if c := contrastRatio(op.Color, under.Color); c < min {
					out = append(out, fmt.Sprintf("%q %s on %s (%.2f)", op.Text, FormatHexColor(op.Color), FormatHexColor(under.Color), c))
				}
			}
			break
		}
		if !covered && f.Clear.A == 255 {
			if c := contrastRatio(op.Color, f.Clear); c < min {
				out = append(out, fmt.Sprintf("%q %s on clear %s (%.2f)", op.Text, FormatHexColor(op.Color), FormatHexColor(f.Clear), c))
			}
		}
	}
	return out
}

// Home and the system view draw one layout in every theme, so their text
// must read in each built-in theme, not only in Retro.
func TestRetroRoomsReadInEveryBuiltinTheme(t *testing.T) {
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Arcade(), theme.Night(), theme.Retro()} {
		t.Run(th.Name, func(t *testing.T) {
			opts := homeWorkOptions(filepath.Join(t.TempDir(), "home.json"))
			opts.Theme = th
			home := newRoom(t, examplePack(t, "example.home"), opts)
			if err := home.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(home.Close)
			settle := func() Frame {
				stepUntil(t, home, func(Frame) bool { return home.CheckGlobal(`require("families").settled()`) == nil })
				var f Frame
				for i := 0; i < 30; i++ {
					f = home.Step(time.Now())
				}
				return f
			}
			games := settle()
			if bad := textContrastFailures(games, dimMinContrast); len(bad) > 0 {
				t.Fatalf("GAMES text that does not read: %v", bad)
			}
			home.Input("filter_next")
			systems := settle()
			if !frameHas(systems, "Utilities") {
				t.Fatal("SYSTEMS tab did not open")
			}
			if bad := textContrastFailures(systems, dimMinContrast); len(bad) > 0 {
				t.Fatalf("SYSTEMS text that does not read: %v", bad)
			}

			core := loadCoreScreen(t, &fakeServices{games: spectrumGames()}, "", "fes.spectrum", Options{Width: 1280, Height: 720, Theme: th})
			t.Cleanup(core.Close)
			view := stepUntil(t, core, coreScreenSettled)
			if bad := textContrastFailures(view, dimMinContrast); len(bad) > 0 {
				t.Fatalf("system view text that does not read: %v", bad)
			}
		})
	}
}

// Setup rooms draw one layout across every built-in theme, so every label
// over both the page background and shaded panels must read in all of them.
func TestSetupRoomsReadInEveryBuiltinTheme(t *testing.T) {
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Arcade(), theme.Night(), theme.Retro()} {
		t.Run(th.Name, func(t *testing.T) {
			t.Run("setup-network", func(t *testing.T) {
				r := newRoom(t, examplePack(t, "example.setup-network"), Options{Width: 1280, Height: 720, Theme: th,
					Setup: Setup{Step: 2, Steps: 6, ID: "network"}, SetupStatus: func() SetupStatus { return SetupStatus{Network: "down"} }})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLUG IN A NETWORK CABLE") })
				var sawClear, sawPanel bool
				for i, op := range f.Ops {
					if op.Kind != OpText || op.Text != "PLUG IN A NETWORK CABLE" && op.Text != "NO NETWORK?" {
						continue
					}
					covered := false
					for j := i - 1; j >= 0; j-- {
						under := f.Ops[j]
						// A flat theme's page background is a full-screen rect.
						if under.W >= 1280 && under.H >= 720 {
							continue
						}
						if under.Kind == OpRect && op.X >= under.X && op.Y >= under.Y && op.X < under.X+under.W && op.Y < under.Y+under.H {
							covered = true
							sawPanel = true
							break
						}
					}
					if !covered {
						sawClear = true
					}
				}
				if !sawClear || !sawPanel {
					t.Fatalf("network step did not exercise both page background (%v) and shaded panel (%v)", sawClear, sawPanel)
				}
				if bad := textContrastFailures(f, dimMinContrast); len(bad) > 0 {
					t.Fatalf("network step text that does not read: %v", bad)
				}
			})

			t.Run("setup-update", func(t *testing.T) {
				st := SetupStatus{Network: "connected", Channel: "stable", Storage: "full", StorageText: "The data partition fills the card.",
					KitSoftware: "available", KitSoftwareText: "Kit software 9 is ready to install.", OSImage: "current", OSImageText: "System image 3 is up to date.",
					Cores: "current", CoresText: "Everything installed is up to date.", Next: "kit-software", NextLabel: "Update kit software"}
				r := newRoom(t, examplePack(t, "example.setup-update"), Options{Width: 1280, Height: 720, Theme: th,
					Setup: Setup{Step: 3, Steps: 6, ID: "update"}, SetupStatus: func() SetupStatus { return st }})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "LET'S UPDATE YOUR KIT") })
				if bad := textContrastFailures(f, dimMinContrast); len(bad) > 0 {
					t.Fatalf("update step text that does not read: %v", bad)
				}
			})

			t.Run("setup-start", func(t *testing.T) {
				r := newRoom(t, examplePack(t, "example.setup-start"), Options{Width: 1280, Height: 720, Theme: th, Setup: Setup{Step: 4, Steps: 6, ID: "start"}})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "HOW DO YOU WANT TO START?") })
				if bad := textContrastFailures(f, dimMinContrast); len(bad) > 0 {
					t.Fatalf("start step text that does not read: %v", bad)
				}
			})

			t.Run("setup-controllers", func(t *testing.T) {
				r := newRoom(t, examplePack(t, "example.setup-controllers"), Options{Width: 1280, Height: 720, Theme: th, Setup: Setup{Step: 1, Steps: 6, ID: "controllers"}})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				waiting := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PICK UP A CONTROLLER") })
				if bad := textContrastFailures(waiting, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-controllers waiting text that does not read: %v", bad)
				}
				tested := xboxPad(1)
				tested.Tested = true
				tested.Pressed = []string{"south"}
				r.SetPads(1, []Pad{tested})
				ready := stepUntil(t, r, func(f Frame) bool {
					return strings.Contains(frameText(f), "TESTED") && strings.Contains(frameText(f), "Ⓐ pressed")
				})
				if bad := textContrastFailures(ready, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-controllers ready text that does not read: %v", bad)
				}
			})

			t.Run("setup-folders", func(t *testing.T) {
				svc := &fakeFolderServices{
					settings: hostclient.LibrarySettings{
						Libraries: []hostclient.LibraryRoot{{ID: "zx81-1", System: "zx81", Root: "/usb/ZX81"}},
					},
					suggestions: []hostclient.LibraryFolderSuggestion{
						{System: "spectrum", Label: "USB / Spectrum", Path: "/usb/Spectrum", GameCount: 4},
					},
					scan: hostclient.LibraryScanStatus{Generation: 1},
				}
				r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Width: 1280, Height: 720, Theme: th, Services: svc, Setup: Setup{Step: 5, Steps: 6, ID: "folders"}})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				configure := stepUntil(t, r, func(f Frame) bool {
					return strings.Contains(frameText(f), "Suggested") && strings.Contains(frameText(f), "Set")
				})
				if bad := textContrastFailures(configure, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-folders configure text that does not read: %v", bad)
				}
				svc.mu.Lock()
				svc.scan = hostclient.LibraryScanStatus{
					Generation: 2,
					Running:    true,
					Roots: []hostclient.LibraryScanRoot{
						{System: "zx81", State: "scanning", Checked: 3},
						{System: "spectrum", State: "done", Games: 4},
					},
				}
				svc.mu.Unlock()
				r.Input("select")
				scanning := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCANNING YOUR FOLDERS") })
				if bad := textContrastFailures(scanning, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-folders scanning text that does not read: %v", bad)
				}
				svc.mu.Lock()
				svc.scan = hostclient.LibraryScanStatus{
					Generation: 2,
					Running:    false,
					Roots: []hostclient.LibraryScanRoot{
						{System: "zx81", State: "done", Games: 2},
						{System: "spectrum", State: "done", Games: 4},
					},
				}
				svc.mu.Unlock()
				results := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCAN RESULTS") })
				if bad := textContrastFailures(results, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-folders results text that does not read: %v", bad)
				}
			})

			t.Run("setup-ready", func(t *testing.T) {
				svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
					machineEntry("zx81", "fes.zx81", ""), titleEntry("zx81-a", "fes.zx81"),
					machineEntry("c64", "fes.c64", "rom"),
				}}}
				svc.computers = []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")}
				r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
					Width:       1280,
					Height:      720,
					Theme:       th,
					Services:    svc,
					Local:       &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}},
					ReleaseOnly: true,
					Released:    testReleased,
					Setup:       Setup{Step: 6, Steps: 6, ID: "ready"},
				})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "1 game") })
				if bad := textContrastFailures(f, dimMinContrast); len(bad) > 0 {
					t.Fatalf("setup-ready text that does not read: %v", bad)
				}
			})
		})
	}
}
