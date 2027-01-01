package tenfoot

import (
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

// PadPrompts is how one pad's hints are drawn: the glyph for each button
// word a gamepad hint uses ("A", "LB", "GUIDE"). A word it lacks stays a
// word.
type PadPrompts map[string]string

// NewPadPrompts picks a pad's glyphs. A hint names the control FES acts on,
// so each word gets the glyph of the button that sends that control through
// the pad's saved profile: with A and B swapped, "A" is drawn as the pad's
// right-hand face button.
func NewPadPrompts(f gfx.PromptFamily, remap *inputmap.Remapper) PadPrompts {
	buttons := []struct {
		word    string
		code    remoteinput.Code
		control gfx.PromptControl
	}{
		{"A", remoteinput.ButtonA, gfx.PromptSouth},
		{"B", remoteinput.ButtonB, gfx.PromptEast},
		{"X", remoteinput.ButtonX, gfx.PromptWest},
		{"Y", remoteinput.ButtonY, gfx.PromptNorth},
		{"LB", remoteinput.ButtonL, gfx.PromptL},
		{"RB", remoteinput.ButtonR, gfx.PromptR},
		{"SELECT", remoteinput.ButtonSelect, gfx.PromptSelect},
		{"START", remoteinput.ButtonStart, gfx.PromptStart},
	}
	// GUIDE is never remapped, and a hint's D-pad means the whole pad.
	p := PadPrompts{
		"GUIDE": string(gfx.PromptRune(f, gfx.PromptGuide)),
		"D-pad": string(gfx.PromptRune(f, gfx.PromptDPad)),
	}
	for _, want := range buttons {
		// The button that still sends its own control wins over one
		// remapped onto it.
		if remap.Target(want.code) == want.code {
			p[want.word] = string(gfx.PromptRune(f, want.control))
			continue
		}
		for _, b := range buttons {
			if remap.Target(b.code) == want.code {
				p[want.word] = string(gfx.PromptRune(f, b.control))
				break
			}
		}
	}
	return p
}

// apply draws a gamepad hint's button words as p's glyphs.
func (p PadPrompts) apply(hint string) string { return gfx.PromptHint(hint, p) }

// affinityPromptsLocked is the glyph set of the pad in use. While a keyboard
// or mouse owns the hints it is the last pad used: rooms and fixed texts name
// pad buttons whatever was used last, and a pad that sleeps keeps its look.
func (a *App) affinityPromptsLocked() PadPrompts {
	if a.affinity.current.Kind == InputGamepad {
		return a.padPrompts[a.affinity.current.ID]
	}
	for _, used := range a.affinity.recents {
		if p := a.padPrompts[used.ID]; used.Kind == InputGamepad && p != nil {
			return p
		}
	}
	for _, id := range a.padIDsLocked() {
		return a.padPrompts[id]
	}
	return a.lostPadPrompts
}

// padHintLocked draws hint's button words as the affinity pad's glyphs, for
// text built apart from the snapshot's own hints.
func (a *App) padHintLocked(hint string) string { return a.affinityPromptsLocked().apply(hint) }
