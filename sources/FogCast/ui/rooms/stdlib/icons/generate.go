//go:build ignore

// generate renders original, 4x supersampled anti-aliased RGBA PNG icons for
// the four v1 computer families (ZX81, ZX Spectrum, Atari ST, Commodore 64).
// Run from repo root:
//
//	go run sources/FogCast/ui/rooms/stdlib/icons/generate.go
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
)

const (
	outW  = 320
	outH  = 200
	scale = 4
	hiW   = outW * scale
	hiH   = outH * scale
)

type canvas struct {
	img *image.NRGBA
}

func newCanvas() *canvas {
	return &canvas{img: image.NewNRGBA(image.Rect(0, 0, hiW, hiH))}
}

func blendOver(dst, src color.NRGBA) color.NRGBA {
	if src.A == 0 {
		return dst
	}
	if src.A == 255 || dst.A == 0 {
		return src
	}
	sa := float64(src.A) / 255.0
	da := float64(dst.A) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return color.NRGBA{}
	}
	r := (float64(src.R)*sa + float64(dst.R)*da*(1-sa)) / outA
	g := (float64(src.G)*sa + float64(dst.G)*da*(1-sa)) / outA
	b := (float64(src.B)*sa + float64(dst.B)*da*(1-sa)) / outA
	return color.NRGBA{
		R: uint8(math.Round(r)),
		G: uint8(math.Round(g)),
		B: uint8(math.Round(b)),
		A: uint8(math.Round(outA * 255)),
	}
}

func (c *canvas) fillInside(x0, y0, x1, y1 float64, inside func(x, y float64) bool, col color.NRGBA) {
	minX := max(0, int(math.Floor(x0*scale)))
	maxX := min(hiW-1, int(math.Ceil(x1*scale)))
	minY := max(0, int(math.Floor(y0*scale)))
	maxY := min(hiH-1, int(math.Ceil(y1*scale)))
	for py := minY; py <= maxY; py++ {
		y := (float64(py) + 0.5) / scale
		for px := minX; px <= maxX; px++ {
			x := (float64(px) + 0.5) / scale
			if !inside(x, y) {
				continue
			}
			cur := c.img.NRGBAAt(px, py)
			c.img.SetNRGBA(px, py, blendOver(cur, col))
		}
	}
}

func inRoundRect(x, y, rx, ry, rw, rh, rad float64) bool {
	if x < rx || x > rx+rw || y < ry || y > ry+rh {
		return false
	}
	if rad <= 0 {
		return true
	}
	cx := math.Max(rx+rad, math.Min(x, rx+rw-rad))
	cy := math.Max(ry+rad, math.Min(y, ry+rh-rad))
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= rad*rad
}

func (c *canvas) roundRect(x, y, w, h, rad float64, col color.NRGBA) {
	c.fillInside(x, y, x+w, y+h, func(px, py float64) bool {
		return inRoundRect(px, py, x, y, w, h, rad)
	}, col)
}

func (c *canvas) roundRectOutlined(x, y, w, h, rad, border float64, fill, outline color.NRGBA) {
	c.roundRect(x-border, y-border, w+2*border, h+2*border, rad+border, outline)
	c.roundRect(x, y, w, h, rad, fill)
}

// shearStripes draws parallel diagonal color stripes clipped to a rounded rectangle.
func (c *canvas) shearStripes(rx, ry, rw, rh, rad, startX, stripeW float64, slope float64, colors []color.NRGBA) {
	for i, col := range colors {
		sx := startX + float64(i)*stripeW
		c.fillInside(rx, ry, rx+rw, ry+rh, func(px, py float64) bool {
			if !inRoundRect(px, py, rx, ry, rw, rh, rad) {
				return false
			}
			shifted := px + (py-ry)*slope
			return shifted >= sx && shifted < sx+stripeW
		}, col)
	}
}

func (c *canvas) circle(cx, cy, r float64, col color.NRGBA) {
	c.fillInside(cx-r, cy-r, cx+r, cy+r, func(px, py float64) bool {
		dx, dy := px-cx, py-cy
		return dx*dx+dy*dy <= r*r
	}, col)
}

func (c *canvas) downsample() *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	const samples = scale * scale
	for y := range outH {
		for x := range outW {
			var r, g, b, a float64
			for dy := range scale {
				for dx := range scale {
					p := c.img.NRGBAAt(x*scale+dx, y*scale+dy)
					pa := float64(p.A)
					r += float64(p.R) * pa
					g += float64(p.G) * pa
					b += float64(p.B) * pa
					a += pa
				}
			}
			avgA := a / samples
			if avgA <= 0.5 {
				out.SetNRGBA(x, y, color.NRGBA{})
				continue
			}
			out.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(r / a)),
				G: uint8(math.Round(g / a)),
				B: uint8(math.Round(b / a)),
				A: uint8(math.Round(avgA)),
			})
		}
	}
	return out
}

func hex(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 255} }

var (
	inkDark    = hex(0x18, 0x22, 0x1F)
	shadowCol  = color.NRGBA{R: 0x14, G: 0x19, B: 0x18, A: 72}
	creamWhite = hex(0xF3, 0xEE, 0xE2)
	crimson    = hex(0xC8, 0x43, 0x3A)
	amberGold  = hex(0xE2, 0xA5, 0x3B)
	forestG    = hex(0x3F, 0x8C, 0x5C)
	slateCyan  = hex(0x4B, 0x8C, 0xA6)
)

// ZX81: sleek black wedge chassis, raised upper hood, cream/red accent bar,
// recessed dark tray, and crisp 4x10 off-white membrane key tiles.
func renderZX81() *image.NRGBA {
	c := newCanvas()
	x, y, w, h := 26.0, 26.0, 268.0, 148.0

	c.roundRect(x+4, y+7, w, h, 14, shadowCol)
	c.roundRectOutlined(x, y, w, h, 12, 4, hex(0x23, 0x2A, 0x29), inkDark)

	// Upper raised hood and bevel line.
	c.roundRect(x+6, y+6, w-12, 52, 8, hex(0x2D, 0x35, 0x34))
	c.roundRect(x+6, y+56, w-12, 4, 2, hex(0x16, 0x1C, 0x1B))
	// Cream and crimson upper deck stripe motif (no brand text).
	c.roundRect(x+18, y+22, 134, 14, 3, creamWhite)
	c.roundRect(x+160, y+22, 90, 14, 3, hex(0x3B, 0x44, 0x42))
	c.roundRect(x+232, y+22, 18, 14, 3, crimson)

	// Recessed membrane keyboard bay.
	kx, ky, kw, kh := x+14, y+68, w-28, 70.0
	c.roundRect(kx, ky, kw, kh, 6, hex(0x14, 0x18, 0x17))

	// 4x10 membrane keys.
	padX, padY := 8.0, 7.0
	gap := 4.0
	cols, rows := 10, 4
	cellW := (kw - 2*padX - gap*float64(cols-1)) / float64(cols)
	cellH := (kh - 2*padY - gap*float64(rows-1)) / float64(rows)
	for r := range rows {
		rowOffset := 0.0
		if r == 1 || r == 2 {
			rowOffset = float64(r) * 2.5
		}
		for col := range cols {
			if r == 3 && col == 9 {
				continue
			}
			wMul := 1.0
			if r == 3 && col == 8 {
				wMul = 2.0 + gap/cellW
			}
			px := kx + padX + float64(col)*(cellW+gap) + rowOffset*(0.4)
			py := ky + padY + float64(r)*(cellH+gap)
			pw := cellW*wMul - 0.5
			if px+pw > kx+kw-padX+2 {
				pw = kx + kw - padX - px
			}
			keyCol := creamWhite
			if r == 3 && col == 0 {
				keyCol = hex(0xD8, 0xD2, 0xC4)
			}
			c.roundRect(px, py, pw, cellH, 2.2, keyCol)
		}
	}
	return c.downsample()
}

// ZX Spectrum: compact dark body, raised rear lip, signature diagonal 4-color
// stripes clipped to lower right, and 4 staggered rows of raised grey rubber keys.
func renderSpectrum() *image.NRGBA {
	c := newCanvas()
	x, y, w, h := 24.0, 28.0, 272.0, 144.0

	c.roundRect(x+4, y+7, w, h, 14, shadowCol)
	c.roundRectOutlined(x, y, w, h, 11, 4, hex(0x22, 0x28, 0x27), inkDark)

	// Subtle brushed top highlight & keyboard surround recess.
	c.roundRect(x+8, y+8, w-16, 28, 5, hex(0x2D, 0x34, 0x33))
	c.roundRect(x+14, y+22, 110, 8, 3, hex(0xE8, 0xE3, 0xD5))

	// Iconic diagonal rainbow corner stripes.
	c.shearStripes(x+4, y+4, w-8, h-8, 8, x+220, 14, 0.72, []color.NRGBA{
		crimson, amberGold, forestG, slateCyan,
	})

	// Recessed rubber keybed (masks upper portion while stripes show lower-right).
	kx, ky, kw, kh := x+12, y+44, w-62, 86.0
	c.roundRect(kx, ky, kw, kh, 6, hex(0x16, 0x1B, 0x1A))

	// 4x10 rubber chiclet keys.
	padX, padY := 7.0, 7.0
	gap := 4.5
	cols, rows := 10, 4
	cellW := (kw - 2*padX - gap*float64(cols-1)) / float64(cols)
	cellH := (kh - 2*padY - gap*float64(rows-1)) / float64(rows)
	for r := range rows {
		for col := range cols {
			px := kx + padX + float64(col)*(cellW+gap)
			py := ky + padY + float64(r)*(cellH+gap)
			pw := cellW
			keyCol := hex(0x6D, 0x7A, 0x77)
			if r == 3 && (col == 0 || col == 9) {
				pw = cellW
				keyCol = hex(0x88, 0x95, 0x92)
			}
			c.roundRect(px, py, pw, cellH, 3.0, hex(0x52, 0x5D, 0x5B))
			c.roundRect(px+1, py+0.5, pw-2, cellH-3, 2.5, keyCol)
		}
	}
	return c.downsample()
}

// Atari ST: light warm-silver sloped wedge, bold dark ventilation louvers across
// top slope, angled F-key row, main keyboard, cursor diamond, and numeric pad.
func renderAtariST() *image.NRGBA {
	c := newCanvas()
	x, y, w, h := 18.0, 26.0, 284.0, 148.0

	c.roundRect(x+4, y+7, w, h, 12, shadowCol)
	c.roundRectOutlined(x, y, w, h, 10, 4, hex(0xDD, 0xD9, 0xCF), inkDark)

	// Front wedge lower apron bevel.
	c.roundRect(x+3, y+h-18, w-6, 15, 5, hex(0xC3, 0xBE, 0xB2))

	// Top rear louver vents strip.
	for i := range 15 {
		vx := x + 44 + float64(i)*14.5
		if i == 7 {
			continue
		}
		c.fillInside(vx-10, y+10, vx+10, y+38, func(px, py float64) bool {
			shifted := px + (py-(y+10))*0.28
			return py >= y+12 && py <= y+36 && shifted >= vx && shifted <= vx+6.5
		}, hex(0x46, 0x52, 0x4D))
	}
	// Small badge accent plate on top-left corner.
	c.roundRect(x+14, y+14, 18, 18, 3, hex(0x6E, 0x79, 0x74))

	// Sloped F-key bar (10 parallelogram-inspired dark grey keys).
	fy := y + 46
	for i := range 10 {
		fx := x + 22 + float64(i)*18.0
		c.fillInside(fx-6, fy, fx+18, fy+14, func(px, py float64) bool {
			shifted := px + (py-fy)*0.32
			return py >= fy && py <= fy+12 && shifted >= fx && shifted <= fx+13.5
		}, hex(0x74, 0x7D, 0x79))
	}

	// Main keyboard + cursor + keypad recessed well.
	kx, ky, kw, kh := x+12, y+63, 184.0, 68.0
	c.roundRect(kx, ky, kw, kh, 4, hex(0x55, 0x5E, 0x5A))
	nx, nw := x+202, 70.0
	c.roundRect(nx, ky, nw, kh, 4, hex(0x55, 0x5E, 0x5A))

	// Main 4 rows + spacebar row.
	keyLight := hex(0xF1, 0xEE, 0xE6)
	keyFunc := hex(0xA8, 0xAE, 0xA9)
	padX, padY, gap := 4.5, 4.5, 3.0
	cols, rows := 12, 4
	cw := (kw - 2*padX - gap*float64(cols-1)) / float64(cols)
	ch := (kh - 2*padY - gap*4) / 4.8
	for r := range rows {
		for col := range cols {
			px := kx + padX + float64(col)*(cw+gap)
			py := ky + padY + float64(r)*(ch+gap)
			colFill := keyLight
			if col == 0 || col == cols-1 {
				colFill = keyFunc
			}
			c.roundRect(px, py, cw, ch, 1.5, colFill)
		}
	}
	// Spacebar + flanking modifier keys.
	sy := ky + padY + 4*(ch+gap)
	sh := kh - padY - (sy - ky)
	c.roundRect(kx+padX, sy, 28, sh, 1.5, keyFunc)
	c.roundRect(kx+padX+31, sy, kw-2*padX-62, sh, 1.5, keyLight)
	c.roundRect(kx+kw-padX-28, sy, 28, sh, 1.5, keyFunc)

	// Keypad + arrow block on the right.
	ncw := (nw - 2*padX - gap*3) / 4
	nch := ch
	for r := range 4 {
		for col := range 4 {
			px := nx + padX + float64(col)*(ncw+gap)
			py := ky + padY + float64(r)*(nch+gap)
			fill := keyLight
			if r == 0 || col == 3 {
				fill = keyFunc
			}
			c.roundRect(px, py, ncw, nch, 1.5, fill)
		}
	}
	c.roundRect(nx+padX, sy, ncw*2+gap, sh, 1.5, keyLight)
	c.roundRect(nx+padX+2*(ncw+gap), sy, ncw, sh, 1.5, keyLight)
	c.roundRect(nx+padX+3*(ncw+gap), sy, ncw, sh, 1.5, keyFunc)

	return c.downsample()
}

// Commodore 64: warm taupe-beige breadbin chassis with lower lip, top vents,
// red power LED, and deep espresso sculpted keyboard + 4 stacked right F-keys.
func renderC64() *image.NRGBA {
	c := newCanvas()
	x, y, w, h := 22.0, 26.0, 276.0, 148.0

	c.roundRect(x+4, y+7, w, h, 18, shadowCol)
	c.roundRectOutlined(x, y, w, h, 16, 4, hex(0xDF, 0xCB, 0xAF), inkDark)

	// Breadbin lower front rounded belly bevel.
	c.roundRect(x+3, y+h-22, w-6, 19, 10, hex(0xC2, 0xAC, 0x8E))
	// Subtle upper lip & 3 horizontal rear vents.
	for i := range 3 {
		vx := x + 22 + float64(i)*72
		c.roundRect(vx, y+13, 56, 5, 2.5, hex(0xA4, 0x8E, 0x72))
	}
	// Badge bar + red power LED.
	c.roundRect(x+22, y+27, 74, 11, 3, hex(0x9E, 0x87, 0x6B))
	c.circle(x+w-30, y+32, 6, hex(0x2A, 0x24, 0x1F))
	c.circle(x+w-30, y+32, 4, hex(0xE0, 0x40, 0x35))

	// Deep recessed keybed.
	kx, ky, kw, kh := x+14, y+48, w-28, 78.0
	c.roundRect(kx, ky, kw, kh, 7, hex(0x9A, 0x83, 0x67))

	// Main brown key area + 4 stacked grey-brown F-keys on right.
	padX, padY, gap := 6.0, 6.0, 3.2
	fW := 24.0
	mainW := kw - 2*padX - fW - 8
	cols, rows := 13, 4
	cw := (mainW - gap*float64(cols-1)) / float64(cols)
	ch := (kh - 2*padY - gap*4) / 4.9
	keyBrown := hex(0x36, 0x2F, 0x2A)
	keyTop := hex(0x4B, 0x42, 0x3B)

	for r := range rows {
		for col := range cols {
			px := kx + padX + float64(col)*(cw+gap)
			py := ky + padY + float64(r)*(ch+gap)
			c.roundRect(px, py, cw, ch, 2.0, keyBrown)
			c.roundRect(px+1, py+0.8, cw-2, ch-2.4, 1.5, keyTop)
		}
	}
	// Spacebar row.
	sy := ky + padY + 4*(ch+gap)
	sh := kh - padY - (sy - ky)
	c.roundRect(kx+padX+cw+gap, sy, mainW-2*(cw+gap), sh, 2.2, keyBrown)
	c.roundRect(kx+padX+cw+gap+1, sy+0.8, mainW-2*(cw+gap)-2, sh-2.4, 1.8, keyTop)

	// Classic 4 stacked grey-brown function keys on the right.
	fx := kx + padX + mainW + 8
	fh := (kh - 2*padY - gap*3) / 4.0
	fDark := hex(0x6D, 0x62, 0x57)
	fLight := hex(0x88, 0x7B, 0x6D)
	for i := range 4 {
		fy := ky + padY + float64(i)*(fh+gap)
		c.roundRect(fx, fy, fW, fh, 2.4, fDark)
		c.roundRect(fx+1.2, fy+1, fW-2.4, fh-3, 1.8, fLight)
	}
	return c.downsample()
}

func main() {
	_, self, _, _ := runtime.Caller(0)
	dir := filepath.Dir(self)
	icons := []struct {
		name string
		fn   func() *image.NRGBA
	}{
		{"zx81.png", renderZX81},
		{"spectrum.png", renderSpectrum},
		{"atari-st.png", renderAtariST},
		{"c64.png", renderC64},
	}
	for _, item := range icons {
		path := filepath.Join(dir, item.name)
		f, err := os.Create(path)
		if err != nil {
			panic(err)
		}
		if err := png.Encode(f, item.fn()); err != nil {
			_ = f.Close()
			panic(err)
		}
		if err := f.Close(); err != nil {
			panic(err)
		}
	}
}
