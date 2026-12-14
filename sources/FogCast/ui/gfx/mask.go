package gfx

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

// Mask is coverage, one byte a pixel in rows of W bytes, that DrawMask draws
// in a colour. A mask must not change once drawn: the menu blitter keeps it
// resident.
type Mask struct {
	W, H int
	Pix  []byte
	blit *menudisplay.BlitSource
}

// Bounds is the whole mask.
func (m *Mask) Bounds() image.Rectangle { return image.Rect(0, 0, m.W, m.H) }

// blitSource is the mask as a blitter coverage source, made once so the
// client can keep it resident while the mask lives.
func (m *Mask) blitSource() *menudisplay.BlitSource {
	if m.blit == nil {
		m.blit = &menudisplay.BlitSource{Pix: m.Pix, Stride: m.W, W: m.W, H: m.H, Coverage: true}
	}
	return m.blit
}

// expandAlpha is alpha a scaled by coverage m, as the menu blitter's EXPAND
// forms it.
func expandAlpha(a, m uint8) uint8 { return uint8(uint32(a) * uint32(m) / 255) }

// ExpandMask returns the src part of m as straight-alpha RGBA. Each pixel is
// c with alpha A·m/255, so drawing it source-over gives exactly what DrawMask
// gives. The SDL renderer uploads this form as a texture.
func ExpandMask(m *Mask, src image.Rectangle, c Color) *image.RGBA {
	src = src.Intersect(m.Bounds())
	img := image.NewRGBA(image.Rect(0, 0, src.Dx(), src.Dy()))
	for y := 0; y < src.Dy(); y++ {
		rasterRow(y)
		row := m.Pix[(src.Min.Y+y)*m.W+src.Min.X : (src.Min.Y+y)*m.W+src.Max.X]
		out := img.Pix[y*img.Stride:]
		for x, v := range row {
			out[x*4], out[x*4+1], out[x*4+2], out[x*4+3] = c.R, c.G, c.B, expandAlpha(c.A, v)
		}
	}
	return img
}

// clipMask is the part of a draw of m's src with its top-left at x, y that
// lands inside a w×h target, and where that part lands.
func clipMask(m *Mask, src image.Rectangle, x, y, w, h int) (image.Rectangle, image.Point, bool) {
	if m == nil {
		return image.Rectangle{}, image.Point{}, false
	}
	off := image.Pt(x, y).Sub(src.Min)
	dst := src.Intersect(m.Bounds()).Add(off).Intersect(image.Rect(0, 0, w, h))
	if dst.Empty() {
		return image.Rectangle{}, image.Point{}, false
	}
	return dst.Sub(off), dst.Min, true
}

// expandRows draws the src part of a coverage mask with stride maskStride
// at dst in c, source-over.
func expandRows(pix []byte, stride int, mask []byte, maskStride int, src image.Rectangle, dst image.Point, c Color) {
	for y := 0; y < src.Dy(); y++ {
		rasterRow(y)
		row := mask[(src.Min.Y+y)*maskStride+src.Min.X : (src.Min.Y+y)*maskStride+src.Max.X]
		start := (dst.Y+y)*stride + dst.X*4
		out := pix[start : start+4*len(row)]
		n := expandMaskBlocks(out, row, c)
		row, out = row[n:], out[4*n:]
		for x, v := range row {
			if v == 0 {
				continue
			}
			i := x * 4
			if v == 255 && c.A == 255 {
				out[i], out[i+1], out[i+2], out[i+3] = c.R, c.G, c.B, 255
				continue
			}
			blendOver(out, i, c.R, c.G, c.B, expandAlpha(c.A, v))
		}
	}
}
