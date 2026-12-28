package tenfoot

import (
	"image"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func TestProgrammingPlus3Chords(t *testing.T) {
	for _, tc := range []struct {
		usage, mods uint8
		want        string // physical keys in row order
	}{
		{0x13, 0, "P"},
		{0x13, 0x10, "P / \" / SYMB"},
		{0x34, 2, "P / SYMB / \""}, // Shift + apostrophe generates SYMBOL + P
		{0x33, 2, "Z / SYMB"},
		{0x1f, 0x20, "2 / CAPS / CAPS SHIFT"},
		{0x20, 2, "TRUE / 3 / CAPS SHIFT"},
		{0x2a, 0, "0 / DELETE / CAPS SHIFT"},
		{0x29, 0, "BREAK / CAPS SHIFT / SPACE"},
		{0x50, 0, "5 / CAPS SHIFT / ←"},
		{0x52, 0, "7 / CAPS SHIFT / ↑"},
		{0, 3, "EXTEND MODE / CAPS SHIFT / SYMB"},
	} {
		raw := programmingChord{8: uint16(tc.mods)}
		raw.press(tc.usage)
		matrix := programmingKeys("spectrum", raw)
		var lit []string
		for _, row := range plus3Keyboard {
			for _, key := range row {
				if key.active(matrix, raw) {
					lit = append(lit, key.label)
				}
			}
		}
		if got := strings.Join(lit, " / "); got != tc.want {
			t.Errorf("usage %#x mods %#x: lit %q, want %q", tc.usage, tc.mods, got, tc.want)
		}
	}
}

func TestProgrammingPlus3DriveAndEnter(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	cache := gfx.NewFrameCache(dev)
	labels := map[string]gpuTexture{}
	s := Snapshot{
		Surround:    SurroundSnapshot{Active: true, Machine: "spectrum-plus3", Picture: image.Rect(320, 0, 960, 480)},
		Programming: ProgrammingKeyboard{Machine: "spectrum"},
	}
	img := dev.Framebuffer()
	drawSurround(cache, s, labels)
	empty := rgba(img, 1120, 82)
	s.Programming.Pressed[2] = 1 << 8 // ENTER
	s.Programming.Last = s.Programming.Pressed
	s.Surround.Medium = "disk"
	drawSurround(cache, s, labels)
	if rgba(img, 1120, 82) == empty {
		t.Fatal("missing mounted disk edge")
	}
	for _, pt := range []image.Point{{1162, 553}, {1094, 600}} {
		if got := rgba(img, pt.X, pt.Y); got != [4]uint8{255, 226, 101, 255} {
			t.Errorf("ENTER did not light at %v: %v", pt, got)
		}
	}
	s.Programming.Pressed = [9]uint16{}
	s.Surround.Medium = "tape"
	drawSurround(cache, s, labels)
	if rgba(img, 1120, 82) != empty {
		t.Fatal("disk edge visible after eject")
	}
}
