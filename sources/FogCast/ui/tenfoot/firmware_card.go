package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// firmwareCardContent is the card's copy for one family.
type firmwareCardContent struct {
	Kicker    string
	Title     string
	Body      []string
	Licence   []string
	Footnote  []string
	Primary   string
	Secondary string
	// LicenceView is the Licence page: notices, sources and licence text.
	LicenceView []string
}

// firmwareCardState is the open card, or the request waiting for the host.
type firmwareCardState struct {
	Open, Loading, FirstUse, LicenceView bool
	Gen                                  int
	Cancel                               context.CancelFunc
	Family, FamilyLabel, CoreID          string
	Content                              firmwareCardContent
	Scroll                               int
}

// FirmwareCardSnapshot is the renderer's copy of the card.
type FirmwareCardSnapshot struct {
	Open        bool
	LicenceView bool
	Scroll      int
	Content     firmwareCardContent
}

type firmwareCardModel struct {
	CoreID, Label string
	// FirmwareFile is the file a user supplies when FES cannot ship the
	// model's firmware, from the core's saved catalog entry. A model with
	// neither this nor bundled firmware gets no card.
	FirmwareFile string
}

// firmwareCardCopy builds the card for a family from the host's bundled
// list. ok is false when the family has no firmware to explain.
func firmwareCardCopy(familyLabel, setupAction string, models []firmwareCardModel, bundled []protocol.BundledFirmware, firstUse bool) (firmwareCardContent, bool) {
	var builtIn []protocol.BundledFirmware
	var builtInLabels, needs []string
	for _, m := range models {
		if fw, ok := bundledForModel(bundled, m); ok {
			builtIn = append(builtIn, fw)
			builtInLabels = append(builtInLabels, m.Label)
			continue
		}
		if file := strings.TrimSpace(m.FirmwareFile); file != "" {
			needs = append(needs, m.Label+" needs "+file+".")
		}
	}
	if len(builtIn) == 0 && len(needs) == 0 {
		return firmwareCardContent{}, false
	}
	c := firmwareCardContent{Kicker: familyLabel + " firmware", Primary: "Close"}
	if firstUse {
		c.Kicker = "First time on the " + familyLabel
		c.Primary = "Continue to " + familyLabel
	}
	switch {
	case len(needs) == 0 && len(builtIn) == 1:
		c.Title = "Built-in firmware: " + builtIn[0].Name
		c.Body = append(c.Body, fmt.Sprintf("The %s starts with %s %s. It comes with FES, so there is nothing to add.", familyLabel, builtIn[0].Name, builtIn[0].Version))
	case len(needs) == 0:
		c.Title = "Built-in firmware"
		c.Body = append(c.Body, "Every "+familyLabel+" model here starts with firmware that comes with FES, so there is nothing to add: "+strings.Join(builtInLabels, ", ")+".")
	case len(builtIn) == 0:
		c.Title = "The " + familyLabel + " needs your firmware"
		c.Body = append(c.Body, "FES can't include this firmware. Put your own file on a USB drive or the SD card, then choose it in "+familyLabel+" › "+setupAction+".")
	default:
		c.Title = "Built-in firmware for most models"
		c.Body = append(c.Body, "Firmware for "+strings.Join(builtInLabels, ", ")+" comes with FES. FES can't include the rest; choose your own file for them in "+familyLabel+" › "+setupAction+".")
	}
	c.Body = append(c.Body, needs...)
	seen := map[string]bool{}
	for _, fw := range builtIn {
		line := "Licence: " + fw.LicenceName + ". " + fw.Notice
		if !seen[line] {
			seen[line] = true
			c.Licence = append(c.Licence, line)
		}
		c.LicenceView = append(c.LicenceView, fw.Name+" "+fw.Version, "Licence: "+fw.LicenceName+" ("+fw.Licence+")", fw.Notice, "Firmware from: "+fw.OriginURL)
		if fw.SourceURL != "" {
			c.LicenceView = append(c.LicenceView, "Source code: "+fw.SourceURL+" (SHA-256 "+fw.SourceSHA256+")")
		}
		if text := strings.TrimSpace(fw.LicenceText); text != "" {
			c.LicenceView = append(c.LicenceView, strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")...)
		}
		c.LicenceView = append(c.LicenceView, "")
	}
	if len(builtIn) > 0 {
		c.Secondary = "Licence"
		c.Footnote = append(c.Footnote, "Prefer your own firmware? Choose it in "+familyLabel+" › "+setupAction+".")
	} else {
		c.Secondary = setupAction
	}
	if firstUse {
		c.Footnote = append(c.Footnote, "Shown once. Open it again from Y Menu › Firmware on the "+familyLabel+" screen.")
	}
	return c, true
}

// bundledForModel is the host's bundled firmware for the model's core that
// the host says fits an installed package's firmware ROM (fits_installed).
// The host matches the package's declared ROM id and size, as at launch.
func bundledForModel(list []protocol.BundledFirmware, model firmwareCardModel) (protocol.BundledFirmware, bool) {
	if model.CoreID == "" {
		return protocol.BundledFirmware{}, false
	}
	for _, fw := range list {
		if fw.CoreID == model.CoreID && fw.FitsInstalled {
			return fw, true
		}
	}
	return protocol.BundledFirmware{}, false
}

// firmwareSetupAction names the workbench button that sets up a model, as
// stdlib/widgets/system_workbench.lua labels it: a ZX81-family model's own
// "Set up <mark>", otherwise "Set up system".
func (a *App) firmwareSetupAction(coreID string) string {
	if e, ok, err := a.coreInfo.Get(coreID); err == nil && ok && e.Core.FamilyID == "zx81" && e.Core.Presentation != nil && e.Core.Presentation.Mark != "" {
		return "Set up " + e.Core.Presentation.Mark
	}
	return "Set up system"
}

// openFirmwareCardLocked handles a workbench's firmware_info request. A
// first-use request is dropped when the family's card was already seen, a
// machine is running, or the host cannot be asked; it is shown again on the
// next opening rather than recorded as seen.
func (a *App) openFirmwareCardLocked(action rooms.Action) {
	family := strings.TrimSpace(action.FamilyID)
	if family == "" || a.client == nil || a.firmwareCard.Open || a.firmwareCard.Loading {
		return
	}
	if action.FirstUse && (a.session.State == "active" || a.firmwareCardSeenLocked(family)) {
		return
	}
	label := strings.TrimSpace(action.FamilyLabel)
	if label == "" {
		label = a.coreInfo.Name(action.CoreID, "")
	}
	coreIDs := action.CoreIDs
	if len(coreIDs) == 0 {
		coreIDs = []string{action.CoreID}
	}
	models := make([]firmwareCardModel, 0, len(coreIDs))
	for _, id := range coreIDs {
		file := a.coreInfo.FirmwareFile(id)
		// The catalog names a firmware file per core id; an installed package
		// that takes none (the DE25 ZX81 has its ROM in the bitstream) asks
		// for nothing, whatever an older build of the core needed.
		if needs, known := a.localNeeds[id]; known && needs != "firmware" {
			file = ""
		}
		models = append(models, firmwareCardModel{CoreID: id, Label: a.coreInfo.Name(id, ""), FirmwareFile: file})
	}
	setup := a.firmwareSetupAction(action.CoreID)
	a.firmwareCard.Gen++
	gen := a.firmwareCard.Gen
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	room := a.room
	a.firmwareCard = firmwareCardState{Loading: true, Gen: gen, Cancel: cancel, FirstUse: action.FirstUse, Family: family, FamilyLabel: label, CoreID: action.CoreID}
	go func() {
		defer cancel()
		bundled, err := a.client.BundledFirmware(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.firmwareCard.Gen != gen {
			return
		}
		a.firmwareCard.Cancel = nil
		if a.room != room {
			a.closeFirmwareCardLocked()
			return
		}
		a.firmwareCard.Loading = false
		if err != nil {
			if !action.FirstUse {
				a.status = "Firmware details are unavailable: " + err.Error()
			}
			return
		}
		content, ok := firmwareCardCopy(label, setup, models, bundled, action.FirstUse)
		if !ok {
			if !action.FirstUse {
				a.status = label + " has no separate firmware to add."
			}
			return
		}
		a.firmwareCard = firmwareCardState{Open: true, Gen: gen, FirstUse: action.FirstUse, Family: family, FamilyLabel: label, CoreID: action.CoreID, Content: content}
	}()
}

func (a *App) closeFirmwareCardLocked() {
	if a.firmwareCard.Cancel != nil {
		a.firmwareCard.Cancel()
	}
	a.firmwareCard = firmwareCardState{Gen: a.firmwareCard.Gen + 1}
}

func (a *App) firmwareCardSnapshotLocked() FirmwareCardSnapshot {
	if !a.firmwareCard.Open {
		return FirmwareCardSnapshot{}
	}
	return FirmwareCardSnapshot{Open: true, LicenceView: a.firmwareCard.LicenceView, Scroll: a.firmwareCard.Scroll, Content: a.firmwareCard.Content}
}

// handleFirmwareCardLocked: A continues and records the family as seen; B
// leaves the workbench without recording it, so the card shows on the next
// opening; Y opens the licence page, or system setup when the family has no
// built-in firmware.
func (a *App) handleFirmwareCardLocked(cmd Command) {
	card := &a.firmwareCard
	if card.LicenceView {
		switch cmd {
		case CmdUp:
			card.Scroll = max(0, card.Scroll-1)
		case CmdDown:
			card.Scroll = min(max(0, len(card.Content.LicenceView)-1), card.Scroll+1)
		case CmdLeft:
			card.Scroll = max(0, card.Scroll-10)
		case CmdRight:
			card.Scroll = min(max(0, len(card.Content.LicenceView)-1), card.Scroll+10)
		case CmdBack, CmdDetails, CmdSelect:
			card.LicenceView = false
			card.Scroll = 0
		}
		return
	}
	switch cmd {
	case CmdSelect:
		if card.FirstUse {
			a.markFirmwareCardSeenLocked(card.Family)
		}
		a.closeFirmwareCardLocked()
	case CmdBack:
		firstUse := card.FirstUse
		a.closeFirmwareCardLocked()
		if firstUse && a.room != nil {
			a.leaveRoomLocked()
		}
	case CmdDetails:
		switch card.Content.Secondary {
		case "Licence":
			card.LicenceView = true
			card.Scroll = 0
		default:
			if !strings.HasPrefix(card.Content.Secondary, "Set up ") {
				return
			}
			coreID, firstUse, family := card.CoreID, card.FirstUse, card.Family
			if firstUse {
				a.markFirmwareCardSeenLocked(family)
			}
			a.closeFirmwareCardLocked()
			if a.session.State != "active" {
				// From Settings › Firmware, system setup replaces Settings.
				a.closeSettingsLocked()
				a.openInstalledCoreSetupLocked(coreID)
			}
		}
	}
}

func (a *App) firmwareCardPrefsPathLocked() string {
	if a.prefsPath != "" {
		return a.prefsPath
	}
	return defaultPrefsPath()
}

func (a *App) firmwareCardSeenLocked(family string) bool {
	if a.firmwareCardSeen == nil {
		a.firmwareCardSeen = map[string]bool{}
		if path := a.firmwareCardPrefsPathLocked(); path != "" {
			prefs, err := loadTenfootPrefs(path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				warnPrefsWrite(path, err)
			}
			for _, id := range prefs.FirmwareInfoSeen {
				a.firmwareCardSeen[id] = true
			}
		}
	}
	return a.firmwareCardSeen[family]
}

func (a *App) markFirmwareCardSeenLocked(family string) {
	if family == "" || a.firmwareCardSeenLocked(family) {
		return
	}
	a.firmwareCardSeen[family] = true
	a.persistPrefsLocked("firmware-info")
}

func (a *App) firmwareCardSeenListLocked() []string {
	out := make([]string, 0, len(a.firmwareCardSeen))
	for id, seen := range a.firmwareCardSeen {
		if seen {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func firmwareCardHint(kind InputKind, snap FirmwareCardSnapshot) string {
	if snap.LicenceView {
		return "D-pad scroll  ·  " + backWord(kind) + " back"
	}
	hint := selectWord(kind) + " continue"
	if snap.Content.Secondary != "" {
		hint += "  ·  " + detailsWord(kind) + " " + strings.ToLower(snap.Content.Secondary)
	}
	return hint + "  ·  " + backWord(kind) + " back"
}

// firmwareCardLook is the card on the retro grid: the room grid's scale
// (512×300 logical at least, as stdlib retro.lua) and the theme's faces and
// inks, each checked against the surface it sits on.
type firmwareCardLook struct {
	s                         int
	pal                       settingsControlPalette
	kicker, ink, dim, wellInk gfx.Color
	primaryInk                gfx.Color
}

func firmwareCardLookFor(snap Snapshot) firmwareCardLook {
	g := snap.Screen
	s := max(1, min(g.contentWidth()/512, g.contentHeight()/300))
	pal := settingsPaletteFor(snap)
	return firmwareCardLook{
		s:          s,
		pal:        pal,
		kicker:     readableInk(pal.hiTop, []gfx.Color{pal.barBG}, 4.5, pal.textLight, pal.textDark),
		ink:        readableInk(pal.textDark, []gfx.Color{pal.panel}, 4.5, pal.textLight),
		dim:        readableInk(pal.bevelDark, []gfx.Color{pal.panel}, 3, readableInk(pal.textDark, []gfx.Color{pal.panel}, 4.5, pal.textLight)),
		wellInk:    readableInk(pal.textDark, []gfx.Color{pal.well}, 4.5, pal.textLight),
		primaryInk: readableInk(pal.textDark, []gfx.Color{pal.hiTop, pal.hiBot}, 4.5, pal.textLight),
	}
}

// readableInk is want when it reaches min against every surface colour,
// else the alternative that reads best there.
func readableInk(want gfx.Color, on []gfx.Color, min float64, alts ...gfx.Color) gfx.Color {
	worst := func(c gfx.Color) float64 {
		w := 21.0
		for _, s := range on {
			w = math.Min(w, rooms.ContrastRatio(c, s))
		}
		return w
	}
	if worst(want) >= min {
		return want
	}
	best, bestRatio := want, worst(want)
	for _, c := range alts {
		if r := worst(c); r > bestRatio {
			best, bestRatio = c, r
		}
	}
	return best
}

// Logical sizes on the retro grid (pixels at scale 1).
const (
	firmwareCardPad     = 12
	firmwareCardHeaderH = 16
	firmwareCardTitle   = 12
	firmwareCardText    = 8
	firmwareCardButtonH = 20
	firmwareCardMaxW    = 420
	// The primary's ▶ mark sits in this inset left of the buttons.
	firmwareCardButtonInset = 12
)

// px is a logical text size in pixels for face: the terminal face's bitmap
// is drawn at twice the size, as retro.lua draws it.
func (l firmwareCardLook) px(size int, face gfx.Weight) int {
	if face == gfx.WeightTerminal {
		return size * l.s * 2
	}
	return size * l.s
}

// step is one line of text: the terminal face's bitmap has room above and
// below its glyphs, so its lines sit 7/8 of its size apart, as the system
// view's (14 logical pixels for size 8).
func (l firmwareCardLook) step(size int, face gfx.Weight) int {
	if face == gfx.WeightTerminal {
		return l.px(size, face) * 7 / 8
	}
	return gfx.TextHeightWeight(l.px(size, face), face) + 3*l.s
}

// firmwareCardPlan is the card's wrapped copy for one width.
type firmwareCardPlan struct {
	title          []string
	body, licences [][]string
	notes          [][]string
	// buttonRows is 2 when the two actions do not fit side by side: the
	// secondary then goes under the primary.
	buttonRows int
}

func planFirmwareCard(snap Snapshot, c firmwareCardContent, inner int, l firmwareCardLook) firmwareCardPlan {
	title, body := l.pal.titleFace, l.pal.bodyFace
	p := firmwareCardPlan{title: gfx.WrapTextWeight(strings.ToUpper(c.Title), l.px(firmwareCardTitle, title), inner, 2, title), buttonRows: 1}
	if c.Secondary != "" && firmwareCardButtonInset*l.s+firmwareCardButtonWidth(snap, l, selectWord(snap.Affinity), c.Primary)+8*l.s+firmwareCardButtonWidth(snap, l, detailsWord(snap.Affinity), c.Secondary) > inner {
		p.buttonRows = 2
	}
	wrap := func(text string, width, lines int) []string {
		return gfx.WrapTextWeight(text, l.px(firmwareCardText, body), width, lines, body)
	}
	for _, text := range c.Body {
		p.body = append(p.body, wrap(text, inner, 3))
	}
	for _, text := range c.Licence {
		p.licences = append(p.licences, wrap(text, inner-12*l.s, 4))
	}
	for _, text := range c.Footnote {
		p.notes = append(p.notes, wrap(text, inner, 2))
	}
	return p
}

// height is the card's panel height for this plan.
func (p firmwareCardPlan) height(l firmwareCardLook) int {
	s, body := l.s, l.pal.bodyFace
	h := 2*s + firmwareCardHeaderH*s + 8*s
	h += len(p.title)*l.step(firmwareCardTitle, l.pal.titleFace) + 6*s
	for _, lines := range p.body {
		h += len(lines)*l.step(firmwareCardText, body) + 4*s
	}
	for _, lines := range p.licences {
		h += len(lines)*l.step(firmwareCardText, body) + 14*s
	}
	for _, lines := range p.notes {
		h += len(lines)*l.step(firmwareCardText, body) + 2*s
	}
	return h + 8*s + p.buttonsHeight(l) + firmwareCardPad*s
}

// buttonsHeight is the height of the action rows.
func (p firmwareCardPlan) buttonsHeight(l firmwareCardLook) int {
	return p.buttonRows*firmwareCardButtonH*l.s + (p.buttonRows-1)*8*l.s
}

// firmwareCardRect is the card's panel inside the safe content area: as tall
// as its copy, and full height for the licence page.
func firmwareCardRect(snap Snapshot) rectI {
	g, card, l := snap.Screen, snap.FirmwareCard, firmwareCardLookFor(snap)
	w := min(firmwareCardMaxW*l.s, g.contentWidth()-48)
	h := g.contentHeight() - 32
	if !card.LicenceView {
		h = min(h, planFirmwareCard(snap, card.Content, w-2*firmwareCardPad*l.s, l).height(l))
	}
	return rectI{X: g.contentLeft() + (g.contentWidth()-w)/2, Y: g.contentTop() + (g.contentHeight()-h)/2, W: w, H: h}
}

// drawFirmwareCard draws the card as a retro window over the dimmed screen:
// a bevelled panel with a header strip, as the system view's Y menu.
func drawFirmwareCard(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	card := snap.FirmwareCard
	if !card.Open {
		return
	}
	l := firmwareCardLookFor(snap)
	s, pal := l.s, l.pal
	r := firmwareCardRect(snap)
	x, y, w, h := r.X, r.Y, r.W, r.H
	dimOutsidePanel(dev, snap.Screen, r)
	dev.FillRect(gfx.Rect{X: float32(x + 4*s), Y: float32(y + 4*s), W: float32(w), H: float32(h)}, pal.barBG)
	drawRetroBevel(dev, r, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
	header := rectI{x + 2*s, y + 2*s, w - 4*s, firmwareCardHeaderH * s}
	dev.FillRect(gfx.Rect{X: float32(header.X), Y: float32(header.Y), W: float32(header.W), H: float32(header.H)}, pal.barBG)
	c := card.Content
	pad := firmwareCardPad * s
	inner := w - 2*pad
	cx := x + pad
	kh := gfx.TextHeightWeight(l.px(firmwareCardText, pal.titleFace), pal.titleFace)
	drawRetroLine(dev, labels, used, "", x+8*s, header.Y+(header.H-kh)/2, w-16*s, firmwareCardText*s, pal.titleFace, l.kicker, strings.ToUpper(c.Kicker))
	cy := header.Y + header.H + 8*s
	body := pal.bodyFace
	bodyStep := l.step(firmwareCardText, body)
	line := func(text string, x, y, w int, color gfx.Color) {
		drawRetroLine(dev, labels, used, "", x, y, w, firmwareCardText*s, body, color, text)
	}
	if card.LicenceView {
		drawRetroLine(dev, labels, used, "", cx, cy, inner, firmwareCardTitle*s, pal.titleFace, l.ink, "LICENCES AND SOURCES")
		cy += l.step(firmwareCardTitle, pal.titleFace) + 6*s
		var lines []string
		for _, text := range c.LicenceView[min(card.Scroll, len(c.LicenceView)):] {
			if strings.TrimSpace(text) == "" {
				lines = append(lines, "")
				continue
			}
			lines = append(lines, gfx.WrapTextWeight(text, l.px(firmwareCardText, body), inner, 8, body)...)
		}
		hintY := y + h - pad - bodyStep
		for _, text := range lines {
			if cy+bodyStep > hintY-4*s {
				break
			}
			line(text, cx, cy, inner, l.ink)
			cy += bodyStep
		}
		drawRetroLine(dev, labels, used, "fwc-hint", cx, hintY, inner, firmwareCardText*s, body, l.dim, snap.padHint(firmwareCardHint(snap.Affinity, card)))
		return
	}
	p := planFirmwareCard(snap, c, inner, l)
	for _, text := range p.title {
		drawRetroLine(dev, labels, used, "", cx, cy, inner, firmwareCardTitle*s, pal.titleFace, l.ink, text)
		cy += l.step(firmwareCardTitle, pal.titleFace)
	}
	cy += 6 * s
	bottom := y + h - pad - p.buttonsHeight(l) - 8*s
	paragraph := func(lines []string, color gfx.Color, gap int) {
		for _, text := range lines {
			if cy+bodyStep > bottom {
				return
			}
			line(text, cx, cy, inner, color)
			cy += bodyStep
		}
		cy += gap
	}
	for _, lines := range p.body {
		paragraph(lines, l.ink, 4*s)
	}
	for _, lines := range p.licences {
		boxH := len(lines)*bodyStep + 8*s
		if cy+boxH > bottom {
			break
		}
		drawRetroBevel(dev, rectI{cx, cy, inner, boxH}, pal.well, pal.bevelLight, pal.bevelDark, s, true)
		ly := cy + 4*s
		for _, text := range lines {
			line(text, cx+6*s, ly, inner-12*s, l.wellInk)
			ly += bodyStep
		}
		cy += boxH + 6*s
	}
	for _, lines := range p.notes {
		paragraph(lines, l.dim, 2*s)
	}
	bx, by := cx+firmwareCardButtonInset*s, y+h-pad-p.buttonsHeight(l)
	primaryW := firmwareCardButton(dev, snap, labels, used, l, bx, by, selectWord(snap.Affinity), c.Primary, true)
	if c.Secondary != "" {
		sx, sy := bx+primaryW+8*s, by
		if p.buttonRows == 2 {
			sx, sy = bx, by+(firmwareCardButtonH+8)*s
		}
		firmwareCardButton(dev, snap, labels, used, l, sx, sy, detailsWord(snap.Affinity), c.Secondary, false)
	}
}

// firmwareCardButton draws one action with its prompt and returns its width:
// the primary on the selection bar with the focus frame, as the system
// view's buttons, the other a raised bevel.
func firmwareCardButton(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, l firmwareCardLook, x, y int, prompt, label string, primary bool) int {
	s, pal := l.s, l.pal
	text := firmwareCardButtonText(snap, prompt, label)
	size := firmwareCardText * s
	w := min(firmwareCardButtonWidth(snap, l, prompt, label), firmwareCardMaxButtonW(snap, l))
	h := firmwareCardButtonH * s
	r := rectI{x, y, w, h}
	ink := l.ink
	if primary {
		drawRetroGradient(dev, r, pal.hiTop, pal.hiBot, max(2, min(firmwareCardButtonH, 8)))
		ink = l.primaryInk
	} else {
		drawRetroBevel(dev, r, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
	}
	th := gfx.TextHeightWeight(l.px(firmwareCardText, pal.titleFace), pal.titleFace)
	drawRetroLine(dev, labels, used, "", x+8*s, y+(h-th)/2, w-16*s, size, pal.titleFace, ink, text)
	if primary {
		loungeOutline(dev, x-2*s, y-2*s, w+4*s, h+4*s, s, pal.textLight)
		drawRetroLine(dev, labels, used, "", x-11*s, y+(h-th)/2, 10*s, size, gfx.WeightPixel, pal.hiTop, "▶")
	}
	return w
}

func firmwareCardButtonText(snap Snapshot, prompt, label string) string {
	return strings.TrimSpace(snap.padHint(prompt) + "  " + label)
}

// firmwareCardButtonWidth is an action's natural width: its prompt and label
// in the pixel face with the button's padding.
func firmwareCardButtonWidth(snap Snapshot, l firmwareCardLook, prompt, label string) int {
	return retroMeasure(firmwareCardButtonText(snap, prompt, label), firmwareCardText*l.s, l.pal.titleFace) + 16*l.s
}

// firmwareCardMaxButtonW is the widest a button may be: the card's inner
// width after the ▶ inset. A longer label is cut to fit.
func firmwareCardMaxButtonW(snap Snapshot, l firmwareCardLook) int {
	r := firmwareCardRect(snap)
	return r.W - 2*firmwareCardPad*l.s - firmwareCardButtonInset*l.s
}
