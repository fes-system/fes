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
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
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

// TapePickerRow is one selectable line in the running machine media selector.
type TapePickerRow struct {
	Name       string
	Path       string
	Kind       string
	Size       int64
	Selectable bool
	Starter    *hostclient.HardwareTape
	// SetMediaID and SetMediaName name a set disk: the library medium and
	// the file name it is put in under.
	SetMediaID, SetMediaName string
}

// TapePickerSnapshot is renderer-facing state for the running media selector.
type TapePickerSnapshot struct {
	Open    bool
	Title   string
	Current string
	Path    string
	Index   int
	Rows    []TapePickerRow
	Status  string
	Busy    bool
	Hint    string
}

func tapePickerHint(kind InputKind) string {
	return selectWord(kind) + " insert  " + detailsWord(kind) + " info  " + backWord(kind) + " back"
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

func listTapePickerDir(p *hostclient.SessionCorePackage, path string) ([]TapePickerRow, error) {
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
		if !admitSessionMedia(p, name, info.Size()) {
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
	case tapePickerKindEject, tapePickerKindSetDisk:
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

func (a *App) tapePickerSnapshotLocked() TapePickerSnapshot {
	if !a.tapePickerOpen {
		return TapePickerSnapshot{}
	}
	status := a.tapePickerStatus
	if a.roomSessionNotice != "" {
		status += " · " + a.roomSessionNotice
	}
	return TapePickerSnapshot{
		Open:    true,
		Title:   tapePickerTitle,
		Current: currentMediaLabel(a.session),
		Path:    a.pickerDisplayPathLocked(a.tapePickerPath),
		Index:   a.tapePickerIndex,
		Rows:    append([]TapePickerRow(nil), a.tapePickerRows...),
		Status:  status,
		Busy:    a.tapePickerBusy,
		Hint:    tapePickerHint(a.affinity.current.Kind),
	}
}

func (a *App) closeTapePickerLocked() {
	// Invalidate in-flight arm/eject. Home and Settings dismiss the overlay
	// without waiting, and a later success must not applySession or paint
	// Tape armed/ejected onto a stopped sofa.
	a.tapePickerGen++
	a.tapePickerOpen = false
	a.tapePickerBusy = false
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

func (a *App) colecoCartridgeOfferedLocked() bool {
	return a.session.State == "active" && a.colecoSessionLocked() && a.liveControlsOfferedLocked() &&
		hostclient.CartridgeSwapCapable(a.session.CorePackage)
}

// sessionCartridgeLocked is a selector that changes the linked cartridge.
func (a *App) sessionCartridgeLocked() bool {
	return hostclient.CartridgeSwapCapable(a.tapePickerSession.CorePackage)
}

// admitSessionMedia is a file the running machine's selector can use.
func admitSessionMedia(p *hostclient.SessionCorePackage, name string, size int64) bool {
	return hostclient.AdmitRemovableMedia(p, name, size) || hostclient.AdmitCartridge(p, name, size)
}

func sessionMediaAdmissionError(p *hostclient.SessionCorePackage, name string) *protocol.APIError {
	if hostclient.RemovableMediaCapable(p) {
		return hostclient.RemovableMediaRequestError(p, name)
	}
	return protocol.LiveMediaRequestError()
}

func (a *App) tapePickerPromptLocked() string {
	if a.sessionCartridgeLocked() {
		return "Choose a cartridge for the running machine."
	}
	return "Choose tape or disk media for the running machine."
}

func (a *App) openTapePickerLocked() {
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
	a.beginColecoCartridgeControlsLocked()
	a.releasePlayHIDLocked()
	a.suppressHeldPlayKeysLocked()
	a.closeFirmwarePickerLocked()
	a.closeDetailLocked()
	a.roomChoiceOpen = false
	a.roomChoice = nil
	a.tapePickerOpen = true
	a.tapePickerSession = a.session
	a.tapePickerBusy = false
	a.tapePickerGen++
	a.refreshStorageRootsLocked()
	a.showTapePickerRootsLocked(a.tapePickerPromptLocked())
	if a.client != nil {
		parent := a.ctx
		if parent == nil {
			parent = context.Background()
		}
		if hostclient.LiveMediaCapable(a.session.CorePackage) {
			go a.fetchLiveTapeStarters(parent, a.tapePickerGen, a.tapePickerSession.GameID)
		}
		// Any running machine's game may be a set, whatever its drive.
		go a.fetchSetDisks(parent, a.tapePickerGen, a.tapePickerSession)
	}
}

func (a *App) fetchLiveTapeStarters(parent context.Context, gen int, gameID string) {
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
	for _, tape := range tapes {
		if tape.ID != "" && protocol.ValidateDigest(tape.SHA256) == nil && protocol.AdmitTapeMediaName(tape.Filename) {
			a.tapePickerStarters = append(a.tapePickerStarters, tape)
		}
	}
	if a.tapePickerAtRoots {
		a.appendTapeStartersLocked()
	}
}

func (a *App) appendTapeStartersLocked() {
	for _, tape := range a.tapePickerStarters {
		copy := tape
		a.tapePickerRows = append(a.tapePickerRows, TapePickerRow{Name: tape.Name, Kind: tapePickerKindStarter, Selectable: true, Starter: &copy})
	}
}

func (a *App) showTapePickerRootsLocked(status string) {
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
	rows, err := listTapePickerDir(a.tapePickerSession.CorePackage, path)
	if err != nil {
		a.tapePickerStatus = err.Error()
		a.status = a.tapePickerStatus
		return
	}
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

// currentMediaLabel prefers observed unit state to the host's last confirmed
// filename. Original filenames cannot be recovered from a content digest.
func currentMediaLabel(s hostclient.SessionResult) string {
	if u, ok := hostclient.RemovableMediaUnit(s.CorePackage); ok {
		if u.State == protocol.MediaUnitEmpty {
			return "No media inserted"
		}
		if u.State == protocol.MediaUnitLoading {
			return "Media loading…"
		}
	}
	if s.MediaEjected {
		return "No media inserted"
	}
	if s.MediaName != "" {
		return "Inserted: " + s.MediaName
	}
	return "Inserted media name unavailable"
}
