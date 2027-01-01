package tenfoot

import (
	"image"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// SurroundPad holds the physical controls sending each action on the first
// playing port. The fixed-size snapshot remains comparable for frame caching.
type SurroundPad struct {
	Menu, Fire1, Fire2    string
	MouseLeft, MouseRight string
	Player                int
	Hold                  bool // Menu is held, not pressed
}

func (a *App) surroundPadLocked(machine string) SurroundPad {
	var hint SurroundPad
	if !a.needsSessionDisplayLocked() {
		return hint
	}
	info, guide := PadInfo{}, false
	if len(a.pads) > 0 {
		id := a.padIDsLocked()[0]
		info, guide = a.pads[id], a.padHasGuideLocked(id)
	}
	// With no identity the kit may be receiving input from a remote pad.
	// Use the logical Select name until a physical controller is identified.
	remap := a.padRemapLocked(info.GUID)
	prompts := NewPadPrompts(info.Family, remap)
	label := func(word string) string {
		glyph := prompts[word]
		if info.Family == gfx.PromptGeneric {
			for _, src := range padSources {
				if glyph == string(gfx.PromptRune(info.Family, src.control)) {
					return strings.ToUpper(padTargetLabel(src.code))
				}
			}
		}
		return glyph
	}
	switch {
	case guide:
		hint.Menu = label("GUIDE")
	case !a.sessionKeypadLocked():
		hint.Menu, hint.Hold = label("SELECT"), true
	}
	if a.sessionKeypadLocked() {
		return hint
	}
	hint.Fire1 = label("A")
	hint.Fire2 = label("B")
	if info.Player == 1 && desktopProfiles[machine].family == "amiga" {
		hint.Player = 1
		if a.session.CoreMouse {
			hint.MouseLeft = label("LB")
			hint.MouseRight = label("RB")
		}
	}
	return hint
}

// legendSize is the largest bold size up to limit at which text fits width.
func legendSize(text string, limit, width int) int {
	for size := limit; size > 8; size-- {
		if gfx.MeasureTextWeight(text, size, gfx.WeightBold) <= width {
			return size
		}
	}
	return 8
}

// drawPadGuide names the controls of the pad on the first joystick port.
func drawPadGuide(dev gfx.Device, cx int, p SurroundPad) {
	ink := gfx.RGB(34, 37, 42)
	caseLegend(dev, cx, 330, "P1   JOY", 17, ink)
	fillRectI(dev, image.Rect(cx-47, 339, cx+47, 342), gfx.RGB(171, 59, 45))
	caseLegend(dev, cx, 368, "D-PAD", 16, ink)
	for i, row := range []struct{ key, action string }{
		{p.Fire1, "FIRE 1"}, {p.Fire2, "FIRE 2"},
		{p.MouseLeft, "LMB"}, {p.MouseRight, "RMB"},
	} {
		key := row.key
		if key == "" {
			continue
		}
		y := 388 + i*44
		drawRoundRect(dev, image.Rect(cx-52, y, cx+52, y+34), 5, ink)
		if m, _, _ := gfx.UIText(key, legendSize(key, 20, 44), gfx.WeightBold, 0); m != nil {
			caseInk(dev, cx-27, y+(34+m.H)/2, m, gfx.RGB(255, 219, 115))
		}
		caseLegend(dev, cx+21, y+23, row.action, 14, gfx.RGB(241, 241, 231))
	}
}
