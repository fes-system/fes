// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

func TestNDSPlayingLayout(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 256, 384))
	colors := [2]color.RGBA{{35, 51, 193, 255}, {173, 27, 17, 255}}
	for i, c := range colors {
		draw.Draw(img, image.Rect(0, 192*i, 256, 192*(i+1)), image.NewUniform(c), image.Point{}, draw.Src)
	}
	for _, size := range []image.Point{{1280, 720}, {1024, 600}, {800, 480}, {640, 360}, {480, 270}} {
		t.Run(fmt.Sprintf("%dx%d", size.X, size.Y), func(t *testing.T) {
			s := Screen{}
			s.Layout(size.X, size.Y)
			s.Safe = insetsFromPct(size.X, size.Y, DefaultSafeAreaPct)
			snap := Snapshot{
				GPUParked: true, Screen: s,
				Session: SessionSnapshot{Title: "Beacon", State: "active", InputState: "attached", HardwareRoom: true},
				Preview: PreviewSnapshot{nds: &ndsPreview{}, Live: true, Image: img, Label: "Click or drag on the lower screen"},
			}
			r := ndsLCDs(s)
			safe := image.Rect(s.contentLeft(), s.contentTop(), s.Width-s.Safe.Right, s.Height-s.Safe.Bottom)
			if r.Empty() || !r.In(safe) || 3*r.Dx() != 2*r.Dy() || r.Dy()%2 != 0 {
				t.Fatal(s, r)
			}
			if size.X == 1280 && (r.Dy() < 600 || r.Min.Y+r.Max.Y != s.Height) {
				t.Fatalf("expected a full-height centered pair, got %v", r)
			}
			b, ok := hardwareRoomButton(snap)
			if !ok || image.Rect(b.X, b.Y, b.X+b.W, b.Y+b.H).Overlaps(r) {
				t.Fatalf("room button %v collides with %v", b, r)
			}
			dev, err := gfx.NewSoftware(size.X, size.Y)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			textures, labels := map[string]gpuTexture{}, map[string]gpuTexture{}
			defer destroyTextures(dev, textures)
			defer destroyTextures(dev, labels)
			for _, hud := range []bool{false, true} {
				snap.DebugHUD = DebugHUDSnapshot{Enabled: hud, Lines: []string{strings.Repeat("long HUD line ", 12), "capture", "frame"}}
				presentFrame(dev, snap, textures, labels, false)
				fb := dev.Framebuffer()
				for y := r.Min.Y; y < r.Max.Y; y++ {
					want := colors[(y-r.Min.Y)/(r.Dy()/2)]
					for x := r.Min.X; x < r.Max.X; x++ {
						if fb.RGBAAt(x, y) != want {
							t.Fatalf("guest covered at %d,%d, HUD %t", x, y, hud)
						}
					}
				}
			}
		})
	}
}

func TestNDSCursorStaysOnTouchPanel(t *testing.T) {
	for _, size := range []image.Point{{1280, 720}, {480, 270}} {
		s := Screen{}
		s.Layout(size.X, size.Y)
		s.Safe = insetsFromPct(size.X, size.Y, DefaultSafeAreaPct)
		dev, err := gfx.NewSoftware(size.X, size.Y)
		if err != nil {
			t.Fatal(err)
		}
		r := ndsLCDs(s)
		lower := r
		lower.Min.Y += r.Dy() / 2
		for _, pt := range []image.Point{{0, 0}, {255, 0}, {0, 191}, {255, 191}, {128, 96}} {
			for _, press := range []bool{false, true} {
				dev.Clear(loungeSurface)
				drawNDSCursor(dev, r, ndsCursor{point: pt, visible: true, pressed: press})
				dev.Present()
				fb := dev.Framebuffer()
				empty := fb.RGBAAt(0, 0)
				hit := false
				// The center of a native pixel maps to the nearest
				// display point even on a window smaller than the LCD.
				x0 := lower.Min.X + (2*pt.X+1)*lower.Dx()/512
				y0 := lower.Min.Y + (2*pt.Y+1)*lower.Dy()/384
				if fb.RGBAAt(x0, y0) != empty {
					t.Fatal("crosshair covered its center", pt)
				}
				for y := 0; y < size.Y; y++ {
					for x := 0; x < size.X; x++ {
						if fb.RGBAAt(x, y) == empty {
							continue
						}
						hit = true
						if !image.Pt(x, y).In(lower) {
							t.Fatalf("pointer %v drew outside lower screen at %d,%d", pt, x, y)
						}
					}
				}
				if !hit {
					t.Fatal("missing cursor", size, pt, press)
				}
			}
		}
		dev.Close()
	}
}

func TestNDSControllerHint(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ndsInputQueue(a)
	check := func(want string) {
		t.Helper()
		got := a.previewSnapshotLocked().Label
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		// drawNDSGuide gives the cue two lines at this width.
		for size := 10; size <= 30; size++ {
			lines := gfx.WrapTextWeight(got, size, 9*size, 2, gfx.WeightBold)
			if strings.Join(lines, " ") != got {
				t.Fatalf("clipped %q at size %d: %q", got, size, lines)
			}
		}
	}
	a.SetPadInfo(2, PadInfo{Player: 2})
	check("Click or drag on the lower screen")
	a.SetPadInfo(1, PadInfo{Player: 1})
	check("R stick aims. RT taps. Guide stops.")
	a.nds.pen.down = true
	check("Click or drag on the lower screen")
	a.nds.pen.down = false
	a.nds.pen.lidOnly = true
	check("Lid closed. Release to open.")
	a.nds.pen.lidOnly = false
	a.SetPadInfo(1, PadInfo{Player: 1, NoGuide: true})
	check("R stick. RT taps. Select+Start stop")
	a.padProfiles["pad"] = inputmap.Profile{SettingsCombo: inputmap.SettingsComboOff}
	a.SetPadInfo(1, PadInfo{Player: 1, GUID: "pad", NoGuide: true})
	check("Right stick aims. RT touches.")
	a.DetachInput(InputGamepad, 1)
	check("Click or drag on the lower screen")
}
