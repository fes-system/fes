package fogcast

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A system whose games the host opens itself (Neo Geo cartridges, N64
// cartridges, CD discs) needs the person's own BIOS beside them. The host's
// [firmware] setting names it where one is set. Otherwise the host looks in
// the BIOS folder of that system's games folder (catalog.BIOSFolder), the
// folder the games page uploads into, and in a BIOS folder shared by all
// systems (shared_bios.go), so a kit needs no config file edit.

// FindSystemBIOSPart is the file in dir that fills part, or "".
func FindSystemBIOSPart(dir string, part protocol.SystemBIOSPart) string {
	if len(part.Names) > 0 {
		for _, name := range part.Names {
			if file, ok := statBIOSFile(filepath.Join(dir, name)); ok && slices.Contains(part.Sizes, file.size) {
				return file.path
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
	return systemSizedBIOSFiles("", dir, sizes)
}

// systemSizedBIOSFiles is sizedBIOSFiles and, for the Dreamcast, every ZIP
// that holds a file of one of sizes (catalog.ReadDreamcastFirmware reads it).
func systemSizedBIOSFiles(system protocol.System, dir string, sizes []int64) []string {
	var out []string
	for _, file := range listBIOSDir(dir) {
		if slices.Contains(sizes, file.size) || system == protocol.DreamcastPlatform &&
			slices.ContainsFunc(zippedBIOSSizes(file), func(size int64) bool { return slices.Contains(sizes, size) }) {
			out = append(out, file.path)
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out
}

type zippedBIOSRead struct {
	size     int64
	modified time.Time
	sizes    []int64
}

// zippedBIOSReads keeps what ZIPs hold, as they may be on a slow share.
var zippedBIOSReads sync.Map // string to zippedBIOSRead

// zippedBIOSSizes is the size of each file in the ZIP file, if it is one.
func zippedBIOSSizes(file biosFile) []int64 {
	if !strings.EqualFold(filepath.Ext(file.path), ".zip") {
		return nil
	}
	if kept, ok := zippedBIOSReads.Load(file.path); ok {
		if read := kept.(zippedBIOSRead); read.size == file.size && read.modified.Equal(file.modified) {
			return read.sizes
		}
	}
	archive, err := zip.OpenReader(file.path)
	if err != nil && !errors.Is(err, zip.ErrFormat) {
		return nil
	}
	read := zippedBIOSRead{size: file.size, modified: file.modified}
	if err == nil {
		defer archive.Close()
		for _, member := range archive.File {
			if member.Mode().IsRegular() {
				read.sizes = append(read.sizes, int64(member.UncompressedSize64))
			}
		}
	}
	zippedBIOSReads.Store(file.path, read)
	return read.sizes
}

// systemBIOSDir is configured, else the first BIOS folder of system that
// holds every required part, else the first BIOS folder (so the launch
// error names the missing file), else "".
func (s *Service) systemBIOSDir(system protocol.System, configured string) string {
	if configured != "" {
		return configured
	}
	dir, _ := s.findSystemBIOSDir(system)
	return dir
}

// findSystemBIOSDir is systemBIOSDir without a setting, and whether that
// folder holds every required part.
func (s *Service) findSystemBIOSDir(system protocol.System) (string, bool) {
	return s.biosLookup().dir(system)
}

func (l biosLookup) dir(system protocol.System) (string, bool) {
	spec, _ := protocol.SystemBIOSFor(system)
	folders := l.folders(system)
	for _, dir := range append(slices.Clone(folders), l.shared()...) {
		complete := true
		for _, part := range spec.Parts {
			if !part.Optional && FindSystemBIOSPart(dir, part) == "" {
				complete = false
				break
			}
		}
		if complete {
			return dir, true
		}
	}
	if len(folders) > 0 {
		return folders[0], false
	}
	return "", false
}

// has reports whether every required part of system's BIOS is there. Named
// parts lie together in one folder; an unnamed one is known by its size.
func (l biosLookup) has(system protocol.System) bool {
	spec, _ := protocol.SystemBIOSFor(system)
	if len(spec.Parts) > 0 && len(spec.Parts[0].Names) == 0 {
		return len(l.files(system, spec.Parts[0])) > 0
	}
	_, complete := l.dir(system)
	return complete
}

// systemBIOSSetting is the [firmware] setting for system's BIOS, or "".
func (s *Service) systemBIOSSetting(system protocol.System) string {
	switch system {
	case protocol.NeoGeoPlatform:
		return s.neoGeoBIOS
	case protocol.N64Platform:
		return s.n64Boot
	case protocol.NDSPlatform:
		return s.ndsSystemDir
	case protocol.PsxPlatform:
		return s.psxBIOS
	case protocol.MegaCDPlatform:
		return s.megaCDBIOS
	case protocol.PceCDPlatform:
		return s.pceCDSystemCard
	case protocol.DreamcastPlatform:
		return s.dreamcastBIOS
	}
	return ""
}

// awaitSystemBIOS is called before a launch looks for system's BIOS: when a
// required part is neither set nor found, and a network share is still being
// read, it waits for that (awaitShareBIOS), so a BIOS that is there is not
// called missing. Optional parts are not waited for.
func (s *Service) awaitSystemBIOS(ctx context.Context, system protocol.System) {
	if _, ok := protocol.SystemBIOSFor(system); ok && s.systemBIOSSetting(system) == "" && !s.hasSystemBIOS(system) {
		s.awaitShareBIOS(ctx)
	}
}

func (s *Service) hasSystemBIOS(system protocol.System) bool { return s.biosLookup().has(system) }

// CoresMissingBIOS lists the cores, installed or not, whose games can't start
// because a required part of their system's BIOS is neither set nor found, so
// the menu doesn't call them ready. It is empty while a network share isn't
// connected or hasn't been read once, as the files may be there, and goes by
// the shares' last listing while they are read again.
func (s *Service) CoresMissingBIOS() []string {
	if s.networkShares != nil && slices.ContainsFunc(s.networkShares.List(), func(share sharemount.Status) bool { return !share.Mounted }) {
		return nil
	}
	near, far := s.biosPlaces()
	shares := s.shareBIOS(far, false)
	if !far.empty() && (shares.folders == nil || shares.partial) {
		return nil
	}
	lookup := biosLookup{near.read(false), shares}
	plays32X := slices.ContainsFunc(s.LibrarySettings().Libraries, func(root catalog.Root) bool { return root.System == protocol.Sega32XPlatform })
	var out []string
	for _, spec := range protocol.SystemBIOSes {
		if spec.System == protocol.PceCDPlatform {
			continue // its cores also play HuCards, which need no BIOS
		}
		if spec.System == protocol.MegaCDPlatform && plays32X {
			continue // its core also plays 32X cartridges, which need no Mega CD BIOS
		}
		if s.systemBIOSSetting(spec.System) == "" && !lookup.has(spec.System) {
			out = append(out, spec.Cores...)
		}
	}
	return out
}

// systemBIOSFile is configured, else the best fitting file in system's BIOS
// folders, else "".
func (s *Service) systemBIOSFile(system protocol.System, configured string) string {
	return s.systemBIOSPartFile(system, 0, configured)
}

// systemBIOSPartFile is configured, else the best file in system's BIOS
// folders for its part'th part, else "".
func (s *Service) systemBIOSPartFile(system protocol.System, part int, configured string) string {
	if configured != "" {
		return configured
	}
	spec, _ := protocol.SystemBIOSFor(system)
	if part >= len(spec.Parts) {
		return ""
	}
	return chooseSystemBIOS(system, s.SystemBIOSFiles(system, spec.Parts[part]), "")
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
	return protocol.FirmwareAdmissionError(protocol.MissingSystemBIOSMessage(system))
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
	rest = append(rest, s.sharedBIOSRoots()...)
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

// awaitMisterBootFiles is misterBootFiles for a launch of a file with
// extension. When a boot ROM that this file requires is not found and a
// network share is still being read, it waits for that and looks once more.
func (s *Service) awaitMisterBootFiles(ctx context.Context, descriptor corepackage.Descriptor, extension string, systems ...protocol.System) map[string]string {
	files := s.misterBootFiles(descriptor, systems...)
	for _, slot := range declaredMisterBootSlots(descriptor) {
		if slot.Required && userBootSlot(slot) && files[slot.ID] == "" && slotMatchesExtension(slot, extension) {
			if s.awaitShareBIOS(ctx) {
				files = s.misterBootFiles(descriptor, systems...)
			}
			break
		}
	}
	return files
}

// userBootSlot reports whether slot is a file of the user's that the host
// sends ahead of a game.
func userBootSlot(slot corepackage.FirmwareSlotDescriptor) bool {
	return slot.Delivery == "mister-ioctl" || isSNESChipDelivery(slot.Delivery)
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
			files = append(files, "a "+contentpage.FormatSizes(file.Sizes)+" "+file.Role+" file")
		}
	}
	return protocol.FirmwareAdmissionError(name + " needs your own boot ROM (" + slot.ID + "): put " + strings.Join(files, ", ") +
		" in the BIOS folder of its games folder (the games page can upload it)")
}

// MisterBootROMParts are the boot ROM files a MiSTer port's package takes
// (its mister-ioctl firmware slots), as parts the games page lists and the
// host finds in a BIOS folder. A file two slots share is listed once.
func MisterBootROMParts(descriptor corepackage.Descriptor) []protocol.SystemBIOSPart {
	return contentpage.MisterBootROMParts(descriptor)
}
