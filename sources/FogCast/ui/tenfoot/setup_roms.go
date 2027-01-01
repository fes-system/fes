package tenfoot

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
)

const romSearchTimeout = 30 * time.Second

// setupROMLabel names a ROM for the player: its role, with its id only when
// the package has two of that role.
func setupROMLabel(roms []hostclient.SetupROM, rom hostclient.SetupROM) string {
	if rom.Role == "" {
		return rom.ID
	}
	label := strings.ToUpper(rom.Role[:1]) + rom.Role[1:]
	for _, other := range roms {
		if other.Role == rom.Role && other.ID != rom.ID {
			return label + " " + rom.ID
		}
	}
	return label
}

// pickedROM is the ROM a file is being chosen for.
func (s *coreLibraryState) pickedROM() (hostclient.SetupROM, bool) {
	if s.Setup == nil || !strings.HasPrefix(s.PickID, "rom:") {
		return hostclient.SetupROM{}, false
	}
	for _, r := range s.Setup.ROMs {
		if "rom:"+r.ID == s.PickID {
			return r, true
		}
	}
	return hostclient.SetupROM{}, false
}

// corePickerRootsLocked is the first page of a file choice. For a ROM it
// offers what is here already, the host's own firmware and the files that
// fit, before the folders. A player on an FES never types a path.
func (a *App) corePickerRootsLocked() []FirmwarePickerRow {
	s := &a.coreLibrary
	if s.HardwareMode == biosFileMode && a.nativeBIOS != nil {
		return []FirmwarePickerRow{{Name: "SD card", Path: "/", Kind: firmwarePickerKindRoot, Selectable: true}}
	}
	roots := a.storagePickerRootsLocked(a.corePickerPurposeLocked())
	if a.kitHost {
		roots = slices.DeleteFunc(roots, func(r FirmwarePickerRow) bool { return r.Kind == firmwarePickerKindOSK })
	}
	if s.HardwareMode == biosFileMode {
		return append(a.biosPlaceRowsLocked(), roots...)
	}
	rom, ok := s.pickedROM()
	if !ok {
		return roots
	}
	var rows []FirmwarePickerRow
	if fw, ok := s.BuiltIn[rom.ID]; ok {
		rows = append(rows, FirmwarePickerRow{Name: fw.Name + " (built in)", Kind: firmwarePickerKindBuiltIn, Selectable: true})
	}
	return append(append(rows, s.FoundROMs...), roots...)
}

// samePickerRow reports whether two rows do the same. A place is the same one
// when the host has just said its name.
func samePickerRow(a, b FirmwarePickerRow) bool {
	place := a.Kind == firmwarePickerKindRoot && a.Path != ""
	return a.Kind == b.Kind && a.Path == b.Path && (place || a.Name == b.Name)
}

// findSetupROMsLocked looks in the system's games and BIOS folders for files that fit
// the ROM being chosen, zipped ones included, and adds them to the page. Only
// a launcher on its own FES can open those folders.
func (a *App) findSetupROMsLocked() {
	s := &a.coreLibrary
	rom, ok := s.pickedROM()
	if !ok || a.client == nil || a.coreInfo == nil || !a.kitHost {
		return
	}
	entry, known, err := a.coreInfo.Get(s.Setup.CoreID)
	if err != nil || !known || entry.Core.System == "" {
		return
	}
	system, sizes := entry.Core.System, protocol.ROMFileSizes(rom.ID, rom.SourceSize)
	client, gen, pick := a.client, s.Gen, s.PickID
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	s.Status = "Looking for files that fit…"
	go func() {
		ctx, cancel := context.WithTimeout(parent, romSearchTimeout)
		defer cancel()
		var found []FirmwarePickerRow
		look := func(dir string) {
			for _, f := range romfiles.Find(ctx, dir, sizes) {
				if !slices.ContainsFunc(found, func(r FirmwarePickerRow) bool { return r.Path == f.Path }) {
					found = append(found, FirmwarePickerRow{Name: filepath.Base(f.Path), Path: f.Path, Kind: firmwarePickerKindFile, Size: f.Size})
				}
			}
		}
		settings, err := client.LibrarySettings(ctx)
		if err == nil {
			for _, lib := range settings.Libraries {
				if lib.System != system {
					continue
				}
				look(lib.Root)
			}
		}
		// The games folders' own BIOS folders are searched already.
		folders, _ := client.BIOSFolders(ctx, protocol.System(system))
		for _, dir := range folders {
			look(dir)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		s := &a.coreLibrary
		if !s.Open || s.Gen != gen || s.PickID != pick {
			return
		}
		s.FoundROMs = found
		if s.Path != "" || s.Busy {
			return
		}
		s.Files, s.Index = retainPickerSelection(s.Files, a.corePickerRootsLocked(), s.Index, samePickerRow)
		s.Status = "Choose the file to use."
		if len(found) == 0 {
			s.Status = "No file of " + protocol.ROMFileSizeText(rom.ID, rom.SourceSize) + " bytes in this system's games or BIOS folder. Add one there, zipped or not, or look in another folder."
		}
	}()
}
