package dreamcast

import (
	"archive/zip"
	"bytes"
	"errors"
	"hash/crc32"
	"io"
	"slices"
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

const (
	// biosTitle is where a BIOS names itself: "SEGA SEGAKATANA  KABUTO Ver.1.01d".
	biosTitle    = 0x7b0
	biosTitleTag = "SEGA SEGAKATANA  KABUTO Ver."
	testedBIOS   = 0x89f2b1a1 // CRC-32 of the American 1.01d
)

// Of several BIOS files the host takes the one of the highest BIOSRank.
const (
	BIOSJapanOnly = iota // starts Japanese discs whatever region the flash holds
	BIOSUnknown          // not recognised, such as a patched one
	BIOSKnown            // a Dreamcast BIOS
	BIOSTested           // the one FES is tested with
)

// BIOSRank says what the host knows of a BIOS.
func BIOSRank(bios []byte) int {
	if len(bios) != BIOSSize || !bytes.HasPrefix(bios[biosTitle:], []byte(biosTitleTag)) {
		return BIOSUnknown
	}
	if bytes.HasPrefix(bios[biosTitle+len(biosTitleTag):], []byte("1.004")) {
		return BIOSJapanOnly
	}
	if crc32.ChecksumIEEE(bios) == testedBIOS {
		return BIOSTested
	}
	return BIOSKnown
}

// ReadFirmware reads the BIOS or flash of want bytes that source is, or that
// lies in it when it is a ZIP. size is the source's.
func ReadFirmware(source io.ReaderAt, size, want int64) ([]byte, error) {
	r := io.Reader(io.NewSectionReader(source, 0, size))
	if size != want {
		archive, err := zip.NewReader(source, size)
		if err != nil {
			return nil, errFirmware
		}
		i := slices.IndexFunc(archive.File, func(member *zip.File) bool {
			return member.Mode().IsRegular() && member.UncompressedSize64 == uint64(want)
		})
		if i < 0 {
			return nil, errFirmware
		}
		member, err := archive.File[i].Open()
		if err != nil {
			return nil, err
		}
		defer member.Close()
		r = member
	}
	data := make([]byte, want)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return data, nil
}

var errFirmware = errors.New("Dreamcast requires a 2 MiB BIOS and optional 128 KiB flash")

// ErrJapanOnlyBIOS is text for the player.
var ErrJapanOnlyBIOS = errors.New("your Dreamcast BIOS starts Japanese discs only, and this disc is from another region: add a US or European BIOS, such as version 1.01d")

// FitRegion gives firmware, a BIOS and the flash behind it, the region of the
// disc whose first high-density sector is sector. It fails with
// ErrJapanOnlyBIOS when that BIOS can't start the disc.
func FitRegion(firmware, sector []byte) error {
	areas := DiscAreas(sector)
	if areas != "" && !strings.Contains(areas, "J") && BIOSRank(firmware[:BIOSSize]) == BIOSJapanOnly {
		return ErrJapanOnlyBIOS
	}
	setFlashRegion(firmware[BIOSSize:], areas)
	return nil
}

// IsFlash reports whether data is a flash dump with its factory record.
func IsFlash(data []byte) bool {
	at := flashRecords[0]
	return len(data) == FlashSize && bytes.HasPrefix(data[at+5:], []byte("Dreamcast"))
}

// setFlashRegion gives flash a region of areas (from DiscAreas). It keeps
// the flash's own where the disc is made for that too. An erased flash, which
// has no region and so starts no disc, gets a whole record.
func setFlashRegion(flash []byte, areas string) {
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
