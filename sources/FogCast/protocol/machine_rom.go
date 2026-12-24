package protocol

import (
	"slices"
	"strconv"
	"strings"
)

// MachineROMID names the firmware requirement that holds a computer's own ROM.
const MachineROMID = "machine-rom"

// The ZX81 family core takes one image for all its models: the 8 KiB ZX81 (or
// Timex) ROM, then the 4 KiB ZX80 ROM. The core banks it by model.
const (
	Zx81FamilyROMBytes int64 = 12 << 10
	Zx81ROMBytes       int64 = 8 << 10
)

// MachineROMPart is one machine's ROM inside a family image.
type MachineROMPart struct{ Offset, Size int64 }

// MachineROMPartFor returns where a ROM file of size bytes goes in the image a
// requirement takes. A whole image is not a part.
func MachineROMPartFor(romID string, required, size int64) (MachineROMPart, bool) {
	if romID != MachineROMID || required != Zx81FamilyROMBytes {
		return MachineROMPart{}, false
	}
	switch size {
	case Zx81ROMBytes:
		return MachineROMPart{Offset: 0, Size: size}, true
	case required - Zx81ROMBytes:
		return MachineROMPart{Offset: Zx81ROMBytes, Size: size}, true
	}
	return MachineROMPart{}, false
}

// ROMFileSizes lists the file sizes a ROM requirement takes: its exact size,
// and for a family image each machine's own ROM.
func ROMFileSizes(romID string, required int64) []int64 {
	if romID == MachineROMID && required == Zx81FamilyROMBytes {
		return []int64{Zx81ROMBytes, required - Zx81ROMBytes, required}
	}
	return []int64{required}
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
