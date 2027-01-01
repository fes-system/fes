package tenfoot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/romfiles"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
)

const (
	tapePickerKindSlot    = "slot"
	tapePickerKindOSK     = "osk"
	tapePickerKindRoot    = "root"
	tapePickerKindParent  = "parent"
	tapePickerKindDir     = "dir"
	tapePickerKindFile    = "file"
	tapePickerKindEject   = "eject"
	tapePickerKindStarter = "starter"
	// tapePickerKindSetDisk is one disk of the running game's set.
	tapePickerKindSetDisk = "set-disk"

	tapePickerOSKLabel   = "Type a path…"
	tapePickerEjectLabel = "Eject media"
	tapePickerTitle      = "Change media"
)

// tapePickerSlotState keeps each slot's browsing and set state while the
// multi-slot picker is open.
type tapePickerSlotState struct {
	Path      string
	AtRoots   bool
	Index     int
	Starters  []hostclient.HardwareTape
	Set       []TapePickerRow
	SetLoaded bool
}

// TapePickerRow is one selectable line in the running machine media selector.
type TapePickerRow struct {
	Name       string
	Path       string
	Kind       string
	Unit       uint8
	Size       int64
	Selectable bool
	Starter    *hostclient.HardwareTape
	// SetMediaID and SetMediaName name a set disk: the library medium and
	// the file name it is put in under.
	SetMediaID, SetMediaName string
}

// TapePickerSnapshot is renderer-facing state for the running media selector.
type TapePickerSnapshot struct {
	Open         bool
	Title        string
	Current      string
	Path         string
	Index        int
	Rows         []TapePickerRow
	Status       string
	Busy         bool
	Hint         string
	Medium       string // artwork for the particular drive under the cursor
	DriveLabel   string
	Device       string // catalog model and optional drive name
	KeyboardHint string
}

func tapePickerHint(kind InputKind) string {
	return selectWord(kind) + " insert  " + detailsWord(kind) + " info  " + backWord(kind) + " back"
}

// S is a menu command only while the picker owns input. Esc navigates back
// through folders and slots without stopping the running machine.
func mediaControlsHint(kind InputKind) string {
	hint := selectWord(kind) + " select  " + detailsWord(kind) + " info  " + backWord(kind) + " back"
	if kind == InputKeyboard || kind == InputMouse {
		hint += "  S stop game"
	}
	return hint
}

func appendTapePickerFilesystemRoot(rows []TapePickerRow, name, path string) []TapePickerRow {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." || pickerSkipsPath(path) {
		return rows
	}
	for _, row := range rows {
		if row.Kind == tapePickerKindRoot && row.Path == path {
			return rows
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return rows
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(path)
	}
	return append(rows, TapePickerRow{Name: name, Path: path, Kind: tapePickerKindRoot})
}

// tapePickerVolumeRoots supplements saved storage roots with local mounts.
// Roots are included only when they exist on the device running tenfoot.
var tapePickerVolumeRoots = []string{"/Volumes", "/media", "/run/media", "/mnt/emuhd"}

func listTapePickerDir(p *hostclient.SessionCorePackage, unit uint8, path string) ([]TapePickerRow, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return nil, fmt.Errorf("folder path is empty")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(path)
	rows := []TapePickerRow{{
		Name: "..",
		Path: parent,
		Kind: tapePickerKindParent,
	}}
	var dirs, files []TapePickerRow
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(path, name)
		if pickerSkipsPath(full) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.IsDir() {
			dirs = append(dirs, TapePickerRow{Name: name + "/", Path: full, Kind: tapePickerKindDir})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if !listsSessionUnitFile(p, unit, name, info.Size()) {
			continue
		}
		files = append(files, TapePickerRow{
			Name:       name,
			Path:       full,
			Kind:       tapePickerKindFile,
			Size:       info.Size(),
			Selectable: true,
		})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name) })
	return tapePickerFolderActions(append(append(rows, dirs...), files...), !hostclient.CartridgeSwapCapable(p)), nil
}

// A linked cartridge has no eject: the machine always runs one.
func tapePickerFolderActions(rows []TapePickerRow, eject bool) []TapePickerRow {
	var actions []TapePickerRow
	if eject {
		actions = append(actions, TapePickerRow{Name: tapePickerEjectLabel, Kind: tapePickerKindEject, Selectable: true})
	}
	actions = append(actions, TapePickerRow{Name: tapePickerOSKLabel, Kind: tapePickerKindOSK, Selectable: true})
	if len(rows) != 0 && rows[0].Kind == tapePickerKindParent {
		return append(append(append([]TapePickerRow(nil), rows[:1]...), actions...), rows[1:]...)
	}
	return append(actions, rows...)
}

func tapePickerRowLabel(row TapePickerRow) string {
	switch row.Kind {
	case tapePickerKindFile:
		label := row.Name + "  ·  " + formatByteSize(row.Size)
		if row.Selectable {
			return label + "  ·  Select"
		}
		return label
	case tapePickerKindSlot, tapePickerKindEject, tapePickerKindSetDisk:
		return row.Name
	case tapePickerKindStarter:
		if row.Starter != nil && row.Starter.MediaID != "" {
			return row.Name + "  ·  Saved program"
		}
		return row.Name + "  ·  Starter tape"
	case tapePickerKindDir, tapePickerKindRoot, tapePickerKindParent:
		return row.Name
	default:
		return row.Name
	}
}

func liveMediaStatusMessage(err error) string {
	if err == nil {
		return ""
	}
	if api, ok := err.(*protocol.APIError); ok {
		msg := strings.TrimSpace(api.Message)
		if msg != "" {
			return msg
		}
	}
	return err.Error()
}

func sessionMediaUnit(p *hostclient.SessionCorePackage, unit uint8) (protocol.MediaUnitStatus, bool) {
	if p == nil {
		return protocol.MediaUnitStatus{}, false
	}
	for _, u := range p.MediaUnits {
		if u.Unit == unit {
			return u, true
		}
	}
	return protocol.MediaUnitStatus{}, false
}

func (a *App) tapePickerCanReturnToSlotsLocked() bool {
	return !a.tapePickerOpenedDirect && !a.sessionCartridgeLocked() && len(hostclient.LiveMediaUnits(a.tapePickerSession.CorePackage)) > 1
}

func (a *App) saveTapePickerSlotStateLocked() {
	if a.tapePickerAtSlots || a.tapePickerSlots == nil {
		return
	}
	st := a.tapePickerSlots[a.tapePickerUnit]
	if st == nil {
		st = &tapePickerSlotState{}
		a.tapePickerSlots[a.tapePickerUnit] = st
	}
	st.Path = a.tapePickerPath
	st.AtRoots = a.tapePickerAtRoots
	st.Index = a.tapePickerIndex
	st.Starters = a.tapePickerStarters
	st.Set = a.tapePickerSet
}

func slotRowLabel(s hostclient.SessionResult, u protocol.MediaUnitStatus) string {
	label := hostclient.LiveMediaUnitLabel(u)
	switch u.State {
	case protocol.MediaUnitEmpty:
		return label + " · Empty"
	case protocol.MediaUnitLoading:
		return label + " · Loading…"
	default:
		if name := s.MediaNameForUnit(u.Unit); name != "" {
			return label + " · Inserted: " + name
		}
		return label + " · Ready"
	}
}

func (a *App) tapePickerSnapshotLocked() TapePickerSnapshot {
	if !a.tapePickerOpen || a.guestKeyboard.Machine != "" {
		return TapePickerSnapshot{}
	}
	status := a.tapePickerStatus
	if a.roomSessionNotice != "" {
		status += " · " + a.roomSessionNotice
	}
	title := tapePickerTitle
	unit := a.tapePickerUnit
	current := currentUnitMediaLabel(a.session, a.tapePickerUnit)
	if a.tapePickerAtSlots {
		current = "Choose a drive or slot"
		if row, ok := a.tapePickerRowLocked(); ok {
			unit = row.Unit
		}
	} else if len(hostclient.LiveMediaUnits(a.tapePickerSession.CorePackage)) > 1 {
		if u, ok := sessionMediaUnit(a.tapePickerSession.CorePackage, a.tapePickerUnit); ok {
			title = tapePickerTitle + " · " + hostclient.LiveMediaUnitLabel(u)
		}
	}
	var medium, device, driveLabel string
	keys := ""
	hint := tapePickerHint(a.affinity.current.Kind)
	if a.mediaControlsDirect {
		hint = mediaControlsHint(a.affinity.current.Kind)
	}
	if a.mediaControlsDirect && a.roomOverlayLocked() && samePlayHIDSession(a.session, a.tapePickerSession) {
		if u, ok := sessionMediaUnit(a.session.CorePackage, unit); ok {
			medium = mediumArt(u.Interface)
			if medium == "" {
				_, drive := desktopSlot(a.machineArtLocked(), u.Unit, u.Interface)
				medium, driveLabel = drive.medium, drive.label
			}
			if medium != "" {
				current = currentUnitMediaLabel(a.session, unit)
				core := a.overlayCoreLocked()
				device = strings.TrimSpace(core.Label)
				if u.Interface == protocol.C64TapeInterface() {
					device = "Commodore Datassette"
				}
				if p := core.Presentation; p != nil && medium != "tape" && p.Drive != "" && device != "" {
					device += " · " + p.Drive
				}
			}
		}
		if a.guestKeyboardMachineLocked() != "" {
			keys = "X Keyboard"
			// F and pad Y still show media details here. The arrow makes
			// clear that the toggle belongs to the keyboard opened with X.
			if a.programmingAvailableLocked() {
				keys += " → " + programmingShortcut(a.affinity.current.Kind, a.programming.enabled[a.session.CorePackage.CoreID])
			}
		}
	}
	return TapePickerSnapshot{
		Medium:       medium,
		DriveLabel:   driveLabel,
		Device:       device,
		KeyboardHint: keys,
		Open:         true,
		Title:        title,
		Current:      current,
		Path:         a.pickerDisplayPathLocked(a.tapePickerPath),
		Index:        a.tapePickerIndex,
		Rows:         append([]TapePickerRow(nil), a.tapePickerRows...),
		Status:       status,
		Busy:         a.tapePickerBusy,
		Hint:         hint,
	}
}

func (a *App) closeTapePickerLocked() {
	// Invalidate in-flight arm/eject. Home and Settings dismiss the overlay
	// without waiting, and a later success must not applySession or paint
	// Tape armed/ejected onto a stopped sofa.
	a.tapePickerGen++
	a.tapePickerOpen = false
	a.tapePickerAtSlots = false
	a.tapePickerBusy = false
	a.tapePickerOpenedDirect = false
	a.tapePickerUnit = 0
	a.tapePickerSlots = nil
	a.tapePickerStatus = ""
	a.tapePickerRows = nil
	a.tapePickerIndex = 0
	a.tapePickerPath = ""
	a.tapePickerAtRoots = false
	a.tapePickerSession = hostclient.SessionResult{}
	a.tapePickerStarters = nil
	a.tapePickerSet = nil
	if a.settingsOSKKind == settingsOSKTapePath {
		a.closeSettingsOSKLocked()
	}
}

// sessionMediaOfferedLocked is the media selector over a running machine: a
// live tape or disk unit, or a linked cartridge that is swapped by relaunch.
func (a *App) sessionMediaOfferedLocked() bool {
	p := a.session.CorePackage
	return a.session.State == "active" && a.liveControlsOfferedLocked() &&
		(hostclient.RemovableMediaCapable(p) || hostclient.CartridgeSwapCapable(p))
}

func (a *App) sessionLiveMediaOfferedLocked() bool {
	return a.session.State == "active" && hostclient.RemovableMediaCapable(a.session.CorePackage) && a.liveControlsOfferedLocked()
}

func (a *App) cartridgeSwapOfferedLocked() bool {
	return a.session.State == "active" && a.liveControlsOfferedLocked() &&
		hostclient.CartridgeSwapCapable(a.session.CorePackage)
}

// sessionCartridgeLocked is a selector that changes the linked cartridge.
func (a *App) sessionCartridgeLocked() bool {
	return hostclient.CartridgeSwapCapable(a.tapePickerSession.CorePackage)
}

// admitSessionUnitMedia is a file the running machine's selector can use for unit.
func admitSessionUnitMedia(p *hostclient.SessionCorePackage, unit uint8, name string, size int64) bool {
	if hostclient.CartridgeSwapCapable(p) {
		return hostclient.AdmitCartridge(p, name, size)
	}
	return hostclient.AdmitUnitMedia(p, unit, name, size)
}

// listsSessionUnitFile is a file the selector shows for unit: one it can use,
// or a zip that may hold one.
func listsSessionUnitFile(p *hostclient.SessionCorePackage, unit uint8, name string, size int64) bool {
	return admitSessionUnitMedia(p, unit, name, size) || opensSessionUnitZip(p, unit, name) && size <= storage.MaxFileBytes
}

// opensSessionUnitZip reports a zip for a disk drive or a cassette deck.
func opensSessionUnitZip(p *hostclient.SessionCorePackage, unit uint8, name string) bool {
	if !romfiles.IsZIP(name) || hostclient.CartridgeSwapCapable(p) {
		return false
	}
	u, ok := sessionMediaUnit(p, unit)
	return ok && u.Interface != protocol.AtapiCdInterface()
}

func sessionUnitMediaAdmissionError(p *hostclient.SessionCorePackage, unit uint8) *protocol.APIError {
	if hostclient.CartridgeSwapCapable(p) {
		return protocol.LiveMediaRequestError()
	}
	return hostclient.UnitMediaRequestError(p, unit)
}

func (a *App) tapePickerPromptLocked() string {
	if a.sessionCartridgeLocked() {
		return "Choose a cartridge for the running machine."
	}
	if u, ok := sessionMediaUnit(a.tapePickerSession.CorePackage, a.tapePickerUnit); ok {
		switch u.Interface {
		case protocol.C64TapeInterface(), protocol.Zx81TapeInterface(), protocol.SpectrumTapeInterface():
			return "Choose a tape for " + hostclient.LiveMediaUnitLabel(u) + "."
		case protocol.AtapiCdInterface():
			return "Choose a disc image for " + hostclient.LiveMediaUnitLabel(u) + "."
		default:
			return "Choose a disk for " + hostclient.LiveMediaUnitLabel(u) + "."
		}
	}
	return "Choose tape or disk media for the running machine."
}

func (a *App) openTapePickerLocked() {
	a.openTapePickerUnitLocked(0, false)
}

func (a *App) openTapePickerForUnitLocked(unit uint8) {
	a.openTapePickerUnitLocked(unit, true)
}

func (a *App) openTapePickerUnitLocked(unit uint8, directUnit bool) {
	if !a.sessionMediaOfferedLocked() {
		a.status = "Removable media is unavailable for this running machine."
		a.roomSessionNotice = a.status
		return
	}
	if a.tapePickerBusy || a.sessionDisplayBusy {
		return
	}
	if a.kitSessionDisplayPlaneLocked() && !a.launcherDisplayFocusedLocked() {
		a.beginSessionDisplayLocked(protocol.SessionDisplayFocused, true)
		return
	}
	units := hostclient.LiveMediaUnits(a.session.CorePackage)
	cartridge := hostclient.CartridgeSwapCapable(a.session.CorePackage)
	if directUnit && !cartridge {
		found := unit == 0 && len(units) == 0 && hostclient.LiveMediaCapable(a.session.CorePackage)
		for _, u := range units {
			if u.Unit == unit {
				found = true
				break
			}
		}
		if !found {
			a.status = "That media slot is unavailable for this running machine."
			a.roomSessionNotice = a.status
			return
		}
	}
	a.beginCartridgeControlsLocked()
	a.releasePlayHIDLocked()
	a.suppressHeldPlayKeysLocked()
	a.closeFirmwarePickerLocked()
	a.closeDetailLocked()
	a.roomChoiceOpen = false
	a.roomChoice = nil
	a.tapePickerOpen = true
	a.tapePickerAtSlots = false
	a.tapePickerOpenedDirect = directUnit
	a.tapePickerSession = a.session
	a.tapePickerBusy = false
	a.tapePickerSlots = map[uint8]*tapePickerSlotState{}
	a.tapePickerGen++
	a.refreshStorageRootsLocked()
	switch {
	case cartridge:
		a.tapePickerUnit = 0
		a.tapePickerStarters = nil
		a.tapePickerSet = nil
		a.showTapePickerRootsLocked(a.tapePickerPromptLocked())
	case directUnit:
		a.enterTapePickerSlotLocked(unit)
	case len(units) <= 1:
		target := uint8(0)
		if len(units) == 1 {
			target = units[0].Unit
		}
		a.enterTapePickerSlotLocked(target)
	default:
		a.showTapePickerSlotsLocked()
	}
}

func (a *App) showTapePickerSlotsLocked() {
	a.saveTapePickerSlotStateLocked()
	units := hostclient.LiveMediaUnits(a.tapePickerSession.CorePackage)
	rows := make([]TapePickerRow, 0, len(units))
	for _, u := range units {
		rows = append(rows, TapePickerRow{
			Name:       slotRowLabel(a.session, u),
			Kind:       tapePickerKindSlot,
			Unit:       u.Unit,
			Selectable: true,
		})
	}
	a.tapePickerAtSlots = true
	a.tapePickerAtRoots = false
	a.tapePickerPath = ""
	a.tapePickerRows = rows
	a.tapePickerIndex = 0
	a.tapePickerStatus = "Choose a drive or slot."
	a.status = a.tapePickerStatus
}

func (a *App) enterTapePickerSlotLocked(unit uint8) {
	if !a.tapePickerAtSlots && a.tapePickerPath != "" {
		a.saveTapePickerSlotStateLocked()
	}
	if a.tapePickerSlots == nil {
		a.tapePickerSlots = map[uint8]*tapePickerSlotState{}
	}
	slot := a.tapePickerSlots[unit]
	if slot == nil {
		slot = &tapePickerSlotState{AtRoots: true}
		a.tapePickerSlots[unit] = slot
	}
	a.tapePickerAtSlots = false
	a.tapePickerUnit = unit
	a.tapePickerStarters = slot.Starters
	a.tapePickerSet = slot.Set
	if slot.Path != "" && !slot.AtRoots {
		a.showTapePickerDirLocked(slot.Path, "")
		if slot.Index >= 0 && slot.Index < len(a.tapePickerRows) {
			a.tapePickerIndex = slot.Index
		}
	} else {
		a.showTapePickerRootsLocked(a.tapePickerPromptLocked())
	}
	if a.client != nil && !a.sessionCartridgeLocked() {
		parent := a.ctx
		if parent == nil {
			parent = context.Background()
		}
		if unit == 0 && hostclient.LiveMediaCapable(a.tapePickerSession.CorePackage) && len(slot.Starters) == 0 {
			go a.fetchLiveTapeStarters(parent, a.tapePickerGen, unit, a.tapePickerSession.GameID)
		}
		if !slot.SetLoaded {
			slot.SetLoaded = true
			go a.fetchSetDisks(parent, a.tapePickerGen, a.tapePickerSession, unit)
		}
	}
}

func (a *App) fetchLiveTapeStarters(parent context.Context, gen int, unit uint8, gameID string) {
	if gameID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tapes, err := a.client.ZX81TapesForGame(ctx, gameID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil || !a.tapePickerOpen || a.tapePickerGen != gen {
		return
	}
	var starters []hostclient.HardwareTape
	for _, tape := range tapes {
		if tape.ID != "" && protocol.ValidateDigest(tape.SHA256) == nil && protocol.AdmitTapeMediaName(tape.Filename) {
			starters = append(starters, tape)
		}
	}
	if a.tapePickerSlots != nil {
		slot := a.tapePickerSlots[unit]
		if slot == nil {
			slot = &tapePickerSlotState{AtRoots: true}
			a.tapePickerSlots[unit] = slot
		}
		slot.Starters = starters
	}
	if !a.tapePickerAtSlots && a.tapePickerUnit == unit {
		a.tapePickerStarters = starters
		if a.tapePickerAtRoots {
			a.appendTapeStartersLocked()
		}
	}
}

func (a *App) appendTapeStartersLocked() {
	for _, tape := range a.tapePickerStarters {
		copy := tape
		a.tapePickerRows = append(a.tapePickerRows, TapePickerRow{Name: tape.Name, Kind: tapePickerKindStarter, Selectable: true, Starter: &copy})
	}
}

func (a *App) showTapePickerRootsLocked(status string) {
	a.tapePickerAtSlots = false
	a.tapePickerAtRoots = true
	a.tapePickerPath = ""
	a.tapePickerRows = nil
	if !a.sessionCartridgeLocked() {
		a.tapePickerRows = append(a.tapePickerRows, TapePickerRow{Name: tapePickerEjectLabel, Kind: tapePickerKindEject, Selectable: true})
	}
	a.tapePickerRows = append(a.tapePickerRows, a.tapePickerSet...)
	for _, r := range a.storagePickerRootsLocked("media") {
		a.tapePickerRows = append(a.tapePickerRows, TapePickerRow{Name: r.Name, Path: r.Path, Kind: r.Kind})
	}
	for _, path := range tapePickerVolumeRoots {
		a.tapePickerRows = appendTapePickerFilesystemRoot(a.tapePickerRows, filepath.Base(path), path)
	}
	a.appendTapeStartersLocked()
	a.tapePickerIndex = 0
	a.tapePickerStatus = status
	a.status = status
}

func (a *App) showTapePickerDirLocked(path, status string) {
	if path == "" {
		a.showTapePickerRootsLocked("")
		return
	}
	if _, _, _, ok := splitDrivePath(path); ok {
		a.loadDrivePickerDirLocked(path, "tape")
		return
	}
	rows, err := listTapePickerDir(a.tapePickerSession.CorePackage, a.tapePickerUnit, path)
	if err != nil {
		a.tapePickerStatus = err.Error()
		a.status = a.tapePickerStatus
		return
	}
	a.tapePickerAtSlots = false
	a.tapePickerAtRoots = false
	a.tapePickerPath = filepath.Clean(path)
	a.tapePickerRows = rows
	a.tapePickerIndex = 0
	a.tapePickerStatus = status
	if status != "" {
		a.status = status
	}
}

// A selector opened from play returns directly to the captured machine.
func (a *App) dismissMediaControlsLocked() {
	direct := a.mediaControlsDirect
	a.closeTapePickerLocked()
	if direct {
		a.resumeRoomSessionLocked()
	}
}

// currentMediaLabel reports unit 0's media label.
func currentMediaLabel(s hostclient.SessionResult) string {
	return currentUnitMediaLabel(s, 0)
}

// currentUnitMediaLabel prefers observed unit state to the host's last
// confirmed filename for unit. Original filenames cannot be recovered from a
// content digest.
func currentUnitMediaLabel(s hostclient.SessionResult, unit uint8) string {
	if u, ok := sessionMediaUnit(s.CorePackage, unit); ok {
		if u.State == protocol.MediaUnitEmpty {
			return "No media inserted"
		}
		if u.State == protocol.MediaUnitLoading {
			return "Media loading…"
		}
		if name := s.MediaNameForUnit(unit); name != "" {
			return "Inserted: " + name
		}
		return "Inserted media name unavailable"
	}
	if unit == 0 && s.MediaEjected {
		return "No media inserted"
	}
	if name := s.MediaNameForUnit(unit); name != "" {
		return "Inserted: " + name
	}
	return "Inserted media name unavailable"
}
