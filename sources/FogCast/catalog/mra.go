package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"iter"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/fes-system/fes/sources/software/protocol"
)

// An arcade game is a MiSTer .mra file: XML that names the core (rbf) and
// lists how to assemble the core's downloads from MAME set zips. This file
// follows Main_MiSTer's support/arcade/mra_loader.cpp event by event, since
// published MRAs rely on what that loader does.

const (
	arcadeMagic       = "FESMRA1\x00"
	arcadeHeaderBytes = 32
	arcadeDIPIndex    = 254
	maxMRABytes       = 16 << 20
	// A CPS-2 set can exceed 32 MiB after the graphics lanes are joined.
	// This bound includes the header and every download in the stream.
	maxCPS2StreamBytes = 64 << 20
)

// IsArcadeGame identifies the files an arcade library lists: MRAs, and the
// MAME zips that a built-in MRA reads.
func IsArcadeGame(name string) bool {
	return strings.EqualFold(path.Ext(name), ".mra") || IsBuiltinArcadeGame(name)
}

// IsBuiltinArcadeGame identifies the MAME zips that a built-in MRA reads.
// Their core is known without the file.
func IsBuiltinArcadeGame(name string) bool { return builtinArcade(name) != nil }

var arcadeCoreName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,80}$`)

// ArcadeCoreID is the MiSTer port an MRA runs on: mister.<rbf>, with the
// MRA's core file name in lower case.
func ArcadeCoreID(libraryRoot, mraPath string) (string, error) {
	if game := builtinArcade(mraPath); game != nil {
		return mraCoreID(decodeMRA(game.mra))
	}
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	decoder, err := openMRA(root, mraPath)
	if err != nil {
		return "", err
	}
	return mraCoreID(decoder)
}

func mraCoreID(decoder *xml.Decoder) (string, error) {
	inside := false
	for {
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			return "", errors.New("the MRA names no core (rbf)")
		}
		if err != nil {
			return "", fmt.Errorf("read MRA: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			inside = strings.EqualFold(t.Name.Local, "rbf")
		case xml.EndElement:
			inside = false
		case xml.CharData:
			if !inside {
				continue
			}
			name := strings.ToLower(strings.TrimSpace(string(t)))
			if !arcadeCoreName.MatchString(name) {
				return "", fmt.Errorf("the MRA names an invalid core %q", name)
			}
			return "mister." + name, nil
		}
	}
}

var (
	mraComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	mraZIPs    = regexp.MustCompile(`(?i)\szip\s*=\s*"([^"]+)"`)
)

// openMRA reads an MRA as leniently as Main_MiSTer's parser: comments may
// hold "--", and a stray Latin-1 byte does not spoil the file. For a MAME zip
// it reads the built-in MRA.
func openMRA(root *os.Root, mraPath string) (*xml.Decoder, error) {
	if game := builtinArcade(mraPath); game != nil {
		return decodeMRA(game.mra), nil
	}
	file, err := root.Open(mraPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxMRABytes {
		return nil, fmt.Errorf("the MRA is not a regular file of at most %d MiB", maxMRABytes>>20)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMRABytes))
	if err != nil {
		return nil, err
	}
	return decodeMRA(data), nil
}

func decodeMRA(data []byte) *xml.Decoder {
	data = mraComment.ReplaceAll(bytes.ToValidUTF8(data, []byte("?")), nil)
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	return decoder
}

// OpenArcade assembles an MRA's downloads into one FESMRA1 stream for the
// MiSTer shell runtime (libmister-runtime mister_arcade.hpp). The header is
// the 8-byte magic, then little-endian u32s: the download count, the sizes of
// the button names and defaults, the NVRAM index and size, and the picture's
// turn (arcadeTurns), zero for none given. After it come {u32 index, u32 size}
// per download, the names, the defaults, and the downloads in the order
// Main_MiSTer sends them, the DIP switches last.
//
// coreID is the installed port selected by ArcadeCoreID. The turn is the
// MRA's rotation tag, which Main_MiSTer ignores. It is sent
// only when turn is set, for a core that declares fes.arcade.rotation.
//
// The MAME zips are looked up as MiSTer lays them out: in a mame folder (or
// hbmame, for a zip named with that path) beside the MRA or in any folder
// above it up to the library root. A zip beside the MRA serves too. For a
// built-in game, a ROM that those zips lack is taken from any zip of the same
// name in the library, as a folder can hold sets of several MAME versions. The
// zip of a chip many boards share (arcadeDeviceZips) may also be anywhere in the
// library, or in one of the folders biosFolders names; that is nil or called at
// most once.
func OpenArcade(ctx context.Context, libraryRoot, mraPath, coreID string, turn bool, biosFolders func() []string) (*PceCDImage, error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	decoder, err := openMRA(root, mraPath)
	if err != nil {
		return nil, err
	}
	zips := newArcadeZips(root, path.Dir(mraPath))
	defer zips.Close()
	if biosFolders != nil {
		zips.biosFolders = sync.OnceValue(biosFolders)
	}
	if builtinArcade(mraPath) != nil {
		zips.selected, zips.exactCRC = mraPath, true
	}
	build := arcadeBuild{ctx: ctx, zips: zips, maxBytes: int(protocol.MaxMediaStreamBytes)}
	switch coreID {
	case "mister.jtcps2":
		build.maxBytes = maxCPS2StreamBytes
		fallthrough
	case "mister.jtcps1", "mister.jtcps15", "mister.jts16", "mister.jts16b", "mister.jts18", "mister.jtoutrun", "mister.jtharier", "mister.jtshanon":
		build.jtCore = coreID
		zips.preferCRC = true
	}
	if err := build.run(decoder); err != nil {
		return nil, err
	}
	if !turn {
		build.turn = 0
	}
	if build.jtCore != "" {
		build.buttonDefaults = jtPadDefaults(build.buttonNames, build.buttonDefaults)
	}
	stream, err := build.stream()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stream)
	return &PceCDImage{Reader: bytes.NewReader(stream), Size: int64(len(stream)), Digest: hex.EncodeToString(sum[:])}, nil
}

// arcadeTurns maps an MRA's rotation tag to the stream's word: one more than
// the rotation fes.mister-shell reports for a picture turned that way. Any
// other text leaves the turn to the core.
var arcadeTurns = map[string]uint32{
	"horizontal":       1,
	"vertical (cw)":    2,
	"vertical (ccw)":   3,
	"horizontal (180)": 4,
}

type arcadeDownload struct {
	index uint8
	data  []byte
}

// arcadeBuild is the state Main_MiSTer keeps over an MRA's elements.
type arcadeBuild struct {
	ctx            context.Context
	zips           *arcadeZips
	downloads      []arcadeDownload
	size, maxBytes int
	jtCore, rbf    string

	buttonNames, buttonDefaults string
	nvramIndex, nvramSize       uint32
	turn                        uint32

	// rom0Problem is the last thing that kept an index 0 ROM from being
	// whole. A valid index 0 ROM, or another index 0 element, clears it.
	// Main_MiSTer drops the other ROMs' problems with it and starts the core
	// without them; problem keeps the first of those.
	rom0Problem, problem error
	validROM0            bool

	insideROM, insideInterleave, insideSwitches bool
	rom                                         arcadeROM
	romIndex                                    int
	romZIP, romMD5, asmMD5                      string
	hash                                        hash.Hash // parts in order, before interleaving
	partBytes                                   int

	part    arcadePart
	patch   arcadePatch
	patches []arcadePatch
	text    strings.Builder

	dips       int
	dipDefault uint64
}

type arcadePatch struct {
	offset int
	xor    bool
	data   []byte
}

type arcadePart struct {
	name, zip              string
	crc                    uint32
	offset, length, repeat int
	laneMap                uint32
}

func (b *arcadeBuild) run(decoder *xml.Decoder) error {
	for {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read MRA: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			err = b.start(strings.ToLower(t.Name.Local), t.Attr)
		case xml.CharData:
			b.text.Write(t)
		case xml.EndElement:
			err = b.end(strings.ToLower(t.Name.Local))
		}
		if err != nil {
			return err
		}
	}
	if b.jtCore != "" && b.rbf != b.jtCore {
		return fmt.Errorf("the MRA does not name the selected %s core", b.jtCore)
	}
	if b.rom0Problem != nil && !b.validROM0 {
		return b.rom0Problem
	}
	if b.problem != nil {
		return b.problem
	}
	if b.jtCore != "" && !slices.ContainsFunc(b.downloads, func(d arcadeDownload) bool {
		return d.index == 0 && len(d.data) > 0
	}) {
		return errors.New("the MRA is missing a nonempty index 0 ROM")
	}
	if b.dips > 0 {
		return b.add(arcadeDIPIndex, binary.LittleEndian.AppendUint64(nil, b.dipDefault))
	}
	return nil
}

func (b *arcadeBuild) add(index uint8, data []byte) error {
	b.size += len(data)
	if b.size > b.maxBytes {
		return arcadeTooLarge(b.maxBytes)
	}
	b.downloads = append(b.downloads, arcadeDownload{index, data})
	return nil
}

func arcadeTooLarge(limit int) error {
	return fmt.Errorf("the game's ROMs exceed the %d MiB media stream", limit>>20)
}

func (b *arcadeBuild) start(tag string, attributes []xml.Attr) error {
	b.text.Reset()
	attribute := func(name string) string {
		for _, a := range attributes {
			if strings.EqualFold(a.Name.Local, name) {
				return a.Value
			}
		}
		return ""
	}
	b.part = arcadePart{repeat: 1}
	switch tag {
	case "rom":
		b.insideROM, b.insideInterleave = true, false
		b.rom = arcadeROM{unit: 1}
		b.romIndex = int(cNumber(attribute("index"), 10))
		if b.jtCore != "" {
			index, err := strconv.ParseUint(strings.TrimSpace(attribute("index")), 10, 8)
			if err != nil {
				return errors.New("the MRA has an invalid ROM index")
			}
			b.romIndex = int(index)
		}
		b.romZIP, b.romMD5 = attribute("zip"), attribute("md5")
		b.hash, b.partBytes, b.patches = nil, 0, nil
		if b.romMD5 != "" && !strings.EqualFold(b.romMD5, "none") {
			b.hash = md5.New()
		}
		if b.jtCore != "" {
			b.asmMD5 = attribute("asm_md5")
			if strings.EqualFold(b.asmMD5, "none") {
				b.asmMD5 = ""
			}
		}
		if b.romIndex < 0 || b.romIndex > 255 {
			return fmt.Errorf("the MRA has a ROM with invalid index %d", b.romIndex)
		}
		// JTFRAME's MiSTer loader also accepts index 0 as ordinary ioctl
		// writes. Use that path for the standard DDR staging hint. No
		// address from the MRA ever goes to the hardware.
		if address := attribute("address"); b.jtCore != "" && address != "" {
			value, err := strconv.ParseUint(strings.TrimSpace(address), 0, 32)
			if err != nil || value != 0 && (value != 0x30000000 || b.romIndex != 0) {
				return errors.New("unsupported DDR3 address for this MRA download")
			}
		} else if cNumber(address, 0) != 0 {
			return errors.New("this core takes its ROMs straight into DDR3, which FES does not support yet")
		}
		if b.romIndex == 0 && b.romZIP != "" {
			b.rom0Problem = nil
		}
	case "interleave":
		if !b.insideROM {
			break
		}
		b.insideInterleave = true
		input, output := int64(8), cNumber(attribute("output"), 0)
		if value := attribute("input"); value != "" {
			input = cNumber(value, 0)
		}
		b.rom.unit = 1
		if input == 8 && output >= 8 && output <= 64 && output%8 == 0 {
			b.rom.unit = int(output / 8)
		}
		b.rom.alignLanes()
	case "part":
		b.part.name, b.part.zip = attribute("name"), attribute("zip")
		b.part.crc = uint32(cNumber(attribute("crc"), 16))
		b.part.offset = int(uint32(cNumber(attribute("offset"), 0)))
		b.part.length = int(int32(cNumber(attribute("length"), 0)))
		if value := attribute("repeat"); value != "" {
			b.part.repeat = int(int32(cNumber(value, 0)))
		}
		if !b.insideROM {
			break
		}
		value := attribute("map")
		b.part.laneMap = uint32(cNumber(value, 16))
		if !b.insideInterleave && b.part.laneMap != 0 {
			b.rom.unit = min(len(value), 8)
			b.rom.alignLanes()
		}
	case "patch":
		if b.jtCore != "" {
			offset, err := strconv.ParseInt(strings.TrimSpace(attribute("offset")), 0, 32)
			if err != nil || offset < 0 {
				return errors.New("the MRA has an invalid ROM patch offset")
			}
			b.patch.offset = int(offset)
		} else {
			b.patch.offset = int(uint32(cNumber(attribute("offset"), 0)))
		}
		b.patch.xor = strings.EqualFold(attribute("operation"), "xor")
	case "switches":
		b.insideSwitches = true
		b.dips, b.dipDefault = 0, 0
		for i, value := range mraHex(attribute("default")) {
			if i < 8 {
				b.dipDefault |= uint64(value) << (8 * i)
			}
		}
	case "buttons":
		if value := attribute("names"); value != "" {
			b.buttonNames = value
		}
		if value := attribute("default"); value != "" {
			b.buttonDefaults = value
		}
	case "nvram":
		b.nvramIndex = uint32(cNumber(attribute("index"), 0))
		b.nvramSize = uint32(cNumber(attribute("size"), 0))
	}
	return nil
}

func (b *arcadeBuild) end(tag string) error {
	switch tag {
	case "rbf":
		b.rbf = "mister." + strings.ToLower(strings.TrimSpace(b.text.String()))
	case "rom":
		if !b.insideROM {
			break
		}
		b.insideROM = false
		return b.finishROM()
	case "interleave":
		b.insideInterleave = false
		b.rom.unit = 1
	case "part":
		// Once an index 0 ROM matched its md5, later ones (the same ROM from
		// another set layout) are not read.
		if !b.insideROM || (b.romIndex == 0 && b.validROM0) {
			break
		}
		if err := b.appendPart(); err != nil {
			return err
		}
		if !b.insideInterleave {
			b.rom.unit = 1
		}
	case "patch":
		if b.insideROM {
			b.patch.data = mraHex(b.text.String())
			if b.jtCore != "" {
				// JTFRAME computes asm_md5 after interleaving, before patches.
				b.patches = append(b.patches, b.patch)
			} else {
				b.rom.patch(b.patch.offset, b.patch.data, b.patch.xor)
			}
		}
	case "rotation":
		b.turn = arcadeTurns[strings.ToLower(strings.TrimSpace(b.text.String()))]
	case "switches":
		b.insideSwitches = false
	case "dip":
		if b.insideSwitches {
			b.dips++
		}
	}
	return nil
}

func (b *arcadeBuild) appendPart() error {
	part := b.part
	data := []byte(nil)
	if part.name == "" {
		data = mraHex(b.text.String())
	} else {
		list := part.zip
		if list == "" {
			list = b.romZIP
		}
		var err error
		if data, err = b.zips.read(b.ctx, strings.Split(list, "|"), part, b.maxBytes); err != nil {
			if b.ctx.Err() != nil {
				return b.ctx.Err()
			}
			b.fail(err)
			return nil
		}
	}
	if len(data) == 0 {
		return nil
	}
	if part.repeat > (b.maxBytes-b.partBytes)/len(data) {
		return arcadeTooLarge(b.maxBytes)
	}
	for range part.repeat {
		if !b.rom.append(data, part.laneMap, b.maxBytes) {
			return arcadeTooLarge(b.maxBytes)
		}
		b.partBytes += len(data)
		if b.hash != nil {
			b.hash.Write(data)
		}
	}
	return nil
}

func (b *arcadeBuild) fail(err error) {
	if b.romIndex == 0 {
		b.rom0Problem = err
	} else if b.problem == nil {
		b.problem = err
	}
}

func (b *arcadeBuild) finishROM() error {
	// The md5 of a ROM with no zip of its own is not enforced.
	matches := b.hash == nil || b.romZIP == "" || strings.EqualFold(b.romMD5, hex.EncodeToString(b.hash.Sum(nil)))
	if b.asmMD5 != "" {
		sum := md5.Sum(b.rom.bytes())
		matches = matches && strings.EqualFold(b.asmMD5, hex.EncodeToString(sum[:]))
	}
	if b.hash != nil || b.asmMD5 != "" {
		if !matches {
			if b.romIndex != 0 || b.rom0Problem == nil {
				b.fail(fmt.Errorf("ROM %d from %s does not match the MRA's md5: the set is a different MAME version",
					b.romIndex, strings.ReplaceAll(b.romZIP, "|", " or ")))
			}
		} else if b.romIndex == 0 {
			b.validROM0, b.rom0Problem = true, nil
		}
	}
	if data := b.rom.bytes(); len(data) > 0 && matches {
		for _, patch := range b.patches {
			if patch.offset > len(data)-len(patch.data) {
				return errors.New("the MRA patch falls outside its ROM")
			}
			b.rom.patch(patch.offset, patch.data, patch.xor)
		}
		return b.add(uint8(b.romIndex), data)
	}
	return nil
}

func (b *arcadeBuild) stream() ([]byte, error) {
	size := arcadeHeaderBytes + 8*len(b.downloads) + len(b.buttonNames) + len(b.buttonDefaults) + b.size
	if size > b.maxBytes {
		return nil, arcadeTooLarge(b.maxBytes)
	}
	stream := append(make([]byte, 0, size), arcadeMagic...)
	for _, word := range []uint32{uint32(len(b.downloads)), uint32(len(b.buttonNames)), uint32(len(b.buttonDefaults)),
		b.nvramIndex, b.nvramSize, b.turn} {
		stream = binary.LittleEndian.AppendUint32(stream, word)
	}
	for _, download := range b.downloads {
		stream = binary.LittleEndian.AppendUint32(stream, uint32(download.index))
		stream = binary.LittleEndian.AppendUint32(stream, uint32(len(download.data)))
	}
	stream = append(append(stream, b.buttonNames...), b.buttonDefaults...)
	for _, download := range b.downloads {
		stream = append(stream, download.data...)
	}
	return stream, nil
}

// arcadeROM is one download as its parts fill it. Interleaved parts each
// write some bytes of every unit, and each byte lane of the unit has its own
// fill position; the first lane's is the ROM's length.
type arcadeROM struct {
	data  []byte
	unit  int
	lanes [8]int
}

func (r *arcadeROM) alignLanes() {
	for i := range r.lanes {
		r.lanes[i] = r.lanes[0]
	}
}

func (r *arcadeROM) bytes() []byte { return r.data[:min(r.lanes[0], len(r.data))] }

// append writes a part through its map: hex digit n of the map, from the
// right, says which of the part's bytes (1 is the first) goes to byte n of
// each unit. It reports whether the ROM still fits the stream.
func (r *arcadeROM) append(data []byte, laneMap uint32, limit int) bool {
	if laneMap == 0 {
		laneMap = 1
	}
	if r.unit == 1 && laneMap == 1 && r.lanes[0] == len(r.data) {
		if len(data) > limit-len(r.data) {
			return false
		}
		r.data = append(r.data, data...)
		r.lanes[0] = len(r.data)
		return true
	}
	lane := 0
	for lane < r.unit && laneMap>>(4*lane)&0xf == 0 {
		lane++
	}
	if lane >= r.unit {
		return true // Main_MiSTer drops a part whose map is outside the unit.
	}
	var offsets []int
	gaps := 0
	for i := 0; i < r.unit; i++ {
		if digit := int(laneMap >> (4 * i) & 0xf); digit != 0 {
			offsets = append(offsets, lane+digit-1+gaps)
		} else if len(offsets) > 0 {
			gaps++
		}
	}
	units := (len(data) + len(offsets) - 1) / len(offsets)
	if units == 0 {
		return true
	}
	end := r.lanes[lane] + (units-1)*r.unit + max(r.unit, slices.Max(offsets)+1)
	if end > limit {
		return false
	}
	if end > len(r.data) {
		r.data = append(r.data, make([]byte, end-len(r.data))...)
	}
	for at := r.lanes[lane]; len(data) > 0; at += r.unit {
		for _, offset := range offsets {
			if len(data) == 0 {
				break
			}
			r.data[at+offset] = data[0]
			data = data[1:]
		}
	}
	r.lanes[lane] += units * r.unit
	return true
}

// patch overwrites or XORs assembled bytes. Main_MiSTer ignores a patch that
// runs past the ROM.
func (r *arcadeROM) patch(offset int, data []byte, xor bool) {
	rom := r.bytes()
	if offset+len(data) > len(rom) {
		return
	}
	for i, value := range data {
		if xor {
			value ^= rom[offset+i]
		}
		rom[offset+i] = value
	}
}

// mraHex reads the hex pairs of a part, patch or switch default, separated by
// any white space or commas. A last single digit is a byte of its own.
func mraHex(text string) []byte {
	digits := func(c byte) byte { return (c%32 + 9) % 25 }
	separator := func(c byte) bool { return c == '\n' || c == '\r' || c == ' ' || c == ',' || c == '\t' }
	var data []byte
	for i := 0; i < len(text); {
		if separator(text[i]) {
			i++
			continue
		}
		if i+1 == len(text) {
			return append(data, digits(text[i]))
		}
		data = append(data, digits(text[i])<<4+digits(text[i+1]))
		i += 2
	}
	return data
}

// cNumber is C's strtoul: the number a string starts with, or 0. Base 0
// takes the 0x and 0 prefixes.
func cNumber(text string, base int) int64 {
	text = strings.TrimSpace(text)
	negative := strings.HasPrefix(text, "-")
	text = strings.TrimLeft(text, "+-")
	hexadecimal := len(text) > 2 && text[0] == '0' && (text[1] == 'x' || text[1] == 'X')
	switch {
	case hexadecimal && (base == 0 || base == 16):
		text, base = text[2:], 16
	case base == 0 && strings.HasPrefix(text, "0"):
		base = 8
	case base == 0:
		base = 10
	}
	end := 0
	for end < len(text) {
		if _, err := strconv.ParseUint(text[end:end+1], base, 64); err != nil {
			break
		}
		end++
	}
	value, _ := strconv.ParseInt(text[:end], base, 64)
	if negative {
		return -value
	}
	return value
}

// arcadeZips opens each set zip an MRA names once.
type arcadeZips struct {
	root      *os.Root
	folders   []string
	opened    map[string]*arcadeZip // by an MRA's name for it
	files     map[string]*arcadeZip // by its path in the library
	elsewhere map[string]*arcadeZipSearch
	preferCRC bool
	// exactCRC refuses a ROM that only matches by name. Built-in MRAs use it:
	// the person gave a zip alone, so a wrong MAME version must be named
	// instead of starting a broken game.
	exactCRC bool
	// selected is the zip the person launched, read from its own path.
	selected string
	// biosFolders are folders, by full path, that can hold a device's zip.
	biosFolders func() []string
}

// arcadeZipSearch is how far the library was searched for a zip's name.
type arcadeZipSearch struct {
	found []string
	done  bool
}

type arcadeZip struct {
	file   *os.File
	reader *zip.Reader
	err    error
}

func newArcadeZips(root *os.Root, mraFolder string) *arcadeZips {
	zips := &arcadeZips{root: root, opened: map[string]*arcadeZip{}, files: map[string]*arcadeZip{}, elsewhere: map[string]*arcadeZipSearch{}}
	for folder := mraFolder; ; folder = path.Dir(folder) {
		zips.folders = append(zips.folders, folder)
		if folder == "." || folder == "/" {
			return zips
		}
	}
}

func (z *arcadeZips) Close() {
	for _, opened := range z.files {
		if opened.file != nil {
			_ = opened.file.Close()
		}
	}
}

func (z *arcadeZips) open(name string) (*zip.Reader, error) {
	if opened, ok := z.opened[name]; ok {
		return opened.reader, opened.err
	}
	opened := &arcadeZip{}
	z.opened[name] = opened
	found, info := z.locate(name)
	if info == nil {
		opened.err = fmt.Errorf("%s: %w", strings.TrimPrefix(name, "/"), os.ErrNotExist)
		return nil, opened.err
	}
	opened.reader, opened.err = z.openFile(found)
	return opened.reader, opened.err
}

// openFile opens the zip at a path in the library, once.
func (z *arcadeZips) openFile(name string) (*zip.Reader, error) {
	if opened, ok := z.files[name]; ok {
		return opened.reader, opened.err
	}
	opened := &arcadeZip{}
	z.files[name] = opened
	if opened.file, opened.err = z.root.Open(name); opened.err != nil {
		return nil, opened.err
	}
	info, err := opened.file.Stat()
	if err != nil {
		opened.err = err
		return nil, err
	}
	if opened.reader, opened.err = zip.NewReader(opened.file, info.Size()); opened.err != nil {
		opened.err = fmt.Errorf("%s: %w", name, opened.err)
	}
	return opened.reader, opened.err
}

// locate is the file an MRA's zip name stands for, or a nil info.
func (z *arcadeZips) locate(name string) (string, os.FileInfo) {
	candidates := make([]string, 0, 1+2*len(z.folders))
	if z.selected != "" && strings.EqualFold(path.Base(name), path.Base(z.selected)) {
		candidates = append(candidates, z.selected)
	}
	for _, folder := range z.folders {
		if !strings.HasPrefix(name, "/") {
			candidates = append(candidates, path.Join(folder, "mame", name))
		}
		candidates = append(candidates, path.Join(folder, name))
	}
	for _, candidate := range candidates {
		if found, info := z.find(candidate); info != nil {
			return found, info
		}
	}
	return "", nil
}

// readDevice reads a part of an arcadeDeviceZips zip from the BIOS folders.
// MAME changed what some of these zips hold, so one without the part is
// passed over.
func (z *arcadeZips) readDevice(ctx context.Context, name string, part arcadePart, limit int) ([]byte, bool) {
	if z.biosFolders == nil {
		return nil, false
	}
	read := func(folder string) ([]byte, bool) {
		root, err := os.OpenRoot(folder)
		if err != nil {
			return nil, false
		}
		defer root.Close()
		found, info := findArcadeZIP(root, name)
		if info == nil {
			return nil, false
		}
		file, err := root.Open(found)
		if err != nil {
			return nil, false
		}
		defer file.Close()
		reader, err := zip.NewReader(file, info.Size())
		if err != nil {
			return nil, false
		}
		member := arcadeMember(reader, part)
		if member == nil || part.crc != 0 && member.CRC32 != part.crc {
			return nil, false
		}
		data, err := readArcadeMember(ctx, member, part, limit)
		return data, err == nil
	}
	for _, folder := range z.biosFolders() {
		if data, ok := read(folder); ok {
			return data, true
		}
	}
	return nil, false
}

// searchLibrary finds a part in any zip called name in the library, whose
// folders can hold sets of several MAME versions.
func (z *arcadeZips) searchLibrary(ctx context.Context, name string, part arcadePart) (string, *zip.File) {
	holds := func(file string) *zip.File {
		reader, err := z.openFile(file)
		if err != nil {
			return nil
		}
		member := arcadeMember(reader, part)
		if member == nil || part.crc != 0 && member.CRC32 != part.crc {
			return nil
		}
		return member
	}
	search := z.elsewhere[strings.ToLower(name)]
	if search == nil {
		search = &arcadeZipSearch{}
		z.elsewhere[strings.ToLower(name)] = search
	}
	for _, file := range search.found {
		if member := holds(file); member != nil {
			return file, member
		}
	}
	if search.done {
		return "", nil
	}
	for file := range z.inLibrary(ctx, name) {
		if slices.Contains(search.found, file) {
			continue
		}
		search.found = append(search.found, file)
		if member := holds(file); member != nil {
			return file, member
		}
	}
	search.done = ctx.Err() == nil
	return "", nil
}

// inLibrary yields every file called name in the library, those in the fewest
// folders first. It asks each folder for the name and lists one only to go
// deeper, since a MAME folder on a network share can hold 14,000 files.
func (z *arcadeZips) inLibrary(ctx context.Context, name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		listing := newScannerTraversalFS(ctx, z.root)
		for folders := []string{"."}; len(folders) > 0; folders = folders[1:] {
			if ctx.Err() != nil {
				return
			}
			exact := path.Join(folders[0], name)
			info, err := z.root.Stat(exact)
			found := err == nil && info.Mode().IsRegular()
			if found && !yield(exact) {
				return
			}
			entries, _, err := listing.list(folders[0])
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if file := path.Join(folders[0], entry.Name()); !found && entry.Type().IsRegular() &&
					strings.EqualFold(entry.Name(), name) && !yield(file) {
					return
				}
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
					folders = append(folders, path.Join(folders[0], entry.Name()))
				}
			}
		}
	}
}

// eachFile names the zips in the library that an MRA's parts are read from, as
// read finds them: those beside the game, and any other that holds a ROM which
// the zips named for it lack. It reads no ROM.
func (z *arcadeZips) eachFile(decoder *xml.Decoder, add func(string)) error {
	var romZIP string
	for {
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read MRA: %w", err)
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		var zipList string
		var part arcadePart
		for _, a := range element.Attr {
			switch strings.ToLower(a.Name.Local) {
			case "zip":
				zipList = a.Value
			case "name":
				part.name = a.Value
			case "crc":
				part.crc = uint32(cNumber(a.Value, 16))
			}
		}
		switch strings.ToLower(element.Name.Local) {
		case "rom":
			romZIP = zipList
		case "part":
			if zipList == "" {
				zipList = romZIP
			}
		default:
			continue
		}
		names := strings.Split(zipList, "|")
		found := part.crc == 0
		for _, name := range names {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			file, info := z.locate(name)
			if info == nil {
				continue
			}
			add(file)
			if reader, err := z.open(name); err == nil && !found {
				member := arcadeMember(reader, part)
				found = member != nil && member.CRC32 == part.crc
			}
		}
		for _, name := range names {
			if name = path.Base(strings.TrimSpace(name)); !found && z.elsewhereToo(name) {
				if file, member := z.searchLibrary(context.Background(), name, part); member != nil {
					add(file)
					found = true
				}
			}
		}
	}
}

// find is the regular file at name, whose own name may differ in letter case:
// MiSTer's exFAT card ignores case, a library's filesystem may not.
func (z *arcadeZips) find(name string) (string, os.FileInfo) { return findArcadeZIP(z.root, name) }

func findArcadeZIP(root *os.Root, name string) (string, os.FileInfo) {
	if info, err := root.Stat(name); err == nil && info.Mode().IsRegular() {
		return name, info
	}
	folder, err := root.Open(path.Dir(name))
	if err != nil {
		return "", nil
	}
	defer folder.Close()
	files, _ := folder.Readdirnames(-1)
	slices.Sort(files)
	for _, file := range files {
		if !strings.EqualFold(file, path.Base(name)) {
			continue
		}
		file = path.Join(path.Dir(name), file)
		if info, err := root.Stat(file); err == nil && info.Mode().IsRegular() {
			return file, info
		}
	}
	return "", nil
}

// elsewhereToo reports whether the zip called name may be anywhere in the
// library: a shared chip's, or any zip of a built-in game, whose every ROM is
// known by its CRC.
func (z *arcadeZips) elsewhereToo(name string) bool {
	return name != "." && (z.exactCRC || IsArcadeDeviceZIP(name))
}

// read finds a part by CRC and then by name. JTFRAME searches the entire
// zip chain for the CRC before falling back to the first matching name.
func (z *arcadeZips) read(ctx context.Context, names []string, part arcadePart, limit int) ([]byte, error) {
	var missing, present []string
	var fallback *zip.File
	for _, name := range names {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		reader, err := z.open(name)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, path.Base(name))
			continue
		}
		if err != nil {
			return nil, err
		}
		present = append(present, path.Base(name))
		if member := arcadeMember(reader, part); member != nil {
			if !z.preferCRC && !z.exactCRC || part.crc == 0 || member.CRC32 == part.crc {
				return readArcadeMember(ctx, member, part, limit)
			}
			if fallback == nil {
				fallback = member
			}
		}
	}
	for _, name := range names {
		name = path.Base(strings.TrimSpace(name))
		if IsArcadeDeviceZIP(name) {
			if data, ok := z.readDevice(ctx, name, part, limit); ok {
				return data, nil
			}
		}
		if z.elsewhereToo(name) {
			if _, member := z.searchLibrary(ctx, name, part); member != nil {
				return readArcadeMember(ctx, member, part, limit)
			}
		}
	}
	if z.exactCRC && len(present) > 0 && (fallback != nil || len(missing) == 0) {
		return nil, &ArcadeZipVersionError{Zips: present, Part: part.name}
	}
	if fallback != nil {
		return readArcadeMember(ctx, fallback, part, limit)
	}
	// A zip that is not there may hold it: a clone's parent, or a sound chip.
	switch {
	case len(missing) > 0:
		return nil, &ArcadeZipsMissingError{Zips: missing}
	case len(present) > 0:
		return nil, fmt.Errorf("%s is not in %s", part.name, strings.Join(present, " or "))
	}
	return nil, fmt.Errorf("the MRA names no zip for %s", part.name)
}

// ArcadeZipsMissingError is an MRA with a ROM in none of the zips that are
// there. Zips are those it names for that ROM that are in none of the folders
// an arcade game reads them from.
type ArcadeZipsMissingError struct{ Zips []string }

func (e *ArcadeZipsMissingError) Error() string {
	return strings.Join(e.Zips, " or ") + " is not in the library's mame folder"
}

// ArcadeZipVersionError is a built-in game with a ROM that none of its zips in
// the library hold: they are from another MAME version.
type ArcadeZipVersionError struct {
	Zips []string
	Part string
}

func (e *ArcadeZipVersionError) Error() string {
	return e.Part + " is not in " + strings.Join(e.Zips, " or ") + ", which is from a different MAME version"
}

func arcadeMember(reader *zip.Reader, part arcadePart) *zip.File {
	if part.crc != 0 {
		for _, member := range reader.File {
			if member.CRC32 == part.crc && !member.FileInfo().IsDir() {
				return member
			}
		}
	}
	for _, member := range reader.File {
		if strings.EqualFold(member.Name, part.name) && !member.FileInfo().IsDir() {
			return member
		}
	}
	return nil
}

func readArcadeMember(ctx context.Context, member *zip.File, part arcadePart, limit int) ([]byte, error) {
	if member.UncompressedSize64 > uint64(protocol.PceCDMaxBytes) || uint64(part.offset) > member.UncompressedSize64 {
		return nil, fmt.Errorf("%s is shorter than the MRA expects", member.Name)
	}
	size := int64(member.UncompressedSize64) - int64(part.offset)
	if part.length > 0 {
		size = min(size, int64(part.length))
	}
	if size > int64(limit) {
		return nil, arcadeTooLarge(limit)
	}
	file, err := member.Open()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", member.Name, err)
	}
	defer file.Close()
	source := contextReader{ctx, file}
	if _, err := io.CopyN(io.Discard, source, int64(part.offset)); err != nil {
		return nil, fmt.Errorf("%s: %w", member.Name, err)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(source, data); err != nil {
		return nil, fmt.Errorf("%s: %w", member.Name, err)
	}
	return data, nil
}
