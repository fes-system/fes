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
	Disks                 bool
}

func (a *App) surroundPadLocked(machine string) SurroundPad {
	var hint SurroundPad
	if !a.needsSessionDisplayLocked() || a.sessionKeypadLocked() {
		return hint
	}
	info := PadInfo{}
	if len(a.pads) > 0 {
		info = a.pads[a.padIDsLocked()[0]]
	}
	// With no identity the kit may be receiving input from a remote pad.
	// Use the logical Select name until a physical controller is identified.
	hint.Disks = a.sessionLiveMediaOfferedLocked() && desktopProfiles[machine].family == "amiga"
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
	hint.Menu = label("SELECT")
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

func drawHoldKey(dev gfx.Device, cx, top, width int, key string) {
	ink, light := gfx.RGB(28, 30, 35), gfx.RGB(229, 227, 213)
	drawRoundRect(dev, image.Rect(cx-width/2, top, cx+width/2, top+42), 5, ink)
	caseLegend(dev, cx, top+16, "HOLD 1s", min(13, width/6), light)
	caseLegend(dev, cx, top+35, key, legendSize(key, 18, width-12), gfx.RGB(255, 215, 107))
}

func drawPadGuide(dev gfx.Device, cx int, p SurroundPad) {
	if p.Menu != "" {
		drawHoldKey(dev, cx, 186, 104, p.Menu)
		label := "MENU"
		if p.Disks {
			label = "DISKS"
		}
		drawRoundRect(dev, image.Rect(cx-52, 232, cx+52, 259), 4, gfx.RGB(28, 30, 35))
		caseLegend(dev, cx, 252, label, 15, gfx.RGB(242, 240, 229))
	}
	if p.Player != 1 {
		return
	}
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
