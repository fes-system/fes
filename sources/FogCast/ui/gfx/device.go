// Package gfx is the tenfoot 2D bitmap device.
//
// UI draw helpers talk only to Device. Production sofa runs use the SDL3
// backend (WrapSDLRenderer, build tag sdl3). Software is a CGO-free
// rasterizer for tests and CI. FPGA records the versioned FC2D command
// stream and rasters through Software until a programmed 2D core exists
// (IsStub stays true; see fpga_protocol.md). FPGAStub is the older thin
// Software wrapper without a stream. LinuxFB rasters with Software and
// Present-blits onto a 32bpp Linux framebuffer. DrawText rasterizes the
// embedded Go Regular UI face (no system fonts). DrawTextWeight selects
// Regular or the embedded Go Bold face. DebugText stays the 8×8
// HUD path and FC2D opcode. Recorder is a call-order test double and does
// not draw pixels.
//
// Window creation, events, gamepad, and text input belong to the selected
// native shell or the injected ui/tenfoot.Platform implementation.
package gfx

import "image"

// Texture is an opaque GPU bitmap handle. The zero value is invalid.
type Texture struct {
	id uint64
	w  int
	h  int
}

// Valid reports whether t was created by a Device and has not been zeroed.
func (t Texture) Valid() bool { return t.id != 0 }

// Width returns the texture width in pixels.
func (t Texture) Width() int { return t.w }

// Height returns the texture height in pixels.
func (t Texture) Height() int { return t.h }

// Rect is a destination or source rectangle in logical pixels.
type Rect struct {
	X, Y, W, H float32
}

// Color is a straight (not premultiplied) 8-bit RGBA value. A is 255 for
// opaque fills. A translucent color clears or replaces to its premultiplied
// form, so the kit's session plane blends it correctly over the machine.
type Color struct {
	R, G, B, A uint8
}

// RGB returns an opaque color.
func RGB(r, g, b uint8) Color { return Color{R: r, G: g, B: b, A: 255} }

// RGBA returns a color with explicit alpha.
func RGBA(r, g, b, a uint8) Color { return Color{R: r, G: g, B: b, A: a} }

// BlendMode selects how FillRect composites.
type BlendMode int

const (
	// BlendNone replaces destination pixels with the premultiplied color.
	BlendNone BlendMode = iota
	// BlendAlpha uses source alpha (SDL_BLENDMODE_BLEND on the SDL path).
	BlendAlpha
)

// Device is a high-performance 2D bitmap device.
//
// Lifecycle is BeginFrame, Clear, draws, Present. Textures are created from
// RGBA8 CPU bitmaps and destroyed individually so GPU park can drop covers
// while keeping a preview handle. Backends must not assume a 3D pipeline.
type Device interface {
	BeginFrame()
	Clear(c Color)
	Present()

	CreateRGBA(img *image.RGBA) (Texture, error)
	UpdateRGBA(tex Texture, img *image.RGBA) error
	Destroy(tex Texture)

	FillRect(r Rect, c Color)
	Draw(tex Texture, src *Rect, dst Rect)
	SetBlend(mode BlendMode)

	DebugText(x, y int, text string, scale int)
	// DrawText rasterizes the embedded UI face (Go Regular) at sizePx.
	// Color tints the glyphs. DebugText stays the 8×8 debug HUD path.
	DrawText(x, y int, text string, sizePx int, c Color)
	// DrawTextWeight is DrawText with an explicit Regular or Bold face.
	// WeightRegular matches DrawText. There is no italic or medium face.
	// The text's ink mask (UIText) is drawn with its top-left at x, y.
	DrawTextWeight(x, y int, text string, sizePx int, w Weight, c Color)
	// DrawMask draws the src part of m with its top-left at x, y in c,
	// source-over, with c's alpha scaled by the coverage: A·m/255.
	DrawMask(m *Mask, src image.Rectangle, x, y int, c Color)

	Close()
}

// Weight selects the embedded UI face. Wire value 0 is Regular so existing
// FC2D DrawText streams stay Regular. Pixel and Terminal are the hard-edged
// pixel faces (see PixelGrid).
type Weight uint8

const (
	WeightRegular  Weight = 0
	WeightBold     Weight = 1
	WeightPixel    Weight = 2
	WeightTerminal Weight = 3
)

// NormalizeWeight maps unknown values to Regular.
func NormalizeWeight(w Weight) Weight {
	switch w {
	case WeightBold, WeightPixel, WeightTerminal:
		return w
	}
	return WeightRegular
}

// ParseWeight maps a face name (regular, bold, pixel, terminal) to its
// Weight; ok is false for any other name.
func ParseWeight(name string) (Weight, bool) {
	for _, w := range []Weight{WeightRegular, WeightBold, WeightPixel, WeightTerminal} {
		if w.String() == name {
			return w, true
		}
	}
	return WeightRegular, false
}

func (w Weight) String() string {
	switch NormalizeWeight(w) {
	case WeightBold:
		return "bold"
	case WeightPixel:
		return "pixel"
	case WeightTerminal:
		return "terminal"
	}
	return "regular"
}
