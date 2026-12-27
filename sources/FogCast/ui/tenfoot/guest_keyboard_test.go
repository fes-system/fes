package tenfoot

import (
	"image"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestGuestKeyboardPhysicalSwitches(t *testing.T) {
	// In the RTL's scan order, including both C64 shifts. The mechanical
	// shift lock holds a switch and RESTORE is off the matrix.
	c64 := []byte{
		0x2a, 0x28, 0x4f, 0x40, 0x3a, 0x3c, 0x3e, 0x51,
		0x20, 0x1a, 0x04, 0x21, 0x1d, 0x16, 0x08, 0xe1,
		0x22, 0x15, 0x07, 0x23, 0x06, 0x09, 0x17, 0x1b,
		0x24, 0x1c, 0x0a, 0x25, 0x05, 0x0b, 0x18, 0x19,
		0x26, 0x0c, 0x0d, 0x27, 0x10, 0x0e, 0x12, 0x11,
		0x57, 0x13, 0x0f, 0x2d, 0x37, 0x34, 0x2f, 0x36,
		0x31, 0x30, 0x33, 0x4a, 0xe5, 0x2e, 0x4b, 0x38,
		0x1e, 0x35, 0xe0, 0x1f, 0x2c, 0xe2, 0x14, 0x29,
	}
	zx := []byte{0xe1, 0xe0, 0x28, 0x2c}
	for i := byte(4); i <= 0x27; i++ {
		zx = append(zx, i)
	}
	screen := Screen{Width: 1280, Height: 720, Safe: insetsFromPct(1280, 720, DefaultSafeAreaPct)}
	panel := guestKeyboardPanel(screen)
	for machine, codes := range map[string][]byte{"c64": c64, "spectrum": zx} {
		k := newGuestKeyboard(machine)
		expected := map[byte]bool{}
		for _, code := range codes {
			expected[code] = true
		}
		for row, keys := range k.rows() {
			for col, key := range keys {
				r := k.keyRect(panel, row, col)
				if !r.In(panel) || r.Empty() {
					t.Fatalf("%s %s outside keyboard %v", machine, key.label, r)
				}
				hit := k.point(screen, r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2)
				if key.label == "RESTORE" {
					if hit {
						t.Fatal("RESTORE has no HID switch")
					}
					continue
				}
				if !hit || k.row != row || k.col != col {
					t.Fatalf("%s %s hit %d,%d", machine, key.label, k.row, k.col)
				}
				if key.usage == guestLock {
					continue
				}
				if !expected[key.usage] {
					t.Fatalf("%s %s duplicate or unknown usage %#x", machine, key.label, key.usage)
				}
				delete(expected, key.usage)
			}
		}
		if len(expected) != 0 {
			t.Fatalf("%s missing keys %#v", machine, expected)
		}
	}
}

func TestGuestKeyboardSpectrumChords(t *testing.T) {
	k := newGuestKeyboard("spectrum")
	if key, mods := k.command(CmdSelect); key != 0x0d || mods != 0 {
		t.Fatalf("J / LOAD = %x + %x", key, mods)
	}
	k.command(CmdUp)
	for range 3 {
		k.command(CmdRight)
	}
	k.command(CmdFilterNext)
	if legend := k.spectrumLegend(k.col, k.rows()[k.row][k.col]); legend != "\"" {
		t.Fatalf("SYMBOL+P legend %q", legend)
	}
	if key, mods := k.command(CmdSelect); key != 0x13 || mods != 1 {
		t.Fatalf("SYMBOL+P = %x + %x", key, mods)
	}
	if key, mods := k.command(CmdSelect); key != 0x13 || mods != 0 {
		t.Fatalf("sticky symbol leaked %x + %x", key, mods)
	}
	k.command(CmdUp)
	k.command(CmdFilterPrev)
	if key, mods := k.command(CmdSelect); key != 0x27 || mods != 2 {
		t.Fatalf("CAPS+0 = %x + %x", key, mods)
	}
	k.command(CmdFilterNext)
	if key, mods := k.command(CmdFilterPrev); key != 0 || mods != 3 || k.sticky != 0 {
		t.Fatalf("extended mode = %x + %x, held %x", key, mods, k.sticky)
	}
}

func TestGuestKeyboardC64NavigationAndLock(t *testing.T) {
	k := newGuestKeyboard("c64")
	k.command(CmdRight) // F5
	k.command(CmdUp)    // F3
	k.command(CmdLeft)  // skip RESTORE
	if key, _ := k.command(CmdSelect); key != 0x4b {
		t.Fatalf("up arrow = %x", key)
	}
	k.command(CmdRight)
	k.command(CmdFilterPrev)
	if key, mods := k.command(CmdSelect); key != 0x3c || mods != 2 {
		t.Fatalf("F4 = %x + %x", key, mods)
	}
	k.focus(2, 1) // SHIFT LOCK
	k.command(CmdSelect)
	k.command(CmdRight)
	for range 2 {
		if key, mods := k.command(CmdSelect); key != 4 || mods != 2 {
			t.Fatalf("locked A = %x + %x", key, mods)
		}
	}
	k.command(CmdLeft)
	k.command(CmdSelect)
	k.command(CmdDown)
	col := k.col
	k.command(CmdDown)
	if key, mods := k.command(CmdSelect); key != 0x2c || mods != 0 {
		t.Fatalf("unlocked space = %x + %x", key, mods)
	}
	k.command(CmdUp)
	if k.col != col {
		t.Fatal("vertical navigation lost the column over space")
	}
	k.command(CmdFilterNext)
	k.command(CmdRight)
	if key, mods := k.command(CmdSelect); key != 0x1d || mods != 4 {
		t.Fatalf("Commodore+Z = %x + %x", key, mods)
	}
}

func TestGuestKeyboardReferenceAndBusy(t *testing.T) {
	k := newGuestKeyboard("spectrum")
	k.Reference = true
	k.command(CmdLeft)
	if k.col != 5 || k.message(Snapshot{}) != "Layout only" || strings.Contains(k.hints(Snapshot{}), "Press") {
		t.Fatal("reference layout did not allow browsing or offered typing")
	}
	for _, cmd := range []Command{CmdFilterPrev, CmdFilterNext, CmdSelect} {
		if key, mods := k.command(cmd); key != 0 || mods != 0 {
			t.Fatal("reference mode issued a tap")
		}
	}
	k.Reference = false
	k.Busy = true
	before := k
	for _, cmd := range []Command{CmdFilterPrev, CmdRight, CmdSelect} {
		if key, mods := k.command(cmd); key != 0 || mods != 0 || k != before {
			t.Fatal("busy keyboard admitted another input")
		}
	}
}

func TestGuestKeyboardSpectrumHeading(t *testing.T) {
	dev, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	snap := Snapshot{
		Screen: Screen{Width: 1280, Height: 720}, GuestKeyboard: newGuestKeyboard("spectrum"),
		Affinity: InputGamepad, Prompts: NewPadPrompts(gfx.PromptXbox, nil),
	}
	snap.Session.LoadTape = true
	for model, want := range map[string]string{
		"":                    "ZX SPECTRUM",
		"ZX Spectrum":         "ZX SPECTRUM",
		"48K":                 "ZX SPECTRUM 48K",
		"128K/+2":             "ZX SPECTRUM 128K/+2",
		"ZX Spectrum 128K/+2": "ZX SPECTRUM 128K/+2",
	} {
		snap.GuestKeyboard.Model = model
		labels := map[string]gpuTexture{}
		drawGuestKeyboard(dev, snap, labels, map[string]struct{}{})
		check := func(text string, size, width int) {
			t.Helper()
			key := roomTextKey(rooms.Op{Text: text, Size: size, Face: gfx.WeightBold, MaxW: width})
			if _, ok := labels[key]; !ok {
				t.Errorf("model %q missing %q in keyboard bar", model, text)
			}
			if _, _, w := gfx.UIText(text, size, gfx.WeightBold, 0); w > width {
				t.Errorf("%q needs %d px, only %d available", text, w, width)
			}
		}
		check(want, 25, 350)
		check(snap.GuestKeyboard.message(snap), 20, 299)
		check(snap.GuestKeyboard.hints(snap), 18, 475)
	}
}

func TestGuestKeyboardDrawerLeavesGameVisible(t *testing.T) {
	for _, machine := range []string{"spectrum", "c64"} {
		dev, err := gfx.NewSoftware(1280, 720)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(dev.Close)
		snap := Snapshot{Screen: Screen{Width: 1280, Height: 720}, GuestKeyboard: newGuestKeyboard(machine)}
		snap.Session.MediaSelector, snap.Session.ControlsOpen = true, true
		drawFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{})
		im := dev.Framebuffer()
		if rgba(im, 640, 240) != [4]byte{} {
			t.Fatal("keyboard covered the upper game picture")
		}
		k := snap.GuestKeyboard
		r := k.keyRect(guestKeyboardPanel(snap.Screen), k.row, k.col)
		want := [4]byte{175, 231, 187, 255}
		if machine == "spectrum" {
			want = [4]byte{255, 220, 96, 255}
		}
		p := r.Min.Add(image.Pt(10, 10))
		if got := rgba(im, p.X, p.Y); got != want {
			t.Fatalf("%s focus pixel %v = %v, want %v", machine, p, got, want)
		}
	}
}
