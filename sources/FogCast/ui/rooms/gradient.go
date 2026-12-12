package rooms

import (
	"fmt"
	"image"
	"image/color"
	"sync"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

const gradientPrefix = "gradient:"

// maxGradientSide bounds a generated gradient. Rooms draw one on their
// logical grid (640×360 at 1280×720) and let gfx.image scale it, so the
// dither lands on whole doubled pixels.
const maxGradientSide = 1280

var gradientCache struct {
	mu    sync.Mutex
	items map[string]*image.RGBA
}

// bayer4 is the 4×4 ordered-dither matrix, thresholds in sixteenths.
var bayer4 = [4][4]uint8{
	{0, 8, 2, 10},
	{12, 4, 14, 6},
	{3, 11, 1, 9},
	{15, 7, 13, 5},
}

// image.gradient(w, h, top, bottom [, levels]) is a w×h vertical gradient
// from top to bottom in levels flat bands (default 8), each band blended
// into the next with a 4×4 ordered dither instead of a smooth ramp. It is
// built synchronously and shared between rooms, so it draws on frame 1.
func (r *Instance) imageGradient(L *lua.LState) int {
	w, h := L.CheckInt(1), L.CheckInt(2)
	if w < 1 || h < 1 || w > maxGradientSide || h > maxGradientSide {
		L.ArgError(1, fmt.Sprintf("gradient size must be 1..%d on each side", maxGradientSide))
	}
	top, bottom := checkColor(L, 3), checkColor(L, 4)
	levels := L.OptInt(5, 8)
	if levels < 2 || levels > 64 {
		L.ArgError(5, "levels must be 2..64")
	}
	key := fmt.Sprintf("%s%dx%d:%s:%s:%d", gradientPrefix, w, h, FormatHexColor(top), FormatHexColor(bottom), levels)
	im, ud := r.handle(L, key)
	if !im.requested {
		im.requested = true
		im.Img = ditheredGradient(key, w, h, top, bottom, levels)
		im.W, im.H, im.Ready = w, h, true
	}
	L.Push(ud)
	return 1
}

func ditheredGradient(key string, w, h int, top, bottom gfx.Color, levels int) *image.RGBA {
	gradientCache.mu.Lock()
	defer gradientCache.mu.Unlock()
	if img := gradientCache.items[key]; img != nil {
		return img
	}
	band := make([]color.RGBA, levels)
	for i := range band {
		band[i] = color.RGBA{
			R: lerp8(top.R, bottom.R, i, levels-1),
			G: lerp8(top.G, bottom.G, i, levels-1),
			B: lerp8(top.B, bottom.B, i, levels-1),
			A: lerp8(top.A, bottom.A, i, levels-1),
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	steps := (levels - 1) * 16
	for y := 0; y < h; y++ {
		// pos is this row's place along the ramp in sixteenths of a band.
		pos := 0
		if h > 1 {
			pos = y * steps / (h - 1)
		}
		lo, frac := pos/16, uint8(pos%16)
		// The Bayer pattern repeats every four pixels along a row.
		// Compute one period and double the filled prefix with each copy.
		for x := 0; x < min(w, 4); x++ {
			c := band[lo]
			if frac > bayer4[y&3][x] && lo+1 < levels {
				c = band[lo+1]
			}
			img.SetRGBA(x, y, c)
		}
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for n := 4 * 4; n < len(row); n *= 2 {
			copy(row[n:], row[:n])
		}
	}
	if gradientCache.items == nil {
		gradientCache.items = map[string]*image.RGBA{}
	}
	if len(gradientCache.items) >= 32 {
		clear(gradientCache.items)
	}
	gradientCache.items[key] = img
	return img
}

func lerp8(a, b uint8, i, n int) uint8 {
	if n <= 0 {
		return a
	}
	return uint8((int(a)*(n-i) + int(b)*i + n/2) / n)
}
