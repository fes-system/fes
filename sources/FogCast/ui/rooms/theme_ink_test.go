package rooms

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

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
// the last opaque rectangle drawn under it. Text over an image (cover art,
// gradients, selection bars) is not judged here, nor the blinking ▶ beside
// a focus ring: it is the ring's colour and sits on whatever is beside it.
func textContrastFailures(f Frame, min float64) []string {
	var out []string
	for i, op := range f.Ops {
		if op.Kind != OpText || op.Text == "" || op.Text == "▶" {
			continue
		}
		x, y := op.X+2, op.Y+2
		switch op.Align {
		case "right":
			x = op.X - 2
		case "center":
			x = op.X + float32(op.MaxW)/2
		}
		for j := i - 1; j >= 0; j-- {
			under := f.Ops[j]
			if under.Kind != OpRect && under.Kind != OpImage {
				continue
			}
			if x < under.X || y < under.Y || x >= under.X+under.W || y >= under.Y+under.H {
				continue
			}
			if under.Kind == OpRect && under.Color.A == 255 {
				if c := contrastRatio(op.Color, under.Color); c < min {
					out = append(out, fmt.Sprintf("%q %s on %s (%.2f)", op.Text, FormatHexColor(op.Color), FormatHexColor(under.Color), c))
				}
			}
			break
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
