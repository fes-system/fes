package tenfoot

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// changeSessionDiskLocked puts one library disk of the running game's set in
// its drive: the core screen's Next disk. It uses the same change as the
// in-play picker, by media ID and the file name the disk was imported under,
// and leaves the room where it is.
func (a *App) changeSessionDiskLocked(unit uint8, mediaID, name string) {
	if !a.sessionLiveMediaOfferedLocked() {
		a.roomSessionNotice = "This running machine can't change its media from here."
		a.status = a.roomSessionNotice
		return
	}
	if a.tapePickerBusy || a.diskChangeBusy || a.client == nil {
		return
	}
	a.diskChangeBusy = true
	prior := a.session
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	a.status = "Putting in " + name + "…"
	go func() {
		result, err := putSetDisk(ctx, a.client, prior, unit, mediaID, name)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.diskChangeBusy = false
		if !samePlayHIDSession(a.session, prior) {
			return
		}
		if err != nil {
			if !protocol.LiveMediaNoChange(err) {
				a.clearCachedSessionUnitNameLocked(unit)
			}
			a.roomSessionNotice = liveMediaStatusMessage(err)
			a.status = a.roomSessionNotice
			return
		}
		a.applySessionLocked(result)
		a.status = name + " is in."
		if a.room != nil {
			a.room.Resume()
		}
	}()
}

const diskNoticeTime = 4 * time.Second

func (a *App) setDiskNoticeLocked(text string) {
	a.status, a.diskNotice, a.diskNoticeUntil = text, text, time.Now().Add(diskNoticeTime)
}

// nextSessionDiskLocked is Shift+F12 during play: the first drive whose title
// has a disk set takes the disk after the one in it, after the last one the
// first again. The machine keeps the screen and its input. With no set to step
// through it opens the menu as F12 does. On the open menu it is the row that
// names it. It reports whether it took the key; without a machine that can
// change its media, or elsewhere in the launcher, the key is a plain F12.
func (a *App) nextSessionDiskLocked(down bool) bool {
	if a.playMenuOpenLocked() && a.stopPhase != "stopping" && !a.retryStopLock {
		if !slices.ContainsFunc(a.playMenuRowsLocked(), func(r PlayMenuRow) bool { return r.ID == playMenuNext }) {
			return false
		}
		if down {
			a.choosePlayMenuLocked(playMenuNext)
		}
		return true
	}
	if !a.sessionLiveMediaOfferedLocked() || a.client == nil || a.stopPhase == "stopping" || a.retryStopLock ||
		a.roomDuringPlay || a.sessionDisplayBusy || a.sessionDisplayUncertain || a.tapePickerOpen || a.firmwarePickerOpen {
		return false
	}
	if !down || a.diskChangeBusy || a.tapePickerBusy {
		return true
	}
	a.diskChangeBusy = true
	client, prior := a.client, a.session
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	a.setDiskNoticeLocked("Changing the disk…")
	go func() {
		disk, _, found := nextSetDisk(ctx, client, prior)
		var result hostclient.SessionResult
		var err error
		if found {
			result, err = putSetDisk(ctx, client, prior, disk.Unit, disk.SetMediaID, disk.SetMediaName)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.diskChangeBusy = false
		if !samePlayHIDSession(a.session, prior) {
			a.diskNotice = ""
			return
		}
		switch {
		case err != nil:
			if !protocol.LiveMediaNoChange(err) {
				a.clearCachedSessionUnitNameLocked(disk.Unit)
			}
			a.setDiskNoticeLocked(liveMediaStatusMessage(err))
		case !found:
			// No set to step through: choose the disk in the menu instead.
			a.diskNotice, a.status = "", ""
			a.handleCommandLocked(CmdHome, time.Now())
		default:
			a.applySessionLocked(result)
			position, _, _ := strings.Cut(disk.Name, " · ")
			a.setDiskNoticeLocked(position + " is in.")
		}
	}()
	return true
}

// nextSetDisk finds the disk that follows the one in the first drive with a
// disk set. found is false when no drive has one, when the disk in the drive is
// not part of its title's set, and when the set can't be read. inDrive is the
// place of the one in the drive, such as "Disk 1 of 2".
func nextSetDisk(parent context.Context, client *Client, session hostclient.SessionResult) (next TapePickerRow, inDrive string, found bool) {
	if session.GameID == "" {
		return TapePickerRow{}, "", false
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	entry, err := client.CoreEntry(ctx, session.GameID)
	if err != nil {
		return TapePickerRow{}, "", false
	}
	units := []uint8{0}
	if live := hostclient.LiveMediaUnits(session.CorePackage); len(live) > 0 {
		units = units[:0]
		for _, u := range live {
			units = append(units, u.Unit)
		}
	}
	for _, unit := range units {
		if rows, next := sessionSetDiskRows(entry, session, unit); next >= 0 {
			for _, row := range rows {
				if strings.HasSuffix(row.Name, setDiskInDrive) {
					inDrive, _, _ = strings.Cut(row.Name, " · ")
				}
			}
			return rows[next], inDrive, true
		}
	}
	return TapePickerRow{}, "", false
}

// sessionSetDiskRows is setDiskRows for the disk the session has in unit.
func sessionSetDiskRows(entry hostclient.CoreEntry, session hostclient.SessionResult, unit uint8) ([]TapePickerRow, int) {
	inDriveID := ""
	if u, ok := sessionMediaUnit(session.CorePackage, unit); ok && u.Persistence != nil {
		inDriveID = u.Persistence.BaseMediaID
	}
	return setDiskRows(entry, unit, inDriveID, session.MediaNameForUnit(unit))
}

// putSetDisk puts one library disk of the running game's set in its drive. A
// PC or Amiga floppy drive takes it bound to its saved changes; any other unit
// takes it through the live media change.
func putSetDisk(ctx context.Context, client *Client, prior hostclient.SessionResult, unit uint8, mediaID, name string) (hostclient.SessionResult, error) {
	if u, ok := sessionMediaUnit(prior.CorePackage, unit); ok && u.Interface == protocol.PcFloppyInterface() {
		return client.InsertPcFloppyForSession(ctx, prior, unit, prior.GameID, mediaID, name, false)
	}
	return client.ReplaceUnitMediaForSession(ctx, prior, unit, mediaID, name)
}

// holdsDiskSet reports a slot role whose games come on several disks or tapes.
func holdsDiskSet(role string) bool {
	return role == protocol.DiskRole || role == protocol.CassetteRole || role == protocol.FloppyRole
}

// setWord names one medium of a set in its drive's terms: "disk", or "tape"
// for a cassette deck.
func setWord(role string) string {
	if role == protocol.CassetteRole {
		return "tape"
	}
	return "disk"
}

// maxSetDisks matches the host's limit on one title's set, disk 1 included.
const maxSetDisks = 16

// diskSetMembers is the picked file's disk set from the folder it was picked
// in: every file whose name carries the same "(Disk N of M)" tag around the
// same name, ordered by disk number. It is nil when the name has no tag, the
// folder holds no other disk of it, two files claim one number, or the set
// is too large.
func diskSetMembers(rows []FirmwarePickerRow, path string) []FirmwarePickerRow {
	var key string
	found := false
	for _, row := range rows {
		if row.Kind == firmwarePickerKindFile && row.Path == path {
			var ok bool
			key, _, _, ok = protocol.DiskSetPosition(row.Name)
			found = ok
			break
		}
	}
	if !found {
		return nil
	}
	byIndex := map[int]FirmwarePickerRow{}
	for _, row := range rows {
		if row.Kind != firmwarePickerKindFile {
			continue
		}
		k, i, _, ok := protocol.DiskSetPosition(row.Name)
		if !ok || k != key {
			continue
		}
		if _, dup := byIndex[i]; dup {
			return nil
		}
		byIndex[i] = row
	}
	if len(byIndex) < 2 || len(byIndex) > maxSetDisks {
		return nil
	}
	indexes := make([]int, 0, len(byIndex))
	for i := range byIndex {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	out := make([]FirmwarePickerRow, 0, len(indexes))
	for _, i := range indexes {
		out = append(out, byIndex[i])
	}
	return out
}

// importedDisk is one disk of a set, imported into the library.
type importedDisk struct {
	MediaID, Name string
}

// pickedDiskSet is what a picked file brings into a drive that holds sets: its
// disk set from the same folder, or the disks in a zip. It is nil for a file
// that is one disk.
func pickedDiskSet(rows []FirmwarePickerRow, path string) []FirmwarePickerRow {
	if members := diskSetMembers(rows, path); members != nil {
		return members
	}
	if romfiles.IsZIP(path) {
		return []FirmwarePickerRow{{Path: path}}
	}
	return nil
}

// importDiskFiles imports each file of a set in order, and of a zip the disks
// in it. admit checks each disk's name and size against the drive.
func (a *App) importDiskFiles(ctx context.Context, manager *storage.Manager, role string, members []FirmwarePickerRow, admit func(name string, size int64) error) ([]importedDisk, error) {
	out := make([]importedDisk, 0, len(members))
	for _, m := range members {
		f, size, name, err := a.openSetupMediaFile(ctx, manager, m.Path, role)
		if err != nil {
			return nil, err
		}
		if romfiles.IsZIP(name) {
			zipped, err := a.importZipDisks(ctx, role, f, size, admit)
			f.Close()
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			for _, d := range zipped {
				out = addImportedDisk(out, d)
			}
			if len(out) > maxSetDisks {
				return nil, fmt.Errorf("these zips hold more %ss than a game takes, which is %d", setWord(role), maxSetDisks)
			}
			continue
		}
		if err := admit(name, size); err != nil {
			f.Close()
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		media, err := a.importSetupMedia(ctx, role, name, size, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, importedDisk{MediaID: media.MediaID, Name: name})
	}
	return out, nil
}

// addImportedDisk adds a zipped disk to a set. Two equal disks, such as blank
// ones for saves, are one in the library, and a set holds each once.
func addImportedDisk(disks []importedDisk, d importedDisk) []importedDisk {
	if slices.ContainsFunc(disks, func(o importedDisk) bool { return o.MediaID == d.MediaID }) {
		return disks
	}
	return append(disks, d)
}

// importZipDisks imports the disks in a zip of size bytes.
func (a *App) importZipDisks(ctx context.Context, role string, f io.Reader, size int64, admit func(name string, size int64) error) ([]importedDisk, error) {
	disks, err := readZipDisks(f, size, admit)
	if err != nil {
		return nil, err
	}
	word := setWord(role)
	if len(disks) == 0 {
		return nil, fmt.Errorf("this zip holds no %s for this drive", word)
	}
	if len(disks) > maxSetDisks {
		return nil, fmt.Errorf("this zip holds %d %ss, and a game takes %d at most", len(disks), word, maxSetDisks)
	}
	out := make([]importedDisk, 0, len(disks))
	for _, d := range disks {
		data, err := d.read()
		if err != nil {
			return nil, err
		}
		media, err := a.importSetupMedia(ctx, role, d.Name, d.Size, bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Name, err)
		}
		out = addImportedDisk(out, importedDisk{MediaID: media.MediaID, Name: d.Name})
	}
	return out, nil
}

// diskSetBudget is how many disks' time an import of members gets. How many a
// zip holds is not known before it is read.
func diskSetBudget(members []FirmwarePickerRow) int {
	for _, m := range members {
		if romfiles.IsZIP(m.Path) {
			return maxSetDisks
		}
	}
	return len(members)
}

// keepDiskSet records disk 1's file name and disks 2 to N on a title whose
// disk 1 is already selected.
func (a *App) keepDiskSet(ctx context.Context, entry hostclient.CoreEntry, unit uint8, disks []importedDisk) (hostclient.CoreEntry, error) {
	slot, ok := entry.Slot(unit)
	if len(disks) == 0 || !ok || slot.MediaID != disks[0].MediaID {
		return entry, fmt.Errorf("the game's first %s changed", setWord(slot.Role))
	}
	named, err := a.client.SetCoreEntryMediaName(ctx, entry.GameID, entry.PackageID, slot.Unit, slot.MediaID, disks[0].Name)
	if err != nil {
		return entry, err
	}
	namedSlot, _ := named.Slot(slot.Unit)
	more := make([]hostclient.SetMedia, 0, len(disks)-1)
	for _, d := range disks[1:] {
		more = append(more, hostclient.SetMedia{MediaID: d.MediaID, MediaName: d.Name})
	}
	return a.client.SetCoreEntryMediaSet(ctx, named.GameID, named.PackageID, namedSlot.Unit, namedSlot.MediaID, setIDs(namedSlot.More), more)
}

func setIDs(more []hostclient.SetMedia) []string {
	ids := make([]string, 0, len(more))
	for _, m := range more {
		ids = append(ids, m.MediaID)
	}
	return ids
}

// openAddDiskLocked opens the media picker to add one disk after the game's
// last. The game must be stopped and already have a disk or a tape.
func (a *App) openAddDiskLocked(action rooms.Action) {
	a.openSystemMediaModeLocked(action, true)
}

// addDiskFileLocked imports one file, or the disks in one zip, and adds them
// after the game's last disk for the targeted slot.
func (a *App) addDiskFileLocked(path, role string, capability protocol.CoreMediaCapability) {
	s := &a.coreLibrary
	unit := s.AddDiskUnit
	game, pkg, expected := s.HardwareGameID, s.HardwarePackageID, s.expectedMediaForUnit(unit)
	manager := a.driveManagerLocked()
	var entry hostclient.CoreEntry
	members := []FirmwarePickerRow{{Path: path}}
	added := 0
	a.coreLibraryAsyncDisksLocked(diskSetBudget(members), func(ctx context.Context) error {
		disks, err := a.importDiskFiles(ctx, manager, role, members, func(name string, size int64) error {
			if !admitSetupMedia(capability, name, size) {
				return fmt.Errorf("choose %s", setupMediaText(capability))
			}
			if !protocol.AdmitLiveMediaName(name) {
				return fmt.Errorf("choose a file named as a disk or tape")
			}
			return nil
		})
		if err != nil {
			return err
		}
		current, err := a.client.CoreEntry(ctx, game)
		if err != nil {
			return err
		}
		slot, ok := current.Slot(unit)
		if current.PackageID != pkg || !ok || slot.MediaID != expected || slot.Role != role {
			return fmt.Errorf("Machine setup changed. Close the picker and refresh the room.")
		}
		word := setWord(role)
		more := append([]hostclient.SetMedia(nil), slot.More...)
		for _, disk := range disks {
			if disk.MediaID == slot.MediaID {
				return fmt.Errorf("%s is already this game's %s 1.", disk.Name, word)
			}
			for _, m := range more {
				if m.MediaID == disk.MediaID {
					return fmt.Errorf("%s is already in this game's set.", disk.Name)
				}
			}
			more = append(more, hostclient.SetMedia{MediaID: disk.MediaID, MediaName: disk.Name})
		}
		if len(more)+1 > maxSetDisks {
			return fmt.Errorf("That makes %d %ss, and a game takes %d at most.", len(more)+1, word, maxSetDisks)
		}
		added = len(disks)
		entry, err = a.client.SetCoreEntryMediaSet(ctx, game, pkg, slot.Unit, slot.MediaID, setIDs(slot.More), more)
		return err
	}, func() {
		a.systemMediaSavedLocked(entry)
		slot, _ := entry.Slot(unit)
		s.Status = fmt.Sprintf("Added as %s %d of %d. Back returns to the room.", setWord(role), len(slot.More)+1, len(slot.More)+1)
		if added > 1 {
			s.Status = fmt.Sprintf("Added %d %ss; the game has %d now. Back returns to the room.", added, setWord(role), len(slot.More)+1)
		}
	})
}

// setDiskInDrive ends the row of the disk that is in the drive now.
const setDiskInDrive = " · In the drive"

// setDiskRows lists a game's disk set on unit for the running machine's media
// picker: "Disk 2 of 3 · NAME", the one in the drive marked. inDriveID is the
// disk the kit reports in a drive that keeps changes, and decides when it is
// known; inDrive is the last file name put in during play. next is the
// index of the disk after the one in the drive. A disk with no file name
// cannot be put in by name and is left out.
func setDiskRows(entry hostclient.CoreEntry, unit uint8, inDriveID, inDrive string) (rows []TapePickerRow, next int) {
	slot, ok := entry.Slot(unit)
	if !ok || len(slot.More) == 0 || !holdsDiskSet(slot.Role) {
		return nil, -1
	}
	word := "Disk"
	if slot.Role == protocol.CassetteRole {
		word = "Tape"
	}
	disks := append([]hostclient.SetMedia{{MediaID: slot.MediaID, MediaName: slot.Name}}, slot.More...)
	current := 0
	if inDriveID != "" || inDrive != "" {
		current = -1
		for i, d := range disks {
			if d.MediaID == inDriveID || inDriveID == "" && d.MediaName == inDrive {
				current = i
			}
		}
	}
	next = -1
	for i, d := range disks {
		if d.MediaName == "" || !protocol.AdmitLiveMediaName(d.MediaName) {
			continue
		}
		label := fmt.Sprintf("%s %d of %d · %s", word, i+1, len(disks), d.MediaName)
		if i == current {
			label += setDiskInDrive
		}
		if current >= 0 && i == (current+1)%len(disks) {
			next = len(rows)
		}
		rows = append(rows, TapePickerRow{Name: label, Kind: tapePickerKindSetDisk, Unit: unit, Selectable: true, SetMediaID: d.MediaID, SetMediaName: d.MediaName})
	}
	return rows, next
}

// fetchSetDisks reads the running game's set for unit and offers its disks at
// the top of that slot's media picker, with focus on the next one while the
// person has not moved yet.
func (a *App) fetchSetDisks(parent context.Context, gen int, session hostclient.SessionResult, unit uint8) {
	if session.GameID == "" || a.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	entry, err := a.client.CoreEntry(ctx, session.GameID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil || !a.tapePickerOpen || a.tapePickerGen != gen {
		return
	}
	rows, next := sessionSetDiskRows(entry, a.session, unit)
	if len(rows) == 0 {
		return
	}
	if a.tapePickerSlots != nil {
		slot := a.tapePickerSlots[unit]
		if slot == nil {
			slot = &tapePickerSlotState{AtRoots: true}
			a.tapePickerSlots[unit] = slot
		}
		slot.Set = rows
		slot.SetLoaded = true
	}
	if a.tapePickerAtSlots || a.tapePickerUnit != unit {
		return
	}
	a.tapePickerSet = rows
	if !a.tapePickerAtRoots {
		return
	}
	at := 0
	if len(a.tapePickerRows) > 0 && a.tapePickerRows[0].Kind == tapePickerKindEject {
		at = 1
	}
	moved := a.tapePickerIndex != 0
	a.tapePickerRows = append(a.tapePickerRows[:at], append(append([]TapePickerRow(nil), rows...), a.tapePickerRows[at:]...)...)
	if moved {
		a.tapePickerIndex += len(rows)
	} else if next >= 0 {
		a.tapePickerIndex = at + next
	}
}

// startSetDiskArmLocked puts one disk of the running game's set in its drive
// from the media picker, by media ID and file name.
func (a *App) startSetDiskArmLocked(row TapePickerRow) {
	if a.tapePickerBusy || a.client == nil || !a.sessionMediaOfferedLocked() {
		return
	}
	unit := row.Unit
	if !a.tapePickerAtSlots && unit == 0 {
		unit = a.tapePickerUnit
	}
	a.tapePickerBusy = true
	a.tapePickerGen++
	gen, prior := a.tapePickerGen, a.tapePickerSession
	a.tapePickerStatus = "Putting in " + row.SetMediaName + "…"
	a.status = a.tapePickerStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := putSetDisk(ctx, a.client, prior, unit, row.SetMediaID, row.SetMediaName)
		a.finishTapeArm(gen, prior, unit, result, true, err)
	}()
}
