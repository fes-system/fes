package fogcast

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Some SNES cartridges carry an NEC DSP whose program FES may not ship. The
// SNES port declares one firmware slot per chip with the delivery
// "mister-snes-chip" (required when present) or "mister-snes-chip-optional"
// (core ships a clean built-in replacement; a user's own file overrides it).
// Every other cartridge is sent as it is, whatever files the user has.

type snesChip struct {
	id, label    string
	programWords int // in the dump, 24 bits each
	dataWords    int // 16 bits each
	digest       string
	// instead is the other revision of the same chip, which also runs the game.
	instead string
}

// digest is the SHA-256 of the chip in the layout the core takes
// (snesChipImage), so a dump of either byte order is told from any other file.
var snesChips = []snesChip{
	{"snes_dsp1", "DSP-1", 2048, 1024, "c9ecf2de927c4f9152151d9dcb1ebf1a6e19b6ab584373115f85d4e8feb5e7b6", "snes_dsp1b"},
	{"snes_dsp1b", "DSP-1B", 2048, 1024, "510883c8cd4af3f6bec413a7ebb23c82b17f3f5d4cbecbd0745bd6bd8f22e9d4", "snes_dsp1"},
	{"snes_dsp2", "DSP-2", 2048, 1024, "4b3c11f07811415e5b0b81df7cc7ce0be5df9353c7dc7d08f8c97c168962da2d", ""},
	{"snes_dsp3", "DSP-3", 2048, 1024, "e5c5831ee1a6c15eabc646fee81b94f74652ed34fb7147b3efab3a453caf2cbe", ""},
	{"snes_dsp4", "DSP-4", 2048, 1024, "ed289fa2e79a76970baf84c7c25636b9b31ceef6e92aaf77374c6171ee8d7717", ""},
	{"snes_st010", "ST010", 16384, 2048, "1350f287c46b22e6fb2b7ac5f0a450e03c90548286cdd5192d1f4668bdc01802", ""},
}

const (
	snesChipDelivery         = "mister-snes-chip"
	snesChipOptionalDelivery = "mister-snes-chip-optional"
	// The core's DSP addresses 2048 program words. The rest of an ST010 is empty.
	snesChipProgramWords = 2048
	// A header is at 0x7fc0, 0xffc0 or 0x40ffc0, after a copier's 512 bytes.
	snesHeaderReach = 0x40ffc0 + 64 + 512
)

func isSNESChipDelivery(delivery string) bool {
	return delivery == snesChipDelivery || delivery == snesChipOptionalDelivery
}

func snesChipByID(id string) (snesChip, bool) {
	i := slices.IndexFunc(snesChips, func(c snesChip) bool { return c.id == id })
	if i < 0 {
		return snesChip{}, false
	}
	return snesChips[i], true
}

func hasSNESChipSlots(descriptor corepackage.Descriptor) bool {
	return slices.ContainsFunc(declaredMisterBootSlots(descriptor), func(slot corepackage.FirmwareSlotDescriptor) bool {
		return isSNESChipDelivery(slot.Delivery)
	})
}

// snesChipPrefix reads the start of a SNES cartridge and returns the FESBOOT1
// prefix its chip needs, if any, and the cartridge from its first byte again.
func snesChipPrefix(descriptor corepackage.Descriptor, files map[string]string, media io.Reader, size int64) ([]byte, io.Reader, error) {
	head, err := io.ReadAll(io.LimitReader(media, snesHeaderReach))
	if err != nil {
		return nil, nil, err
	}
	whole := io.MultiReader(bytes.NewReader(head), media)
	if size&512 != 0 {
		head = head[min(512, len(head)):]
	}
	id := snesCartridgeChip(head)
	if id == "" {
		return nil, whole, nil
	}
	if id == "snes_st011" {
		return nil, nil, snesChipError(protocol.CodeUnsupportedOperation, "this game has an ST011 chip, which the SNES core does not support")
	}
	chip, _ := snesChipByID(id)
	var names []string
	optional := false
	for _, name := range []string{chip.id, chip.instead} {
		for _, slot := range declaredMisterBootSlots(descriptor) {
			if name == "" || slot.ID != name || !isSNESChipDelivery(slot.Delivery) {
				continue
			}
			names = append(names, strings.TrimPrefix(name, "snes_")+".rom")
			if slot.Delivery == snesChipOptionalDelivery {
				optional = true
			}
			path := files[slot.ID]
			if path == "" {
				continue
			}
			found, _ := snesChipByID(slot.ID)
			image, err := readSNESChip(path, found)
			var refused *protocol.APIError
			if errors.As(err, &refused) {
				return nil, nil, err
			}
			if err != nil {
				return nil, nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare", Message: err.Error(), Cause: err}
			}
			return encodeMisterBootPrefix([]resolvedBootFile{{index: uint32(slot.Files[0].TargetIndex), data: image}}), whole, nil
		}
	}
	if len(names) == 0 || optional {
		return nil, whole, nil
	}
	return nil, nil, snesChipError(protocol.CodeBadRequest, "this game needs your own copy of its "+chip.label+" chip: put "+
		strings.Join(names, " or ")+
		" in the BIOS folder of your SNES games folder (the games page can upload it)")
}

// snesChipError refuses a launch in words the user gets to read, so message is
// made of fixed text only.
func snesChipError(code protocol.ErrorCode, message string) error {
	return &protocol.APIError{Code: code, Phase: "admission", Message: message, ForUser: true}
}

func readSNESChip(path string, chip snesChip) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(chip.programWords*4+chip.dataWords*2)+1))
	if err != nil {
		return nil, err
	}
	if image := snesChipImage(data, chip); image != nil {
		return image, nil
	}
	return nil, snesChipError(protocol.CodeBadRequest, "your "+chip.label+" file is not a "+chip.label+" chip ROM: replace it in the BIOS folder of your SNES games folder")
}

// snesChipImage is a dump in the layout the core takes: 2048 program words in
// 32 bits each, then the data words, all little-endian. A dump has its program
// in 3 bytes a word, in either byte order, or in 4 as MAME keeps it (high byte
// first, then an unused one). It is nil for any other file.
func snesChipImage(dump []byte, chip snesChip) []byte {
	var width int
	switch len(dump) - chip.dataWords*2 {
	case chip.programWords * 3:
		width = 3
	case chip.programWords * 4:
		width = 4
	default:
		return nil
	}
	program, data := dump[:chip.programWords*width], dump[chip.programWords*width:]
	for _, bigEndian := range []bool{false, true} {
		if width == 4 && !bigEndian {
			continue
		}
		image := make([]byte, 0, snesChipProgramWords*4+len(data))
		for i := range snesChipProgramWords {
			w := program[i*width:]
			if bigEndian {
				image = append(image, w[2], w[1], w[0], 0)
			} else {
				image = append(image, w[0], w[1], w[2], 0)
			}
		}
		for i := 0; i < len(data); i += 2 {
			if bigEndian {
				image = append(image, data[i+1], data[i])
			} else {
				image = append(image, data[i], data[i+1])
			}
		}
		if sum := sha256.Sum256(image); hex.EncodeToString(sum[:]) == chip.digest {
			return image
		}
	}
	return nil
}

// The cartridge header's place and its chip, as the runtime's SnesHeader
// (de25_mister_shell.cpp, after Main_MiSTer support/snes/snes.cpp, GPL-3.0)
// tells them to the core. rom has no copier header.
const (
	snesMapper      = 0x15
	snesROMType     = 0x16
	snesROMSize     = 0x17
	snesRAMSize     = 0x18
	snesRegion      = 0x19
	snesCompany     = 0x1a
	snesComplement  = 0x1c
	snesChecksum    = 0x1e
	snesResetVector = 0x3c
)

// The two competition cartridges have a DSP-1 and no usual header.
var snesCompetitionTitles = []string{
	"\x00\x08\x22\x02\x1c\x00\x10\x00\x08\x65\x80\x84\x20\x00\x22\x25\x00\x83\x0c\x80\x10\x00\x00\xa0\x80\x01\x80\x80\x00\x01\x02\x2d",
	"\xc9\x80\x80\x44\x15\x00\x62\x09\x29\xa0\x52\x70\x50\x12\x05\x35\x31\x63\xc0\x22\x01\x80\xc2\x3a\x6c\xb0\xe8\x4a\x11\x20\xc0\xf8",
	"PREHISTORIK MAN     \x20\x30\x00\x0a\x00\x01\x33\x00\xff\xff\x00\x00\xff\xff\xff\xff\x2b\x80\x2b\x80\x2b\x80\xfe\x91\x2b\x80\xa4\xf7" +
		"\xff\xff\xff\xff\x2b\x80\x2b\x80\x2b\x80\x75\xf7\x00\x80\xa4\xf7",
}

func snesHeaderScore(rom []byte, at int) int {
	if len(rom) < at+64 {
		return 0
	}
	header := rom[at:]
	reset := int(binary.LittleEndian.Uint16(header[snesResetVector:]))
	if reset < 0x8000 {
		return 0
	}
	score := 0
	switch rom[at&^0x7fff|reset&0x7fff] {
	case 0x78, 0x18, 0x38, 0x9c, 0x4c, 0x5c:
		score += 8
	case 0xc2, 0xe2, 0xad, 0xae, 0xac, 0xaf, 0xa9, 0xa2, 0xa0, 0x20, 0x22:
		score += 4
	case 0x40, 0x60, 0x6b, 0xcd, 0xec, 0xcc:
		score -= 4
	case 0x00, 0x02, 0xdb, 0x42, 0xff:
		score -= 8
	}
	checksum, complement := int(binary.LittleEndian.Uint16(header[snesChecksum:])), int(binary.LittleEndian.Uint16(header[snesComplement:]))
	if checksum+complement == 0xffff && checksum != 0 && complement != 0 {
		score += 4
	}
	mapper := header[snesMapper] &^ 0x10
	for _, ok := range []bool{
		at == 0x7fc0 && (mapper == 0x20 || mapper == 0x22) || at == 0xffc0 && mapper == 0x21 || at == 0x40ffc0 && mapper == 0x25,
		header[snesCompany] == 0x33,
	} {
		if ok {
			score += 2
		}
	}
	for _, ok := range []bool{header[snesROMType] < 0x08, header[snesROMSize] < 0x10, header[snesRAMSize] < 0x08, header[snesRegion] < 14} {
		if ok {
			score++
		}
	}
	return max(score, 0)
}

func snesHeaderAddress(rom []byte) int {
	lo, hi, ex := snesHeaderScore(rom, 0x7fc0), snesHeaderScore(rom, 0xffc0), snesHeaderScore(rom, 0x40ffc0)
	if ex != 0 {
		ex += 4
	}
	switch {
	case max(lo, hi, ex) == 0:
		return 0
	case lo >= hi && lo >= ex:
		return 0x7fc0
	case hi >= ex:
		return 0xffc0
	}
	return 0x40ffc0
}

// snesCartridgeChip is the firmware slot id of the cartridge's NEC DSP, or ""
// for a cartridge without one. The core runs no ST011 ("snes_st011").
func snesCartridgeChip(rom []byte) string {
	at := snesHeaderAddress(rom)
	if at == 0 || bytes.HasPrefix(rom, []byte("BANDAI SFC-ADX")) || bytes.HasPrefix(rom[0x7fc0:], []byte("Satellaview BS-X     ")) {
		return ""
	}
	for _, title := range snesCompetitionTitles {
		if bytes.HasPrefix(rom[0x7fc0:], []byte(title)) {
			return "snes_dsp1"
		}
	}
	mapper, kind, company := rom[at+snesMapper], rom[at+snesROMType], rom[at+snesCompany]
	switch {
	case mapper == 0x20 && kind == 0x03:
		return "snes_dsp1"
	case mapper == 0x20 && kind == 0x05:
		return "snes_dsp2"
	case mapper == 0x30 && kind == 0x05 && company == 0xb2:
		return "snes_dsp3"
	case mapper == 0x30 && kind == 0x03:
		return "snes_dsp4"
	case mapper == 0x30 && kind == 0xf6 && rom[at+snesROMSize] < 10:
		return "snes_st011"
	case mapper == 0x30 && kind == 0xf6:
		return "snes_st010"
	case mapper == 0x21 && kind == 0x03, mapper == 0x30 && kind == 0x05, mapper == 0x31 && (kind == 0x03 || kind == 0x05):
		return "snes_dsp1b"
	}
	return ""
}
