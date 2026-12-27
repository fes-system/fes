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
