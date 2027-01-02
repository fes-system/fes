package hostapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
)

// The games page's BIOS part lists, for each installed core that takes a
// firmware ROM, which file it takes and which files of that size are in the
// system's BIOS folder, and takes uploads into that folder. The launcher's
// Set up system page offers those files (romfiles walks the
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

// biosNeeds lists installed cores' files. The loopback picker also knows
// the system BIOSes by core ID, even before Tenfoot sends its first list
// of playable systems to the LAN games page.
func (p *ContentPage) biosNeeds(ctx context.Context, forPicker bool) ([]contentpage.BIOSNeed, error) {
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
	if forPicker {
		for _, spec := range protocol.SystemBIOSes {
			offered[spec.System] = true
		}
	}
	descriptors := make([]corepackage.Descriptor, len(packages))
	for i, pkg := range packages {
		descriptors[i] = pkg.Descriptor
	}
	p.mu.Lock()
	coreSystems := p.coreSystems
	p.mu.Unlock()
	return contentpage.ComputeBIOSNeeds(descriptors, offered, coreSystems), nil
}

func (p *ContentPage) biosState(ctx context.Context) ([]contentpage.BIOSItem, error) {
	needs, err := p.biosNeeds(ctx, false)
	if err != nil {
		return nil, err
	}
	return p.biosItems(ctx, needs), nil
}

func (p *ContentPage) biosItems(ctx context.Context, needs []contentpage.BIOSNeed) []contentpage.BIOSItem {
	if len(needs) == 0 {
		return []contentpage.BIOSItem{}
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
	out := make([]contentpage.BIOSItem, 0, len(needs))
	for _, need := range needs {
		item := contentpage.BIOSItem{
			CoreID:  need.CoreID,
			Core:    need.Core,
			System:  need.System,
			ROMID:   need.ROMID,
			Sizes:   need.Sizes,
			Files:   []string{},
			BuiltIn: builtIn[[2]string{need.CoreID, need.ROMID}],
		}
		if part := need.Part; part != nil {
			item.Auto, item.Label, item.Names, item.Optional, item.Hint = true, part.Label, part.Names, part.Optional, need.Hint
		}
		if games, ok, err := p.existingSystemFolder(need.System); err == nil && ok {
			item.Folder = filepath.Join(games, contentBIOSFolder)
			if need.Part != nil {
				if file := fogcast.FindSystemBIOSPart(item.Folder, *need.Part); file != "" {
					item.Files = append(item.Files, filepath.Base(file))
				}
			} else {
				for _, file := range romfiles.Find(ctx, item.Folder, need.Sizes) {
					item.Files = append(item.Files, filepath.Base(file.Path))
				}
			}
		}
		if amiga, ok := p.service.(contentAmigaBIOS); ok && need.Part == nil {
			if files, ok := amiga.AmigaFirmwareFiles(need.CoreID, need.System, slices.Max(need.Sizes)); ok {
				item.Files = files
				out = append(out, item)
				continue
			}
		}
		if folders, ok := p.service.(contentBIOSFolders); ok && len(item.Files) == 0 {
			if need.Part != nil {
				if files := folders.SystemBIOSFiles(need.System, *need.Part); len(files) > 0 {
					item.Files = append(item.Files, filepath.Base(files[0]))
				}
			} else {
				for _, dir := range folders.SystemBIOSFolders(need.System) {
					for _, file := range romfiles.Find(ctx, dir, need.Sizes) {
						if name := filepath.Base(file.Path); !slices.Contains(item.Files, name) {
							item.Files = append(item.Files, name)
						}
					}
				}
			}
		}
		out = append(out, item)
	}
	return out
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
	needs, err := p.biosNeeds(r.Context(), false)
	if err != nil {
		writeSessionError(w, err)
		return
	}
	need, ok := contentpage.FindBIOSNeed(needs, query.Get("core"), query.Get("rom"))
	if !ok {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "that system no longer takes this BIOS; reload")
		return
	}
	name := query.Get("name")
	if !contentpage.ValidateBIOSFilename(name) {
		writeError(w, http.StatusBadRequest, "BAD_NAME", "this file name can't be used")
		return
	}
	if need.Part != nil {
		p.uploadSystemBIOS(w, r, *need, needs, name)
		return
	}
	if bioErr := contentpage.ValidateFirmwareUploadSize(*need, name, r.ContentLength); bioErr != nil {
		writeError(w, bioErr.Status, bioErr.Code, bioErr.Message)
		return
	}
	games, err := p.systemFolder(r.Context(), need.System)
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
	if romfiles.IsZIP(name) {
		check = func(temp string) error {
			f, err := os.Open(temp)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := romfiles.FromZIP(f, r.ContentLength, need.Sizes); err != nil {
				return contentpage.ErrBIOSZipNoMatch
			}
			return nil
		}
	}
	replace := query.Get("replace") == "1"
	err = p.writeContentFileChecked(folder, name, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength, replace, check)
	switch {
	case errors.Is(err, contentpage.ErrBIOSZipNoMatch):
		writeError(w, http.StatusBadRequest, "WRONG_SIZE", fmt.Sprintf("this ZIP holds no single file of %s for %s", contentpage.FormatSizes(need.Sizes), need.Core))
	case errors.Is(err, fs.ErrExist):
		writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already in the BIOS folder")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "folder": folder})
	}
}

// uploadSystemBIOS delegates validation and ZIP unpacking to the shared
// contentpage.PrepareSystemBIOSUpload helper and writes the resulting files
// into the system's BIOS folder.
func (p *ContentPage) uploadSystemBIOS(w http.ResponseWriter, r *http.Request, need contentpage.BIOSNeed, needs []contentpage.BIOSNeed, name string) {
	files, bioErr := contentpage.PrepareSystemBIOSUpload(need, needs, name, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength)
	if bioErr != nil {
		writeError(w, bioErr.Status, bioErr.Code, bioErr.Message)
		return
	}
	games, err := p.systemFolder(r.Context(), need.System)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the games folder")
		return
	}
	folder := filepath.Join(games, contentBIOSFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the BIOS folder")
		return
	}
	total := int64(0)
	for _, f := range files {
		total += int64(len(f.Data))
	}
	if free, ok := contentFreeBytes(folder); ok && total > free-contentReserveBytes {
		writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
		return
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if err := p.writeContentFileChecked(folder, f.Name, bytes.NewReader(f.Data), int64(len(f.Data)), true, func(string) error { return nil }); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish")
			return
		}
		names = append(names, f.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": strings.Join(names, ", "), "names": names, "folder": folder, "auto": true})
}

var _ ContentBIOSService = (*fogcast.Service)(nil)
