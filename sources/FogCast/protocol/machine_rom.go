package protocol

import (
	"slices"
	"strconv"
	"strings"
)

// MachineROMID names the firmware requirement that holds a computer's own ROM.
const MachineROMID = "machine-rom"

// SpectrumFirmwareROMID names the ZX Spectrum's ROM requirement.
const SpectrumFirmwareROMID = "spectrum-firmware"

// A family core takes one image that holds each of its machines' ROMs. The
// core banks it by model.
const (
	Zx81FamilyROMBytes     int64 = 12 << 10
	Zx81ROMBytes           int64 = 8 << 10
	SpectrumFamilyROMBytes int64 = 160 << 10
)

// MachineROMPart is one machine's ROM inside a family image, and the
// fes.machine.model values that run it.
type MachineROMPart struct {
	Offset, Size int64
	Models       []uint16
}

type romRequirement struct {
	id   string
	size int64
}

// Each part has its own size, so a ROM file's size says which machine it is for.
var familyROMs = map[romRequirement][]MachineROMPart{
	{MachineROMID, Zx81FamilyROMBytes}: {
		{Offset: 0, Size: Zx81ROMBytes, Models: []uint16{0, 2, 3}},
		{Offset: Zx81ROMBytes, Size: 4 << 10, Models: []uint16{1}},
	},
	{SpectrumFirmwareROMID, SpectrumFamilyROMBytes}: {
		{Offset: 0, Size: 16 << 10, Models: []uint16{0}},
		{Offset: 16 << 10, Size: 32 << 10, Models: []uint16{1}},
		{Offset: 48 << 10, Size: 64 << 10, Models: []uint16{2}},
		{Offset: 112 << 10, Size: 48 << 10, Models: []uint16{3}},
	},
}

// FamilyROM reports whether a ROM requirement takes a family image.
func FamilyROM(romID string, required int64) bool {
	return familyROMs[romRequirement{romID, required}] != nil
}

// MachineROMPartFor returns where a ROM file of size bytes goes in the image a
// requirement takes. A whole image is not a part.
func MachineROMPartFor(romID string, required, size int64) (MachineROMPart, bool) {
	for _, part := range familyROMs[romRequirement{romID, required}] {
		if part.Size == size {
			return part, true
		}
	}
	return MachineROMPart{}, false
}

// ModelROMPart returns the part of a family image that model runs.
func ModelROMPart(romID string, required int64, model uint16) (MachineROMPart, bool) {
	for _, part := range familyROMs[romRequirement{romID, required}] {
		if slices.Contains(part.Models, model) {
			return part, true
		}
	}
	return MachineROMPart{}, false
}

// ROMFileSizes lists the file sizes a ROM requirement takes: its exact size,
// and for a family image each machine's own ROM.
func ROMFileSizes(romID string, required int64) []int64 {
	var sizes []int64
	for _, part := range familyROMs[romRequirement{romID, required}] {
		sizes = append(sizes, part.Size)
	}
	return append(sizes, required)
}

// AdmitROMFileSize reports whether a ROM requirement takes a file of size bytes.
func AdmitROMFileSize(romID string, required, size int64) bool {
	return size > 0 && slices.Contains(ROMFileSizes(romID, required), size)
}

// ROMFileSizeText is ROMFileSizes for a message, such as "8192, 4096 or 12288".
func ROMFileSizeText(romID string, required int64) string {
	var text []string
	for _, size := range ROMFileSizes(romID, required) {
		text = append(text, strconv.FormatInt(size, 10))
	}
	last := len(text) - 1
	if last == 0 {
		return text[0]
	}
	return strings.Join(text[:last], ", ") + " or " + text[last]
}
