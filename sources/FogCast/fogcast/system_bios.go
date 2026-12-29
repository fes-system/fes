package fogcast

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A system whose games the host opens itself (Neo Geo cartridges, N64
// cartridges, CD discs) needs the person's own BIOS beside them. The host's
// [firmware] setting names it where one is set. Otherwise the host looks in
// the BIOS folder of that system's games folder (catalog.BIOSFolder), the
// folder the games page uploads into, so a kit needs no config file edit.

// SystemBIOSFolders are the BIOS folders of system's games folders that
// exist, in library order.
func (s *Service) SystemBIOSFolders(system protocol.System) []string {
	var out []string
	for _, root := range s.LibrarySettings().Libraries {
		if root.System != system {
			continue
		}
		dir := filepath.Join(root.Path, catalog.BIOSFolder)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, dir)
		}
	}
	return out
}

// SystemBIOSFileSizes is the size of each file in each system's BIOS
// folders, by system: what a package's firmware can be taken from at launch
// (kitHostFolderFirmware takes a file of exactly the firmware's size). The
// menu compares it with an installed package's firmware size, so it says
// "Ready" rather than "needs your firmware" when the file is already there.
func (s *Service) SystemBIOSFileSizes() map[protocol.System][]int64 {
	out := map[protocol.System][]int64{}
	for _, root := range s.LibrarySettings().Libraries {
		if root.System == "" {
			continue
		}
		var roms []amigaROM
		switch root.System {
		case amigaSystem:
			roms = amigaROMs(filepath.Join(root.Path, catalog.BIOSFolder))
		case protocol.AmigaCD32Platform:
			roms = amigaFirmware([]string{firmwareCD32}, s.amigaBIOSFolders(root.System), amigaCD32FirmwareBytes)
		}
		if len(roms) > 0 {
			// Kickstarts also count when they are zipped or stored twice, and
			// a CD32's two ROMs count as one.
			for _, rom := range roms {
				if (knownAmigaROM(rom.sum) || rom.next != nil) && !slices.Contains(out[root.System], rom.size) {
					out[root.System] = append(out[root.System], rom.size)
				}
			}
		}
		entries, err := os.ReadDir(filepath.Join(root.Path, catalog.BIOSFolder))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			info, err := os.Stat(filepath.Join(root.Path, catalog.BIOSFolder, entry.Name()))
			if err != nil || !info.Mode().IsRegular() || slices.Contains(out[root.System], info.Size()) {
				continue
			}
			out[root.System] = append(out[root.System], info.Size())
		}
	}
	for system := range out {
		slices.Sort(out[system])
	}
	return out
}

// FindSystemBIOSPart is the file in dir that fills part, or "".
func FindSystemBIOSPart(dir string, part protocol.SystemBIOSPart) string {
	fits := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular() && slices.Contains(part.Sizes, info.Size())
	}
	if len(part.Names) > 0 {
		for _, name := range part.Names {
			if path := filepath.Join(dir, name); fits(path) {
				return path
			}
		}
		return ""
	}
	if files := sizedBIOSFiles(dir, part.Sizes); len(files) > 0 {
		return files[0]
	}
	return ""
}

// sizedBIOSFiles is every plain, non-hidden file in dir of one of sizes,
// sorted by name.
func sizedBIOSFiles(dir string, sizes []int64) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && slices.Contains(sizes, info.Size()) {
			out = append(out, path)
		}
	}
	return out
}

// systemBIOSDir is configured, else the first BIOS folder of system that
// holds every required part, else the first BIOS folder (so the launch
// error names the missing file), else "".
func (s *Service) systemBIOSDir(system protocol.System, configured string) string {
	if configured != "" {
		return configured
	}
	spec, _ := protocol.SystemBIOSFor(system)
	folders := s.SystemBIOSFolders(system)
	for _, dir := range folders {
		complete := true
		for _, part := range spec.Parts {
			if !part.Optional && FindSystemBIOSPart(dir, part) == "" {
				complete = false
				break
			}
		}
		if complete {
			return dir
		}
	}
	if len(folders) > 0 {
		return folders[0]
	}
	return ""
}

// systemBIOSFile is configured, else the first fitting file in system's
// BIOS folders, else "".
func (s *Service) systemBIOSFile(system protocol.System, configured string) string {
	return s.systemBIOSPartFile(system, 0, configured)
}

// systemBIOSPartFile is configured, else the first file in system's BIOS
// folders that fills its part'th part, else "".
func (s *Service) systemBIOSPartFile(system protocol.System, part int, configured string) string {
	if configured != "" {
		return configured
	}
	spec, _ := protocol.SystemBIOSFor(system)
	if part >= len(spec.Parts) {
		return ""
	}
	for _, dir := range s.SystemBIOSFolders(system) {
		if path := FindSystemBIOSPart(dir, spec.Parts[part]); path != "" {
			return path
		}
	}
	return ""
}

func (s *Service) dreamcastBIOSFile() string {
	return s.systemBIOSFile(protocol.DreamcastPlatform, s.dreamcastBIOS)
}

// dreamcastFlashFile is the flash setting, else one in the BIOS folder only
// when the BIOS also came from there.
func (s *Service) dreamcastFlashFile() string {
	if s.dreamcastBIOS != "" {
		return s.dreamcastFlash
	}
	return s.systemBIOSPartFile(protocol.DreamcastPlatform, 1, s.dreamcastFlash)
}

func (s *Service) ndsSystemFolder() string {
	return s.systemBIOSDir(protocol.NDSPlatform, s.ndsSystemDir)
}

func (s *Service) neoGeoBIOSDir() string {
	return s.systemBIOSDir(protocol.NeoGeoPlatform, s.neoGeoBIOS)
}

func (s *Service) n64BootDir() string { return s.systemBIOSDir(protocol.N64Platform, s.n64Boot) }

func (s *Service) psxBIOSFile() string { return s.systemBIOSFile(protocol.PsxPlatform, s.psxBIOS) }

func (s *Service) megaCDBIOSFile() string {
	return s.systemBIOSFile(protocol.MegaCDPlatform, s.megaCDBIOS)
}

func (s *Service) pceCDSystemCardFile() string {
	return s.systemBIOSFile(protocol.PceCDPlatform, s.pceCDSystemCard)
}

// MissingSystemBIOS is the launch error for a system whose BIOS is not
// there: what to put where.
func MissingSystemBIOS(system protocol.System) error {
	return protocol.FirmwareAdmissionError(missingSystemBIOSMessage(system))
}

// missingSystemBIOSMessage is MissingSystemBIOS's text. It is built only
// from protocol.SystemBIOSes, so SafeTargetDiagnostic lets it through to
// the player as it is.
func missingSystemBIOSMessage(system protocol.System) string {
	spec, ok := protocol.SystemBIOSFor(system)
	if !ok {
		return "this system needs its BIOS"
	}
	var names []string
	for _, part := range spec.Parts {
		if part.Optional {
			continue
		}
		if len(part.Names) > 0 {
			names = append(names, strings.Join(part.Names, " or "))
		} else {
			names = append(names, "a "+part.Label+" of "+sizesText(part.Sizes))
		}
	}
	return spec.Name + " needs your own BIOS: put " + strings.Join(names, ", ") +
		" in the BIOS folder of your " + spec.Name + " games folder (the games page can upload it)"
}

// isMissingSystemBIOSMessage reports whether message is the missing-BIOS
// text of one of protocol.SystemBIOSes.
func isMissingSystemBIOSMessage(message string) bool {
	for _, spec := range protocol.SystemBIOSes {
		if message == missingSystemBIOSMessage(spec.System) {
			return true
		}
	}
	return false
}

func sizesText(sizes []int64) string {
	parts := make([]string, len(sizes))
	for i, size := range sizes {
		if size%1024 == 0 {
			parts[i] = strconv.FormatInt(size/1024, 10) + " KiB"
		} else {
			parts[i] = strconv.FormatInt(size, 10) + " bytes"
		}
	}
	return strings.Join(parts, " or ")
}

// misterBootSystems are the systems whose games a MiSTer port runs, for the
// ports that take a boot ROM, so their BIOS folders are searched first.
var misterBootSystems = map[string][]protocol.System{
	"mister.gba":              {"gba"},
	"mister.nes":              {"nes", "fds"},
	"mister.svi328":           {"svi328"},
	protocol.MisterMegaCDCore: {protocol.Sega32XPlatform, protocol.MegaCDPlatform, "megadrive", "genesis"},
}

// misterBootFiles is the boot ROM file or folder for each of descriptor's
// slots: the [firmware.mister] setting where set, otherwise what the BIOS
// folders of the games folders hold. systems (such as the launched game's)
// are searched first, then the core's own, then any other folder for a
// file it names or the one file there of its size.
func (s *Service) misterBootFiles(descriptor corepackage.Descriptor, systems ...protocol.System) map[string]string {
	out := make(map[string]string, len(s.misterBootROMs))
	for id, path := range s.misterBootROMs {
		out[id] = path
	}
	slots := declaredMisterBootSlots(descriptor)
	if len(slots) == 0 {
		return out
	}
	systems = append(systems, protocol.System(descriptor.Core.System))
	systems = append(systems, misterBootSystems[descriptor.Core.ID]...)
	var first, rest []string
	seen := map[string]bool{}
	for _, system := range systems {
		if system == "" {
			continue
		}
		for _, dir := range s.SystemBIOSFolders(system) {
			if !seen[dir] {
				seen[dir] = true
				first = append(first, dir)
			}
		}
	}
	for _, root := range s.LibrarySettings().Libraries {
		dir := filepath.Join(root.Path, catalog.BIOSFolder)
		if info, err := os.Stat(dir); err == nil && info.IsDir() && !seen[dir] {
			seen[dir] = true
			rest = append(rest, dir)
		}
	}
	for _, slot := range slots {
		if !userBootSlot(slot) || out[slot.ID] != "" || len(slot.Files) == 0 {
			continue
		}
		if path := findMisterBootSlot(slot, first, true); path != "" {
			out[slot.ID] = path
		} else if path := findMisterBootSlot(slot, rest, false); path != "" {
			out[slot.ID] = path
		}
	}
	return out
}

// userBootSlot reports whether slot is a file of the user's that the host
// sends ahead of a game.
func userBootSlot(slot corepackage.FirmwareSlotDescriptor) bool {
	return slot.Delivery == "mister-ioctl" || slot.Delivery == snesChipDelivery
}

// findMisterBootSlot is the file (one-file slot) or folder (several files)
// in dirs that fills slot. Outside the core's own folders (own false) a file
// without names counts only when it is the only one of its size there.
func findMisterBootSlot(slot corepackage.FirmwareSlotDescriptor, dirs []string, own bool) string {
	part := func(f corepackage.FirmwareFileDescriptor) protocol.SystemBIOSPart {
		return protocol.SystemBIOSPart{Names: f.Candidates, Sizes: f.Sizes}
	}
	if len(slot.Files) == 1 {
		file := slot.Files[0]
		if own || len(file.Candidates) > 0 {
			for _, dir := range dirs {
				if path := FindSystemBIOSPart(dir, part(file)); path != "" {
					return path
				}
			}
			return ""
		}
		// Outside the core's own folders a nameless file counts only when it
		// is the only file of its size in all of them.
		var found []string
		for _, dir := range dirs {
			found = append(found, sizedBIOSFiles(dir, file.Sizes)...)
		}
		if len(found) == 1 {
			return found[0]
		}
		return ""
	}
	for _, dir := range dirs {
		complete := true
		for _, file := range slot.Files {
			if len(file.Candidates) == 0 || FindSystemBIOSPart(dir, part(file)) == "" {
				complete = false
				break
			}
		}
		if complete {
			return dir
		}
	}
	return ""
}

// sega32xBootROMs is the 32X boot ROM setting, or a BIOS folder that may
// hold the files (the launch names any that are missing), or "".
func (s *Service) sega32xBootROMs() string {
	if path := s.misterBootROMs["sega32xcart"]; path != "" {
		return path
	}
	for _, system := range misterBootSystems[protocol.MisterMegaCDCore] {
		if folders := s.SystemBIOSFolders(system); len(folders) > 0 {
			return folders[0]
		}
	}
	return ""
}

// missingMisterBootROM is the launch error for a required boot ROM that is
// neither set nor in a BIOS folder: which file to put where.
func missingMisterBootROM(descriptor corepackage.Descriptor, slot corepackage.FirmwareSlotDescriptor) error {
	name := descriptor.Core.Name
	if name == "" {
		name = descriptor.Core.ID
	}
	var files []string
	for _, file := range slot.Files {
		if len(file.Candidates) > 0 {
			files = append(files, strings.Join(file.Candidates, " or "))
		} else {
			files = append(files, "a "+sizesText(file.Sizes)+" "+file.Role+" file")
		}
	}
	return protocol.FirmwareAdmissionError(name + " needs your own boot ROM (" + slot.ID + "): put " + strings.Join(files, ", ") +
		" in the BIOS folder of its games folder (the games page can upload it)")
}

// misterBootLabels name the boot ROM slots people meet on the games page.
var misterBootLabels = map[string]string{
	"gba_bios":          "GBA BIOS",
	"nes_fds_bios":      "Famicom Disk System BIOS",
	"svi328_basic":      "BASIC ROM",
	"svi328_sv806_font": "SV-806 80-column font ROM",
	"sega32x":           "32X boot ROM",
	"sega32xcart":       "32X boot ROM",
	"snes_dsp1":         "DSP-1 chip",
	"snes_dsp1b":        "DSP-1B chip",
	"snes_dsp2":         "DSP-2 chip",
	"snes_dsp3":         "DSP-3 chip",
	"snes_dsp4":         "DSP-4 chip",
	"snes_st010":        "ST010 chip",
}

// MisterBootROMParts are the boot ROM files a MiSTer port's package takes
// (its mister-ioctl firmware slots), as parts the games page lists and the
// host finds in a BIOS folder. A file two slots share is listed once.
func MisterBootROMParts(descriptor corepackage.Descriptor) []protocol.SystemBIOSPart {
	var parts []protocol.SystemBIOSPart
	index := map[string]int{}
	for _, slot := range declaredMisterBootSlots(descriptor) {
		if !userBootSlot(slot) {
			continue
		}
		label := misterBootLabels[slot.ID]
		if label == "" {
			label = strings.ReplaceAll(slot.ID, "_", " ") + " boot ROM"
		}
		for _, file := range slot.Files {
			key := file.Role + "\x00" + strings.Join(file.Candidates, "\x00")
			if i, ok := index[key]; ok {
				parts[i].Optional = parts[i].Optional && !slot.Required
				continue
			}
			part := protocol.SystemBIOSPart{ID: slot.ID, Label: label, Names: file.Candidates, Sizes: file.Sizes, Optional: !slot.Required}
			if len(slot.Files) > 1 {
				part.ID += "/" + file.Role
				part.Label += " (" + file.Role + ")"
			}
			index[key] = len(parts)
			parts = append(parts, part)
		}
	}
	return parts
}
