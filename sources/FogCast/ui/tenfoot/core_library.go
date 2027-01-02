package tenfoot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/romfiles"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

type setupSlotSelection struct {
	Unit    uint8
	Role    string
	MediaID string
	Disks   []importedDisk
}

type coreLibraryState struct {
	Open, Busy, Online                 bool
	Cancel                             context.CancelFunc
	Gen, Index                         int
	Cores                              []hostclient.AvailableCore
	Ref                                *hostclient.CoreReference
	Setup                              *hostclient.CoreSetup
	ROMs                               map[string]string
	Label, Title, Status, Path, PickID string
	Files                              []FirmwarePickerRow
	FilterCoreID, HardwareMode         string
	HardwareGameID, HardwarePackageID  string
	ExpectedMediaID                    string
	ExpectedMediaUnit                  uint8
	ExpectedMediaByUnit                map[uint8]string
	SlotMediaByUnit                    map[uint8]hostclient.SlotMedia
	// MediaByUnit holds the media selected for each unit during new-game setup,
	// with optional disk-set members per unit.
	MediaByUnit map[uint8]setupSlotSelection
	// AddDisk is the system-media picker adding a disk to the game's set,
	// in AddDiskUnit / AddDiskRole's drive, rather than choosing its next-start disk.
	AddDisk           bool
	AddDiskUnit       uint8
	AddDiskRole       string
	InstalledSetup    bool
	SetupFamilyPicker bool
	SystemExpansions  systemExpansionState
	ExpansionFamily   int
	Tapes             []hostclient.HardwareTape
	// BuiltIn is the bundled firmware preselected for a ROM, by ROM ID.
	BuiltIn map[string]protocol.BundledFirmware
	// ROMNames is the file name of each ROM chosen from a file, by ROM ID.
	ROMNames map[string]string
	// FoundROMs are the files on this FES that fit the ROM being chosen.
	FoundROMs []FirmwarePickerRow
	// Shelf is a computer's disk shelf (Atari ST or PC/XT), shown when
	// HardwareMode is "disk-shelf".
	Shelf diskShelfState
	// BIOSCores are the cores a BIOS file is being picked for, when
	// HardwareMode is biosFileMode.
	BIOSCores []string
}

func (a *App) coreLibraryRowsLocked() []FirmwarePickerRow {
	s := &a.coreLibrary
	if s.PickID != "" {
		return s.Files
	}
	if s.HardwareMode == "disk-shelf" {
		return a.diskShelfRowsLocked()
	}
	if s.HardwareMode == "system-media" {
		return a.systemMediaRowsLocked()
	}
	if s.HardwareMode == "system-expansions" {
		return a.systemExpansionRowsLocked()
	}
	if s.HardwareMode != "" {
		return a.hardwarePickerRowsLocked()
	}
	rows := []FirmwarePickerRow{}
	add := func(name, kind string) {
		rows = append(rows, FirmwarePickerRow{Name: name, Kind: kind, Selectable: true})
	}
	if s.Ref == nil {
		if s.InstalledSetup && s.SetupFamilyPicker && s.FilterCoreID == "" {
			family := a.coreInfo.Family(zx81FamilyID)
			for _, e := range family {
				label := e.Core.Label
				if detail := strings.TrimSpace(e.Core.Description); detail != "" {
					label += " · " + detail
				}
				add(label, "variant:"+e.Core.CoreID)
			}
			return rows
		}
		add("Refresh systems", "refresh")
		// The published list is a PC host's; an FES installs from Get More.
		if s.InstalledSetup && !a.kitHost {
			add("Browse published systems", "published")
		}
		for _, r := range s.Cores {
			if (s.FilterCoreID != "" && r.CoreID != s.FilterCoreID) || (s.FilterCoreID == "" && !a.allCores && !a.coreReleased(r.CoreID)) {
				continue
			}
			label := r.Label + " · " + r.Standing + " · " + r.ArtifactState
			if strings.TrimSpace(r.VideoInventoryError) != "" {
				label += " · " + r.VideoInventoryError
			}
			add(label, "system")
			rows[len(rows)-1].Core = &r
		}
		return rows
	}
	if s.Setup == nil {
		add("Install core", "install")
		return rows
	}
	// A DS game is an indexed card. Its save size and package are
	// selected in Details, never by creating a title-only entry.
	if protocol.DeclaresNDS(s.Setup.Descriptor) {
		add("Go to Home", "nds-home")
		return rows
	}
	for _, r := range s.Setup.ROMs {
		// What is chosen comes first: a long row loses its end.
		status := "choose a file"
		if fw, ok := s.BuiltIn[r.ID]; ok && s.ROMs[r.ID] == fw.MediaID {
			status = fw.Name + " (built in)"
		} else if s.ROMs[r.ID] != "" {
			status = "chosen"
			if name := s.ROMNames[r.ID]; name != "" {
				status = name
			}
		}
		add(setupROMLabel(s.Setup.ROMs, r)+" · "+status, "rom:"+r.ID)
	}
	for _, m := range s.Setup.Capabilities.Media {
		unit := mediaCapUnit(m)
		status := "choose file"
		if sel, ok := s.MediaByUnit[unit]; ok && sel.Role == m.Role && sel.MediaID != "" {
			status = "selected"
		}
		if m.Role == "blob" && protocol.RequiresCoreMedia(s.Setup.Descriptor) {
			status = "required · " + status
		}
		add(mediaCapabilitySlotLabel(m)+" · "+status, slotPickID(unit, m.Role))
	}
	add("Title · "+s.Title, "title")
	add("Add game to library", "create")
	return rows
}
func (a *App) coreLibrarySnapshotLocked() FirmwarePickerSnapshot {
	s := &a.coreLibrary
	if !s.Open {
		return FirmwarePickerSnapshot{}
	}
	title := "Systems"
	if s.HardwareMode == "system-media" {
		title = "Media for next start"
		if s.AddDisk {
			title = "Add a " + setWord(s.AddDiskRole) + " to this game"
		}
	}
	if s.HardwareMode == "disk-shelf" {
		title = a.diskShelfTitleLocked()
	}
	if s.HardwareMode == "system-expansions" {
		title = "Expansion for next start"
	}
	if s.HardwareMode == "tapes" {
		title = "Cassette for next start"
	}
	if s.HardwareMode == "expansions" {
		title = "Import expansion"
	}
	if s.InstalledSetup && s.Ref == nil {
		if s.FilterCoreID == "" {
			title = "ZX81 family"
		} else {
			title = a.coreInfo.Name(s.FilterCoreID, "")
		}
	}
	if s.Ref != nil {
		title = "Set up " + a.coreInfo.Name(s.Ref.CoreID, s.Label)
	}
	if s.HardwareMode == biosFileMode {
		title = "Add a file for the " + s.Label
	} else if s.PickID != "" {
		if strings.HasPrefix(s.PickID, "media:") && s.Setup != nil {
			if cap, ok := findSetupMediaCap(s.Setup.Capabilities.Media, s.PickID); ok {
				title = "Choose " + mediaCapabilitySlotLabel(cap)
			} else {
				title = "Choose " + strings.TrimPrefix(s.PickID, "media:")
			}
		} else {
			title = "Choose " + strings.TrimPrefix(s.PickID, "media:")
			if r, ok := s.pickedROM(); ok {
				title = "Choose " + strings.ToLower(setupROMLabel(s.Setup.ROMs, r))
			}
		}
	}
	return FirmwarePickerSnapshot{Open: true, Title: title, Path: a.pickerDisplayPathLocked(s.Path), Rows: a.coreLibraryRowsLocked(), Index: s.Index, Busy: s.Busy, Status: s.Status, Hint: selectWord(a.affinity.current.Kind) + " choose  " + backWord(a.affinity.current.Kind) + " back"}
}
func (a *App) openCoreLibraryLocked() {
	a.resetCoreLibraryLocked()
	a.refreshCoreLibraryLocked()
}

func (a *App) resetCoreLibraryLocked() {
	if a.coreLibrary.Cancel != nil {
		a.coreLibrary.Cancel()
		a.coreLibrary.Cancel = nil
	}
	a.coreLibrary.Gen++
	a.coreLibrary.Busy = false
	a.closeSettingsLocked()
	a.closeDetailLocked()
	a.closeFirmwarePickerLocked()
	a.closeTapePickerLocked()
	a.coreLibrary.InstalledSetup = false
	a.coreLibrary.SetupFamilyPicker = false
	a.coreLibrary.MediaByUnit = nil
	a.coreLibrary.ExpectedMediaByUnit = nil
	a.coreLibrary.SlotMediaByUnit = nil
	a.coreLibrary.AddDisk, a.coreLibrary.AddDiskUnit, a.coreLibrary.AddDiskRole = false, 0, ""
	a.coreLibrary.HardwareMode = ""
	a.coreLibrary.FilterCoreID = ""
	a.coreLibrary.Open = true
	a.coreLibrary.Index = 0
	a.coreLibrary.Ref = nil
	a.coreLibrary.Setup = nil
	a.coreLibrary.PickID = ""
}
func (a *App) coreLibraryAsyncLocked(work func(context.Context) error, done func()) {
	a.coreLibraryAsyncDisksLocked(1, work, done)
}

// coreLibraryAsyncDisksLocked gives work that imports and keeps a set of
// disks one ordinary budget per disk: a kit host's library change is slow.
func (a *App) coreLibraryAsyncDisksLocked(disks int, work func(context.Context) error, done func()) {
	s := &a.coreLibrary
	if s.Busy {
		s.Status = "Please wait for the current library action to finish."
		return
	}
	s.Busy = true
	s.Gen++
	gen := s.Gen
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	budget := 2 * time.Minute
	if strings.HasPrefix(s.PickID, "media:") && s.Setup != nil {
		if cap, ok := findSetupMediaCap(s.Setup.Capabilities.Media, s.PickID); ok && (cap.Role == protocol.HardDiskRole || cap.Role == protocol.CDRole) {
			// A host drive streams into the launcher before the upload
			// completes. Cover both bounded transfers and selection.
			budget = 2 * hostclient.HardDiskImportBudget(cap.MaxBytes)
		}
	}
	if disks > 1 {
		budget *= time.Duration(disks)
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	s.Cancel = cancel
	go func() {
		defer cancel()
		err := work(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.coreLibrary.Gen != gen || !a.coreLibrary.Open {
			return
		}
		a.coreLibrary.Busy = false
		a.coreLibrary.Cancel = nil
		if err != nil {
			a.coreLibrary.Status = coreLibraryErrorText(err)
			return
		}
		done()
	}()
}

// coreLibraryErrorText is a failed library action in words for the player:
// the host's message without its status and code.
func coreLibraryErrorText(err error) string {
	var status *hostclient.HTTPStatusError
	if !errors.As(err, &status) {
		return err.Error()
	}
	if status.Code == string(protocol.CodeUnsupportedOperation) {
		return "This isn't available here."
	}
	if _, message, ok := strings.Cut(status.Error(), status.Code+": "); ok && status.Code != "" && message != "" {
		return strings.ToUpper(message[:1]) + message[1:]
	}
	return "The library didn't answer. Please retry."
}

func (a *App) refreshCoreLibraryLocked() {
	a.coreLibrary.Online = false
	a.coreLibrary.Setup = nil
	a.coreLibrary.Ref = nil
	a.coreLibrary.Index = 0
	a.coreLibrary.Status = "Loading systems…"
	var rows []hostclient.AvailableCore
	a.coreLibraryAsyncLocked(func(ctx context.Context) error { var err error; rows, err = a.client.AvailableCores(ctx); return err }, func() {
		a.coreLibrary.Cores = rows
		a.coreLibrary.Online = true
		a.coreLibrary.Status = "Choose a system. Adding a game does not launch it."
	})
}
func setupNamesEntryFirmware(setup hostclient.CoreSetup) bool {
	for _, r := range setup.ROMs {
		if r.Binding == "entry" && r.Role == protocol.FirmwareRole {
			return true
		}
	}
	return false
}

func (a *App) loadCoreSetupLocked(install bool) {
	ref := *a.coreLibrary.Ref
	installedSetup := a.coreLibrary.InstalledSetup
	var setup hostclient.CoreSetup
	var bundled []protocol.BundledFirmware
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		if install {
			if err := a.client.InstallAvailableCore(ctx, ref); err != nil {
				return err
			}
		}
		var err error
		if installedSetup {
			setup, err = a.client.InstalledCoreSetup(ctx, ref.PackageID)
		} else {
			setup, err = a.client.CoreSetup(ctx, ref.SourceID, ref.CoreID, ref.PackageID)
		}
		if err == nil && !installedSetup && (setup.LibrarySourceID != ref.LibrarySourceID || setup.PackageID != ref.PackageID || setup.SourceID != ref.SourceID || setup.CoreID != ref.CoreID) {
			return fmt.Errorf("System changed; refresh and choose again")
		}
		if err == nil && setupNamesEntryFirmware(setup) {
			// Without the list nothing is preselected; the user chooses a file.
			bundled, _ = a.client.BundledFirmware(ctx)
		}
		return err
	}, func() {
		if install {
			for i := range a.coreLibrary.Cores {
				row := &a.coreLibrary.Cores[i]
				if row.LibrarySourceID == ref.LibrarySourceID && row.SourceID == ref.SourceID && row.CoreID == ref.CoreID && row.PackageID == ref.PackageID {
					row.ArtifactState = "installed"
				}
			}
		}
		a.coreLibrary.Setup = &setup
		a.coreLibrary.ROMs = map[string]string{}
		a.coreLibrary.ROMNames = map[string]string{}
		a.coreLibrary.BuiltIn = map[string]protocol.BundledFirmware{}
		for _, r := range setup.ROMs {
			if fw, ok := hostclient.BundledFirmwareFor(bundled, setup.CoreID, r.ID, r.SourceSize); ok && r.Binding == "entry" && r.Role == protocol.FirmwareRole {
				a.coreLibrary.ROMs[r.ID] = fw.MediaID
				a.coreLibrary.BuiltIn[r.ID] = fw
			}
		}
		a.coreLibrary.Index = 0
		if protocol.DeclaresNDS(setup.Descriptor) {
			a.coreLibrary.Status = "Open an .nds card in the paired launcher."
			if a.externalNDSPickerLocked() {
				a.coreLibrary.Status = "Open an .nds card in Games and choose Set up DS."
			}
			return
		}
		a.coreLibrary.Status = "Check the title, then add the game."
		if len(setup.ROMs) != 0 {
			a.coreLibrary.Status = "Choose the required ROMs, then add the game."
			if len(a.coreLibrary.BuiltIn) == len(setup.ROMs) {
				a.coreLibrary.Status = "The firmware is built in. Add the game now, or choose your own files first."
				a.coreLibrary.Index = len(a.coreLibraryRowsLocked()) - 1
			}
		}
	})
}
func (a *App) handleCoreLibraryLocked(cmd Command) {
	s := &a.coreLibrary
	if s.Busy {
		// A shelf change is several steps on the host. Leaving would cancel
		// it part way, so the shelf waits for the answer.
		if s.HardwareMode == "disk-shelf" && s.Shelf.Loaded {
			return
		}
		if cmd == CmdBack || cmd == CmdHome || cmd == CmdSettings {
			if s.Cancel != nil {
				s.Cancel()
				s.Cancel = nil
			}
			s.Gen++
			s.Open = false
			s.Busy = false
		}
		return
	}
	if cmd == CmdBack || cmd == CmdHome || cmd == CmdSettings {
		if cmd == CmdBack && s.HardwareMode == "disk-shelf" && a.diskShelfBackLocked() {
			return
		}
		if s.HardwareMode == biosFileMode {
			// Up a folder, and from the list of places back to the card.
			if cmd == CmdBack && s.Path != "" && len(s.Files) > 0 && s.Files[0].Kind == firmwarePickerKindParent {
				a.coreLibraryDirLocked(s.Files[0].Path)
				return
			}
			s.Open = false
			s.Gen++
			return
		}
		if s.PickID != "" {
			s.PickID = ""
			s.Files = nil
			s.Path = ""
			s.Index = 0
			return
		}
		if s.Ref != nil {
			s.Ref = nil
			s.Setup = nil
			s.Index = 0
			return
		}
		if s.InstalledSetup && s.SetupFamilyPicker && s.FilterCoreID != "" {
			s.FilterCoreID = ""
			s.Index = 0
			s.Online = true
			s.Status = "Choose a ZX81-family machine…"
			s.Cores = nil
			return
		}
		s.Open = false
		s.Gen++
		if a.room != nil {
			a.room.Resume()
		}
		return
	}
	rows := a.coreLibraryRowsLocked()
	n := len(rows)
	if n == 0 {
		return
	}
	if s.Index < 0 || s.Index >= n {
		s.Index = 0
	}
	switch cmd {
	case CmdUp, CmdLeft, CmdTabPrev:
		s.Index = (s.Index + n - 1) % n
		return
	case CmdDown, CmdRight, CmdTab:
		s.Index = (s.Index + 1) % n
		return
	case CmdSelect:
	default:
		return
	}
	row := rows[s.Index]
	if s.PickID != "" {
		a.coreLibraryFileLocked(row)
		return
	}
	if s.HardwareMode == "disk-shelf" {
		a.handleDiskShelfLocked(row)
		return
	}
	if s.HardwareMode == "system-media" {
		a.handleSystemMediaLocked(row)
		return
	}
	if s.HardwareMode == "system-expansions" {
		a.handleSystemExpansionLocked(row)
		return
	}
	if s.HardwareMode != "" {
		a.handleHardwarePickerLocked(row)
		return
	}
	if row.Kind == "published" {
		variant := s.FilterCoreID
		a.openCoreLibraryLocked()
		if variant != "" {
			a.coreLibrary.FilterCoreID = variant
		}
		return
	}
	if strings.HasPrefix(row.Kind, "variant:") {
		id := strings.TrimPrefix(row.Kind, "variant:")
		if !a.coreInfo.InFamily(id, zx81FamilyID) {
			return
		}
		s.FilterCoreID = id
		s.Index = 0
		a.refreshInstalledCoreSetupLocked()
		return
	}
	if row.Kind == "refresh" {
		if s.InstalledSetup {
			a.refreshInstalledCoreSetupLocked()
			return
		}
		a.refreshCoreLibraryLocked()
		return
	}
	if !s.Online {
		s.Status = "Source unavailable. Refresh systems to enable setup."
		return
	}
	if row.Kind == "system" {
		if row.Core == nil {
			s.Status = "System changed; refresh and choose again"
			return
		}
		r := *row.Core
		if r.PackageID == "" || r.ArtifactState == "unavailable" || r.ArtifactState == "unproduced" {
			s.Status = "No installable package has been published for this system."
			return
		}
		if strings.TrimSpace(r.VideoInventoryError) != "" {
			s.Status = r.VideoInventoryError
			return
		}
		ref := r.CoreReference
		s.Ref = &ref
		s.Setup = nil
		s.Index = 0
		s.ROMs = map[string]string{}
		s.Title = a.coreInfo.Name(r.CoreID, r.Label)
		s.Label = a.coreInfo.Name(r.CoreID, r.Label)
		s.MediaByUnit = nil
		if r.ArtifactState == "installed" {
			a.loadCoreSetupLocked(false)
		}
		return
	}
	if row.Kind == "nds-home" {
		s.Gen++
		s.Open = false
		a.goHomeNowLocked()
		return
	}
	if row.Kind == "install" {
		a.loadCoreSetupLocked(true)
		return
	}
	if strings.HasPrefix(row.Kind, "rom:") || strings.HasPrefix(row.Kind, "media:") {
		s.PickID = row.Kind
		s.Path = ""
		s.FoundROMs = nil
		s.Files = a.corePickerRootsLocked()
		a.refreshStorageRootsLocked()
		s.Index = 0
		a.findSetupROMsLocked()
		return
	}
	if row.Kind == "title" {
		a.settingsOSKKind = settingsOSKCoreTitle
		a.settingsOSKField = shared.TextField{Buffer: s.Title}
		a.settingsOSKField.OSK.Reset()
		return
	}
	if row.Kind == "create" {
		a.createCoreLibraryGameLocked()
	}
}
func (a *App) coreLibraryFileLocked(row FirmwarePickerRow) {
	s := &a.coreLibrary
	if row.Kind == firmwarePickerKindOSK {
		a.settingsOSKKind = settingsOSKCorePath
		a.settingsOSKField = shared.TextField{Buffer: s.Path}
		a.settingsOSKField.OSK.Reset()
		a.settingsOSKField.OSK.CyclePage(1)
		return
	}
	if row.Kind == firmwarePickerKindBuiltIn {
		id := strings.TrimPrefix(s.PickID, "rom:")
		if fw, ok := s.BuiltIn[id]; ok {
			s.ROMs[id] = fw.MediaID
			delete(s.ROMNames, id)
		}
		s.PickID, s.Path, s.Index, s.Files = "", "", 0, nil
		s.Status = "Review selections before adding the game."
		return
	}
	if row.Kind == firmwarePickerKindDir || row.Kind == firmwarePickerKindRoot || row.Kind == firmwarePickerKindParent {
		a.coreLibraryDirLocked(row.Path)
		return
	}
	if row.Kind == firmwarePickerKindFile {
		a.importCoreLibraryFileLocked(row.Path)
	}
}
func (a *App) coreLibraryDirLocked(path string) {
	if path == "" {
		a.coreLibrary.Path = ""
		a.coreLibrary.Files = a.corePickerRootsLocked()
		a.coreLibrary.Index = 0
		return
	}
	if _, _, _, ok := splitDrivePath(path); ok {
		a.loadDrivePickerDirLocked(path, "core")
		return
	}
	if a.coreLibrary.HardwareMode == biosFileMode {
		a.openBIOSFolderLocked(path)
		return
	}
	rows, err := listFirmwarePickerDir(path)
	if err != nil {
		a.coreLibrary.Status = err.Error()
		return
	}
	for i := range rows {
		rows[i].Selectable = true
	}
	a.coreLibrary.Files = rows
	a.coreLibrary.Path = filepath.Clean(path)
	a.coreLibrary.Index = 0
}
func (a *App) submitCoreLibraryOSKLocked() {
	kind := a.settingsOSKKind
	value := strings.TrimSpace(a.settingsOSKField.Buffer)
	a.closeSettingsOSKLocked()
	if kind == settingsOSKCoreTitle {
		a.coreLibrary.Title = value
		return
	}
	info, err := os.Stat(value)
	if err != nil {
		a.coreLibrary.Status = err.Error()
		return
	}
	if info.IsDir() {
		a.coreLibraryDirLocked(value)
		return
	}
	a.importCoreLibraryFileLocked(value)
}
func (a *App) importCoreLibraryFileLocked(path string) {
	s := &a.coreLibrary
	if s.HardwareMode == biosFileMode {
		a.addBIOSFileLocked(path)
		return
	}
	if s.HardwareMode == "system-media" {
		a.importSystemMediaLocked(path)
		return
	}
	if s.HardwareMode == "system-expansions" {
		a.importSystemExpansionLocked(path)
		return
	}
	if s.HardwareMode != "" {
		a.importHardwareFileLocked(path)
		return
	}
	if !s.Online || s.Setup == nil {
		s.Status = "Refresh and choose an installed system."
		return
	}
	pick := s.PickID
	min, max := int64(0), int64(0)
	var romSizes []int64
	var capMatched protocol.CoreMediaCapability
	isMediaPick := strings.HasPrefix(pick, "media:")
	if isMediaPick {
		var ok bool
		capMatched, ok = findSetupMediaCap(s.Setup.Capabilities.Media, pick)
		if !ok {
			s.Status = "Unsupported media requirement"
			return
		}
		min = capMatched.MinBytes
		max = capMatched.MaxBytes
	} else {
		for _, r := range s.Setup.ROMs {
			if pick == "rom:"+r.ID {
				romSizes = protocol.ROMFileSizes(r.ID, r.SourceSize)
				min, max = slices.Min(romSizes), slices.Max(romSizes)
			}
		}
	}
	unit := mediaCapUnit(capMatched)
	role := capMatched.Role
	limit := storage.MaxFileBytes
	if isMediaPick && role == protocol.HardDiskRole {
		limit = protocol.AtaDiskLargeMaxBytes
	} else if isMediaPick && role == protocol.CDRole {
		limit = protocol.AtapiCdMaxBytes
	}
	if max < 1 || max > limit {
		s.Status = "Unsupported media requirement"
		return
	}
	manager := a.driveManagerLocked()
	var media hostclient.CoreMedia
	var disks []importedDisk
	admit := func(name string, size int64) error {
		if !isMediaPick && (size < min || size > max) {
			return fmt.Errorf("Choose a regular file of %d–%d bytes", min, max)
		}
		if isMediaPick && !admitSetupMedia(capMatched, name, size) {
			return fmt.Errorf("Choose %s", setupMediaText(capMatched))
		}
		return nil
	}
	if isMediaPick && holdsDiskSet(role) {
		if members := pickedDiskSet(s.Files, path); members != nil {
			a.coreLibraryAsyncDisksLocked(diskSetBudget(members), func(ctx context.Context) error {
				var err error
				disks, err = a.importDiskFiles(ctx, manager, role, members, admit)
				return err
			}, func() {
				if s.MediaByUnit == nil {
					s.MediaByUnit = map[uint8]setupSlotSelection{}
				}
				s.MediaByUnit[unit] = setupSlotSelection{Unit: unit, Role: role, MediaID: disks[0].MediaID, Disks: disks}
				s.PickID, s.Path, s.Index, s.Files = "", "", 0, nil
				s.Status = "File imported. Review selections before adding the game."
				if len(disks) > 1 {
					s.Status = fmt.Sprintf("All %d %ss of the set imported. Review selections before adding the game.", len(disks), setWord(role))
				}
			})
			return
		}
	}
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		f, size, name, err := a.openSetupMediaFile(ctx, manager, path, role)
		if err != nil {
			return err
		}
		defer f.Close()
		var content io.Reader = f
		if !isMediaPick && romfiles.IsZIP(name) {
			data, err := romfiles.FromZIP(f, size, romSizes)
			if err != nil {
				return err
			}
			content, size = bytes.NewReader(data), int64(len(data))
		}
		if !isMediaPick && (size < min || size > max) {
			return fmt.Errorf("Choose a regular file of %d–%d bytes", min, max)
		}
		if !isMediaPick && !slices.Contains(romSizes, size) {
			return fmt.Errorf("Choose a ROM file of %s bytes", protocol.ROMFileSizeText(strings.TrimPrefix(pick, "rom:"), max))
		}
		if isMediaPick && !admitSetupMedia(capMatched, name, size) {
			return fmt.Errorf("Choose %s", setupMediaText(capMatched))
		}
		media, err = a.importSetupMedia(ctx, role, name, size, content)
		disks = []importedDisk{{MediaID: media.MediaID, Name: name}}
		return err
	}, func() {
		if strings.HasPrefix(pick, "rom:") {
			id := strings.TrimPrefix(pick, "rom:")
			s.ROMs[id] = media.MediaID
			if s.ROMNames == nil {
				s.ROMNames = map[string]string{}
			}
			s.ROMNames[id] = disks[0].Name
		} else {
			if s.MediaByUnit == nil {
				s.MediaByUnit = map[uint8]setupSlotSelection{}
			}
			s.MediaByUnit[unit] = setupSlotSelection{Unit: unit, Role: role, MediaID: media.MediaID, Disks: disks}
		}
		s.PickID = ""
		s.Path = ""
		s.Index = 0
		s.Files = nil
		s.Status = importedMediaStatus(media, disks[0].Name, "File imported. Review selections before adding the game.")
	})
}
func (a *App) createCoreLibraryGameLocked() {
	s := &a.coreLibrary
	if s.Ref == nil || s.Setup == nil || !s.Online {
		return
	}
	if strings.TrimSpace(s.Title) == "" {
		s.Status = "Enter a game title."
		return
	}
	if protocol.RequiresCoreMedia(s.Setup.Descriptor) && !(s.Setup.Descriptor.ROM != nil && s.Setup.Descriptor.ROM.Role == "cartridge") {
		hasBlob := false
		for _, sel := range s.MediaByUnit {
			if sel.Role == "blob" && sel.MediaID != "" {
				hasBlob = true
				break
			}
		}
		if !hasBlob {
			s.Status = "Choose required blob media."
			return
		}
	}
	roms := map[string]string{}
	for _, r := range s.Setup.ROMs {
		id := s.ROMs[r.ID]
		if id == "" {
			s.Status = "Choose " + r.ID
			return
		}
		roms[r.ID] = id
	}
	installedSetup, setup := s.InstalledSetup, *s.Setup
	var media []hostclient.SlotMedia
	var selections []setupSlotSelection
	totalDisks := 0
	for _, sel := range s.MediaByUnit {
		if sel.MediaID == "" || sel.Role == "" {
			continue
		}
		selections = append(selections, sel)
	}
	sort.Slice(selections, func(i, j int) bool { return selections[i].Unit < selections[j].Unit })
	for i := range selections {
		sel := &selections[i]
		media = append(media, hostclient.SlotMedia{Unit: sel.Unit, Role: sel.Role, MediaID: sel.MediaID})
		if len(sel.Disks) == 0 || sel.Disks[0].MediaID != sel.MediaID || (!holdsDiskSet(sel.Role) && sel.Role != "blob") {
			sel.Disks = nil
		}
		totalDisks += len(sel.Disks)
	}
	req := hostclient.CoreSetupRequest{CoreReference: *s.Ref, Title: s.Title, ROMs: roms, Media: media}
	setNote := ""
	a.coreLibraryAsyncDisksLocked(max(1, totalDisks), func(ctx context.Context) error {
		a.setImportStatus(ctx, "Adding "+req.Title+"…")
		var entry hostclient.CoreEntry
		var err error
		if installedSetup {
			entry, err = a.client.CreateInstalledCoreEntry(ctx, setup, req.Title, roms, media)
		} else {
			var result hostclient.CoreSetupResult
			result, err = a.client.CreateCoreSetupEntry(ctx, req)
			entry = result.Entry
		}
		if err != nil || totalDisks == 0 {
			return err
		}
		// The game is added. Its media names and disk sets are kept after;
		// an older host that takes neither still has the game.
		for _, sel := range selections {
			if len(sel.Disks) == 0 {
				continue
			}
			if len(sel.Disks) == 1 {
				_, _ = a.client.SetCoreEntryMediaName(ctx, entry.GameID, entry.PackageID, sel.Unit, sel.MediaID, sel.Disks[0].Name)
				continue
			}
			updated, err := a.keepDiskSet(ctx, entry, sel.Unit, sel.Disks)
			if err != nil {
				setNote += " Its other " + setWord(sel.Role) + "s were not kept: " + err.Error()
			} else {
				entry = updated
			}
		}
		return nil
	}, func() {
		s.Status = "Game added to the library. Launch checks readiness and executor compatibility." + setNote
		if installedSetup {
			s.Status = "Setup added to the library." + setNote
			if a.room != nil {
				a.room.Resume()
			}
		}
	})
}
