package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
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
	// Extra is a third action, "" for none. AddFirst starts on the button
	// that adds a file, because one is missing.
	Extra    string
	AddFirst bool
	// TakesFile is set when a model here starts with a file of the player's.
	TakesFile bool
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
	// Focus is the button A presses, an index into Content.buttons.
	Focus int
	// System is set on the card of a system whose BIOS the host reads by
	// itself. CoreIDs are the cores a file is added for, and Action opened
	// the card.
	System  protocol.System
	CoreIDs []string
	Action  rooms.Action
}

// buttons are the card's actions in the order the pad moves over them.
func (c firmwareCardContent) buttons() []string {
	out := []string{c.Primary}
	for _, label := range []string{c.Secondary, c.Extra} {
		if label != "" {
			out = append(out, label)
		}
	}
	return out
}

func (c firmwareCardContent) firstFocus() int {
	if c.AddFirst {
		return max(0, slices.Index(c.buttons(), firmwareAddFile))
	}
	return 0
}

// FirmwareCardSnapshot is the renderer's copy of the card.
type FirmwareCardSnapshot struct {
	Open        bool
	LicenceView bool
	Scroll      int
	Focus       int
	Content     firmwareCardContent
}

type firmwareCardModel struct {
	CoreID, Label string
	// FirmwareFile is the file a user supplies when FES cannot ship the
	// model's firmware, from the core's saved catalog entry. A model with
	// neither this nor bundled firmware gets no card.
	FirmwareFile string
	// Systems are the systems the model's core plays, whose BIOS folders the
	// host takes its firmware from at launch. InBIOS is true when one of
	// them holds a file of the firmware's size.
	Systems []protocol.System
	InBIOS  bool
}

// firmwareCardCopy builds the card for a family from the host's bundled
// list. ok is false when the family has no firmware to explain.
func firmwareCardCopy(familyLabel, setupAction string, models []firmwareCardModel, bundled []protocol.BundledFirmware, firstUse bool) (firmwareCardContent, bool) {
	var builtIn []protocol.BundledFirmware
	var builtInLabels, needs, inBIOS []string
	for _, m := range models {
		if fw, ok := bundledForModel(bundled, m); ok {
			builtIn = append(builtIn, fw)
			builtInLabels = append(builtInLabels, m.Label)
			continue
		}
		file := strings.TrimSpace(m.FirmwareFile)
		switch {
		case file != "" && m.InBIOS:
			inBIOS = append(inBIOS, m.Label)
		case file != "":
			needs = append(needs, m.Label+" needs "+file+".")
		}
	}
	if len(builtIn) == 0 && len(needs) == 0 {
		if len(inBIOS) == 0 || firstUse {
			return firmwareCardContent{}, false
		}
		// The person's own file is in the BIOS folder already: the host
		// takes it at launch, so there is nothing to do.
		return firmwareCardContent{Kicker: familyLabel + " firmware", Primary: "Close", Secondary: setupAction, TakesFile: true,
			Title: "Firmware from your BIOS folder",
			Body:  []string{"The " + familyLabel + " starts with the firmware file in your BIOS folder. There is nothing to add."}}, true
	}
	c := firmwareCardContent{Kicker: familyLabel + " firmware", Primary: "Close", TakesFile: len(needs) > 0, AddFirst: len(needs) > 0}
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
		c.Body = append(c.Body, "FES can't include this firmware. Put your own file in the BIOS folder inside the "+familyLabel+" games folder (the games page has a BIOS part for it), or choose it in "+familyLabel+" › "+setupAction+".")
	default:
		c.Title = "Built-in firmware for most models"
		c.Body = append(c.Body, "Firmware for "+strings.Join(builtInLabels, ", ")+" comes with FES. FES can't include the rest; choose your own file for them in "+familyLabel+" › "+setupAction+".")
	}
	if len(needs) > 0 && len(inBIOS) > 0 {
		c.Body = append(c.Body, "Found in your BIOS folder for "+strings.Join(inBIOS, ", ")+".")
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
		if len(needs) == 0 {
			c.Extra = setupAction
		}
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

// firmwareSetupAction names the button that sets up a model: "Set up <mark>"
// in the Sinclair workshop (example.hardware) for a ZX81-family model,
// otherwise "Set up system" in the Y menu of the core's page.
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
	// A console can need a BIOS even though its package takes no ROM.
	// Open the same card as Settings on request. Some systems only need
	// this for particular media (PC Engine CD), so don't interrupt entry.
	if spec, ok := protocol.SystemBIOSForCore(action.CoreID); ok {
		if !action.FirstUse {
			a.openSystemBIOSCardLocked(string(spec.System))
		}
		return
	}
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
	coreIDs = slices.Clone(coreIDs)
	models := make([]firmwareCardModel, 0, len(coreIDs))
	for _, id := range coreIDs {
		played, _ := a.cartridgeSystemsLocked(id)
		models = append(models, firmwareCardModel{CoreID: id, Label: a.coreInfo.Name(id, ""), FirmwareFile: a.coreInfo.FirmwareFile(id), Systems: played})
	}
	coreID := action.CoreID
	a.firmwareCard.Gen++
	gen := a.firmwareCard.Gen
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	room, cores := a.room, a.localCores
	a.firmwareCard = firmwareCardState{Loading: true, Gen: gen, Cancel: cancel, FirstUse: action.FirstUse, Family: family, FamilyLabel: label, CoreID: action.CoreID}
	go func() {
		defer cancel()
		bundled, err := a.client.BundledFirmware(ctx)
		if err == nil && cores != nil {
			// Read now, not at startup: the core may have been installed since.
			var installed []localcores.Core
			if installed, err = cores.List(ctx); err == nil {
				// Only what is installed can be set up here.
				isInstalled := func(id string) bool {
					return slices.ContainsFunc(installed, func(c localcores.Core) bool { return c.CoreID == id })
				}
				if slices.ContainsFunc(coreIDs, isInstalled) {
					models = slices.DeleteFunc(models, func(m firmwareCardModel) bool { return !isInstalled(m.CoreID) })
					coreIDs = slices.DeleteFunc(coreIDs, func(id string) bool { return !isInstalled(id) })
					if !isInstalled(coreID) {
						coreID = coreIDs[0]
					}
				}
				dropUnneededFirmware(models, installed)
				// A failed read only loses the BIOS folder hint.
				if hw, hwErr := a.client.Hardware(ctx); hwErr == nil {
					markFirmwareInBIOS(models, installed, hw.BIOSSizes)
				}
			}
		}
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
				a.settingsStatus = a.status
			}
			return
		}
		content, ok := firmwareCardCopy(label, a.firmwareSetupAction(coreID), models, bundled, action.FirstUse)
		if !ok && !action.FirstUse && a.settingsOpen {
			content, ok = firmwareCardContent{Kicker: label + " firmware", Primary: "Close", Title: "Built-in firmware",
				Body: []string{"The " + label + " has its firmware built in. There is nothing to add."}}, true
		}
		if !ok {
			if !action.FirstUse {
				a.status = label + " has its firmware built in. There is nothing to add."
				a.settingsStatus = a.status
			}
			return
		}
		if a.kitHost {
			content = content.withAddFile()
		}
		a.firmwareCard = firmwareCardState{Open: true, Gen: gen, FirstUse: action.FirstUse, Family: family, FamilyLabel: label, CoreID: coreID, Content: content,
			Focus: content.firstFocus(), CoreIDs: coreIDs, Action: action}
	}()
}

// withAddFile offers to add a file from the card where the host uses one the
// player adds: it takes its own built-in firmware before any file, so a
// family with nothing else keeps only its setup action.
func (c firmwareCardContent) withAddFile() firmwareCardContent {
	if !c.TakesFile {
		return c
	}
	if c.Secondary == "Licence" {
		c.Extra = firmwareAddFile
	} else {
		c.Secondary, c.Extra = firmwareAddFile, c.Secondary
	}
	return c
}

// dropUnneededFirmware clears the file of each model whose installed package
// takes no firmware. The catalog names a firmware file per core id, but the
// DE25 ZX81 has its ROM in the bitstream.
func dropUnneededFirmware(models []firmwareCardModel, installed []localcores.Core) {
	for i := range models {
		for _, core := range installed {
			if core.CoreID == models[i].CoreID && takesNoFirmware(core) {
				models[i].FirmwareFile = ""
			}
		}
	}
}

// takesNoFirmware reports whether an installed package is known to take no
// firmware file. Needs names only the first thing that stops a local launch:
// a missing video part hides a firmware need, and an unavailable core is not
// described at all.
func takesNoFirmware(core localcores.Core) bool {
	switch core.Needs {
	case "firmware", "parts", "unavailable":
		return false
	}
	return core.FirmwareSize == 0
}

// markFirmwareInBIOS marks each model whose installed package's firmware has
// a file of its size in a BIOS folder of a system the model plays: the host
// takes that file at launch (kitHostFolderFirmware).
func markFirmwareInBIOS(models []firmwareCardModel, installed []localcores.Core, sizes map[string][]int64) {
	for i := range models {
		for _, core := range installed {
			if core.CoreID != models[i].CoreID || core.FirmwareSize <= 0 {
				continue
			}
			for _, system := range models[i].Systems {
				if slices.Contains(sizes[string(system)], core.FirmwareSize) {
					models[i].InBIOS = true
				}
			}
		}
	}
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
	return FirmwareCardSnapshot{Open: true, LicenceView: a.firmwareCard.LicenceView, Scroll: a.firmwareCard.Scroll, Focus: a.firmwareCard.Focus, Content: a.firmwareCard.Content}
}

// handleFirmwareCardLocked: the d-pad moves over the buttons and A presses
// one. The first continues and records the family as seen; B leaves the
// workbench without recording it, so the card shows on the next opening; Y
// presses the second button from anywhere.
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
		case CmdBack, CmdDetails, CmdSearch, CmdSelect:
			card.LicenceView = false
			card.Scroll = 0
		}
		return
	}
	buttons := card.Content.buttons()
	card.Focus = min(max(card.Focus, 0), len(buttons)-1)
	switch cmd {
	case CmdLeft, CmdUp, CmdTabPrev:
		card.Focus = (card.Focus + len(buttons) - 1) % len(buttons)
	case CmdRight, CmdDown, CmdTab:
		card.Focus = (card.Focus + 1) % len(buttons)
	case CmdSelect:
		if card.Focus > 0 {
			a.pressFirmwareCardLocked(buttons[card.Focus])
			return
		}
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
	// A pad's Y arrives as CmdSearch, the keyboard's I as CmdDetails.
	case CmdDetails, CmdSearch:
		a.pressFirmwareCardLocked(card.Content.Secondary)
	}
}

// pressFirmwareCardLocked runs a button other than the first.
func (a *App) pressFirmwareCardLocked(label string) {
	card := &a.firmwareCard
	switch {
	case label == "Licence":
		card.LicenceView = true
		card.Scroll = 0
	case label == firmwareAddFile:
		a.openBIOSFilePickerLocked()
	case strings.HasPrefix(label, "Set up "):
		coreID, firstUse, family := card.CoreID, card.FirstUse, card.Family
		if firstUse {
			a.markFirmwareCardSeenLocked(family)
		}
		a.closeFirmwareCardLocked()
		if a.session.State != "active" {
			// From Settings › Firmware, system setup replaces Settings.
			a.closeSettingsLocked()
			a.openInstalledCoreSetupLocked(coreID)
		} else {
			a.status = "Stop the running machine first, then set up the system."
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

// firmwareCardPlan is the card's wrapped copy for one width.
type firmwareCardPlan struct {
	title          []string
	body, licences [][]string
	notes          [][]string
	// buttons are the actions, placed from the first one's corner. One that
	// does not fit beside the one before it starts a new row.
	buttons    []rectI
	buttonRows int
}

func layoutFirmwareCardButtons(snap Snapshot, l retroLook, c firmwareCardContent, inner int) []rectI {
	var out []rectI
	x, y, room := 0, 0, inner-firmwareCardButtonInset*l.s
	for i, label := range c.buttons() {
		// Focus changes a button's prompt, so each is as wide as its widest.
		w := firmwareCardButtonWidth(snap, l, selectWord(snap.Affinity), label)
		if i == 1 {
			w = max(w, firmwareCardButtonWidth(snap, l, detailsWord(snap.Affinity), label))
		}
		w = min(w, room)
		if x > 0 && x+w > room {
			x, y = 0, y+(firmwareCardButtonH+8)*l.s
		}
		out = append(out, rectI{X: x, Y: y, W: w, H: firmwareCardButtonH * l.s})
		// The focus mark takes the inset left of each button.
		x += w + firmwareCardButtonInset*l.s
	}
	return out
}

// firmwareCardButtonRects are the actions' places on the screen.
func firmwareCardButtonRects(snap Snapshot) []rectI {
	l := retroLookFor(snap)
	r := firmwareCardRect(snap)
	p := planFirmwareCard(snap, snap.FirmwareCard.Content, r.W-2*firmwareCardPad*l.s, l)
	x, y := r.X+(firmwareCardPad+firmwareCardButtonInset)*l.s, r.Y+r.H-firmwareCardPad*l.s-p.buttonsHeight(l)
	for i := range p.buttons {
		p.buttons[i].X += x
		p.buttons[i].Y += y
	}
	return p.buttons
}

func planFirmwareCard(snap Snapshot, c firmwareCardContent, inner int, l retroLook) firmwareCardPlan {
	title, body := l.pal.titleFace, l.pal.bodyFace
	p := firmwareCardPlan{title: gfx.WrapTextWeight(strings.ToUpper(c.Title), l.px(firmwareCardTitle, title), inner, 2, title)}
	p.buttons = layoutFirmwareCardButtons(snap, l, c, inner)
	p.buttonRows = 1 + p.buttons[len(p.buttons)-1].Y/((firmwareCardButtonH+8)*l.s)
	wrap := func(text string, width, lines int) []string {
		return gfx.WrapTextWeight(text, l.px(firmwareCardText, body), width, lines, body)
	}
	for _, text := range c.Body {
		p.body = append(p.body, wrap(text, inner, 5))
	}
	for _, text := range c.Licence {
		p.licences = append(p.licences, wrap(text, inner-12*l.s, 4))
	}
	for _, text := range c.Footnote {
		text = strings.Replace(text, "Y Menu", snap.padHint("Y Menu"), 1)
		p.notes = append(p.notes, wrap(text, inner, 2))
	}
	return p
}

// height is the card's panel height for this plan.
func (p firmwareCardPlan) height(l retroLook) int {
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
func (p firmwareCardPlan) buttonsHeight(l retroLook) int {
	return p.buttonRows*firmwareCardButtonH*l.s + (p.buttonRows-1)*8*l.s
}

// firmwareCardRect is the card's panel inside the safe content area: as tall
// as its copy, and full height for the licence page.
func firmwareCardRect(snap Snapshot) rectI {
	g, card, l := snap.Screen, snap.FirmwareCard, retroLookFor(snap)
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
	l := retroLookFor(snap)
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
	labelsOf := c.buttons()
	for i, rect := range firmwareCardButtonRects(snap) {
		prompt := ""
		switch {
		case i == card.Focus:
			prompt = selectWord(snap.Affinity)
		case i == 1:
			prompt = detailsWord(snap.Affinity)
		}
		firmwareCardButton(dev, snap, labels, used, l, rect, prompt, labelsOf[i], i == card.Focus)
	}
}

// firmwareCardButton draws one action with its prompt: the focused one on
// the selection bar with the focus frame, as the system view's buttons, the
// others a raised bevel.
func firmwareCardButton(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, l retroLook, r rectI, prompt, label string, focused bool) {
	s, pal := l.s, l.pal
	x, y, w, h := r.X, r.Y, r.W, r.H
	size := firmwareCardText * s
	ink := l.ink
	if focused {
		drawRetroGradient(dev, r, pal.hiTop, pal.hiBot, max(2, min(firmwareCardButtonH, 8)))
		ink = l.primaryInk
	} else {
		drawRetroBevel(dev, r, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
	}
	th := gfx.TextHeightWeight(l.px(firmwareCardText, pal.titleFace), pal.titleFace)
	drawRetroLine(dev, labels, used, "", x+8*s, y+(h-th)/2, w-16*s, size, pal.titleFace, ink, firmwareCardButtonText(snap, prompt, label))
	if focused {
		loungeOutline(dev, x-2*s, y-2*s, w+4*s, h+4*s, s, pal.textLight)
		drawRetroLine(dev, labels, used, "", x-11*s, y+(h-th)/2, 10*s, size, gfx.WeightPixel, pal.hiTop, "▶")
	}
}

func firmwareCardButtonText(snap Snapshot, prompt, label string) string {
	return strings.TrimSpace(snap.padHint(prompt) + "  " + label)
}

// firmwareCardButtonWidth is an action's natural width: its prompt and label
// in the pixel face with the button's padding.
func firmwareCardButtonWidth(snap Snapshot, l retroLook, prompt, label string) int {
	return retroMeasure(firmwareCardButtonText(snap, prompt, label), firmwareCardText*l.s, l.pal.titleFace) + 16*l.s
}
