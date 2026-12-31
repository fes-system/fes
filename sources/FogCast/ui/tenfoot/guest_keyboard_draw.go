package tenfoot

import (
	"image"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func guestKeyboardPanel(s Screen) image.Rectangle {
	w := min(s.contentWidth(), s.Width*93/100, s.contentHeight()*3)
	x := s.contentLeft() + (s.contentWidth()-w)/2
	bottom := s.Height - max(s.Safe.Bottom, s.Height*4/100)
	return image.Rect(x, bottom-w*390/1190, x+w, bottom)
}

func (k GuestKeyboard) keyRect(panel image.Rectangle, row, col int) image.Rectangle {
	w := panel.Dx()
	left, width, total := k.pitch(row, col)
	inset, gap := w*20/1190, max(1, w*6/1190)
	bed := panel.Inset(inset)
	bed.Min.Y = panel.Min.Y + w*74/1190
	n := len(k.rows())
	return image.Rect(
		bed.Min.X+bed.Dx()*left/total+gap/2,
		bed.Min.Y+bed.Dy()*row/n,
		bed.Min.X+bed.Dx()*(left+width)/total-(gap+1)/2,
		bed.Min.Y+bed.Dy()*(row+1)/n-gap,
	)
}

// Show the alternate legends as soon as the player latches a shift. In
// particular, the quote used by LOAD "" is SYMBOL+P.
func (k GuestKeyboard) spectrumLegend(col int, key guestKey) string {
	if k.sticky == guestCtrlBit && key.usage >= 4 && key.usage <= 29 {
		return [...]string{
			"STOP", "*", "?", "STEP", ">=", "TO", "THEN", "↑", "AT", "-", "+", "=", ".", ",",
			";", "\"", "<=", "<", "NOT", ">", "OR", "/", "<>", "£", "AND", ":",
		}[key.usage-4]
	}
	if key.usage >= 0x1e && key.usage <= 0x27 {
		if k.sticky == guestShiftBit {
			return [...]string{"EDIT", "CAPS LOCK", "TRUE VID", "INV VID", "←", "↓", "↑", "→", "GRAPHICS", "DELETE"}[col]
		}
		if k.sticky == guestCtrlBit && col == 9 {
			return "_"
		}
	}
	return key.legend
}

func (k GuestKeyboard) message(snap Snapshot) string {
	switch {
	case k.Reference:
		return "Layout only"
	case k.Busy:
		return "Sending…"
	case k.Status != "":
		return k.Status
	case k.Machine == "spectrum" && k.sticky == guestCtrlBit:
		return "SYMBOL SHIFT"
	case k.Machine == "spectrum" && k.sticky == guestShiftBit:
		return "CAPS SHIFT"
	}
	var held []string
	if k.lock {
		held = append(held, "SHIFT LOCK")
	} else if k.sticky&guestEitherShift != 0 {
		held = append(held, "SHIFT")
	}
	if k.sticky&guestCtrlBit != 0 {
		held = append(held, "CTRL")
	}
	if k.sticky&guestAltBit != 0 {
		held = append(held, "C=")
	}
	if len(held) != 0 {
		return strings.Join(held, " + ")
	}
	switch snap.Affinity {
	case InputMouse:
		return "Click a key"
	case InputKeyboard:
		if k.Machine == "spectrum" {
			return "[ Caps  ] Symbol"
		}
		if k.Machine == "zx81" {
			return "[ Shift"
		}
		return "[ Shift  ] C="
	}
	if k.Machine == "spectrum" {
		return snap.padHint("LB Caps  RB Symbol")
	}
	if k.Machine == "zx81" {
		return snap.padHint("LB Shift")
	}
	return snap.padHint("LB Shift  RB C=")
}

// Both the media picker and the focused keyboard describe the same second step.
func programmingShortcut(kind InputKind, enabled bool) string {
	key := "F "
	if kind == InputGamepad {
		key = "Y "
	}
	if enabled {
		return key + "Full screen"
	}
	return key + "Programming"
}

func (k GuestKeyboard) hints(snap Snapshot) string {
	if snap.Affinity == InputMouse && !k.ProgrammingAvailable {
		return "Click outside to play"
	}
	hints := "D-pad Move  A Press  B Play"
	if k.Reference {
		hints = "D-pad Move  B Play"
	}
	if snap.Affinity == InputKeyboard {
		hints = "Arrows Move  Enter Press  Esc Play"
		if k.Reference {
			hints = "Arrows Move  Esc Play"
		}
	}
	if k.ProgrammingAvailable {
		hints = "Enter Press  Esc Play  "
		if snap.Affinity == InputGamepad {
			hints = "A Press  B Play  "
		}
		hints += programmingShortcut(snap.Affinity, k.ProgrammingEnabled)
	}
	switchKey := "Tab"
	if snap.Affinity == InputGamepad {
		switchKey = "X"
	}
	if snap.Session.LoadTape {
		hints += "  " + switchKey + " Media"
	} else if k.Setup {
		hints += "  " + switchKey + " Controls"
	}
	return snap.padHint(hints)
}

func (k GuestKeyboard) title() string {
	if k.Machine != "spectrum" {
		if k.Model != "" {
			return k.Model
		}
		if k.Machine == "zx81" {
			return "ZX81"
		}
		return "COMMODORE  64"
	}
	if model := spectrumModelSuffix(k.Model); model != "" {
		return "ZX SPECTRUM " + model
	}
	return "ZX SPECTRUM"
}

// The catalog can supply either a suffix (48K) or a full model name.
func spectrumModelSuffix(model string) string {
	const family = "ZX SPECTRUM"
	if len(model) >= len(family) && strings.EqualFold(model[:len(family)], family) {
		return strings.TrimSpace(model[len(family):])
	}
	return model
}

func drawGuestKeyboard(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	k := snap.GuestKeyboard
	panel := guestKeyboardPanel(snap.Screen)
	if len(k.rows()) == 0 || panel.Empty() {
		return
	}
	px := func(n int) int { return max(1, (n*panel.Dx()+595)/1190) }
	// Use the shared ink masks for labels so unchanged keys survive redraws.
	text := func(rect image.Rectangle, value string, size int, color gfx.Color, align int) {
		t, ok := roomText(labels, used, rooms.Op{Kind: rooms.OpText, Text: value, Size: px(size), Face: gfx.WeightBold, MaxW: rect.Dx()})
		if ok {
			drawMask(dev, t, rect.Min.X+(rect.Dx()-t.w)*(align+1)/2, rect.Min.Y+(rect.Dy()-t.h)/2, color)
		}
	}
	zx := k.Machine == "spectrum" || k.Machine == "zx81"
	shell, edge := gfx.RGB(185, 168, 145), gfx.RGB(34, 31, 33)
	keytop, letters, accent := gfx.RGB(73, 63, 54), gfx.RGB(255, 241, 210), gfx.RGB(175, 231, 187)
	radius := px(7)
	if zx {
		shell, edge = gfx.RGB(32, 33, 39), gfx.RGB(16, 15, 20)
		keytop, letters, accent = gfx.RGB(56, 56, 61), gfx.RGB(246, 247, 238), gfx.RGB(255, 220, 96)
		radius = px(12)
	}
	navy := gfx.RGB(29, 36, 52)
	dev.SetBlend(gfx.BlendAlpha)
	fillRoundRect(dev, panel.Add(image.Pt(px(6), px(8))), px(10), gfx.RGBA(6, 9, 21, 112))
	dev.SetBlend(gfx.BlendNone)
	fillRoundRect(dev, panel, px(10), navy)
	fillRoundRect(dev, panel.Inset(px(3)), px(7), shell)
	bar := panel.Inset(px(8))
	bar.Max.Y = bar.Min.Y + px(52)
	fillRectI(dev, bar, navy)
	bar = bar.Inset(px(14))
	name := bar
	// Reserve the full model width, including "ZX SPECTRUM 128K/+2".
	name.Max.X = name.Min.X + px(350)
	text(name, k.title(), 25, letters, -1)
	message := bar
	message.Min.X = name.Max.X + px(12)
	if k.Status == "" || k.ProgrammingAvailable {
		right := bar
		right.Min.X = right.Max.X - px(475)
		text(right, k.hints(snap), 18, letters, 1)
		message.Max.X = right.Min.X - px(10)
	}
	text(message, k.message(snap), 20, accent, 0)

	for row, keys := range k.rows() {
		for col, key := range keys {
			r := k.keyRect(panel, row, col)
			bg, fg, sub := keytop, letters, gfx.RGB(226, 205, 178)
			label, legend := key.label, key.legend
			if zx {
				sub = gfx.RGB(133, 236, 220)
				if k.Machine == "zx81" {
					legend = zx81Legend(key, k.sticky == guestShiftBit)
				} else {
					legend = k.spectrumLegend(col, key)
				}
				if key.usage >= guestCtrl {
					bg = gfx.RGB(165, 41, 49)
					sub = letters
				}
			} else {
				if key.usage >= 0x3a && key.usage <= 0x40 {
					bg, sub = gfx.RGB(147, 104, 73), letters
				}
				if k.modifiers()&guestEitherShift != 0 {
					switch {
					case key.usage >= 0x1e && key.usage <= 0x26:
						legend = string("!\"#$%&'()"[key.usage-0x1e])
					case key.usage == 0x36:
						legend = "<"
					case key.usage == 0x37:
						legend = ">"
					case key.usage == 0x38:
						legend = "?"
					}
					if legend != "" && key.usage != guestLock && key.usage != 0x29 {
						label, legend = legend, label
					}
				}
			}
			latched := key.usage == guestLock && k.lock || key.usage >= guestCtrl && k.sticky&(1<<(key.usage-guestCtrl)) != 0
			active := row == k.row && col == k.col
			if key.usage == 0 {
				fg = mix(fg, bg, 1, 2)
			} else if active || latched {
				bg, fg, sub = accent, navy, navy
				if active {
					fillRoundRect(dev, r.Inset(-px(2)), radius+px(2), letters)
				}
			}
			fillRoundRect(dev, r.Add(image.Pt(0, px(4))), radius, edge)
			fillRoundRect(dev, r, radius, bg)
			fillRectI(dev, image.Rect(r.Min.X+radius, r.Min.Y, r.Max.X-radius, r.Min.Y+px(2)), lighten(bg, 38))
			fillRectI(dev, image.Rect(r.Min.X+radius, r.Max.Y-px(3), r.Max.X-radius, r.Max.Y), mix(bg, edge, 1, 4))
			size, secondary := 27, 14
			if len([]rune(label)) > 2 {
				size = 16
				if zx {
					size = 18
				}
			}
			if zx && len([]rune(legend)) <= 2 {
				secondary = 20
			}
			if !zx && (key.usage == 0x51 || key.usage == 0x4f) {
				size, secondary = 20, 17
			}
			if legend == "" {
				text(r, label, size, fg, 0)
			} else {
				text(r.Sub(image.Pt(0, px(10))), label, size, fg, 0)
				text(r.Add(image.Pt(0, px(14))), legend, secondary, sub, 0)
			}
		}
	}
}
