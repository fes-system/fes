package fogcast

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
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
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if path := filepath.Join(dir, entry.Name()); fits(path) {
			return path
		}
	}
	return ""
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
	if configured != "" {
		return configured
	}
	spec, _ := protocol.SystemBIOSFor(system)
	if len(spec.Parts) == 0 {
		return ""
	}
	for _, dir := range s.SystemBIOSFolders(system) {
		if path := FindSystemBIOSPart(dir, spec.Parts[0]); path != "" {
			return path
		}
	}
	return ""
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

// missingSystemBIOS is the launch error for a system whose BIOS is not
// there: what to put where.
func missingSystemBIOS(system protocol.System) error {
	spec, ok := protocol.SystemBIOSFor(system)
	if !ok {
		return protocol.FirmwareAdmissionError("this system needs its BIOS")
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
	return protocol.FirmwareAdmissionError(spec.Name + " needs your own BIOS: put " + strings.Join(names, ", ") +
		" in the BIOS folder of your " + spec.Name + " games folder (the games page can upload it)")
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
