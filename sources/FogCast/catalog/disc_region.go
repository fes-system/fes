package catalog

import (
	"bytes"
	"encoding/binary"
	"io"

	"github.com/fes-system/fes/sources/software/protocol"
)

// discRegionSectors covers a PlayStation disc's licence text (sector 4) and
// a Mega CD disc's security code (sector 0).
const discRegionSectors = 16

// DiscRegion is the region a PlayStation or Mega CD disc is made for,
// "usa", "europe" or "japan": the console's BIOS starts only its own region's
// discs. It is "" when the disc doesn't say or can't be read. bios is any
// BIOS file of the system, which the disc's stream is opened with.
func DiscRegion(libraryRoot, discPath, bios string, system protocol.System) string {
	kind := psxRawCD
	if system == protocol.MegaCDPlatform {
		kind = megaRawCD
	}
	image, err := openRawCDStream(libraryRoot, discPath, bios, kind)
	if err != nil {
		return ""
	}
	defer image.Close()
	r := image.open()
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ""
	}
	table := make([]byte, 12*binary.LittleEndian.Uint32(header[8:12]))
	if _, err := io.ReadFull(r, table); err != nil {
		return ""
	}
	// Each entry is the track's start with its pregap, its INDEX 01 and its
	// mode, 0 for audio. The disc says who it is for at the data's INDEX 01.
	data := int64(0)
	for ; len(table) > 0; table = table[12:] {
		if binary.LittleEndian.Uint32(table[8:]) != 0 {
			data = int64(binary.LittleEndian.Uint32(table[4:])) * pceSectorBytes
			break
		}
	}
	if _, err := io.CopyN(io.Discard, r, kind.biosBytes+data); err != nil {
		return ""
	}
	head, _ := io.ReadAll(io.LimitReader(r, discRegionSectors*pceSectorBytes))
	if system == protocol.MegaCDPlatform {
		return megaCDRegion(head)
	}
	return psxDiscRegion(head)
}

func psxDiscRegion(head []byte) string {
	for text, region := range map[string]string{"Amer": "usa", "Euro": "europe", "Inc.": "japan"} {
		if bytes.Contains(head, []byte("Sony Computer Entertainment "+text)) {
			return region
		}
	}
	return ""
}

// megaCDRegion tells the region by the security code the disc's boot sector
// must hold, a different program for each region's BIOS.
func megaCDRegion(head []byte) string {
	start := bytes.Index(head, []byte("SEGADISCSYSTEM"))
	if start < 0 || start+0x20c > len(head) {
		return ""
	}
	switch head[start+0x20b] {
	case 0x7a:
		return "usa"
	case 0x64:
		return "europe"
	case 0xa1:
		return "japan"
	}
	return ""
}

// ConsoleRegion maps a dump's region (Game.Region) to the console region
// that plays it, or "" when the name says none or several.
func ConsoleRegion(region string) string {
	switch region {
	case "usa", "canada", "brazil":
		return "usa"
	case "europe", "france", "germany", "spain", "italy", "australia":
		return "europe"
	case "japan", "korea", "asia":
		return "japan"
	}
	return ""
}
