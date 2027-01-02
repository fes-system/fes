package tenfoot

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func slotPickID(unit uint8, role string) string {
	return fmt.Sprintf("media:%d:%s", unit, role)
}

func findSetupMediaCap(caps []protocol.CoreMediaCapability, pickID string) (protocol.CoreMediaCapability, bool) {
	rest, ok := strings.CutPrefix(pickID, "media:")
	if !ok {
		return protocol.CoreMediaCapability{}, false
	}
	if unitStr, role, hasUnit := strings.Cut(rest, ":"); hasUnit {
		parsed, err := strconv.ParseUint(unitStr, 10, 8)
		if err != nil {
			return protocol.CoreMediaCapability{}, false
		}
		target := uint8(parsed)
		for _, c := range caps {
			if mediaCapUnit(c) == target && c.Role == role {
				return c, true
			}
		}
		return protocol.CoreMediaCapability{}, false
	}
	for _, c := range caps {
		if c.Role == rest {
			return c, true
		}
	}
	return protocol.CoreMediaCapability{}, false
}

func mediaCapabilityLabel(cap protocol.CoreMediaCapability) string {
	label := cap.Role
	if len(cap.Extensions) > 0 {
		label += " · " + strings.Join(cap.Extensions, " / ")
	}
	return label
}

func mediaCapabilitySlotLabel(cap protocol.CoreMediaCapability) string {
	if cap.Role == protocol.FloppyRole {
		label := "floppy " + protocol.PcFloppyDriveName(mediaCapUnit(cap), cap.FloppyDisks())
		if len(cap.Extensions) > 0 {
			label += " · " + strings.Join(cap.Extensions, " / ")
		}
		return label
	}
	return mediaCapabilityLabel(cap)
}

// setupMediaText names the files that fit cap, for a refusal.
func setupMediaText(cap protocol.CoreMediaCapability) string {
	text := mediaCapabilitySlotLabel(cap)
	if cap.Role == protocol.FloppyRole && cap.FloppyDisks() == protocol.AmigaDisks {
		return fmt.Sprintf("%s: an IPF file, or an ADF of %d bytes", text, protocol.AdfBytes)
	}
	return fmt.Sprintf("%s of %d–%d bytes", text, cap.MinBytes, cap.MaxBytes)
}

func admitSetupMedia(cap protocol.CoreMediaCapability, name string, size int64) bool {
	if cap.Role == protocol.FloppyRole && cap.Unit != nil {
		return protocol.AdmitPcFloppyFile(*cap.Unit, name, size, cap.FloppyDisks())
	}
	if size < cap.MinBytes || size > cap.MaxBytes {
		return false
	}
	if cap.Role == protocol.HardDiskRole && !protocol.AdmitAtaDiskSizeFor(size, cap.MaxBytes) {
		return false
	}
	if cap.Role == protocol.FloppyRole {
		if _, ok := protocol.PcFloppyFormatFor(size); !ok {
			return false
		}
	}
	if cap.Role == protocol.CDRole && !protocol.AdmitAtapiCdSize(size) {
		return false
	}
	if len(cap.Extensions) == 0 {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, allowed := range cap.Extensions {
		if ext == allowed {
			return true
		}
	}
	return false
}

func (a *App) openSetupMediaFile(ctx context.Context, manager *storage.Manager, path, role string) (io.ReadCloser, int64, string, error) {
	a.setImportStatus(ctx, "Copying "+filepath.Base(path)+"…")
	if role == protocol.HardDiskRole {
		return openHardDiskPickerFile(ctx, manager, a.client, path)
	}
	if role == protocol.CDRole {
		return openCdPickerFile(ctx, manager, a.client, path)
	}
	return openPickerFile(ctx, manager, a.client, path, storage.MaxFileBytes)
}

// importSetupMedia sends a file to the host's library and shows on the setup
// page how far it is.
func (a *App) importSetupMedia(ctx context.Context, role, name string, size int64, content io.Reader) (hostclient.CoreMedia, error) {
	content = &importProgress{Reader: content, size: size, show: func(percent int64) {
		status := fmt.Sprintf("Copying %d%%: %s", percent, name)
		if percent == 100 {
			status = "Checking " + name + "…"
		}
		a.setImportStatus(ctx, status)
	}}
	if role == protocol.HardDiskRole {
		return a.client.ImportHardDiskMedia(ctx, size, content)
	}
	if role == protocol.CDRole {
		return a.client.ImportCdMedia(ctx, size, content)
	}
	return a.client.ImportCoreMedia(ctx, size, content)
}

// importedMediaStatus is the setup page's line after an import: done, or what
// a hard disk needs before it can start. The page has room for two short
// lines, so the host's full reason is left to the refused start.
func importedMediaStatus(media hostclient.CoreMedia, done string) string {
	if media.GeometryError == "" {
		return done
	}
	return "Kept. To start it, set its disk geometry in the web library."
}

// setImportStatus changes the setup page's status line, unless the page was
// closed, which ends ctx.
func (a *App) setImportStatus(ctx context.Context, status string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() == nil {
		a.coreLibrary.Status = status
	}
}

// importProgress calls show each time the percentage read of size changes.
type importProgress struct {
	io.Reader
	size, done, shown int64
	show              func(percent int64)
}

func (r *importProgress) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.done += int64(n)
	if percent := min(r.done, r.size) * 100 / max(r.size, 1); percent != r.shown {
		r.shown = percent
		r.show(percent)
	}
	return n, err
}

func (a *App) openSystemMediaLocked(action rooms.Action) {
	a.openSystemMediaModeLocked(action, false)
}

// openSystemMediaModeLocked opens the next-start media picker, or with
// addDisk the picker that adds a disk after the game's last.
func mediaCapUnit(cap protocol.CoreMediaCapability) uint8 {
	if cap.Unit != nil {
		return *cap.Unit
	}
	return 0
}

func (a *App) openSystemMediaModeLocked(action rooms.Action, addDisk bool) {
	if a.client == nil || a.session.State == "active" || a.stopPhase == "stopping" || a.retryStopLock || a.launch.Phase == "launching" {
		a.status = "Stop the machine before choosing media for its next start."
		return
	}
	if protocol.ValidateGameID(action.GameID) != nil || protocol.ValidateDigest(action.PackageID) != nil {
		a.status = "Refresh the machine setup."
		return
	}
	a.resetCoreLibraryLocked()
	s := &a.coreLibrary
	s.HardwareMode = "system-media"
	s.HardwareGameID, s.HardwarePackageID, s.ExpectedMediaID = action.GameID, action.PackageID, action.ExpectedMediaID
	s.ExpectedMediaUnit = 0
	s.ExpectedMediaByUnit = nil
	s.SlotMediaByUnit = nil
	s.AddDisk = addDisk
	s.Status = "Checking this machine's media…"
	var setup hostclient.CoreSetup
	var role string
	var targetUnit uint8
	var mediaByUnit map[uint8]string
	var slotsByUnit map[uint8]hostclient.SlotMedia
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		entry, err := a.client.CoreEntry(ctx, action.GameID)
		if err != nil {
			return err
		}
		var target hostclient.SlotMedia
		var hasTarget bool
		if action.HasMediaUnit {
			target, hasTarget = entry.Slot(action.MediaUnit)
		} else {
			target, hasTarget = entry.PrimaryMedia()
		}
		if entry.PackageID != action.PackageID || entry.CoreID != action.CoreID || target.MediaID != action.ExpectedMediaID {
			return fmt.Errorf("Machine setup changed. Close the picker and refresh the room.")
		}
		targetUnit = target.Unit
		if action.HasMediaUnit {
			targetUnit = action.MediaUnit
		}
		mediaByUnit = make(map[uint8]string, len(entry.Media))
		slotsByUnit = make(map[uint8]hostclient.SlotMedia, len(entry.Media))
		for _, m := range entry.Media {
			mediaByUnit[m.Unit] = m.MediaID
			slotsByUnit[m.Unit] = m
		}
		if addDisk {
			if !hasTarget || !holdsDiskSet(target.Role) {
				return fmt.Errorf("Choose this game's first disk or tape before adding another.")
			}
			if len(target.More)+1 >= maxSetDisks {
				return fmt.Errorf("This game already has %d %ss.", maxSetDisks, setWord(target.Role))
			}
			role = target.Role
			targetUnit = target.Unit
		}
		setup, err = a.client.InstalledCoreSetup(ctx, action.PackageID)
		return err
	}, func() {
		s.Setup = &setup
		s.Online = true
		s.ExpectedMediaUnit = targetUnit
		s.ExpectedMediaByUnit = mediaByUnit
		s.SlotMediaByUnit = slotsByUnit
		s.AddDiskUnit = targetUnit
		s.AddDiskRole = role
		s.Status = "Choose media for the next start. The running machine is unchanged."
		if addDisk {
			s.Status = "Choose the " + setWord(role) + " to add after this game's last one."
		}
	})
}

func (a *App) systemMediaRowsLocked() []FirmwarePickerRow {
	s := &a.coreLibrary
	if s.Setup == nil {
		return nil
	}
	caps := s.Setup.Capabilities.Media
	if s.AddDisk {
		var rows []FirmwarePickerRow
		for _, cap := range caps {
			unit := mediaCapUnit(cap)
			if unit != s.AddDiskUnit || cap.Role != s.AddDiskRole {
				continue
			}
			rows = append(rows, FirmwarePickerRow{Name: "Import " + mediaCapabilitySlotLabel(cap) + "…", Kind: slotPickID(unit, cap.Role), Selectable: true})
		}
		return rows
	}
	if len(caps) <= 1 {
		rows := []FirmwarePickerRow{{Name: "No removable media", Kind: "clear-media", Selectable: true}}
		for _, cap := range caps {
			unit := mediaCapUnit(cap)
			rows = append(rows, FirmwarePickerRow{Name: "Import " + mediaCapabilitySlotLabel(cap) + "…", Kind: slotPickID(unit, cap.Role), Selectable: true})
		}
		return rows
	}
	var rows []FirmwarePickerRow
	for _, cap := range caps {
		unit := mediaCapUnit(cap)
		label := "Import " + mediaCapabilitySlotLabel(cap) + "…"
		filled := s.expectedMediaForUnit(unit) != ""
		if filled {
			label += " · selected"
		}
		rows = append(rows, FirmwarePickerRow{Name: label, Kind: slotPickID(unit, cap.Role), Selectable: true})
		if filled {
			rows = append(rows, FirmwarePickerRow{Name: "Clear " + mediaCapabilitySlotLabel(cap), Kind: fmt.Sprintf("clear-media:%d", unit), Selectable: true})
		}
	}
	return rows
}

func (s *coreLibraryState) expectedMediaForUnit(unit uint8) string {
	if s.ExpectedMediaByUnit != nil {
		return s.ExpectedMediaByUnit[unit]
	}
	if unit == s.ExpectedMediaUnit {
		return s.ExpectedMediaID
	}
	return ""
}

func (a *App) handleSystemMediaLocked(row FirmwarePickerRow) {
	if row.Kind == "clear-media" {
		a.saveSystemMediaLocked(a.coreLibrary.ExpectedMediaUnit, "", "")
		return
	}
	if unitStr, ok := strings.CutPrefix(row.Kind, "clear-media:"); ok {
		parsed, err := strconv.ParseUint(unitStr, 10, 8)
		if err != nil {
			return
		}
		a.saveSystemMediaLocked(uint8(parsed), "", "")
		return
	}
	if !strings.HasPrefix(row.Kind, "media:") {
		return
	}
	s := &a.coreLibrary
	s.PickID = row.Kind
	s.Path = ""
	s.Index = 0
	s.Files = a.storagePickerRootsLocked("media")
	a.refreshStorageRootsLocked()
	s.Status = "Choose a file from this launcher or a saved media drive."
}

func (a *App) saveSystemMediaLocked(unit uint8, role, id string) {
	s := &a.coreLibrary
	game, pkg, expected := s.HardwareGameID, s.HardwarePackageID, s.expectedMediaForUnit(unit)
	var entry hostclient.CoreEntry
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		var err error
		entry, err = a.client.SelectCoreEntryMedia(ctx, game, pkg, unit, expected, role, id)
		return err
	}, func() { a.systemMediaSavedLocked(entry) })
}

func (a *App) systemMediaSavedLocked(entry hostclient.CoreEntry) {
	s := &a.coreLibrary
	primary, _ := entry.PrimaryMedia()
	s.ExpectedMediaID = primary.MediaID
	s.ExpectedMediaUnit = primary.Unit
	byUnit := make(map[uint8]string, len(entry.Media))
	slotsByUnit := make(map[uint8]hostclient.SlotMedia, len(entry.Media))
	for _, m := range entry.Media {
		byUnit[m.Unit] = m.MediaID
		slotsByUnit[m.Unit] = m
	}
	s.ExpectedMediaByUnit = byUnit
	s.SlotMediaByUnit = slotsByUnit
	s.PickID, s.Path = "", ""
	s.Files = nil
	s.Index = 0
	s.Status = "Media saved for the next start. Back returns to the room."
	if a.room != nil {
		a.room.Resume()
	}
}

func (a *App) importSystemMediaLocked(path string) {
	s := &a.coreLibrary
	if s.Setup == nil || !s.Online {
		return
	}
	capability, ok := findSetupMediaCap(s.Setup.Capabilities.Media, s.PickID)
	if !ok {
		return
	}
	role := capability.Role
	if s.AddDisk {
		a.addDiskFileLocked(path, role, capability)
		return
	}
	unit := mediaCapUnit(capability)
	game, pkg, expected := s.HardwareGameID, s.HardwarePackageID, s.expectedMediaForUnit(unit)
	manager := a.driveManagerLocked()
	var entry hostclient.CoreEntry
	var media hostclient.CoreMedia
	var members []FirmwarePickerRow
	if holdsDiskSet(role) {
		members = pickedDiskSet(s.Files, path)
	}
	if members != nil {
		var disks []importedDisk
		a.coreLibraryAsyncDisksLocked(diskSetBudget(members), func(ctx context.Context) error {
			var err error
			disks, err = a.importDiskFiles(ctx, manager, role, members, func(name string, size int64) error {
				if !admitSetupMedia(capability, name, size) {
					return fmt.Errorf("choose %s", setupMediaText(capability))
				}
				return nil
			})
			if err != nil {
				return err
			}
			if entry, err = a.client.SelectCoreEntryMedia(ctx, game, pkg, unit, expected, role, disks[0].MediaID); err != nil {
				return err
			}
			entry, err = a.keepDiskSet(ctx, entry, unit, disks)
			return err
		}, func() {
			a.systemMediaSavedLocked(entry)
			w := setWord(role)
			if len(disks) > 1 {
				s.Status = fmt.Sprintf("All %d %ss of the set saved; %s 1 goes in at the next start. Back returns to the room.", len(disks), w, w)
			}
		})
		return
	}
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		f, size, name, err := a.openSetupMediaFile(ctx, manager, path, role)
		if err != nil {
			return err
		}
		defer f.Close()
		if !admitSetupMedia(capability, name, size) {
			return fmt.Errorf("Choose %s", setupMediaText(capability))
		}
		media, err = a.importSetupMedia(ctx, role, name, size, f)
		if err != nil {
			return err
		}
		entry, err = a.client.SelectCoreEntryMedia(ctx, game, pkg, unit, expected, role, media.MediaID)
		if err != nil {
			return err
		}
		if ((role == "blob" || role == protocol.CartridgeRole || role == protocol.RomsetRole || role == protocol.CDRole) && protocol.MediaExtension(name) != "") || capability.Format == "zx81-p" || capability.Format == "zx80-o" ||
			(holdsDiskSet(role) && protocol.AdmitLiveMediaName(name)) {
			// The filename is display text, and a disk set's Next disk needs
			// it to put this disk back. A MiSTer core takes the file's type
			// from it. Older hosts may not expose the route,
			// or take only cassette names, so keep the selection either way.
			_, _ = a.client.SetCoreEntryMediaName(ctx, game, pkg, unit, media.MediaID, name)
		}
		return nil
	}, func() {
		a.systemMediaSavedLocked(entry)
		s.Status = importedMediaStatus(media, s.Status)
	})
}
