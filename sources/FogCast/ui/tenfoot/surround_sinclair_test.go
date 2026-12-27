package tenfoot

import (
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestSinclairPanelMarginsAndKeyboardFocus(t *testing.T) {
	const cx = 80
	dev, err := gfx.NewSoftware(2*cx, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	vents := image.Rect(cx-55, 20, cx+55, 170)
	badge := image.Rect(cx-55, 510, cx+55, 700)
	for _, model := range []string{"zx80", "zx81", "ts1000", "ts1500"} {
		for _, right := range []bool{false, true} {
			for _, show := range []bool{false, true} {
				dev.Clear(gfx.Color{})
				drawSinclairPanel(dev, model, cx, right, show)
				img := dev.Framebuffer()
				var hasVents, hasBadge bool
				for y := range img.Rect.Dy() {
					for x := range img.Rect.Dx() {
						if img.RGBAAt(x, y).A == 0 {
							continue
						}
						switch p := image.Pt(x, y); {
						case p.In(vents):
							hasVents = true
						case p.In(badge):
							hasBadge = true
						default:
							t.Fatalf("%s right=%t painted outside the rail or over the cassette at %v", model, right, p)
						}
					}
				}
				if !hasVents || hasBadge != show {
					t.Fatalf("%s right=%t show=%t drew vents=%t badge=%t", model, right, show, hasVents, hasBadge)
				}
			}
		}
	}
}
