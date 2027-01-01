package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// The play menu is the one short list Guide, F12, Home and a held Select open
// over a running machine, whatever its core. roomDuringPlay means the launcher
// has the controls: the menu, or what one of its rows opened on top of it. A
// row is listed only when it works on this machine.

// Row IDs. The selection is kept by ID, so a row that arrives late never moves
// the cursor off the row the player is on.
const (
	playMenuResume   = "resume"
	playMenuMedia    = "media"
	playMenuNext     = "next-disk"
	playMenuKeyboard = "keyboard"
	playMenuControls = "controls"
	playMenuSettings = "core-settings"
	playMenuStop     = "stop"
)

// PlayMenuRow is one choice, with what it applies to on the right.
type PlayMenuRow struct {
	ID    string
	Label string
	Value string
}

// PlayMenuSnapshot is the menu as drawn. It is closed while a row's own
// screen covers it.
type PlayMenuSnapshot struct {
	Open     bool
	Title    string
	Subtitle string
	Rows     []PlayMenuRow
	Index    int
	Status   string
	Hint     string
}

type playMenuState struct {
	focus string
	// next is the disk after the one in the drive, read when the menu opens.
	next    *TapePickerRow
	inDrive string // "Disk 1 of 2", the disk next follows
	nextFor hostclient.SessionResult
	status  string
}

// playMenuAvailableLocked reports a running machine whose picture the menu can
// be shown over.
func (a *App) playMenuAvailableLocked() bool {
	return a.liveControlsOfferedLocked() && a.session.State == "active" && !a.sessionDisplayBusy &&
		a.stopPhase != "stopping" && !a.retryStopLock
}

// openPlayMenuLocked gives the launcher the controls. On a kit it first asks
// for the display; the accepted change calls it again. The machine keeps
// running and the kit lease is kept.
func (a *App) openPlayMenuLocked() {
	if !a.playMenuAvailableLocked() {
		return
	}
	a.nativePadFenceMappingLocked()
	if a.kitSessionDisplayPlaneLocked() && !a.launcherDisplayFocusedLocked() {
		a.beginSessionDisplayLocked(protocol.SessionDisplayFocused, false)
		return
	}
	a.releasePlayHIDLocked()
	a.suppressHeldPlayKeysLocked()
	a.repeat.Clear()
	a.hold.Clear()
	a.roomDuringPlay = true
	a.playMenu = playMenuState{}
	a.syncGPUParkLocked()
	a.status = ""
	a.fetchPlayMenuNextLocked()
}

// fetchPlayMenuNextLocked looks up the disk after the one in the drive. Its
// row joins the list when the library answers.
func (a *App) fetchPlayMenuNextLocked() {
	if a.client == nil || !a.sessionLiveMediaOfferedLocked() || a.session.GameID == "" {
		return
	}
	client, prior, ctx := a.client, a.session, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		disk, inDrive, found := nextSetDisk(ctx, client, prior)
		a.mu.Lock()
		defer a.mu.Unlock()
		if found && a.roomDuringPlay && samePlayHIDSession(a.session, prior) {
			a.playMenu.next, a.playMenu.inDrive, a.playMenu.nextFor = &disk, inDrive, prior
		}
	}()
}

func (a *App) playMenuNextLocked() *TapePickerRow {
	if a.playMenu.next == nil || !samePlayHIDSession(a.playMenu.nextFor, a.session) {
		return nil
	}
	return a.playMenu.next
}

func (a *App) playMenuRowsLocked() []PlayMenuRow {
	rows := []PlayMenuRow{{ID: playMenuResume, Label: "Back to game"}}
	if label, value := a.playMenuMediaLocked(); label != "" {
		rows = append(rows, PlayMenuRow{ID: playMenuMedia, Label: label, Value: value})
		if next := a.playMenuNextLocked(); next != nil {
			position, _, _ := strings.Cut(next.Name, " of ")
			row := PlayMenuRow{ID: playMenuNext, Label: "Put in " + strings.ToLower(position)}
			if a.keyboards > 0 {
				row.Value = "Shift+F12"
			}
			rows = append(rows, row)
		}
	}
	if a.guestKeyTap != nil && a.guestKeyboardMachineLocked() != "" {
		rows = append(rows, PlayMenuRow{ID: playMenuKeyboard, Label: "Keyboard"})
	}
	if a.padGuideAvailableLocked() {
		rows = append(rows, PlayMenuRow{ID: playMenuControls, Label: "Controls"})
	}
	if a.canOpenLiveCoreSettingsLocked() {
		rows = append(rows, PlayMenuRow{ID: playMenuSettings, Label: "Core settings"})
	}
	return append(rows, PlayMenuRow{ID: playMenuStop, Label: "Stop game"})
}

// playMenuMediaLocked names what this machine can change while it runs, and
// what is in its first drive. The label is empty when nothing can be changed.
func (a *App) playMenuMediaLocked() (label, value string) {
	p := a.session.CorePackage
	if !a.sessionMediaOfferedLocked() {
		return "", ""
	}
	if hostclient.CartridgeSwapCapable(p) {
		return "Change cartridge", a.session.MediaNameForUnit(0)
	}
	units := hostclient.LiveMediaUnits(p)
	if len(units) == 0 {
		return "Change tape", a.playMenuMediumLocked(0)
	}
	var words []string
	for _, u := range units {
		word := "disk"
		switch u.Interface {
		case protocol.C64TapeInterface(), protocol.Zx81TapeInterface(), protocol.SpectrumTapeInterface():
			word = "tape"
		case protocol.AtapiCdInterface():
			word = "CD"
		}
		if !strings.Contains(strings.Join(words, " "), word) {
			words = append(words, word)
		}
	}
	value = a.playMenuMediumLocked(units[0].Unit)
	if _, drive := desktopSlot(a.machineArtLocked(), units[0].Unit, units[0].Interface); drive.label != "" && len(units) > 1 {
		value = strings.TrimSuffix(drive.label, ":") + ": " + value
	}
	return "Change " + strings.Join(words, " or "), value
}

// playMenuMediumLocked is the medium in one drive, in a few words.
func (a *App) playMenuMediumLocked(unit uint8) string {
	s := a.session
	if u, ok := sessionMediaUnit(s.CorePackage, unit); ok {
		switch u.State {
		case protocol.MediaUnitEmpty:
			return "Empty"
		case protocol.MediaUnitLoading:
			return "Loading…"
		}
	} else if s.MediaEjected {
		return "Empty"
	}
	if next := a.playMenuNextLocked(); next != nil && next.Unit == unit && a.playMenu.inDrive != "" {
		return a.playMenu.inDrive
	}
	return s.MediaNameForUnit(unit)
}

// playMenuCoveredLocked reports that a row's own screen is over the menu.
func (a *App) playMenuCoveredLocked() bool {
	return a.tapePickerOpen || a.settingsOpen || a.settingsOSKOpenLocked() || a.guestKeyboard.Machine != ""
}

func (a *App) playMenuOpenLocked() bool {
	return a.roomDuringPlay && !a.playMenuCoveredLocked()
}

// playMenuIndexLocked is the selected row: the one the player moved to, else
// the media row, else the first.
func (a *App) playMenuIndexLocked(rows []PlayMenuRow) int {
	want := a.playMenu.focus
	if want == "" {
		want = playMenuMedia
	}
	for i, row := range rows {
		if row.ID == want {
			return i
		}
	}
	return 0
}

func (a *App) playMenuSnapshotLocked(session SessionSnapshot) PlayMenuSnapshot {
	if !a.playMenuOpenLocked() {
		return PlayMenuSnapshot{}
	}
	rows := a.playMenuRowsLocked()
	system := strings.TrimSpace(a.overlayCoreLocked().Label)
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = system
	}
	if title == "" {
		title = "Menu"
	}
	subtitle := "Still running"
	if system != "" {
		subtitle = system + " · still running"
	}
	status := a.playMenu.status
	if status == "" {
		status = a.roomSessionNotice
	}
	return PlayMenuSnapshot{
		Open: true, Title: title, Subtitle: subtitle, Rows: rows, Index: a.playMenuIndexLocked(rows),
		Status: status, Hint: a.playMenuHintLocked(),
	}
}

func (a *App) playMenuHintLocked() string {
	kind := a.affinity.current.Kind
	hint := selectWord(kind) + " Choose  " + backWord(kind) + " Back to game"
	switch kind {
	case InputMouse:
		return hint
	case InputKeyboard:
		return hint + "  F12 Close"
	}
	if a.padHasGuideLocked(a.affinity.current.ID) {
		hint += "  GUIDE Close"
	}
	return hint
}

func (a *App) handlePlayMenuLocked(cmd Command) {
	if a.diskChangeBusy && cmd != CmdStop {
		return
	}
	rows := a.playMenuRowsLocked()
	i, n := a.playMenuIndexLocked(rows), len(rows)
	switch cmd {
	case CmdUp, CmdTabPrev:
		a.focusPlayMenuLocked(rows[(i-1+n)%n].ID)
	case CmdDown, CmdTab:
		a.focusPlayMenuLocked(rows[(i+1)%n].ID)
	case CmdBack:
		a.resumeRoomSessionLocked()
	case CmdStop:
		a.startStopLocked()
	case CmdSelect:
		a.choosePlayMenuLocked(rows[i].ID)
	}
}

func (a *App) focusPlayMenuLocked(id string) {
	a.playMenu.focus = id
	a.playMenu.status = ""
}

func (a *App) choosePlayMenuLocked(id string) {
	a.focusPlayMenuLocked(id)
	switch id {
	case playMenuResume:
		a.resumeRoomSessionLocked()
	case playMenuMedia:
		a.openTapePickerLocked()
	case playMenuNext:
		if disk := a.playMenuNextLocked(); disk != nil {
			a.putPlayMenuDiskLocked(*disk)
		}
	case playMenuKeyboard:
		a.openGuestKeyboardLocked()
	case playMenuControls:
		a.openPadGuideLocked()
	case playMenuSettings:
		a.openSettingsLocked()
	case playMenuStop:
		a.startStopLocked()
	}
}

// putPlayMenuDiskLocked puts the next disk in and returns to the game. A
// refused change stays on the menu and says why.
func (a *App) putPlayMenuDiskLocked(disk TapePickerRow) {
	if a.client == nil || a.diskChangeBusy || a.tapePickerBusy {
		return
	}
	a.diskChangeBusy = true
	a.playMenu.status = "Changing the disk…"
	client, prior, ctx := a.client, a.session, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := putSetDisk(ctx, client, prior, disk.Unit, disk.SetMediaID, disk.SetMediaName)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.diskChangeBusy = false
		if !samePlayHIDSession(a.session, prior) {
			return
		}
		if err != nil {
			if !protocol.LiveMediaNoChange(err) {
				a.clearCachedSessionUnitNameLocked(disk.Unit)
			}
			a.playMenu.status = liveMediaStatusMessage(err)
			return
		}
		a.applySessionLocked(result)
		position, _, _ := strings.Cut(disk.Name, " · ")
		a.setDiskNoticeLocked(position + " is in.")
		if a.playMenuOpenLocked() {
			a.resumeRoomSessionLocked()
		}
	}()
}

// padHasGuideLocked reports a pad known to have a Guide button. A remote pad
// has no identity here, so nothing is said of its button.
func (a *App) padHasGuideLocked(id int) bool {
	info, ok := a.pads[id]
	return ok && !info.NoGuide
}

// togglePlayMenu is F12 during play: it opens the menu, and closes it again
// from any of its screens. It reports whether there is a menu to open.
func (a *App) togglePlayMenu(down bool, now time.Time) bool {
	a.mu.Lock()
	available := a.playMenuAvailableLocked()
	a.mu.Unlock()
	if available && down {
		a.Press(CmdHome, now)
	}
	return available
}

// playMenuPanel is the menu's window: a two-line heading, the rows, a status
// line when there is one, and the hint.
func playMenuPanel(snap Snapshot) (listPanel, bool) {
	m := snap.PlayMenu
	if !m.Open {
		return listPanel{}, false
	}
	g := snap.Screen
	lines := 0
	if m.Status != "" {
		lines = 2
	}
	headerH, footerH, rowH := retroListGeometry(snap, true, lines, 52)
	w := min(680, g.contentWidth()-24)
	visible := min(len(m.Rows), max(1, (g.contentHeight()-24-headerH-footerH-8)/rowH))
	h := headerH + footerH + visible*rowH + 8
	start := min(max(0, m.Index-visible/2), len(m.Rows)-visible)
	return listPanel{
		X: g.contentLeft() + (g.contentWidth()-w)/2, Y: g.contentTop() + max(8, (g.contentHeight()-h)/2), W: w, H: h,
		HeaderH: headerH, FooterH: footerH, RowH: rowH, Start: start, Visible: visible,
	}, true
}

func drawPlayMenu(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := playMenuPanel(snap)
	if !ok {
		return
	}
	m, l := snap.PlayMenu, retroLookFor(snap)
	s, body := l.s, l.pal.bodyFace
	top := drawRetroWindow(dev, snap, labels, used, l, rectI{panel.X, panel.Y, panel.W, panel.H}, "play-title", m.Title, !snap.Session.OverPlay)
	drawRetroLine(dev, labels, used, "play-subtitle", panel.X+8*s, top+4*s, panel.W-16*s, firmwareCardText*s, body, l.dim, m.Subtitle)
	drawRetroListRows(dev, labels, used, l, panel, "play", len(m.Rows), m.Index, func(i int) string { return m.Rows[i].Label })
	th := gfx.TextHeightWeight(l.px(firmwareCardText, body), body)
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		row := m.Rows[idx]
		if row.Value == "" {
			continue
		}
		ink := l.dim
		if idx == m.Index {
			ink = l.primaryInk
		}
		size := firmwareCardText * s
		left := panel.X + 16*s + retroMeasure(row.Label, size, body) + 12*s
		right := panel.X + panel.W - 16*s
		value := gfx.FitTextWeight(row.Value, l.px(firmwareCardText, body), right-left, body)
		drawRetroLine(dev, labels, used, fmt.Sprintf("play-value-%d", idx), right-retroMeasure(value, size, body),
			panel.rowY(i)+(panel.RowH-4-th)/2, right-left, size, body, ink, value)
	}
	drawRetroListFooter(dev, labels, used, l, panel, "play", m.Status, snap.padHint(m.Hint))
}
