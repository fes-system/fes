// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"image"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// Only the paired launcher has this preview. Keep all chrome outside the
// two LCDs. Only the local gamepad pointer overlays the lower LCD.
func drawNDSPlaying(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture) {
	dev.Clear(loungeBackground)
	used := map[string]struct{}{}
	s := snap.Screen
	r := ndsLCDs(s)
	if r.Empty() {
		loungeLine(dev, labels, used, s.contentLeft()+16, s.contentTop()+8, s.contentWidth()-32, 16, true, loungeText, "Enlarge the window to play")
	} else if !snap.OSK.Open && !snap.TapePicker.Open {
		fillRoundRect(dev, r.Inset(-8), 8, loungeText)
		tex, ok := sessionPreviewTexture(dev, snap, textures)
		if ok {
			drawGPU(dev, tex, float32(r.Min.X), float32(r.Min.Y), float32(r.Dx()), float32(r.Dy()))
			if snap.Preview.cursor.visible && !snap.Session.Stopping {
				drawNDSCursor(dev, r, snap.Preview.cursor)
			}
		}
		drawNDSGuide(dev, snap, labels, used, r, ok)
	}
	drawHardwareRoomButton(dev, snap, labels, used)
	drawTapePicker(dev, snap, labels, used)
	drawOSK(dev, snap, labels, used)
	dropUnusedLabels(labels, used)
	dev.Present()
}

func drawNDSGuide(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, r image.Rectangle, video bool) {
	s := snap.Screen
	top, bottom := s.contentTop(), s.contentTop()+s.contentHeight()
	if b, ok := hardwareRoomButton(snap); ok {
		bottom = b.Y - 6
	}
	left := s.contentLeft() + 16
	size := max(10, min(30, (bottom-top)/25, (r.Min.X-left-16)/15))
	x := max(left, r.Min.X-19*size)
	w := min(16*size, r.Min.X-x-size)
	line := func(y, n int, bold bool, c gfx.Color, text string) {
		loungeLine(dev, labels, used, x, y, w, n, bold, c, text)
	}
	title := strings.TrimSpace(snap.Session.Title)
	if title == "" {
		title = snap.Session.GameID
	}
	status := "Playing"
	switch {
	case snap.Session.Stopping:
		status = "Stopping"
	case !video:
		status = "Waiting for video"
	case snap.Session.InputState != "attached":
		status = "Connecting controls"
	}
	right := s.contentLeft() + s.contentWidth() - r.Max.X
	cue := snap.Preview.Label
	if !video || snap.Session.Stopping {
		cue = ""
	}
	// Place the pen hint beside the lower LCD when there is space. Otherwise
	// keep it with the keyboard guide, above the room button.
	rows := 21
	beside := right >= 11*size
	if !beside && cue != "" {
		rows += 3
	}
	y := top + max(0, (bottom-top-rows*size)/2)
	line(y, size, true, loungeAccent, "Nintendo DS")
	line(y+size*3/2, 2*size, true, loungeText, title)
	line(y+4*size, size, false, loungeSecondary, status)
	y += 6 * size
	if cue != "" {
		cx, cy, cw := x, y, 9*size
		if beside {
			mid := r.Min.Y + 3*r.Dy()/4
			cx, cy = r.Max.X+2*size, mid-size*5/4
			fillRectI(dev, image.Rect(r.Max.X+8, mid, cx-size/2, mid+2), loungeDivider)
		} else {
			y += size * 3
		}
		for _, text := range gfx.WrapTextWeight(cue, size, cw, 2, gfx.WeightBold) {
			loungeLine(dev, labels, used, cx, cy, cw, size, true, loungeAccent, text)
			cy += size * 5 / 4
		}
	}
	// The HUD temporarily replaces the shortcuts. Its text can be much
	// wider than this column and must never cover the touch screen.
	if snap.DebugHUD.Enabled && len(snap.DebugHUD.Lines) > 0 {
		for _, text := range snap.DebugHUD.Lines {
			if y+2*size > bottom {
				break
			}
			line(y, size, false, loungeText, text)
			y += size * 3 / 2
		}
		return
	}
	if bottom-y >= 17*size {
		line(y, size, true, loungeAccent, "Keyboard")
		y += size * 2
	}
	keys := [][2]string{
		{"Arrow keys", "D-pad"}, {"Z  X  C  V", "A  B  X  Y"}, {"Q  E", "L  R"},
		{"Tab", "Start"}, {"Shift", "Select"}, {"L", "Close lid"}, {"M", "Blow"}, {"Backspace", "Stop game"},
	}
	keyW := w / 2
	n := size * 9 / 10
	step := min(size*2, (bottom-y)/len(keys))
	for i, pair := range keys {
		// On very short windows keep Stop available even if the full
		// keyboard guide would overlap the Hardware room button.
		if step < size*3/2 && i != len(keys)-1 {
			continue
		}
		if i == len(keys)-1 && bottom-y >= size*3 {
			y += size
		}
		fillRoundRect(dev, image.Rect(x, y, x+keyW, y+size*3/2), size/4, loungeRaised)
		dx := (keyW - gfx.MeasureTextWeight(pair[0], n, gfx.WeightBold)) / 2
		loungeLine(dev, labels, used, x+max(0, dx), y+size/5, keyW, n, true, loungeText, pair[0])
		loungeLine(dev, labels, used, x+keyW+size, y+size/5, w-keyW-size, size, false, loungeText, pair[1])
		y += step
	}
}

// Keep the target pixel clear. A dark outline and light center remain
// visible on both black and white backgrounds, even at a corner.
func drawNDSCursor(dev gfx.Device, r image.Rectangle, c ndsCursor) {
	r.Min.Y += r.Dy() / 2
	x := r.Min.X + (2*c.point.X+1)*r.Dx()/512
	y := r.Min.Y + (2*c.point.Y+1)*r.Dy()/384
	unit := max(1, r.Dx()/224)
	ink := loungeOnAccent
	gap := 6 * unit
	if c.pressed {
		ink = gfx.RGBA(255, 199, 62, 255)
		gap = 3 * unit
	}
	end := gap + 6*unit
	for _, tick := range []image.Rectangle{
		image.Rect(x-end, y-unit, x-gap, y+unit+1),
		image.Rect(x+gap+1, y-unit, x+end+1, y+unit+1),
		image.Rect(x-unit, y-end, x+unit+1, y-gap),
		image.Rect(x-unit, y+gap+1, x+unit+1, y+end+1),
	} {
		fillRectI(dev, tick.Inset(-unit).Intersect(r), loungeText)
		fillRectI(dev, tick.Intersect(r), ink)
	}
}
