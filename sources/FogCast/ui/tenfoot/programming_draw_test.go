package tenfoot

import (
	"bytes"
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func TestProgrammingKeyboardKeepsTheWholePictureClear(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	labels := map[string]gpuTexture{}
	frame := dev.Framebuffer().Bounds()
	for _, tc := range []struct {
		machine string
		picture image.Rectangle
		valid   bool
	}{
		{"spectrum", image.Rect(320, 0, 960, 480), true},
		{"zx81", image.Rect(280, 0, 1000, 540), true},
		{"c64", image.Rect(256, 0, 1024, 544), true},
		{"spectrum", image.Rect(280, 0, 1000, 540), false},
		{"zx81", image.Rectangle{}, false},
		{"c64", image.Rect(320, 0, 960, 480), false},
	} {
		snap := Snapshot{
			Surround:    SurroundSnapshot{Active: true, Picture: tc.picture},
			Programming: ProgrammingKeyboard{Machine: tc.machine, Model: "128K/+2", Held: [9]uint16{1: 8}, Last: [9]uint16{1: 8}},
		}
		drawSurround(dev, snap, labels)
		img := dev.Framebuffer()
		for y := range frame.Dy() {
			for x := range frame.Dx() {
				got := rgba(img, x, y)
				if !tc.valid || image.Pt(x, y).In(tc.picture) {
					if got != [4]uint8{} {
						t.Fatalf("%s %v covered (%d,%d) with %v", tc.machine, tc.picture, x, y, got)
					}
				} else if got[3] != 255 {
					t.Fatalf("%s gap at (%d,%d): %v", tc.machine, x, y, got)
				}
			}
		}
	}
}

func TestProgrammingCachedFramesMatchFullRepaint(t *testing.T) {
	plain, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	cache := gfx.NewFrameCache(dev)
	labels := map[string]gpuTexture{}
	for _, machine := range []string{"spectrum", "zx81", "c64"} {
		s := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: image.Rect(320, 0, 960, 480)}}
		if machine == "zx81" {
			s.Surround.Picture = image.Rect(280, 0, 1000, 540)
		} else if machine == "c64" {
			s.Surround.Picture = image.Rect(256, 0, 1024, 544)
		}
		s.Programming.Machine = machine
		for i, rows := range [][9]uint16{
			{1: 8}, {}, {1: 2}, {1: 2, 8: guestShiftBit}, {}, {2: 1 << 10}, {},
			{2: 1, 8: guestCtrlBit}, {2: 1, 8: guestAltBit}, {8: 32}, {3: 1 << 11}, {},
		} {
			s.Programming.Held = rows
			if rows != ([9]uint16{}) {
				s.Programming.Last = rows
			}
			drawSurround(cache, s, labels)
			drawSurround(plain, s, map[string]gpuTexture{})
			if !bytes.Equal(plain.Framebuffer().Pix, dev.Framebuffer().Pix) {
				t.Fatalf("%s stale cached keyboard at frame %d", machine, i)
			}
		}
	}
}

func TestProgrammingKeyPressAndReleaseRefreshOnlyChangedFrames(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	painter := &revisionPainter{Software: dev}
	cache := gfx.NewFrameCache(painter)
	labels := map[string]gpuTexture{}
	for _, tc := range []struct {
		machine string
		picture image.Rectangle
		lit     [4]uint8
	}{
		{"spectrum", image.Rect(320, 0, 960, 480), [4]uint8{255, 226, 101, 255}},
		{"zx81", image.Rect(280, 0, 1000, 540), [4]uint8{255, 204, 94, 255}},
		{"c64", image.Rect(256, 0, 1024, 544), [4]uint8{255, 215, 106, 255}},
	} {
		snap := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: tc.picture}}
		panel := programmingPanel{machine: tc.machine}
		col := 9
		if tc.machine == "c64" {
			col = 10
		}
		r := panel.keyRect(tc.picture.Max.Y, 1, col) // P
		k := &snap.Programming
		k.Machine = tc.machine
		k.Last = [9]uint16{1: 8}
		k.Pressed = k.Last // a tap already released between frames
		drawSurround(cache, snap, labels)
		k.Held, k.Pressed = k.Last, [9]uint16{}
		drawSurround(cache, snap, labels)
		img := dev.Framebuffer()
		x := r.Min.X + 36
		if got := rgba(img, x, r.Max.Y+1); got != tc.lit {
			t.Fatalf("%s P did not move down and light on press: %v", tc.machine, got)
		}
		k.Held = [9]uint16{}
		drawSurround(cache, snap, labels)
		drawSurround(cache, snap, labels)
		if got := rgba(img, x, r.Max.Y+1); got == tc.lit || rgba(img, x, r.Max.Y-1) != tc.lit || rgba(img, x, r.Min.Y+10) == tc.lit {
			t.Fatalf("%s P did not return to a last-key outline", tc.machine)
		}
		rev := painter.revisions[len(painter.revisions)-4:]
		if rev[0] != rev[1] || rev[1] == rev[2] || rev[2] != rev[3] {
			t.Fatalf("%s tap, hold, release, idle frame revisions %v", tc.machine, rev)
		}
	}
}
