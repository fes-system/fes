// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

const (
	fdtMagic     = 0xd00dfeed
	fdtBeginNode = 1
	fdtEndNode   = 2
	fdtProp      = 3
	fdtNop       = 4
	fdtEnd       = 9
	maxFITBytes  = 64 << 20
)

type TamagoFITInfo struct {
	ColdChain     [32]byte
	ATFSHA256     [32]byte
	ATFSize       uint32
	EntrySHA256   [32]byte
	EntrySize     uint32
	FirmwareOCRAM uint32
}

type parsedFDT struct {
	nodes map[string]map[string][]byte
}

func align4(v int) (int, bool) {
	if v < 0 || v > maxFITBytes {
		return 0, false
	}
	aligned := (v + 3) &^ 3
	if aligned < v {
		return 0, false
	}
	return aligned, true
}

func readCString(buf []byte, off int) (string, int, bool) {
	if off < 0 || off >= len(buf) {
		return "", 0, false
	}
	idx := bytes.IndexByte(buf[off:], 0)
	if idx < 0 {
		return "", 0, false
	}
	return string(buf[off : off+idx]), off + idx + 1, true
}

func parseFDT(raw []byte) (parsedFDT, error) {
	if len(raw) < 40 {
		return parsedFDT{}, fmt.Errorf("%w: FDT truncated (%d bytes)", ErrPayloadUnavailable, len(raw))
	}
	if len(raw) > maxFITBytes {
		return parsedFDT{}, fmt.Errorf("%w: FDT exceeds %d bytes", ErrPayloadUnavailable, maxFITBytes)
	}
	magic := binary.BigEndian.Uint32(raw[0:4])
	if magic != fdtMagic {
		return parsedFDT{}, fmt.Errorf("%w: invalid FDT magic %#x", ErrPayloadUnavailable, magic)
	}
	totalSize := binary.BigEndian.Uint32(raw[4:8])
	offStruct := binary.BigEndian.Uint32(raw[8:12])
	offStrings := binary.BigEndian.Uint32(raw[12:16])
	version := binary.BigEndian.Uint32(raw[20:24])
	lastComp := binary.BigEndian.Uint32(raw[24:28])
	sizeStrings := binary.BigEndian.Uint32(raw[32:36])
	sizeStruct := binary.BigEndian.Uint32(raw[36:40])

	if totalSize < 40 || int(totalSize) > len(raw) {
		return parsedFDT{}, fmt.Errorf("%w: invalid FDT totalsize %d (have %d)", ErrPayloadUnavailable, totalSize, len(raw))
	}
	if version < 16 || lastComp > version {
		return parsedFDT{}, fmt.Errorf("%w: unsupported FDT version %d/%d", ErrPayloadUnavailable, version, lastComp)
	}
	if offStruct < 40 || offStruct%4 != 0 || sizeStruct == 0 || uint64(offStruct)+uint64(sizeStruct) > uint64(totalSize) {
		return parsedFDT{}, fmt.Errorf("%w: invalid FDT struct block bounds", ErrPayloadUnavailable)
	}
	if offStrings < 40 || uint64(offStrings)+uint64(sizeStrings) > uint64(totalSize) {
		return parsedFDT{}, fmt.Errorf("%w: invalid FDT strings block bounds", ErrPayloadUnavailable)
	}

	structBlk := raw[offStruct : offStruct+sizeStruct]
	stringsBlk := raw[offStrings : offStrings+sizeStrings]
	out := parsedFDT{nodes: map[string]map[string][]byte{}}
	var stack []string
	pos := 0
	sawEnd := false

	for pos+4 <= len(structBlk) {
		tok := binary.BigEndian.Uint32(structBlk[pos : pos+4])
		pos += 4
		switch tok {
		case fdtBeginNode:
			name, nextRaw, ok := readCString(structBlk, pos)
			if !ok {
				return parsedFDT{}, fmt.Errorf("%w: unterminated FDT node name", ErrPayloadUnavailable)
			}
			next, ok := align4(nextRaw)
			if !ok || next > len(structBlk) {
				return parsedFDT{}, fmt.Errorf("%w: FDT node name alignment out of bounds", ErrPayloadUnavailable)
			}
			pos = next
			var path string
			if len(stack) == 0 {
				if name != "" {
					return parsedFDT{}, fmt.Errorf("%w: root FDT node must be unnamed", ErrPayloadUnavailable)
				}
				path = "/"
			} else if stack[len(stack)-1] == "/" {
				path = "/" + name
			} else {
				path = stack[len(stack)-1] + "/" + name
			}
			stack = append(stack, path)
			if _, exists := out.nodes[path]; !exists {
				out.nodes[path] = map[string][]byte{}
			}
		case fdtEndNode:
			if len(stack) == 0 {
				return parsedFDT{}, fmt.Errorf("%w: unexpected FDT_END_NODE", ErrPayloadUnavailable)
			}
			stack = stack[:len(stack)-1]
		case fdtProp:
			if len(stack) == 0 || pos+8 > len(structBlk) {
				return parsedFDT{}, fmt.Errorf("%w: invalid FDT_PROP header", ErrPayloadUnavailable)
			}
			valLen := int(binary.BigEndian.Uint32(structBlk[pos : pos+4]))
			nameOff := int(binary.BigEndian.Uint32(structBlk[pos+4 : pos+8]))
			pos += 8
			propName, _, ok := readCString(stringsBlk, nameOff)
			if !ok || propName == "" {
				return parsedFDT{}, fmt.Errorf("%w: invalid FDT property name offset", ErrPayloadUnavailable)
			}
			if valLen < 0 || pos+valLen > len(structBlk) {
				return parsedFDT{}, fmt.Errorf("%w: FDT property %q truncated", ErrPayloadUnavailable, propName)
			}
			val := structBlk[pos : pos+valLen]
			next, ok := align4(pos + valLen)
			if !ok || next > len(structBlk) {
				return parsedFDT{}, fmt.Errorf("%w: FDT property %q alignment out of bounds", ErrPayloadUnavailable, propName)
			}
			pos = next
			out.nodes[stack[len(stack)-1]][propName] = val
		case fdtNop:
		case fdtEnd:
			if len(stack) != 0 {
				return parsedFDT{}, fmt.Errorf("%w: unclosed FDT nodes at FDT_END", ErrPayloadUnavailable)
			}
			sawEnd = true
			if !out.hasRootImages() {
				return parsedFDT{}, fmt.Errorf("%w: FIT lacks /images node", ErrPayloadUnavailable)
			}
			return out, nil
		default:
			return parsedFDT{}, fmt.Errorf("%w: unknown FDT token %#x", ErrPayloadUnavailable, tok)
		}
	}
	if !sawEnd {
		return parsedFDT{}, fmt.Errorf("%w: FDT missing FDT_END token", ErrPayloadUnavailable)
	}
	return out, nil
}

func (f parsedFDT) hasRootImages() bool {
	if _, ok := f.nodes["/images"]; ok {
		return true
	}
	for k := range f.nodes {
		if strings.HasPrefix(k, "/images/") {
			return true
		}
	}
	return false
}

// ValidateTamagoFIT checks that raw is a valid FIT FDT carrying the complete
// TamaGo cold-chain handoff metadata on /configurations/board-0.
func ValidateTamagoFIT(raw []byte) (TamagoFITInfo, error) {
	fdt, err := parseFDT(raw)
	if err != nil {
		return TamagoFITInfo{}, err
	}
	props, ok := fdt.nodes["/configurations/board-0"]
	if !ok {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing /configurations/board-0 handoff node", ErrPayloadUnavailable)
	}
	readU32 := func(key string) (uint32, bool) {
		val, present := props[key]
		if !present || len(val) != 4 {
			return 0, false
		}
		return binary.BigEndian.Uint32(val), true
	}
	chain, ok := props["fes,cold-chain"]
	if !ok || len(chain) != 32 {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,cold-chain property", ErrPayloadUnavailable)
	}
	atfSHA, ok := props["fes,atf-sha256"]
	if !ok || len(atfSHA) != 32 {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,atf-sha256 property", ErrPayloadUnavailable)
	}
	atfSize, ok := readU32("fes,atf-size")
	if !ok || atfSize == 0 {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,atf-size property", ErrPayloadUnavailable)
	}
	entrySHA, ok := props["fes,entry-sha256"]
	if !ok || len(entrySHA) != 32 {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,entry-sha256 property", ErrPayloadUnavailable)
	}
	entrySize, ok := readU32("fes,entry-size")
	if !ok || entrySize == 0 {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,entry-size property", ErrPayloadUnavailable)
	}
	ocramFlag, ok := readU32("fes,firmware-ocram")
	if !ok {
		return TamagoFITInfo{}, fmt.Errorf("%w: missing or invalid fes,firmware-ocram property", ErrPayloadUnavailable)
	}
	info := TamagoFITInfo{
		ATFSize:       atfSize,
		EntrySize:     entrySize,
		FirmwareOCRAM: ocramFlag,
	}
	copy(info.ColdChain[:], chain)
	copy(info.ATFSHA256[:], atfSHA)
	copy(info.EntrySHA256[:], entrySHA)
	return info, nil
}

// ValidateLinuxFIT verifies raw is a valid FIT FDT and not a selector FIT.
func ValidateLinuxFIT(raw []byte) error {
	fdt, err := parseFDT(raw)
	if err != nil {
		return err
	}
	if props, ok := fdt.nodes["/configurations/board-0"]; ok {
		if v, exists := props["fes,dualboot-selector"]; exists && len(v) == 4 && binary.BigEndian.Uint32(v) == 1 {
			return fmt.Errorf("%w: Linux FIT carries fes,dualboot-selector marker", ErrPayloadUnavailable)
		}
	}
	return nil
}
