package hostapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/romfiles"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The games page's BIOS part lists, for each installed core that takes a
// firmware ROM, which file it takes and which files of that size are in the
// system's BIOS folder, and takes uploads into that folder. The launcher's
// Set up system page offers those files (internal/romfiles walks the
// system's library folder); it does not pick one by itself, so the page says
// a file is on this FES, not that it is in use. The library scan skips the
// folder, so a BIOS is never listed as a game.

// contentBIOSFolder is the folder in a system's games folder that holds its
// BIOS files. The library scanner skips it (catalog.BIOSFolder).
const contentBIOSFolder = catalog.BIOSFolder

// ContentBIOSService is what the BIOS part needs from the host besides the
// games page's own service.
type ContentBIOSService interface {
	CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error)
	BundledFirmware(context.Context) (protocol.BundledFirmwareList, error)
}

// contentBIOSFolders tells what the host finds in every BIOS folder, the
// shared ones beside the games folders included (fogcast.Service).
type contentBIOSFolders interface {
	SystemBIOSFiles(protocol.System, protocol.SystemBIOSPart) []string
	SystemBIOSFolders(protocol.System) []string
}

// contentAmigaBIOS tells which file starts which Amiga: Kickstarts of several
// models have one size (fogcast.Service).
type contentAmigaBIOS interface {
	AmigaFirmwareFiles(coreID string, system protocol.System, size int64) ([]string, bool)
	ForAnotherAmiga(coreID string, data []byte) bool
}

type contentBIOS struct {
	CoreID string          `json:"core_id"`
	Core   string          `json:"core"`
	System protocol.System `json:"system"`
	ROMID  string          `json:"rom_id"`
	// Sizes are the file sizes the core takes; a ZIP holding one such file
	// works too.
	Sizes []int64 `json:"sizes"`
	// Folder is where uploads go ("" until the system has a games folder).
	Folder string `json:"folder,omitempty"`
	// Files are the fitting files already in Folder, else those in another
	// BIOS folder the host reads.
	Files []string `json:"files"`
	// BuiltIn names the free firmware FES uses when none of the person's
	// own is chosen.
	BuiltIn string `json:"built_in,omitempty"`
	// Auto is set for a system whose BIOS FES reads from the BIOS folder by
	// itself (protocol.SystemBIOSes): nothing to choose on the TV. Label
	// names the part, Names the file names it must have (any name when
	// empty), Hint where people usually have it.
	Auto     bool     `json:"auto,omitempty"`
	Label    string   `json:"label,omitempty"`
	Names    []string `json:"names,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	Hint     string   `json:"hint,omitempty"`
}

type contentBIOSNeed struct {
	coreID, core, romID string
	system              protocol.System
	sizes               []int64
	// part is set for a system BIOS the host reads by itself.
	part *protocol.SystemBIOSPart
	hint string
}

// biosNeeds are the installed cores' firmware ROMs on systems the page
// offers.
func (p *ContentPage) biosNeeds(ctx context.Context) ([]contentBIOSNeed, error) {
	service, ok := p.service.(ContentBIOSService)
	if !ok {
		return nil, nil
	}
	packages, err := service.CorePackages(ctx)
	if err != nil {
		return nil, err
	}
	offered := map[protocol.System]bool{}
	for _, system := range p.pageSystems() {
		offered[system] = true
	}
	p.mu.Lock()
	coreSystems := p.coreSystems
	p.mu.Unlock()
	var needs []contentBIOSNeed
	seen := map[string]bool{}
	for _, pkg := range packages {
		d := pkg.Descriptor
		system := coreSystems[d.Core.ID]
		if system == "" {
			system = protocol.System(d.Core.System)
		}
		if !offered[system] {
			continue
		}
		// A system the host opens itself reads its BIOS parts (below), never
		// the package's own firmware ROM, so that ROM gets no row: a file
		// uploaded for it would never be used.
		hostOpened := slices.ContainsFunc(protocol.SystemBIOSes, func(spec protocol.SystemBIOS) bool { return slices.Contains(spec.Cores, d.Core.ID) })
		var roms []struct {
			id   string
			size int64
		}
		if rom := d.ROM; !hostOpened && rom != nil && rom.Role == protocol.FirmwareRole && rom.SourceSize > 0 {
			roms = append(roms, struct {
				id   string
				size int64
			}{rom.ID, rom.SourceSize})
		}
		for _, rom := range d.ROMs {
			if !hostOpened && rom.Role == protocol.FirmwareRole && rom.SourceSize > 0 {
				roms = append(roms, struct {
					id   string
					size int64
				}{rom.ID, rom.SourceSize})
			}
		}
		for _, spec := range protocol.SystemBIOSes {
			if !slices.Contains(spec.Cores, d.Core.ID) || !offered[spec.System] {
				continue
			}
			for i := range spec.Parts {
				part := spec.Parts[i]
				key := "system-bios\x00" + string(spec.System) + "\x00" + part.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				hint := ""
				if i == 0 {
					hint = spec.Hint
				}
				needs = append(needs, contentBIOSNeed{coreID: d.Core.ID, core: spec.Name, romID: part.ID,
					system: spec.System, sizes: part.Sizes, part: &part, hint: hint})
			}
		}
		bootName := d.Core.Name
		if bootName == "" {
			bootName = d.Core.ID
		}
		for _, part := range fogcast.MisterBootROMParts(d) {
			key := d.Core.ID + "\x00boot\x00" + part.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			part := part
			needs = append(needs, contentBIOSNeed{coreID: d.Core.ID, core: bootName, romID: part.ID,
				system: system, sizes: part.Sizes, part: &part})
		}
		for _, rom := range roms {
			key := d.Core.ID + "\x00" + rom.id
			if seen[key] {
				continue
			}
			seen[key] = true
			sizes := slices.Clone(protocol.ROMFileSizes(rom.id, rom.size))
			slices.Sort(sizes)
			sizes = slices.Compact(sizes)
			name := d.Core.Name
			if name == "" {
				name = d.Core.ID
			}
			needs = append(needs, contentBIOSNeed{coreID: d.Core.ID, core: name, romID: rom.id, system: system, sizes: sizes})
		}
	}
	sort.SliceStable(needs, func(i, j int) bool {
		if needs[i].core != needs[j].core {
			return needs[i].core < needs[j].core
		}
		if needs[i].part != nil || needs[j].part != nil {
			return false // a system BIOS keeps its parts' order
		}
		return needs[i].romID < needs[j].romID
	})
	return needs, nil
}

func (p *ContentPage) biosState(ctx context.Context) ([]contentBIOS, error) {
	needs, err := p.biosNeeds(ctx)
	if err != nil || len(needs) == 0 {
		return []contentBIOS{}, err
	}
	builtIn := map[[2]string]string{}
	if service, ok := p.service.(ContentBIOSService); ok {
		if list, err := service.BundledFirmware(ctx); err == nil {
			for _, fw := range list.Firmware {
				if fw.FitsInstalled {
					builtIn[[2]string{fw.CoreID, fw.ROMID}] = fw.Name
				}
			}
		}
	}
	out := make([]contentBIOS, 0, len(needs))
	for _, need := range needs {
		item := contentBIOS{CoreID: need.coreID, Core: need.core, System: need.system, ROMID: need.romID,
			Sizes: need.sizes, Files: []string{}, BuiltIn: builtIn[[2]string{need.coreID, need.romID}]}
		if part := need.part; part != nil {
			item.Auto, item.Label, item.Names, item.Optional, item.Hint = true, part.Label, part.Names, part.Optional, need.hint
		}
		if games, ok, err := p.existingSystemFolder(need.system); err == nil && ok {
			item.Folder = filepath.Join(games, contentBIOSFolder)
			if need.part != nil {
				if file := fogcast.FindSystemBIOSPart(item.Folder, *need.part); file != "" {
					item.Files = append(item.Files, filepath.Base(file))
				}
			} else {
				for _, file := range romfiles.Find(ctx, item.Folder, need.sizes) {
					item.Files = append(item.Files, filepath.Base(file.Path))
				}
			}
		}
		if amiga, ok := p.service.(contentAmigaBIOS); ok && need.part == nil {
			if files, ok := amiga.AmigaFirmwareFiles(need.coreID, need.system, slices.Max(need.sizes)); ok {
				item.Files = files
				out = append(out, item)
				continue
			}
		}
		if folders, ok := p.service.(contentBIOSFolders); ok && len(item.Files) == 0 {
			if need.part != nil {
				if files := folders.SystemBIOSFiles(need.system, *need.part); len(files) > 0 {
					item.Files = append(item.Files, filepath.Base(files[0]))
				}
			} else {
				for _, dir := range folders.SystemBIOSFolders(need.system) {
					for _, file := range romfiles.Find(ctx, dir, need.sizes) {
						if name := filepath.Base(file.Path); !slices.Contains(item.Files, name) {
							item.Files = append(item.Files, name)
						}
					}
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// uploadBIOS takes PUT /api/bios?core=&rom=&name=: one firmware file, plain
// or as a ZIP holding exactly one file the core takes, into the system's
// BIOS folder. A file of the wrong size is refused before anything is kept.
func (p *ContentPage) uploadBIOS(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 {
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length")
		return
	}
	query := r.URL.Query()
	needs, err := p.biosNeeds(r.Context())
	if err != nil {
		writeSessionError(w, err)
		return
	}
	var need *contentBIOSNeed
	for i := range needs {
		if needs[i].coreID == query.Get("core") && needs[i].romID == query.Get("rom") {
			need = &needs[i]
		}
	}
	if need == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "that system no longer takes this BIOS; reload")
		return
	}
	name := query.Get("name")
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") || name != strings.TrimSpace(name) {
		writeError(w, http.StatusBadRequest, "BAD_NAME", "this file name can't be used")
		return
	}
	zipped := romfiles.IsZIP(name)
	if need.part != nil {
		p.uploadSystemBIOS(w, r, *need, needs, name, zipped)
		return
	}
	if !zipped && !slices.Contains(need.sizes, r.ContentLength) {
		writeError(w, http.StatusBadRequest, "WRONG_SIZE", fmt.Sprintf("this file is %s; %s needs %s", contentSize(r.ContentLength), need.core, contentSizes(need.sizes)))
		return
	}
	games, err := p.systemFolder(r.Context(), need.system)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the games folder")
		return
	}
	folder := filepath.Join(games, contentBIOSFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the BIOS folder")
		return
	}
	if free, ok := contentFreeBytes(folder); ok && r.ContentLength > free-contentReserveBytes {
		writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
		return
	}
	check := func(string) error { return nil }
	if zipped {
		check = func(temp string) error {
			f, err := os.Open(temp)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := romfiles.FromZIP(f, r.ContentLength, need.sizes); err != nil {
				return errContentBIOSZip
			}
			return nil
		}
	}
	replace := query.Get("replace") == "1"
	err = p.writeContentFileChecked(folder, name, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength, replace, check)
	switch {
	case errors.Is(err, errContentBIOSZip):
		writeError(w, http.StatusBadRequest, "WRONG_SIZE", fmt.Sprintf("this ZIP holds no single file of %s for %s", contentSizes(need.sizes), need.core))
	case errors.Is(err, fs.ErrExist):
		writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already in the BIOS folder")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "folder": folder})
	}
}

var errContentBIOSZip = errors.New("zip holds no fitting firmware file")

func contentSize(n int64) string {
	if n%1024 == 0 {
		return fmt.Sprintf("%d KiB", n/1024)
	}
	return fmt.Sprintf("%d bytes", n)
}

func contentSizes(sizes []int64) string {
	parts := make([]string, len(sizes))
	for i, s := range sizes {
		parts[i] = contentSize(s)
	}
	return strings.Join(parts, " or ")
}

var _ ContentBIOSService = (*fogcast.Service)(nil)
