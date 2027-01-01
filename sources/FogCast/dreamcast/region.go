package dreamcast

import (
	"bytes"
	"strings"
)

// A disc's first high-density sector names the areas it is made for, and the
// BIOS starts only a disc made for the console's own. BIOS 1.01d takes that
// from the flash, so a disc of any region starts when the flash handed to the
// core carries a region of the disc. BIOS 1.004 starts Japanese discs only.

const (
	hardwareID   = "SEGA SEGAKATANA "
	areaSymbols  = 0x30
	flashRegions = "JUE" // the region's digit in the flash is its place here
)

// The factory record is in the flash twice: the region, language and
// broadcast digits in front of the console's name.
var flashRecords = []int{0x1a000, 0x1a0a0}

const (
	flashRecord = "00000Dreamcast  "
	regionDigit = 2
)

// DiscAreas is the areas in a disc's first high-density sector, raw or user
// data only: letters of "JUE", or "" when it isn't a Dreamcast boot sector.
func DiscAreas(sector []byte) string {
	for _, start := range []int{0, 16} {
		if len(sector) < start+areaSymbols+8 || !bytes.HasPrefix(sector[start:], []byte(hardwareID)) {
			continue
		}
		areas := ""
		for _, area := range flashRegions {
			if bytes.ContainsRune(sector[start+areaSymbols:start+areaSymbols+8], area) {
				areas += string(area)
			}
		}
		return areas
	}
	return ""
}

// BIOSVersion is the version a Dreamcast BIOS gives itself, such as "1.01d".
func BIOSVersion(title []byte) string {
	text, ok := strings.CutPrefix(string(title), "SEGA SEGAKATANA  KABUTO Ver.")
	if !ok {
		return ""
	}
	end := strings.IndexFunc(text, func(r rune) bool { return r != '.' && (r < '0' || r > '9') && (r < 'a' || r > 'z') })
	if end < 0 {
		end = len(text)
	}
	return text[:end]
}

// BIOSTitleOffset is where a BIOS holds what BIOSVersion reads.
const BIOSTitleOffset, BIOSTitleSize = 0x7b0, 48

// JapanOnly reports whether a BIOS of version starts Japanese discs whatever
// region the flash holds.
func JapanOnly(version string) bool { return version == "1.004" }

// IsFlash reports whether data is a flash dump with its factory record.
func IsFlash(data []byte) bool {
	at := flashRecords[0]
	return len(data) == FlashSize && bytes.HasPrefix(data[at+5:], []byte("Dreamcast"))
}

// SetFlashRegion gives flash a region of areas (from DiscAreas). It keeps
// the flash's own where the disc is made for that too. An erased flash, which
// has no region and so starts no disc, gets a whole record.
func SetFlashRegion(flash []byte, areas string) {
	if areas == "" || len(flash) != FlashSize {
		return
	}
	region := strings.IndexByte(flashRegions, areas[0])
	if strings.Contains(areas, "U") {
		region = strings.IndexByte(flashRegions, 'U')
	}
	if IsFlash(flash) {
		own := int(flash[flashRecords[0]+regionDigit]) - '0'
		if own >= 0 && own < len(flashRegions) && strings.Contains(areas, flashRegions[own:own+1]) {
			region = own
		}
	}
	for _, at := range flashRecords {
		if !bytes.HasPrefix(flash[at+5:], []byte("Dreamcast")) {
			copy(flash[at:], flashRecord)
			if region != 0 {
				flash[at+3] = '1' // English
			}
		}
		flash[at+regionDigit] = byte('0' + region)
	}
}
