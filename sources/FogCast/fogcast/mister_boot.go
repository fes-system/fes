package fogcast

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// misterBootROM is a firmware file a MiSTer port's core reads before its
// game, as Main_MiSTer sends a core's boot.rom (index 0) to boot3.rom (0xC0).
// The user supplies their own copy under [firmware.mister] by id; FES never
// ships or fetches one.
type misterBootROM struct {
	// ID is the [firmware.mister] key, for example gba_bios.
	ID string
	// Index is the core's ioctl download index for the file.
	Index uint8
	// Size is the only file size the core takes.
	Size int64
	// Required firmware has no built-in default in the core: without the
	// user's file the port does not launch. Optional firmware falls back to
	// the core's own (an open replacement BIOS, for example).
	Required bool
	// Extension limits the firmware to files of one type; empty sends it
	// ahead of every file.
	Extension string
}

// misterBootROMs lists, per MiSTer port, the firmware its core reads before
// the game. A later field can key an entry by media region (PSX: SCPH-7001
// for NTSC-U, SCPH-7502 for PAL) without changing the stream.
var misterBootROMs = map[string][]misterBootROM{
	// The GBA core runs Normmatt's open BIOS unless boot.rom replaces it.
	"mister.gba": {{ID: "gba_bios", Index: 0, Size: 16 << 10}},
	// The NES core runs a Famicom disk only with the user's Disk System BIOS.
	"mister.nes": {{ID: "nes_fds_bios", Index: 0, Size: 8 << 10, Required: true, Extension: "fds"}},
	// The SVI-328 core has no BASIC of its own, and nothing starts without
	// it. Its SV-806 card stays out until its character ROM (boot1.rom) comes.
	"mister.svi328": {
		{ID: "svi328_basic", Index: 0, Size: 32 << 10, Required: true},
		{ID: "svi328_sv806_font", Index: 0x40, Size: 4 << 10},
	},
}

// misterBootROMDeclared reports whether a [firmware.mister] key names a
// declared firmware file.
func misterBootROMDeclared(id string) bool {
	for _, roms := range misterBootROMs {
		for _, rom := range roms {
			if rom.ID == id {
				return true
			}
		}
	}
	return false
}

// misterBootROMIDs is the declared [firmware.mister] keys, sorted.
func misterBootROMIDs() []string {
	var ids []string
	for _, roms := range misterBootROMs {
		for _, rom := range roms {
			ids = append(ids, rom.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// misterTypedFiles lists, per MiSTer port, the file types the core tells
// apart from its first one. Kit software that ignores a file's extension
// would load them as that first type.
var misterTypedFiles = map[string][]string{
	"mister.gameboy": {"gb", "bin"}, // .gbc runs as a Game Boy Color
	"mister.nes":     {"fds", "nsf"},
	"mister.svi328":  {"cas", "dsk"},
}

// misterTypedMedia reports whether a launch streams one of misterTypedFiles.
func misterTypedMedia(descriptor corepackage.Descriptor, launch []*coreEntryMedia) bool {
	return descriptor.ABI.ID == "fes.mister-shell" && slices.ContainsFunc(launch, func(media *coreEntryMedia) bool {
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
		Message: "the kit software cannot load this file type; update the kit software"}
}

const misterBootMagic = "FESBOOT1"

// withMisterBootROMs puts the user's boot ROMs for a MiSTer port ahead of its
// streamed file as one FESBOOT1 stream (libmister-runtime MisterBootPlan):
// the magic, a little-endian u32 count, count {u32 index, u32 size} pairs,
// the ROMs, then the file. A port with no declared or configured ROM keeps
// the file as it is.
func withMisterBootROMs(descriptor corepackage.Descriptor, files map[string]string, media *coreEntryMedia) (*coreEntryMedia, error) {
	if media == nil || !media.stream || descriptor.ABI.ID != "fes.mister-shell" {
		return media, nil
	}
	var header bytes.Buffer
	var roms [][]byte
	for _, rom := range misterBootROMs[descriptor.Core.ID] {
		if rom.Extension != "" && rom.Extension != media.extension {
			continue
		}
		path := files[rom.ID]
		if path == "" {
			if rom.Required {
				return nil, protocol.FirmwareAdmissionError("configure firmware.mister." + rom.ID + " for " + descriptor.Core.ID)
			}
			continue
		}
		data, err := readMisterBootROM(path, rom.Size)
		if err != nil {
			return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
				Message: fmt.Sprintf("firmware.mister.%s must be a readable %d-byte file", rom.ID, rom.Size), Cause: err}
		}
		roms = append(roms, data)
		_ = binary.Write(&header, binary.LittleEndian, [2]uint32{uint32(rom.Index), uint32(len(data))})
	}
	if len(roms) == 0 {
		return media, nil
	}
	prefix := append([]byte(misterBootMagic), binary.LittleEndian.AppendUint32(nil, uint32(len(roms)))...)
	prefix = append(prefix, header.Bytes()...)
	for _, data := range roms {
		prefix = append(prefix, data...)
	}
	// The boot ROMs travel inside the shell's one media stream, so they
	// count against its limit: a file that fills it cannot also carry them.
	if int64(len(prefix))+media.size > protocol.MaxMediaStreamBytes {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: fmt.Sprintf("%s with firmware.mister boot ROMs exceeds the %d-byte media stream; remove them to launch this file", descriptor.Core.ID, protocol.MaxMediaStreamBytes)}
	}
	return &coreEntryMedia{ReadCloser: prefixedReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), media.ReadCloser), Closer: media.ReadCloser},
		mediaID: media.mediaID, size: int64(len(prefix)) + media.size, stream: true, extension: media.extension, unit: media.unit}, nil
}

func readMisterBootROM(path string, size int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size {
		return nil, fmt.Errorf("%s is %d bytes", path, len(data))
	}
	return data, nil
}

type prefixedReadCloser struct {
	io.Reader
	io.Closer
}
