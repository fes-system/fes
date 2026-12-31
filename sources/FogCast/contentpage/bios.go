// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
)

const (
	// BIOSFolder is the folder inside a system's games folder that holds its
	// BIOS files. The library scanner skips it (catalog.BIOSFolder).
	BIOSFolder = "BIOS"

	// SystemBIOSMaxBytes bounds one system BIOS upload, a plain file or a ZIP
	// such as MAME's neogeo.zip, which is read whole.
	SystemBIOSMaxBytes = 64 << 20
)

// ErrBIOSZipNoMatch reports that an uploaded firmware ZIP holds no single
// file matching the requested sizes.
var ErrBIOSZipNoMatch = errors.New("zip holds no fitting firmware file")

// BIOSItem is one row in the content page's BIOS list (GET /api/state `bios`).
type BIOSItem struct {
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

// BIOSNeed describes one firmware or system BIOS file accepted by an installed
// core on an offered system.
type BIOSNeed struct {
	CoreID string
	Core   string
	ROMID  string
	System protocol.System
	Sizes  []int64
	// Part is set for a system BIOS or MiSTer boot ROM that the host reads
	// from the BIOS folder by itself.
	Part *protocol.SystemBIOSPart
	Hint string
}

// BIOSFile is a validated BIOS file ready for an OS adapter to write into the
// system's BIOS folder.
type BIOSFile struct {
	Name string
	Data []byte
}

// BIOSError carries an HTTP status, stable error code, and user-facing message
// returned by BIOS upload validation.
type BIOSError struct {
	Status  int
	Code    string
	Message string
}

func (e *BIOSError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type legacyMisterBootROM struct {
	id        string
	index     uint8
	size      int64
	required  bool
	extension string
}

var legacyMisterBootROMs = map[string][]legacyMisterBootROM{
	"mister.gba": {{id: "gba_bios", index: 0, size: 16 << 10}},
	"mister.nes": {{id: "nes_fds_bios", index: 0, size: 8 << 10, required: true, extension: "fds"}},
	"mister.svi328": {
		{id: "svi328_basic", index: 0, size: 32 << 10, required: true},
		{id: "svi328_sv806_font", index: 0x40, size: 4 << 10},
	},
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

func declaredMisterBootSlots(descriptor corepackage.Descriptor) []corepackage.FirmwareSlotDescriptor {
	if descriptor.Format == 6 && descriptor.Firmware != nil {
		return descriptor.Firmware.Slots
	}
	legacy := legacyMisterBootROMs[descriptor.Core.ID]
	if len(legacy) == 0 {
		return nil
	}
	slots := make([]corepackage.FirmwareSlotDescriptor, 0, len(legacy))
	for _, rom := range legacy {
		var whenExts []string
		if rom.extension != "" {
			whenExts = []string{"." + rom.extension}
		}
		slots = append(slots, corepackage.FirmwareSlotDescriptor{
			ID:             rom.id,
			Required:       rom.required,
			Delivery:       "mister-ioctl",
			WhenExtensions: whenExts,
			Files: []corepackage.FirmwareFileDescriptor{
				{Role: rom.id, TargetIndex: int64(rom.index), Sizes: []int64{rom.size}},
			},
		})
	}
	return slots
}

func userBootSlot(slot corepackage.FirmwareSlotDescriptor) bool {
	return slot.Delivery == "mister-ioctl" ||
		slot.Delivery == "mister-snes-chip" ||
		slot.Delivery == "mister-snes-chip-optional"
}

// MisterBootROMParts returns the boot ROM files a MiSTer port's package takes
// (its mister-ioctl and SNES chip firmware slots), as parts the games page
// lists and the host finds in a BIOS folder. A file two slots share is listed
// once.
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
			part := protocol.SystemBIOSPart{
				ID:       slot.ID,
				Label:    label,
				Names:    file.Candidates,
				Sizes:    file.Sizes,
				Optional: !slot.Required,
			}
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

// ComputeBIOSNeeds returns the deduplicated, deterministically sorted BIOS
// requirements for descriptors on offered systems.
func ComputeBIOSNeeds(descriptors []corepackage.Descriptor, offered map[protocol.System]bool, coreSystems map[string]protocol.System) []BIOSNeed {
	var needs []BIOSNeed
	seen := map[string]bool{}
	for _, d := range descriptors {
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
		hostOpened := slices.ContainsFunc(protocol.SystemBIOSes, func(spec protocol.SystemBIOS) bool {
			return slices.Contains(spec.Cores, d.Core.ID)
		})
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
				needs = append(needs, BIOSNeed{
					CoreID: d.Core.ID,
					Core:   spec.Name,
					ROMID:  part.ID,
					System: spec.System,
					Sizes:  part.Sizes,
					Part:   &part,
					Hint:   hint,
				})
			}
		}
		bootName := d.Core.Name
		if bootName == "" {
			bootName = d.Core.ID
		}
		for _, part := range MisterBootROMParts(d) {
			key := d.Core.ID + "\x00boot\x00" + part.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			part := part
			needs = append(needs, BIOSNeed{
				CoreID: d.Core.ID,
				Core:   bootName,
				ROMID:  part.ID,
				System: system,
				Sizes:  part.Sizes,
				Part:   &part,
			})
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
			needs = append(needs, BIOSNeed{
				CoreID: d.Core.ID,
				Core:   name,
				ROMID:  rom.id,
				System: system,
				Sizes:  sizes,
			})
		}
	}
	sort.SliceStable(needs, func(i, j int) bool {
		if needs[i].Core != needs[j].Core {
			return needs[i].Core < needs[j].Core
		}
		if needs[i].Part != nil || needs[j].Part != nil {
			return false // a system BIOS keeps its parts' order
		}
		return needs[i].ROMID < needs[j].ROMID
	})
	return needs
}

// FindBIOSNeed returns the matching BIOSNeed for coreID and romID.
func FindBIOSNeed(needs []BIOSNeed, coreID, romID string) (*BIOSNeed, bool) {
	for i := range needs {
		if needs[i].CoreID == coreID && needs[i].ROMID == romID {
			return &needs[i], true
		}
	}
	return nil, false
}

// ValidateBIOSFilename reports whether name is safe to store in a BIOS folder.
func ValidateBIOSFilename(name string) bool {
	return name != "" && len(name) <= 200 &&
		!strings.ContainsAny(name, "/\\\x00") &&
		!strings.HasPrefix(name, ".") &&
		name == strings.TrimSpace(name)
}

// FindSystemBIOSPartFS returns the slash-separated path inside fsys under dir
// for the first regular, non-hidden file matching part, or "".
func FindSystemBIOSPartFS(fsys fs.FS, dir string, part protocol.SystemBIOSPart) string {
	cleanDir := "."
	if dir != "" {
		cleanDir = path.Clean(strings.TrimPrefix(dir, "/"))
	}
	entries, err := fs.ReadDir(fsys, cleanDir)
	if err != nil {
		return ""
	}
	type candidate struct {
		name string
		path string
	}
	var matches []candidate
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !slices.Contains(part.Sizes, info.Size()) {
			continue
		}
		matches = append(matches, candidate{name: name, path: path.Join(cleanDir, name)})
	}
	if len(matches) == 0 {
		return ""
	}
	if len(part.Names) > 0 {
		for _, want := range part.Names {
			for _, m := range matches {
				if strings.EqualFold(m.name, want) {
					return m.path
				}
			}
		}
		return ""
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return strings.ToLower(matches[i].name) < strings.ToLower(matches[j].name)
	})
	return matches[0].path
}

// ValidateFirmwareUploadSize checks a non-system-BIOS upload's content length.
// ZIP files are validated after reading their contents.
func ValidateFirmwareUploadSize(need BIOSNeed, name string, contentLength int64) *BIOSError {
	if romfiles.IsZIP(name) || slices.Contains(need.Sizes, contentLength) {
		return nil
	}
	return &BIOSError{
		Status:  http.StatusBadRequest,
		Code:    "WRONG_SIZE",
		Message: fmt.Sprintf("this file is %s; %s needs %s", FormatSize(contentLength), need.Core, FormatSizes(need.Sizes)),
	}
}

// PrepareSystemBIOSUpload validates and reads a plain file or ZIP upload for a
// system BIOS part (need.Part != nil). For ZIP uploads, every member matching
// any part of need.CoreID in needs is extracted under its canonical name.
func PrepareSystemBIOSUpload(need BIOSNeed, needs []BIOSNeed, name string, r io.Reader, contentLength int64) ([]BIOSFile, *BIOSError) {
	if contentLength > SystemBIOSMaxBytes {
		return nil, &BIOSError{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "TOO_LARGE",
			Message: "this file is too big to be a BIOS",
		}
	}
	part := *need.Part
	zipped := romfiles.IsZIP(name)
	if !zipped {
		if !slices.Contains(part.Sizes, contentLength) {
			return nil, &BIOSError{
				Status:  http.StatusBadRequest,
				Code:    "WRONG_SIZE",
				Message: fmt.Sprintf("this file is %s; the %s %s is %s", FormatSize(contentLength), need.Core, part.Label, FormatSizes(part.Sizes)),
			}
		}
		target := name
		if len(part.Names) > 0 {
			target = SystemBIOSName(part, name)
			if target == "" {
				return nil, &BIOSError{
					Status:  http.StatusBadRequest,
					Code:    "WRONG_NAME",
					Message: fmt.Sprintf("the %s %s must be named %s", need.Core, part.Label, strings.Join(part.Names, " or ")),
				}
			}
		}
		data := make([]byte, contentLength)
		if _, err := io.ReadFull(io.LimitReader(r, contentLength), data); err != nil {
			return nil, &BIOSError{
				Status:  http.StatusBadRequest,
				Code:    "UPLOAD_FAILED",
				Message: "the upload did not finish; nothing was changed",
			}
		}
		return []BIOSFile{{Name: target, Data: data}}, nil
	}
	raw := make([]byte, contentLength)
	if _, err := io.ReadFull(io.LimitReader(r, contentLength), raw); err != nil {
		return nil, &BIOSError{
			Status:  http.StatusBadRequest,
			Code:    "UPLOAD_FAILED",
			Message: "the upload did not finish; nothing was changed",
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, &BIOSError{
			Status:  http.StatusBadRequest,
			Code:    "BAD_ZIP",
			Message: "this ZIP is damaged",
		}
	}
	var files []BIOSFile
	var wanted []string
	for _, other := range needs {
		if other.CoreID != need.CoreID || other.Part == nil {
			continue
		}
		wanted = append(wanted, SystemBIOSWanted(*other.Part))
		member, target := SystemBIOSMember(zr, *other.Part)
		if member == nil {
			continue
		}
		rc, err := member.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, int64(member.UncompressedSize64)+1))
		rc.Close()
		if err != nil || int64(len(data)) != int64(member.UncompressedSize64) {
			return nil, &BIOSError{
				Status:  http.StatusBadRequest,
				Code:    "BAD_ZIP",
				Message: "this ZIP is damaged",
			}
		}
		files = append(files, BIOSFile{Name: target, Data: data})
	}
	if len(files) == 0 {
		return nil, &BIOSError{
			Status:  http.StatusBadRequest,
			Code:    "WRONG_ZIP",
			Message: fmt.Sprintf("this ZIP holds none of the files the %s BIOS is made of (%s)", need.Core, strings.Join(wanted, "; ")),
		}
	}
	return files, nil
}

// SystemBIOSName returns the canonical name in part.Names matching name
// (case-insensitive), or "".
func SystemBIOSName(part protocol.SystemBIOSPart, name string) string {
	for _, want := range part.Names {
		if strings.EqualFold(want, name) {
			return want
		}
	}
	return ""
}

// SystemBIOSMember returns the file in zr that fills part and the name to keep
// it under: by name when part has names, else the single file of a fitting
// size.
func SystemBIOSMember(zr *zip.Reader, part protocol.SystemBIOSPart) (*zip.File, string) {
	var fits []*zip.File
	for _, f := range zr.File {
		if f.Mode().IsRegular() && slices.Contains(part.Sizes, int64(f.UncompressedSize64)) {
			fits = append(fits, f)
		}
	}
	if len(part.Names) > 0 {
		for _, want := range part.Names {
			for _, f := range fits {
				if strings.EqualFold(path.Base(f.Name), want) {
					return f, want
				}
			}
		}
		return nil, ""
	}
	if len(fits) != 1 {
		return nil, ""
	}
	base := path.Base(fits[0].Name)
	if strings.HasPrefix(base, ".") || strings.ContainsAny(base, "\\\x00") || len(base) > 200 {
		return nil, ""
	}
	return fits[0], base
}

// SystemBIOSWanted describes part for error messages.
func SystemBIOSWanted(part protocol.SystemBIOSPart) string {
	if len(part.Names) > 0 {
		return strings.Join(part.Names, " or ")
	}
	return "a " + FormatSizes(part.Sizes) + " " + part.Label
}

// FormatSize formats a byte count as KiB when evenly divisible by 1024, else
// as bytes.
func FormatSize(n int64) string {
	if n%1024 == 0 {
		return fmt.Sprintf("%d KiB", n/1024)
	}
	return fmt.Sprintf("%d bytes", n)
}

// FormatSizes formats a list of accepted byte counts joined by " or ".
func FormatSizes(sizes []int64) string {
	parts := make([]string, len(sizes))
	for i, s := range sizes {
		parts[i] = FormatSize(s)
	}
	return strings.Join(parts, " or ")
}
