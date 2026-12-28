package fogcast

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

var misterFirmwareIDRE = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)

func validMisterFirmwareID(id string) bool {
	return misterFirmwareIDRE.MatchString(id)
}

// misterBootROM is a legacy pre-format-6 firmware entry kept only for sealed
// format-2 MiSTer port packages that have not been rebuilt with format 6
// [[firmware.slots]] declarations (ADR 0016, #724). Delete once all pinned
// port forks in config/cores.toml migrate to format 6.
type misterBootROM struct {
	ID        string
	Index     uint8
	Size      int64
	Required  bool
	Extension string
}

var misterBootROMs = map[string][]misterBootROM{
	"mister.gba": {{ID: "gba_bios", Index: 0, Size: 16 << 10}},
	"mister.nes": {{ID: "nes_fds_bios", Index: 0, Size: 8 << 10, Required: true, Extension: "fds"}},
	"mister.svi328": {
		{ID: "svi328_basic", Index: 0, Size: 32 << 10, Required: true},
		{ID: "svi328_sv806_font", Index: 0x40, Size: 4 << 10},
	},
}

// misterTypedFiles is a legacy pre-format-6 fallback kept only for sealed
// format-2 packages without [[media.slots]] (ADR 0016).
var misterTypedFiles = map[string][]string{
	"mister.gameboy": {"gb", "bin"}, // .gbc runs as a Game Boy Color
	"mister.nes":     {"fds", "nsf"},
	"mister.svi328":  {"cas", "dsk"},
}

// declaredMisterBootSlots returns the boot-ROM slots declared in a format-6
// descriptor, or converts legacy misterBootROMs for pre-format-6 packages.
func declaredMisterBootSlots(descriptor corepackage.Descriptor) []corepackage.FirmwareSlotDescriptor {
	if descriptor.Format == 6 && descriptor.Firmware != nil {
		return descriptor.Firmware.Slots
	}
	legacy := misterBootROMs[descriptor.Core.ID]
	if len(legacy) == 0 {
		return nil
	}
	slots := make([]corepackage.FirmwareSlotDescriptor, 0, len(legacy))
	for _, rom := range legacy {
		var whenExts []string
		if rom.Extension != "" {
			whenExts = []string{"." + rom.Extension}
		}
		slots = append(slots, corepackage.FirmwareSlotDescriptor{
			ID:             rom.ID,
			Required:       rom.Required,
			Delivery:       "mister-ioctl",
			WhenExtensions: whenExts,
			Files: []corepackage.FirmwareFileDescriptor{
				{Role: rom.ID, TargetIndex: int64(rom.Index), Sizes: []int64{rom.Size}},
			},
		})
	}
	return slots
}

// misterTypedMedia reports whether a launch streams a file extension that
// requires the kit's MediaExtension capability. Format-6 packages derive this
// from [[media.slots]] (non-first extension or non-zero target_index).
func misterTypedMedia(descriptor corepackage.Descriptor, launch []*coreEntryMedia) bool {
	if descriptor.ABI.ID != "fes.mister-shell" {
		return false
	}
	// The separate PC Engine disc library supplies the drive's transport
	// extension even when the package only advertises cartridge slots.
	if de25PCE(descriptor) && slices.ContainsFunc(launch, func(media *coreEntryMedia) bool {
		return media != nil && media.stream && protocol.PceDiscExtension(media.extension)
	}) {
		return true
	}
	// The Mega-CD runtime uses the cartridge extension to choose the
	// cartridge bus before it opens a drive or binds the disc backup.
	if descriptor.Core.ID == protocol.MisterMegaCDCore && slices.ContainsFunc(launch, func(m *coreEntryMedia) bool {
		return m != nil && m.stream && m.extension == "32x"
	}) {
		return true
	}
	if descriptor.Format == 6 && descriptor.Media != nil {
		return slices.ContainsFunc(launch, func(media *coreEntryMedia) bool {
			if media == nil || !media.stream || media.extension == "" {
				return false
			}
			ext := "." + strings.ToLower(strings.TrimPrefix(media.extension, "."))
			for _, slot := range descriptor.Media.Slots {
				for idx, declared := range slot.Extensions {
					if declared == ext && (idx > 0 || slot.TargetIndex > 0) {
						return true
					}
				}
			}
			return false
		})
	}
	return slices.ContainsFunc(launch, func(media *coreEntryMedia) bool {
		return media != nil && media.stream && slices.Contains(misterTypedFiles[descriptor.Core.ID], media.extension)
	})
}

// requireMediaExtension refuses a kit whose software would load the file as
// the wrong type, before the kit changes anything.
func requireMediaExtension(ctx context.Context, client serviceClient) error {
	if target, ok := client.(targetCapabilitiesClient); ok {
		capabilities, err := target.Capabilities(ctx)
		if err != nil {
			return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
		if capabilities.MediaExtension {
			return nil
		}
	}
	return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "admission",
		Message: "the FES software cannot load this file type; update the FES software"}
}

const misterBootMagic = "FESBOOT1"

func slotMatchesExtension(slot corepackage.FirmwareSlotDescriptor, ext string) bool {
	if len(slot.WhenExtensions) == 0 {
		return true
	}
	normalized := "." + strings.ToLower(strings.TrimPrefix(ext, "."))
	return slices.Contains(slot.WhenExtensions, normalized)
}

// withMisterBootROMs puts the user's boot ROMs for a MiSTer port ahead of its
// streamed file as one FESBOOT1 stream (libmister-runtime MisterBootPlan):
// the magic, a little-endian u32 count, count {u32 index, u32 size} pairs,
// the ROMs, then the file. Boot ROM overhead is budgeted separately from the
// 32 MiB game stream limit (MaxMisterBootOverheadBytes) so a 32 MiB GBA ROM
// launches cleanly alongside its BIOS (#724).
func withMisterBootROMs(descriptor corepackage.Descriptor, files map[string]string, media *coreEntryMedia) (*coreEntryMedia, error) {
	if media == nil || !media.stream || descriptor.ABI.ID != "fes.mister-shell" {
		return media, nil
	}
	prefix, err := misterBootPrefix(descriptor, files, media.extension)
	if err != nil {
		return nil, err
	}
	if hasSNESChipSlots(descriptor) {
		chip, whole, err := snesChipPrefix(descriptor, files, media.ReadCloser, media.size)
		if err != nil {
			return nil, err
		}
		prefix = chip
		read := *media
		read.ReadCloser = prefixedReadCloser{Reader: whole, Closer: media.ReadCloser}
		media = &read
	}
	if len(prefix) == 0 {
		return media, nil
	}
	if media.size > protocol.MaxMediaStreamBytes || int64(len(prefix)) > protocol.MaxMisterBootOverheadBytes {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: fmt.Sprintf("%s media (%d bytes) or boot ROM prefix (%d bytes) exceeds stream limits", descriptor.Core.ID, media.size, len(prefix))}
	}
	return prependMisterBoot(media, prefix), nil
}

func misterBootPrefix(descriptor corepackage.Descriptor, files map[string]string, extension string) ([]byte, error) {
	var roms []resolvedBootFile
	for _, slot := range declaredMisterBootSlots(descriptor) {
		if slot.Delivery != "mister-ioctl" || !slotMatchesExtension(slot, extension) {
			continue
		}
		path := files[slot.ID]
		if path == "" {
			if slot.Required {
				return nil, missingMisterBootROM(descriptor, slot)
			}
			continue
		}
		resolved, err := readMisterFirmwareSlot(path, slot)
		if err != nil {
			return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
				Message: fmt.Sprintf("the %s boot ROM (%s) is invalid: %v", descriptor.Core.ID, slot.ID, err), Cause: err}
		}
		roms = append(roms, resolved...)
	}
	if len(roms) == 0 {
		return nil, nil
	}
	const maxMisterBootROMs = 4
	if len(roms) > maxMisterBootROMs {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: fmt.Sprintf("%s resolved %d boot ROM files; FESBOOT1 accepts at most %d", descriptor.Core.ID, len(roms), maxMisterBootROMs)}
	}
	return encodeMisterBootPrefix(roms), nil
}

func encodeMisterBootPrefix(roms []resolvedBootFile) []byte {
	prefix := binary.LittleEndian.AppendUint32([]byte(misterBootMagic), uint32(len(roms)))
	for _, rom := range roms {
		prefix = binary.LittleEndian.AppendUint32(prefix, rom.index)
		prefix = binary.LittleEndian.AppendUint32(prefix, uint32(len(rom.data)))
	}
	for _, rom := range roms {
		prefix = append(prefix, rom.data...)
	}
	return prefix
}

func prependMisterBoot(media *coreEntryMedia, prefix []byte) *coreEntryMedia {
	return &coreEntryMedia{ReadCloser: prefixedReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), media.ReadCloser), Closer: media.ReadCloser},
		mediaID: media.mediaID, size: int64(len(prefix)) + media.size, stream: true, extension: media.extension, unit: media.unit}
}

type resolvedBootFile struct {
	index uint32
	data  []byte
}

func readMisterFirmwareSlot(path string, slot corepackage.FirmwareSlotDescriptor) ([]resolvedBootFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		out := make([]resolvedBootFile, 0, len(slot.Files))
		for _, spec := range slot.Files {
			data, err := readFirmwareCandidate(path, spec)
			if err != nil {
				return nil, err
			}
			out = append(out, resolvedBootFile{index: uint32(spec.TargetIndex), data: data})
		}
		return out, nil
	}
	if len(slot.Files) != 1 {
		return nil, fmt.Errorf("multi-file slot %s requires a folder path", slot.ID)
	}
	spec := slot.Files[0]
	data, err := readMisterBootROMWithSizes(path, spec.Sizes)
	if err != nil {
		return nil, err
	}
	return []resolvedBootFile{{index: uint32(spec.TargetIndex), data: data}}, nil
}

func readFirmwareCandidate(dir string, spec corepackage.FirmwareFileDescriptor) ([]byte, error) {
	if len(spec.Candidates) == 0 {
		return nil, fmt.Errorf("role %s declares no candidate filenames for folder %s", spec.Role, dir)
	}
	var lastErr error
	for _, name := range spec.Candidates {
		data, err := readMisterBootROMWithSizes(filepath.Join(dir, name), spec.Sizes)
		if errors.Is(err, os.ErrNotExist) {
			lastErr = err
			continue
		}
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = os.ErrNotExist
	}
	return nil, fmt.Errorf("missing firmware %s (%s): %w", spec.Role, strings.Join(spec.Candidates, " or "), lastErr)
}

func readMisterBootROMWithSizes(path string, sizes []int64) ([]byte, error) {
	var maxSize int64
	for _, sz := range sizes {
		if sz > maxSize {
			maxSize = sz
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, err
	}
	if slices.Contains(sizes, int64(len(data))) {
		return data, nil
	}
	return nil, fmt.Errorf("%s is %d bytes (accepted: %v)", path, len(data), sizes)
}

type prefixedReadCloser struct {
	io.Reader
	io.Closer
}
