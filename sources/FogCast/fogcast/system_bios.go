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

// SystemBIOSPart is one file a system's BIOS is made of. Names, when set,
// are the names the file must have (the first is the usual one); otherwise
// any file of one of Sizes fits.
type SystemBIOSPart struct {
	ID       string
	Label    string
	Names    []string
	Sizes    []int64
	Optional bool
}

// SystemBIOS is the BIOS one system's games need, and the core that runs
// them.
type SystemBIOS struct {
	System protocol.System
	Core   string
	Name   string
	Parts  []SystemBIOSPart
	// Hint says where people usually have these files.
	Hint string
}

// SystemBIOSes lists the systems whose BIOS comes from the BIOS folder.
var SystemBIOSes = []SystemBIOS{
	{System: protocol.NeoGeoPlatform, Core: "mister.neogeo", Name: "Neo Geo", Hint: "all three are in MAME's neogeo.zip, which you can upload as it is",
		Parts: []SystemBIOSPart{
			{ID: "system", Label: "System ROM (MVS or AES)", Names: []string{"sp-s2.sp1", "neo-epo.sp1"}, Sizes: []int64{128 << 10}},
			{ID: "lo", Label: "LO ROM", Names: []string{"000-lo.lo"}, Sizes: []int64{64 << 10, 128 << 10}},
			{ID: "sfix", Label: "SFIX ROM", Names: []string{"sfix.sfix", "sfix.sfx"}, Sizes: []int64{128 << 10}},
		}},
	{System: protocol.N64Platform, Core: protocol.MisterN64Core, Name: "N64",
		Parts: []SystemBIOSPart{
			{ID: "ntsc", Label: "NTSC boot ROM", Names: []string{"boot.rom", "pif.ntsc.rom"}, Sizes: []int64{2 << 10, 2<<10 - 64}},
			{ID: "pal", Label: "PAL boot ROM, for PAL games", Names: []string{"boot1.rom", "pif.pal.rom"}, Sizes: []int64{2 << 10, 2<<10 - 64}, Optional: true},
		}},
	{System: protocol.PsxPlatform, Core: protocol.MisterPsxCore, Name: "PlayStation",
		Parts: []SystemBIOSPart{{ID: "bios", Label: "BIOS", Sizes: []int64{512 << 10}}}},
	{System: protocol.MegaCDPlatform, Core: protocol.MisterMegaCDCore, Name: "Mega CD",
		Parts: []SystemBIOSPart{{ID: "bios", Label: "BIOS", Sizes: []int64{128 << 10}}}},
	{System: protocol.PceCDPlatform, Core: "mister.pce", Name: "PC Engine CD",
		Parts: []SystemBIOSPart{{ID: "card", Label: "System Card", Sizes: []int64{catalog.PceSystemCardBytes}}}},
}

// systemBIOSSpec is the entry for system, if it has one.
func systemBIOSSpec(system protocol.System) (SystemBIOS, bool) {
	for _, spec := range SystemBIOSes {
		if spec.System == system {
			return spec, true
		}
	}
	return SystemBIOS{}, false
}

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
func FindSystemBIOSPart(dir string, part SystemBIOSPart) string {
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
	spec, _ := systemBIOSSpec(system)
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
	spec, _ := systemBIOSSpec(system)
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
	spec, ok := systemBIOSSpec(system)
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
