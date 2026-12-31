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

// TouchPixelInBottomRect maps a physical 1280x720 HDMI coordinate onto an explicit bottom DS LCD rectangle.
func TouchPixelInBottomRect(bottom image.Rectangle, x, y int) (px, py uint16, ok bool) {
	if bottom.Dx() <= 0 || bottom.Dy() <= 0 {
		return 0, 0, false
	}
	if x < bottom.Min.X || x >= bottom.Max.X || y < bottom.Min.Y || y >= bottom.Max.Y {
		return 0, 0, false
	}
	px = uint16((x - bottom.Min.X) * Width / bottom.Dx())
	py = uint16((y - bottom.Min.Y) * Height / bottom.Dy())
	return px, py, true
}

// TouchPixel maps a physical 1280x720 HDMI coordinate onto the bottom DS LCD.
// Only the bottom LCD has a digitizer. Matches De25NdsTouchPixel in libmister-runtime.
func TouchPixel(picture image.Rectangle, x, y int) (px, py uint16, ok bool) {
	stacked := picture == StackedRect
	if !stacked && picture != SideBySideRect {
		return 0, 0, false
	}
	var bottom image.Rectangle
	if stacked {
		bottom = image.Rect(picture.Min.X, picture.Min.Y+picture.Dy()/2, picture.Max.X, picture.Max.Y)
	} else {
		bottom = image.Rect(picture.Min.X+picture.Dx()/2, picture.Min.Y, picture.Max.X, picture.Max.Y)
	}
	return TouchPixelInBottomRect(bottom, x, y)
}
