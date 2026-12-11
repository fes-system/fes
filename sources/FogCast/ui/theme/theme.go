// Package theme is the data-driven look for kit fbgrid paint and the
// desktop tenfoot shell. Tokens load from a built-in name or a JSON/TOML
// file. There is no scripted theme VM; derived colours stay in Go.
package theme

import (
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

const (
	NameDefault = "default"
	NamePaper   = "paper"
	NameArcade  = "arcade"
	NameNight   = "night"
	NameRetro   = "retro"
)

// Theme is one complete (or partial) look. Zero-alpha colours and non-positive
// spacing inherit Default when Complete runs. Swap looks by loading a
// different Theme; UI code should not fork on name.
type Theme struct {
	Name string

	Background        gfx.Color
	SofaBackground    gfx.Color
	AttractBackground gfx.Color
	Highlight         gfx.Color
	Flash             gfx.Color
	LabelBar          gfx.Color
	Label             gfx.Color
	Status            gfx.Color
	Header            gfx.Color
	HeaderBar         gfx.Color
	FooterBar         gfx.Color
	Surface           gfx.Color
	Raised            gfx.Color
	Text              gfx.Color
	Secondary         gfx.Color
	Divider           gfx.Color
	Accent            gfx.Color
	OnAccent          gfx.Color
	CoverFrame        gfx.Color
	CoverFrameWidth   int
	// BackgroundEnd is where a room's background gradient ends; zero
	// alpha means a flat Background. BevelLight and BevelDark edge raised
	// panels (zero alpha inherits Raised and Divider). HighlightEnd is the
	// far end of the selection bar (zero alpha: a flat Highlight).
	BackgroundEnd gfx.Color
	BevelLight    gfx.Color
	BevelDark     gfx.Color
	HighlightEnd  gfx.Color
	// Vignette is the edge-darken colour. VignetteA is peak alpha at the
	// outer stage edge (0 disables). Zero-alpha Vignette inherits Default.
	Vignette  gfx.Color
	VignetteA int
	// Bezel is the optional thin TV-ish frame. BezelWidth 0 hides it.
	Bezel      gfx.Color
	BezelWidth int
	// Cabinet is the optional focus-only hardware/bezel fill. CabinetWidth 0
	// leaves focus art unframed beyond the existing highlight ring.
	Cabinet      gfx.Color
	CabinetWidth int
	// Transition is none, curtain, wipe, or glitch. Empty inherits Default
	// (curtain) in Complete. "none" is an honest no-op overlay.
	Transition string
	// AudioChrome enables kit edge chrome. Built-ins stay false. A measured
	// level file or test injector drives the bars; otherwise attract may
	// use a labeled idle pulse. This is not FPGA HDMI audio.
	AudioChrome bool

	Pad     int
	Gap     int
	Border  int
	HeaderH int
	FooterH int
	// HeaderScale, LabelScale and StatusScale are legacy size multipliers.
	// TitlePx / BodyPx / CaptionPx / StatusPx prefer the matching *_px token
	// when it is set; otherwise they map 8*scale (the former DebugText glyph
	// height) so older theme JSON that only set *scale keeps that hierarchy.
	// A theme with no type tokens at all inherits Default's pixel roles.
	// TitleBold (default true on built-ins) selects the embedded Go Bold
	// face for the title role. HeaderBold follows TitleBold when unset.
	// Body, caption, and status stay Regular unless the matching *_bold
	// token is set. There is no font-family picker, italic, or medium.
	HeaderScale int
	LabelScale  int
	StatusScale int
	TitleSize   int
	BodySize    int
	CaptionSize int
	StatusSize  int
	TitleBold   bool
	HeaderBold  bool
	BodyBold    bool
	CaptionBold bool
	StatusBold  bool
	// TitleFace and BodyFace name the UI faces (regular, bold, pixel,
	// terminal) for the title and header roles and for the body, caption
	// and status roles. Empty keeps the *_bold choice.
	TitleFace string
	BodyFace  string

	titleBoldSet   bool
	headerBoldSet  bool
	bodyBoldSet    bool
	captionBoldSet bool
	statusBoldSet  bool
	vignetteASet   bool
	audioChromeSet bool

	Systems map[string]gfx.Color
	// Classes are the accent colours of the core classes (computers,
	// consoles, handhelds, arcade, utilities) on system marks and
	// generated box art.
	Classes map[string]gfx.Color
}

// Default is today's kit cover-grid look. SofaBackground and AttractBackground
// keep the desktop shell's existing clears.
func Default() Theme {
	return Theme{
		Name:              NameDefault,
		Background:        gfx.RGB(16, 16, 24),
		SofaBackground:    gfx.RGB(12, 14, 20),
		AttractBackground: gfx.RGB(8, 8, 12),
		Highlight:         gfx.RGB(255, 220, 0),
		Flash:             gfx.RGB(255, 255, 255),
		LabelBar:          gfx.RGB(8, 8, 12),
		Label:             gfx.RGB(236, 240, 248),
		Status:            gfx.RGB(236, 240, 248),
		Header:            gfx.RGB(236, 240, 248),
		HeaderBar:         gfx.RGB(16, 16, 24),
		FooterBar:         gfx.RGB(16, 16, 24),
		Surface:           gfx.RGB(255, 252, 245),
		Raised:            gfx.RGB(233, 230, 220),
		Text:              gfx.RGB(36, 54, 49),
		Secondary:         gfx.RGB(83, 98, 90),
		Divider:           gfx.RGB(206, 207, 192),
		Accent:            gfx.RGB(35, 90, 70),
		OnAccent:          gfx.RGB(252, 252, 243),
		CoverFrame:        gfx.Color{},
		CoverFrameWidth:   0,
		Vignette:          gfx.RGB(0, 0, 0),
		VignetteA:         96,
		Bezel:             gfx.RGB(255, 220, 0),
		BezelWidth:        0,
		vignetteASet:      true,
		Cabinet:           gfx.Color{},
		CabinetWidth:      0,
		Transition:        "curtain",
		Pad:               16,
		Gap:               8,
		Border:            4,
		HeaderH:           36,
		FooterH:           28,
		HeaderScale:       2,
		LabelScale:        1,
		StatusScale:       2,
		TitleSize:         20,
		BodySize:          13,
		CaptionSize:       12,
		StatusSize:        14,
		TitleBold:         true,
		HeaderBold:        true,
		titleBoldSet:      true,
		headerBoldSet:     true,
		bodyBoldSet:       true,
		captionBoldSet:    true,
		statusBoldSet:     true,
		audioChromeSet:    true,
		Systems:           defaultSystems(),
	}
}

// Arcade is a high-contrast alternate: magenta highlight, crimson fill,
// thick cover frame. It is meant to be obviously different on the kit grid.
func Arcade() Theme {
	bg := gfx.RGB(26, 0, 8)
	return Theme{
		Name:              NameArcade,
		Background:        bg,
		SofaBackground:    bg,
		AttractBackground: gfx.RGB(16, 0, 6),
		Highlight:         gfx.RGB(255, 0, 170),
		Flash:             gfx.RGB(0, 255, 240),
		LabelBar:          gfx.RGB(64, 0, 24),
		Label:             gfx.RGB(255, 240, 220),
		Status:            gfx.RGB(255, 240, 220),
		Header:            gfx.RGB(255, 240, 220),
		HeaderBar:         gfx.RGB(255, 51, 0),
		FooterBar:         gfx.RGB(255, 34, 0),
		Surface:           gfx.RGB(42, 0, 16),
		Raised:            gfx.RGB(64, 0, 24),
		Text:              gfx.RGB(255, 240, 220),
		Secondary:         gfx.RGB(255, 196, 176),
		Divider:           gfx.RGB(128, 0, 64),
		Accent:            gfx.RGB(255, 0, 170),
		OnAccent:          gfx.RGB(255, 255, 255),
		CoverFrame:        gfx.RGB(255, 230, 0),
		CoverFrameWidth:   3,
		Vignette:          gfx.RGB(0, 0, 0),
		VignetteA:         110,
		Bezel:             gfx.RGB(255, 230, 0),
		BezelWidth:        2,
		vignetteASet:      true,
		Cabinet:           gfx.RGB(42, 0, 16),
		CabinetWidth:      8,
		Transition:        "glitch",
		Pad:               16,
		Gap:               8,
		Border:            6,
		HeaderH:           36,
		FooterH:           28,
		HeaderScale:       2,
		LabelScale:        1,
		StatusScale:       2,
		TitleSize:         22,
		BodySize:          13,
		CaptionSize:       12,
		StatusSize:        15,
		TitleBold:         true,
		HeaderBold:        true,
		titleBoldSet:      true,
		headerBoldSet:     true,
		bodyBoldSet:       true,
		captionBoldSet:    true,
		statusBoldSet:     true,
		audioChromeSet:    true,
		Systems: map[string]gfx.Color{
			"pong":      gfx.RGB(57, 255, 20),
			"megadrive": gfx.RGB(255, 140, 0),
			"snes":      gfx.RGB(191, 64, 191),
			"default":   gfx.RGB(255, 85, 119),
		},
	}
}

// Night is a cool dark alternate: cyan-blue highlight, near-black fill.
func Night() Theme {
	bg := gfx.RGB(5, 7, 12)
	return Theme{
		Name:              NameNight,
		Background:        bg,
		SofaBackground:    bg,
		AttractBackground: gfx.RGB(3, 5, 8),
		Highlight:         gfx.RGB(61, 184, 255),
		Flash:             gfx.RGB(232, 244, 255),
		LabelBar:          gfx.RGB(10, 16, 24),
		Label:             gfx.RGB(220, 230, 240),
		Status:            gfx.RGB(220, 230, 240),
		Header:            gfx.RGB(220, 230, 240),
		HeaderBar:         gfx.RGB(10, 32, 64),
		FooterBar:         gfx.RGB(10, 32, 64),
		Surface:           gfx.RGB(10, 16, 24),
		Raised:            gfx.RGB(18, 28, 42),
		Text:              gfx.RGB(220, 230, 240),
		Secondary:         gfx.RGB(148, 170, 192),
		Divider:           gfx.RGB(36, 56, 84),
		Accent:            gfx.RGB(61, 184, 255),
		OnAccent:          gfx.RGB(8, 16, 24),
		CoverFrame:        gfx.RGB(61, 184, 255),
		CoverFrameWidth:   2,
		Vignette:          gfx.RGB(0, 0, 0),
		VignetteA:         128,
		Bezel:             gfx.RGB(61, 184, 255),
		BezelWidth:        2,
		vignetteASet:      true,
		Cabinet:           gfx.RGB(8, 16, 24),
		CabinetWidth:      6,
		Transition:        "wipe",
		Pad:               16,
		Gap:               8,
		Border:            4,
		HeaderH:           36,
		FooterH:           28,
		HeaderScale:       2,
		LabelScale:        1,
		StatusScale:       2,
		TitleSize:         20,
		BodySize:          13,
		CaptionSize:       12,
		StatusSize:        14,
		TitleBold:         true,
		HeaderBold:        true,
		titleBoldSet:      true,
		headerBoldSet:     true,
		bodyBoldSet:       true,
		captionBoldSet:    true,
		statusBoldSet:     true,
		audioChromeSet:    true,
		Systems: map[string]gfx.Color{
			"pong":      gfx.RGB(200, 160, 40),
			"megadrive": gfx.RGB(40, 90, 160),
			"snes":      gfx.RGB(160, 70, 90),
			"default":   gfx.RGB(70, 90, 130),
		},
	}
}

// Paper is the warm-paper FES look shared with modern Lua rooms.
func Paper() Theme {
	t := Default()
	t.Name = NamePaper
	t.Background = gfx.RGB(244, 240, 232)
	t.SofaBackground = gfx.RGB(244, 240, 232)
	t.AttractBackground = gfx.RGB(233, 230, 220)
	t.Highlight = gfx.RGB(35, 90, 70)
	t.Flash = gfx.RGB(252, 252, 243)
	t.LabelBar = gfx.RGB(255, 252, 245)
	t.Label = gfx.RGB(36, 54, 49)
	t.Status = gfx.RGB(36, 54, 49)
	t.Header = gfx.RGB(36, 54, 49)
	t.HeaderBar = gfx.RGB(233, 230, 220)
	t.FooterBar = gfx.RGB(233, 230, 220)
	t.Bezel = gfx.RGB(35, 90, 70)
	return t
}

// Retro is the late-90s front-end look: a dithered navy-to-indigo field,
// grey bevelled panels, white and pale-cyan text, a yellow-to-orange
// selection bar and the pixel faces, sized for a 2× pixel grid.
func Retro() Theme {
	t := Default()
	t.Name = NameRetro
	t.Background = gfx.RGB(16, 20, 64)
	t.BackgroundEnd = gfx.RGB(40, 24, 96)
	t.SofaBackground = gfx.RGB(16, 20, 64)
	t.AttractBackground = gfx.RGB(8, 8, 16)
	t.Highlight = gfx.RGB(255, 214, 64)
	t.HighlightEnd = gfx.RGB(255, 140, 32)
	t.Flash = gfx.RGB(240, 240, 250)
	t.LabelBar = gfx.RGB(8, 8, 16)
	t.Label = gfx.RGB(240, 240, 250)
	t.Status = gfx.RGB(240, 240, 250)
	t.Header = gfx.RGB(240, 240, 250)
	t.HeaderBar = gfx.RGB(8, 8, 16)
	t.FooterBar = gfx.RGB(8, 8, 16)
	t.Surface = gfx.RGB(150, 150, 166)
	t.Raised = gfx.RGB(150, 150, 166)
	t.BevelLight = gfx.RGB(214, 214, 226)
	t.BevelDark = gfx.RGB(70, 70, 90)
	t.Text = gfx.RGB(240, 240, 250)
	t.Secondary = gfx.RGB(150, 220, 255)
	t.Divider = gfx.RGB(150, 220, 255)
	t.Accent = gfx.RGB(255, 214, 64)
	t.OnAccent = gfx.RGB(8, 8, 16)
	t.Bezel = gfx.RGB(150, 220, 255)
	t.Transition = "wipe"
	t.TitleSize = 16
	t.BodySize = 16
	t.CaptionSize = 16
	t.StatusSize = 16
	t.TitleFace = gfx.WeightPixel.String()
	t.BodyFace = gfx.WeightTerminal.String()
	return t
}

func defaultClasses() map[string]gfx.Color {
	return map[string]gfx.Color{
		"computers": gfx.RGB(32, 160, 160),
		"consoles":  gfx.RGB(208, 56, 56),
		"handhelds": gfx.RGB(64, 176, 80),
		"arcade":    gfx.RGB(200, 64, 200),
		"utilities": gfx.RGB(150, 150, 166),
	}
}

func defaultSystems() map[string]gfx.Color {
	return map[string]gfx.Color{
		"pong":      gfx.RGB(196, 148, 36),
		"megadrive": gfx.RGB(44, 96, 156),
		"snes":      gfx.RGB(156, 52, 60),
		"default":   gfx.RGB(84, 76, 132),
	}
}

// Builtin returns a built-in theme. Empty and "default" are today's look.
// Pack aliases classic / neon / sofa-dim select the same tokens as
// default / arcade / night.
func Builtin(name string) (Theme, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", NameDefault, PackClassic:
		return Default(), true
	case NamePaper, "paper-light":
		return Paper(), true
	case NameArcade, PackNeon:
		return Arcade(), true
	case NameNight, PackSofaDim, "sofa", "sofadim":
		return Night(), true
	case NameRetro:
		return Retro(), true
	default:
		return Theme{}, false
	}
}

// Complete fills omitted tokens from Default. It copies Systems so callers
// can mutate the result.
func (t Theme) Complete() Theme {
	d := Default()
	if strings.TrimSpace(t.Name) == "" {
		t.Name = d.Name
	} else {
		t.Name = strings.TrimSpace(t.Name)
	}
	t.Background = completeColor(t.Background, d.Background)
	t.SofaBackground = completeColor(t.SofaBackground, d.SofaBackground)
	t.AttractBackground = completeColor(t.AttractBackground, d.AttractBackground)
	t.Highlight = completeColor(t.Highlight, d.Highlight)
	t.Flash = completeColor(t.Flash, d.Flash)
	t.LabelBar = completeColor(t.LabelBar, d.LabelBar)
	t.Label = completeColor(t.Label, d.Label)
	t.Status = completeColor(t.Status, d.Status)
	t.Header = completeColor(t.Header, d.Header)
	t.HeaderBar = completeColor(t.HeaderBar, d.HeaderBar)
	t.FooterBar = completeColor(t.FooterBar, d.FooterBar)
	t.Surface = completeColor(t.Surface, d.Surface)
	t.Raised = completeColor(t.Raised, d.Raised)
	t.Text = completeColor(t.Text, d.Text)
	t.Secondary = completeColor(t.Secondary, d.Secondary)
	t.Divider = completeColor(t.Divider, d.Divider)
	t.Accent = completeColor(t.Accent, d.Accent)
	t.OnAccent = completeColor(t.OnAccent, d.OnAccent)
	t.CoverFrame = completeColor(t.CoverFrame, d.CoverFrame)
	if t.CoverFrameWidth < 0 {
		t.CoverFrameWidth = d.CoverFrameWidth
	}
	t.Vignette = completeColor(t.Vignette, d.Vignette)
	if !t.vignetteASet {
		t.VignetteA = d.VignetteA
		t.vignetteASet = true
	}
	if t.VignetteA < 0 {
		t.VignetteA = 0
	}
	if t.VignetteA > 255 {
		t.VignetteA = 255
	}
	t.Bezel = completeColor(t.Bezel, d.Bezel)
	if t.BezelWidth < 0 {
		t.BezelWidth = d.BezelWidth
	}
	t.Cabinet = completeColor(t.Cabinet, d.Cabinet)
	if t.CabinetWidth < 0 {
		t.CabinetWidth = d.CabinetWidth
	}
	if strings.TrimSpace(t.Transition) == "" {
		t.Transition = d.Transition
	} else {
		t.Transition = strings.ToLower(strings.TrimSpace(t.Transition))
	}
	if t.Pad <= 0 {
		t.Pad = d.Pad
	}
	if t.Gap <= 0 {
		t.Gap = d.Gap
	}
	if t.Border <= 0 {
		t.Border = d.Border
	}
	if t.HeaderH <= 0 {
		t.HeaderH = d.HeaderH
	}
	if t.FooterH <= 0 {
		t.FooterH = d.FooterH
	}
	// A file that only set *scale must keep ScalePx fallback. A theme with
	// no type tokens at all inherits Default's pixel roles.
	hadTypeTokens := t.HeaderScale > 0 || t.LabelScale > 0 || t.StatusScale > 0 ||
		t.TitleSize > 0 || t.BodySize > 0 || t.CaptionSize > 0 || t.StatusSize > 0
	if t.HeaderScale <= 0 {
		t.HeaderScale = d.HeaderScale
	}
	if t.LabelScale <= 0 {
		t.LabelScale = d.LabelScale
	}
	if t.StatusScale <= 0 {
		t.StatusScale = d.StatusScale
	}
	if !hadTypeTokens {
		t.TitleSize = d.TitleSize
		t.BodySize = d.BodySize
		t.CaptionSize = d.CaptionSize
		t.StatusSize = d.StatusSize
	}
	if !t.titleBoldSet {
		t.TitleBold = d.TitleBold
		t.titleBoldSet = true
	}
	if !t.headerBoldSet {
		t.HeaderBold = t.TitleBold
		t.headerBoldSet = true
	}
	if !t.bodyBoldSet {
		t.BodyBold = d.BodyBold
		t.bodyBoldSet = true
	}
	if !t.captionBoldSet {
		t.CaptionBold = d.CaptionBold
		t.captionBoldSet = true
	}
	if !t.statusBoldSet {
		t.StatusBold = d.StatusBold
		t.statusBoldSet = true
	}
	if !t.audioChromeSet {
		t.AudioChrome = d.AudioChrome
		t.audioChromeSet = true
	}
	t.BevelLight = completeColor(t.BevelLight, t.Raised)
	t.BevelDark = completeColor(t.BevelDark, t.Divider)
	t.TitleFace = completeFace(t.TitleFace)
	t.BodyFace = completeFace(t.BodyFace)
	t.Systems = mergeSystems(d.Systems, t.Systems)
	t.Classes = mergeSystems(defaultClasses(), t.Classes)
	return t
}

// completeFace keeps a known face name and drops anything else.
func completeFace(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if _, ok := gfx.ParseWeight(name); ok {
		return name
	}
	return ""
}

// face is the named face, or the *_bold choice when none is named.
func face(name string, bold bool) gfx.Weight {
	if w, ok := gfx.ParseWeight(name); ok && name != "" {
		return w
	}
	return faceWeight(bold)
}

// TitlePx is the header UI-face size. An explicit title_px wins; otherwise
// the completed header_scale maps through gfx.ScalePx.
func (t Theme) TitlePx() int {
	t = t.Complete()
	if t.TitleSize > 0 {
		return t.TitleSize
	}
	return gfx.ScalePx(t.HeaderScale)
}

// BodyPx is the tile-name UI-face size. An explicit body_px wins; otherwise
// the completed label_scale maps through gfx.ScalePx.
func (t Theme) BodyPx() int {
	t = t.Complete()
	if t.BodySize > 0 {
		return t.BodySize
	}
	return gfx.ScalePx(t.LabelScale)
}

// CaptionPx is the placeholder-lettermark size. caption_px wins, then body_px,
// then label_scale through gfx.ScalePx.
func (t Theme) CaptionPx() int {
	t = t.Complete()
	if t.CaptionSize > 0 {
		return t.CaptionSize
	}
	if t.BodySize > 0 {
		return t.BodySize
	}
	return gfx.ScalePx(t.LabelScale)
}

// StatusPx is the footer UI-face size. An explicit status_px wins; otherwise
// the completed status_scale maps through gfx.ScalePx.
func (t Theme) StatusPx() int {
	t = t.Complete()
	if t.StatusSize > 0 {
		return t.StatusSize
	}
	return gfx.ScalePx(t.StatusScale)
}

func faceWeight(bold bool) gfx.Weight {
	if bold {
		return gfx.WeightBold
	}
	return gfx.WeightRegular
}

// TitleWeight is the UI-face weight for the title role (detail title and
// attract title). Built-ins use Bold.
func (t Theme) TitleWeight() gfx.Weight {
	t = t.Complete()
	return face(t.TitleFace, t.TitleBold)
}

// HeaderWeight is the UI-face weight for chrome headers. It follows
// TitleWeight when header_bold is omitted.
func (t Theme) HeaderWeight() gfx.Weight {
	t = t.Complete()
	return face(t.TitleFace, t.HeaderBold)
}

// BodyWeight is the UI-face weight for tile names and detail meta.
func (t Theme) BodyWeight() gfx.Weight {
	t = t.Complete()
	return face(t.BodyFace, t.BodyBold)
}

// CaptionWeight is the UI-face weight for placeholder lettermarks.
func (t Theme) CaptionWeight() gfx.Weight {
	t = t.Complete()
	return face(t.BodyFace, t.CaptionBold)
}

// StatusWeight is the UI-face weight for footer chrome.
func (t Theme) StatusWeight() gfx.Weight {
	t = t.Complete()
	return face(t.BodyFace, t.StatusBold)
}

// SystemColor is the solid-tile fallback for a catalog system id.
func (t Theme) SystemColor(system string) gfx.Color {
	t = t.Complete()
	key := strings.ToLower(strings.TrimSpace(system))
	if c, ok := t.Systems[key]; ok {
		return c
	}
	if c, ok := t.Systems["default"]; ok {
		return c
	}
	return gfx.RGB(84, 76, 132)
}

// Equal reports whether t and o paint the same after Complete.
func (t Theme) Equal(o Theme) bool {
	t, o = t.Complete(), o.Complete()
	if t.Name != o.Name ||
		t.Background != o.Background ||
		t.SofaBackground != o.SofaBackground ||
		t.AttractBackground != o.AttractBackground ||
		t.Highlight != o.Highlight ||
		t.Flash != o.Flash ||
		t.LabelBar != o.LabelBar ||
		t.Label != o.Label ||
		t.Status != o.Status ||
		t.Header != o.Header ||
		t.HeaderBar != o.HeaderBar ||
		t.FooterBar != o.FooterBar ||
		t.Surface != o.Surface ||
		t.Raised != o.Raised ||
		t.Text != o.Text ||
		t.Secondary != o.Secondary ||
		t.Divider != o.Divider ||
		t.Accent != o.Accent ||
		t.OnAccent != o.OnAccent ||
		t.CoverFrame != o.CoverFrame ||
		t.CoverFrameWidth != o.CoverFrameWidth ||
		t.Vignette != o.Vignette ||
		t.VignetteA != o.VignetteA ||
		t.Bezel != o.Bezel ||
		t.BezelWidth != o.BezelWidth ||
		t.Cabinet != o.Cabinet ||
		t.CabinetWidth != o.CabinetWidth ||
		t.Transition != o.Transition ||
		t.Pad != o.Pad ||
		t.Gap != o.Gap ||
		t.Border != o.Border ||
		t.HeaderH != o.HeaderH ||
		t.FooterH != o.FooterH ||
		t.HeaderScale != o.HeaderScale ||
		t.LabelScale != o.LabelScale ||
		t.StatusScale != o.StatusScale ||
		t.TitleSize != o.TitleSize ||
		t.BodySize != o.BodySize ||
		t.CaptionSize != o.CaptionSize ||
		t.StatusSize != o.StatusSize ||
		t.TitleBold != o.TitleBold ||
		t.HeaderBold != o.HeaderBold ||
		t.BodyBold != o.BodyBold ||
		t.CaptionBold != o.CaptionBold ||
		t.StatusBold != o.StatusBold ||
		t.TitleFace != o.TitleFace ||
		t.BodyFace != o.BodyFace ||
		t.BackgroundEnd != o.BackgroundEnd ||
		t.BevelLight != o.BevelLight ||
		t.BevelDark != o.BevelDark ||
		t.HighlightEnd != o.HighlightEnd ||
		t.AudioChrome != o.AudioChrome {
		return false
	}
	return sameColors(t.Systems, o.Systems) && sameColors(t.Classes, o.Classes)
}

func sameColors(a, b map[string]gfx.Color) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func completeColor(c, fallback gfx.Color) gfx.Color {
	if c.A == 0 {
		return fallback
	}
	return c
}

func mergeSystems(base, overlay map[string]gfx.Color) map[string]gfx.Color {
	out := make(map[string]gfx.Color, len(base)+len(overlay))
	for k, v := range base {
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	for k, v := range overlay {
		if v.A == 0 {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}
