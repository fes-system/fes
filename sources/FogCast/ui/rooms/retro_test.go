package rooms

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestBevelGradientAndFacesRecordOps(t *testing.T) {
	script := `
		function load() end
		function draw()
			gfx.clear("#000000")
			gfx.bevel(10, 20, 100, 40, "#969696", "#d6d6e2", "#46465a", 2)
			local img = image.gradient(64, 32, "#101440", "#281860")
			store.set("img", { w = img.w, h = img.h, ready = img.ready, key = img.key })
			gfx.image(img, 0, 0, 128, 64)
			gfx.text("FES", 0, 0, { face = "pixel", size = 16 })
			gfx.paint({ { "t", "Ready", 0, 20, 32, "#ffffff", 0, "terminal" } })
			local w = gfx.measure("FES", 16, "pixel")
			store.set("measure", { w = w })
		end
	`
	r := newRoom(t, memPack(t, "test.retro-ops", script, nil), Options{Width: 640, Height: 360})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, r, func(f Frame) bool { return len(f.Ops) > 0 || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	bevel := f.Ops[:5]
	want := []Op{
		{Kind: OpRect, X: 12, Y: 22, W: 96, H: 36, Color: gfx.RGB(150, 150, 150)},
		{Kind: OpRect, X: 10, Y: 20, W: 100, H: 2, Color: gfx.RGB(214, 214, 226)},
		{Kind: OpRect, X: 10, Y: 22, W: 2, H: 38, Color: gfx.RGB(214, 214, 226)},
		{Kind: OpRect, X: 12, Y: 58, W: 98, H: 2, Color: gfx.RGB(70, 70, 90)},
		{Kind: OpRect, X: 108, Y: 22, W: 2, H: 36, Color: gfx.RGB(70, 70, 90)},
	}
	for i := range want {
		if bevel[i] != want[i] {
			t.Fatalf("bevel op %d = %+v, want %+v", i, bevel[i], want[i])
		}
	}
	img := r.store.values["img"].(map[string]any)
	if img["w"] != float64(64) || img["h"] != float64(32) || img["ready"] != true || !strings.HasPrefix(img["key"].(string), gradientPrefix) {
		t.Fatalf("gradient handle %+v", img)
	}
	if f.Ops[5].Kind != OpImage || f.Ops[6].Face != gfx.WeightPixel || f.Ops[7].Face != gfx.WeightTerminal {
		t.Fatalf("ops after bevel %+v", f.Ops[5:])
	}
	if w := r.store.values["measure"].(map[string]any)["w"]; w != float64(gfx.MeasureTextWeight("FES", 16, gfx.WeightPixel)) {
		t.Fatalf("measure in pixel face = %v", w)
	}
}

func TestDitheredGradientBlendsBandsWithOrderedDither(t *testing.T) {
	top, bottom := gfx.RGB(0, 0, 0), gfx.RGB(160, 160, 160)
	img := ditheredGradient("test-gradient", 8, 33, top, bottom, 3)
	at := func(x, y int) uint8 { return img.RGBAAt(x, y).R }
	for x := 0; x < 8; x++ {
		if at(x, 0) != 0 || at(x, 32) != 160 {
			t.Fatalf("ends at column %d are %d and %d", x, at(x, 0), at(x, 32))
		}
	}
	// Halfway into the first band step the row is a mix of two band colours
	// and nothing else: a dither, not a smooth ramp.
	seen := map[uint8]bool{}
	for y := 6; y < 10; y++ {
		for x := 0; x < 4; x++ {
			seen[at(x, y)] = true
		}
	}
	if len(seen) != 2 || !seen[0] || !seen[80] {
		t.Fatalf("dithered rows hold %v, want bands 0 and 80", seen)
	}
}

func TestGradientMatchesPerPixelDither(t *testing.T) {
	top := gfx.Color{R: 18, G: 71, B: 0, A: 91}
	bottom := gfx.Color{R: 207, G: 13, B: 190, A: 221}
	for _, tc := range [][3]int{{1, 1, 2}, {3, 19, 3}, {4, 17, 8}, {13, 61, 64}, {640, 360, 8}} {
		w, h, levels := tc[0], tc[1], tc[2]
		img := ditheredGradient(fmt.Sprint("reference-", tc), w, h, top, bottom, levels)
		for y := range h {
			pos := y * (levels - 1) * 16 / max(1, h-1)
			for x := range w {
				i := pos / 16
				if uint8(pos%16) > bayer4[y%4][x%4] {
					i++
				}
				want := color.RGBA{
					R: lerp8(top.R, bottom.R, i, levels-1), G: lerp8(top.G, bottom.G, i, levels-1),
					B: lerp8(top.B, bottom.B, i, levels-1), A: lerp8(top.A, bottom.A, i, levels-1),
				}
				if got := img.RGBAAt(x, y); got != want {
					t.Fatalf("%v at (%d,%d) = %v, want %v", tc, x, y, got, want)
				}
			}
		}
	}
}

func TestUnknownFaceIsAnError(t *testing.T) {
	script := `
		function load() end
		function draw() gfx.text("x", 0, 0, { face = "italic" }) end
	`
	r := newRoom(t, memPack(t, "test.bad-face", script, nil), Options{Width: 320, Height: 200})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	r.Step(time.Unix(1000, 0))
	if r.Err() == nil || !strings.Contains(r.Err().Error(), "face must be regular, bold, pixel or terminal") {
		t.Fatalf("err = %v", r.Err())
	}
}

func TestRoomThemeCarriesRetroTokens(t *testing.T) {
	script := `
		function load()
			local th = room.theme
			store.set("theme", {
				name = th.name, background_end = th.background_end, highlight_end = th.highlight_end,
				bevel_light = th.bevel_light, bevel_dark = th.bevel_dark,
				title_face = th.title_face, body_face = th.body_face, consoles = th.classes.consoles,
			})
		end
		function draw() gfx.clear("#000000") end
	`
	r := newRoom(t, memPack(t, "test.retro-theme", script, nil), Options{Width: 640, Height: 360, Theme: theme.Retro()})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["theme"] != nil || r.Err() != nil })
	got := r.store.values["theme"].(map[string]any)
	want := map[string]any{
		"name": "retro", "background_end": "#281860", "highlight_end": "#ff8c20",
		"bevel_light": "#d6d6e2", "bevel_dark": "#46465a",
		"title_face": "pixel", "body_face": "terminal", "consoles": "#d03838",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("room.theme.%s = %v, want %v (all %+v)", k, got[k], v, got)
		}
	}
}

func TestRetroWrapKeepsEveryLineInsideTheBox(t *testing.T) {
	script := `
		local retro = require "retro"
		function load() end
		function draw()
			gfx.clear("#000000")
			local g = retro.grid()
			local out = {}
			for _, title in ipairs({ "INTERNATIONAL KARATE", "SUPERCALIFRAGILISTIC", "A VERY LONG TITLE THAT WRAPS TWICE OVER", "ÉLITE" }) do
				for _, line in ipairs(retro.wrap(g, title, 78, "pixel", 3)) do
					out[#out + 1] = { line = line, w = (retro.measure(g, line, 8, "pixel")) }
				end
			end
			store.set("lines", out)
		end
	`
	r := newRoom(t, memPack(t, "test.retro-wrap", script, nil), Options{Width: 1280, Height: 720})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["lines"] != nil })
	lines := r.store.values["lines"].([]any)
	if len(lines) < 6 {
		t.Fatalf("lines %+v", lines)
	}
	for _, l := range lines {
		row := l.(map[string]any)
		if row["w"].(float64) > 78 || row["line"] == "" {
			t.Fatalf("line %q is %v wide, box is 78 (all %+v)", row["line"], row["w"], lines)
		}
	}
}
