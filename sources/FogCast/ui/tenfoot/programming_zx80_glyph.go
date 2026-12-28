package tenfoot

import (
	"strconv"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

// The embedded font lacks several ZX80 block graphics. Each pair gives
// the top and bottom four scanlines of the 8x8 character. In shaded halves
// the checker pattern alternates on each line. See ZX80_GLYPHS in
// build_zx81_openrom.py and openrom/font.txt.
var zx80Graphics = map[string][2]byte{
	"▌": {0xf0, 0xf0}, "▄": {0x00, 0xff}, "▘": {0xf0, 0x00}, "▝": {0x0f, 0x00}, "🮏": {0x00, 0xaa},
	"▒": {0xaa, 0xaa}, "▞": {0x0f, 0xf0}, "▖": {0x00, 0xf0}, "▗": {0x00, 0x0f}, "🮎": {0xaa, 0x00},
}

func (p programmingPanel) drawZX80Graphic(x, y, size int, value string, ink gfx.Color, align int) bool {
	rows, ok := zx80Graphics[value]
	if !ok {
		return false
	}
	scale := max(1, size/8)
	side := 8*scale + 2
	mask := shapeMask("zx80-block-"+value+strconv.Itoa(scale), side, side, func(v *vector.Rasterizer) {
		// Show the cell boundary so a single filled quadrant is unambiguous.
		addRoundRect(v, 0, 0, float32(side), float32(side), 0, false)
		addRoundRect(v, 1, 1, float32(side-2), float32(side-2), 0, true)
		for row := range 8 {
			bits := rows[row/4]
			if bits == 0xaa && row%2 != 0 {
				bits = 0x55
			}
			for col := range 8 {
				if bits&(0x80>>col) != 0 {
					addRoundRect(v, float32(1+col*scale), float32(1+row*scale), float32(scale), float32(scale), 0, false)
				}
			}
		}
	})
	drawShape(p.dev, mask, x-side*(align+1)/2, y-side/2, ink)
	return true
}
