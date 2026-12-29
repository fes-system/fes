package tenfoot

import (
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func TestMachineSurroundFollowsPictureIncludingGuestBorder(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	frame := dev.Framebuffer().Bounds()
	for _, s := range []SurroundSnapshot{
		{Machine: "megadrive", Drives: [3]desktopDrive{{"megadrive-cart", "CART"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "n64", Drives: [3]desktopDrive{{"n64-cart", "CART"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "neogeo", Drives: [3]desktopDrive{{"neogeo-cart", "CART"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "psx", Drives: [3]desktopDrive{{"psx-disc", "CD-ROM"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "segacd", Drives: [3]desktopDrive{{"segacd-disc", "MEGA-CD"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "cdi", Drives: [3]desktopDrive{2: {"cdi-disc", "CD-i"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "atari-st", Drives: [3]desktopDrive{{"st-floppy", "A:"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "amiga-1200", Drives: [3]desktopDrive{{"amiga-floppy", "DF0:"}, {"amiga-floppy", "DF1:"}}, Picture: image.Rect(135, 25, 1145, 700)},
		{Machine: "pc386", Drives: [3]desktopDrive{{"pc-35", "A:"}, {"pc-525", "B:"}, {"cd-rom", "CD-ROM"}}, Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "pcxt", Picture: image.Rect(134, 20, 1146, 700)},
		{Machine: "c64", Medium: "d64", Picture: image.Rect(160, 0, 1120, 720)},
		{Machine: "spectrum", Medium: "tape+disk", Picture: image.Rect(160, 0, 1120, 720)},
		{Machine: "c64", Medium: "d64", Picture: image.Rect(255, 88, 1023, 632)},
		{Machine: "spectrum", Medium: "tape", Picture: image.Rect(2, 24, 1145, 720)},
		{Machine: "spectrum", Medium: "disk", Picture: image.Rect(135, 0, 1160, 720)},
		{Machine: "zx80", Medium: "zx81-tape", Picture: image.Rect(160, 0, 1120, 720)},
		{Machine: "zx81", Picture: image.Rect(72, 0, 1208, 720)},
		{Machine: "ts1000", Medium: "zx81-tape", Picture: image.Rect(135, 32, 1145, 690)},
		{Machine: "ts1500", Picture: image.Rect(160, 0, 1120, 720)},
		{Machine: "spectrum-plus3", Medium: "tape+disk", Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "c64c", Medium: "d64", Picture: image.Rect(135, 0, 1145, 720)},
		{Machine: "c64", Picture: image.Rectangle{}},
		{Machine: "spectrum", Picture: image.Rect(-1, 0, 1120, 720)},
		{Machine: "spectrum", Picture: frame},
	} {
		s.Active = true
		drawSurround(dev, Snapshot{Surround: s, Session: SessionSnapshot{HardwareRoom: true}}, nil)
		img := dev.Framebuffer()
		for y := range frame.Dy() {
			for x := range frame.Dx() {
				pixel := rgba(img, x, y)
				if s.Picture.Empty() || !s.Picture.In(frame) || image.Pt(x, y).In(s.Picture) {
					if pixel != [4]uint8{} {
						t.Fatalf("%+v covered picture at %d,%d with %v", s, x, y, pixel)
					}
				} else if pixel[3] != 255 {
					t.Fatalf("%+v has a gap at %d,%d: %v", s, x, y, pixel)
				}
			}
		}
	}
}

func TestMachineSurroundMenuHintFollowsControls(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	s := Snapshot{Surround: SurroundSnapshot{Active: true, Machine: "spectrum", Picture: image.Rect(160, 0, 1120, 720)}}
	for _, available := range []bool{false, true, false} {
		s.Session.HardwareRoom = available
		drawSurround(dev, s, nil)
		if key := rgba(dev.Framebuffer(), 25, 678); (key == [4]uint8{229, 227, 213, 255}) != available {
			t.Fatalf("F12 key %v with controls available=%t", key, available)
		}
	}
}

func TestMachineSurroundCachesArtUntilMediaChanges(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	painter := &revisionPainter{Software: dev}
	cache := gfx.NewFrameCache(painter)
	snap := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: image.Rect(160, 0, 1120, 720)}}
	for _, tc := range []struct {
		machine, medium string
		x, y            int
		ink             [4]uint8
	}{
		{"c64", "d64", 1211, 339, [4]uint8{93, 89, 88, 255}},
		{"spectrum", "tape", 1211, 333, [4]uint8{128, 112, 91, 255}},
		{"spectrum", "disk", 1211, 342, [4]uint8{48, 47, 52, 255}},
		{"spectrum", "tape+disk", 1211, 254, [4]uint8{128, 112, 91, 255}},
		{"spectrum", "tape+disk", 1211, 407, [4]uint8{48, 47, 52, 255}},
		{"c64", "tape+disk", 1211, 254, [4]uint8{128, 112, 91, 255}},
		{"c64", "tape+disk", 1211, 404, [4]uint8{93, 89, 88, 255}},
		{"c64c", "tape+disk", 1211, 254, [4]uint8{128, 112, 91, 255}},
		{"c64c", "tape+disk", 1211, 501, [4]uint8{54, 51, 47, 255}},
	} {
		snap.Surround.Machine = tc.machine
		snap.Surround.Medium = tc.medium
		for range 3 {
			drawSurround(cache, snap, nil)
		}
		img := dev.Framebuffer()
		if got := rgba(img, tc.x, tc.y); got != tc.ink {
			t.Fatalf("%s %s mounted, got %v at %d,%d", tc.machine, tc.medium, got, tc.x, tc.y)
		}
		snap.Surround.Medium = ""
		drawSurround(cache, snap, nil)
		r := painter.revisions
		if n := len(r); r[n-2] != r[n-3] || r[n-1] == r[n-2] {
			t.Fatalf("%s frame revisions %v", tc.medium, r)
		}
		if rgba(dev.Framebuffer(), tc.x, tc.y) == tc.ink {
			t.Fatalf("%s stayed visible on eject", tc.medium)
		}
	}
}
