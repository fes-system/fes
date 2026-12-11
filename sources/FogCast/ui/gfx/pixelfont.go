package gfx

import (
	_ "embed"
	"image"
	"image/color"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// The pixel faces are bitmap-era designs shipped as outline TTFs under the
// SIL Open Font License 1.1 (licences beside them in fonts/). They draw
// without anti-aliasing: every pixel is ink or not, which is what keeps them
// crisp when a room lays out on a coarse grid and doubles it.
var (
	//go:embed fonts/PressStart2P-Regular.ttf
	pressStart2PTTF []byte
	//go:embed fonts/VT323-Regular.ttf
	vt323TTF []byte
)

// PixelGrid is the design pixel of each pixel face at size 1: a size that is
// a whole multiple of it lands every design pixel on whole screen pixels.
func PixelGrid(w Weight) int {
	switch NormalizeWeight(w) {
	case WeightPixel:
		return 8
	case WeightTerminal:
		return 16
	}
	return 0
}

// pixelFace draws the runes its font has with hard edges and every other
// rune from fallback, so names in scripts the pixel font lacks still draw.
// Callers serialize use of it, as they do any font.Face.
type pixelFace struct {
	pixel    font.Face
	fallback font.Face
	font     *sfnt.Font
	buf      sfnt.Buffer
}

func newPixelFace(pixel, fallback font.Face, f *sfnt.Font) font.Face {
	return &pixelFace{pixel: pixel, fallback: fallback, font: f}
}

func (f *pixelFace) has(r rune) bool {
	i, err := f.font.GlyphIndex(&f.buf, r)
	return err == nil && i != 0
}

// Close closes the pixel face only: fallback is the shared Regular face.
func (f *pixelFace) Close() error { return f.pixel.Close() }

func (f *pixelFace) Metrics() font.Metrics { return f.pixel.Metrics() }

func (f *pixelFace) Kern(r0, r1 rune) fixed.Int26_6 {
	if f.has(r0) && f.has(r1) {
		return f.pixel.Kern(r0, r1)
	}
	return 0
}

func (f *pixelFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	if !f.has(r) {
		return f.fallback.Glyph(dot, r)
	}
	dr, mask, maskp, advance, ok := f.pixel.Glyph(dot, r)
	if mask != nil {
		mask = hardEdge{mask}
	}
	return dr, mask, maskp, advance, ok
}

func (f *pixelFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	if !f.has(r) {
		return f.fallback.GlyphBounds(r)
	}
	return f.pixel.GlyphBounds(r)
}

func (f *pixelFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) {
	if !f.has(r) {
		return f.fallback.GlyphAdvance(r)
	}
	return f.pixel.GlyphAdvance(r)
}

// hardEdge is a glyph mask with its coverage rounded to ink or none.
type hardEdge struct{ image.Image }

func (h hardEdge) ColorModel() color.Model { return color.Alpha16Model }

func (h hardEdge) At(x, y int) color.Color {
	_, _, _, a := h.Image.At(x, y).RGBA()
	if a >= 0x8000 {
		return color.Alpha16{A: 0xffff}
	}
	return color.Alpha16{}
}
