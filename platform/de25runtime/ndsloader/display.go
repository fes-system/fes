// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import "image"

const (
	// Width is the native horizontal pixel width of each DS LCD.
	Width = 256
	// Height is the native vertical pixel height of each DS LCD.
	Height = 192
)

var (
	// StackedRect is the 1280x720 destination rectangle for stacked dual LCDs ({400, 0, 480, 720}).
	StackedRect = image.Rect(400, 0, 880, 720)
	// SideBySideRect is the 1280x720 destination rectangle for side-by-side LCDs ({160, 180, 960, 360}).
	SideBySideRect = image.Rect(160, 180, 1120, 540)
)

// TouchPixel maps a physical 1280x720 HDMI coordinate onto the bottom DS LCD.
// Only the bottom LCD has a digitizer. Matches De25NdsTouchPixel in libmister-runtime.
func TouchPixel(picture image.Rectangle, x, y int) (px, py uint16, ok bool) {
	stacked := picture == StackedRect
	if !stacked && picture != SideBySideRect {
		return 0, 0, false
	}
	left := picture.Min.X
	top := picture.Min.Y
	if stacked {
		top += picture.Dy() / 2
	} else {
		left += picture.Dx() / 2
	}
	if x < left || x >= picture.Max.X || y < top || y >= picture.Max.Y {
		return 0, 0, false
	}
	px = uint16((x - left) * Width / (picture.Max.X - left))
	py = uint16((y - top) * Height / (picture.Max.Y - top))
	return px, py, true
}
