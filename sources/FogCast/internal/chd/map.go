package chd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	compTypeCodec0    = 0
	compTypeCodec1    = 1
	compTypeCodec2    = 2
	compTypeCodec3    = 3
	compTypeNone      = 4
	compTypeSelf      = 5
	compTypeParent    = 6
	compTypeRLESmall  = 7
	compTypeRLELarge  = 8
	compTypeSelf0     = 9
	compTypeSelf1     = 10
	compTypeParentS   = 11
	compTypeParent0   = 12
	compTypeParent1   = 13
	rawMapEntryBytes  = 12
)

type mapEntry struct {
	compType uint8
	compLen  uint32
	offset   uint64
	crc16    uint16
}

func parseUncompressedMap(r io.ReaderAt, mapOffset uint64, fileSize int64, totalHunks int, hunkBytes uint32) ([]mapEntry, error) {
	mapSize := int64(totalHunks) * 4
	if mapOffset > uint64(fileSize) || mapSize > fileSize-int64(mapOffset) {
		return nil, errors.New("chd: truncated uncompressed map")
	}
	raw := make([]byte, mapSize)
	if _, err := r.ReadAt(raw, int64(mapOffset)); err != nil {
		return nil, fmt.Errorf("chd: read uncompressed map: %w", err)
	}
	entries := make([]mapEntry, totalHunks)
	for i := range totalHunks {
		block := binary.BigEndian.Uint32(raw[i*4 : i*4+4])
		if block == 0 {
			entries[i] = mapEntry{compType: compTypeNone, offset: 0}
			continue
		}
		off := uint64(block) * uint64(hunkBytes)
		if off+uint64(hunkBytes) > uint64(fileSize) {
			return nil, fmt.Errorf("chd: hunk %d extends past end of file", i)
		}
		entries[i] = mapEntry{
			compType: compTypeNone,
			compLen:  hunkBytes,
			offset:   off,
		}
	}
	return entries, nil
}

func parseCompressedMap(r io.ReaderAt, mapOffset uint64, fileSize int64, totalHunks int, hunkBytes uint32) ([]mapEntry, error) {
	var hdr [16]byte
	if mapOffset > uint64(fileSize) || int64(len(hdr)) > fileSize-int64(mapOffset) {
		return nil, errors.New("chd: truncated compressed map header")
	}
	if _, err := r.ReadAt(hdr[:], int64(mapOffset)); err != nil {
		return nil, fmt.Errorf("chd: read compressed map header: %w", err)
	}
	mapBytes := uint64(binary.BigEndian.Uint32(hdr[0:4]))
	firstOffs := uint64(hdr[4])<<40 | uint64(hdr[5])<<32 | uint64(hdr[6])<<24 |
		uint64(hdr[7])<<16 | uint64(hdr[8])<<8 | uint64(hdr[9])
	wantCRC := binary.BigEndian.Uint16(hdr[10:12])
	lenBits := int(hdr[12])
	hunkBits := int(hdr[13])
	parentUnitBits := int(hdr[14])

	if lenBits > 24 || hunkBits > 48 || parentUnitBits > 48 {
		return nil, errors.New("chd: invalid compressed map bit widths")
	}
	if mapOffset+16 > uint64(fileSize) || mapBytes > uint64(fileSize)-(mapOffset+16) {
		return nil, errors.New("chd: truncated compressed map data")
	}
	data := make([]byte, mapBytes)
	if _, err := r.ReadAt(data, int64(mapOffset+16)); err != nil {
		return nil, fmt.Errorf("chd: read compressed map data: %w", err)
	}

	br := newBitReader(data)
	tree, err := importTreeRLE(br, 16, 8)
	if err != nil {
		return nil, fmt.Errorf("chd: map huffman tree: %w", err)
	}

	entries := make([]mapEntry, totalHunks)
	var lastComp uint8
	var repCount int
	for i := range totalHunks {
		if repCount > 0 {
			entries[i].compType = lastComp
			repCount--
			continue
		}
		sym, err := tree.decode(br)
		if err != nil {
			return nil, fmt.Errorf("chd: decode map entry %d type: %w", i, err)
		}
		switch sym {
		case compTypeRLESmall:
			c, err := tree.decode(br)
			if err != nil {
				return nil, fmt.Errorf("chd: decode map RLE small: %w", err)
			}
			entries[i].compType = lastComp
			repCount = int(c) + 2 // 3 total minus current
		case compTypeRLELarge:
			hi, err := tree.decode(br)
			if err != nil {
				return nil, fmt.Errorf("chd: decode map RLE large: %w", err)
			}
			lo, err := tree.decode(br)
			if err != nil {
				return nil, fmt.Errorf("chd: decode map RLE large: %w", err)
			}
			entries[i].compType = lastComp
			repCount = (int(hi)<<4 | int(lo)) + 18 // 19 total minus current
		default:
			entries[i].compType = uint8(sym)
			lastComp = uint8(sym)
		}
	}

	curOffs := firstOffs
	var lastSelf uint64
	rawMap := make([]byte, totalHunks*rawMapEntryBytes)
	for i := range totalHunks {
		e := &entries[i]
		switch e.compType {
		case compTypeCodec0, compTypeCodec1, compTypeCodec2, compTypeCodec3:
			clen, err := br.read(lenBits)
			if err != nil {
				return nil, fmt.Errorf("chd: map hunk %d length: %w", i, err)
			}
			crc, err := br.read(16)
			if err != nil {
				return nil, fmt.Errorf("chd: map hunk %d crc: %w", i, err)
			}
			e.compLen = clen
			e.offset = curOffs
			e.crc16 = uint16(crc)
			curOffs += uint64(clen)
		case compTypeNone:
			crc, err := br.read(16)
			if err != nil {
				return nil, fmt.Errorf("chd: map hunk %d crc: %w", i, err)
			}
			e.compLen = hunkBytes
			e.offset = curOffs
			e.crc16 = uint16(crc)
			curOffs += uint64(hunkBytes)
		case compTypeSelf:
			ref, err := br.read64(hunkBits)
			if err != nil {
				return nil, fmt.Errorf("chd: map hunk %d self ref: %w", i, err)
			}
			e.offset = ref
			lastSelf = ref
		case compTypeSelf0:
			e.compType = compTypeSelf
			e.offset = lastSelf
		case compTypeSelf1:
			e.compType = compTypeSelf
			lastSelf++
			e.offset = lastSelf
		case compTypeParent, compTypeParentS, compTypeParent0, compTypeParent1:
			return nil, errors.New("chd: parent-dependent CHDs are unsupported")
		default:
			return nil, fmt.Errorf("chd: unknown map compression type %d", e.compType)
		}

		// Reconstruct 12-byte raw map entry for CRC-16 verification.
		row := rawMap[i*rawMapEntryBytes : (i+1)*rawMapEntryBytes]
		row[0] = e.compType
		row[1] = byte(e.compLen >> 16)
		row[2] = byte(e.compLen >> 8)
		row[3] = byte(e.compLen)
		row[4] = byte(e.offset >> 40)
		row[5] = byte(e.offset >> 32)
		row[6] = byte(e.offset >> 24)
		row[7] = byte(e.offset >> 16)
		row[8] = byte(e.offset >> 8)
		row[9] = byte(e.offset)
		row[10] = byte(e.crc16 >> 8)
		row[11] = byte(e.crc16)
	}

	if gotCRC := crc16CCITT(rawMap); gotCRC != wantCRC {
		return nil, fmt.Errorf("chd: map CRC mismatch (got 0x%04x, want 0x%04x)", gotCRC, wantCRC)
	}

	for i, e := range entries {
		switch e.compType {
		case compTypeSelf:
			if e.offset >= uint64(i) {
				return nil, fmt.Errorf("chd: hunk %d has invalid self reference %d", i, e.offset)
			}
		default:
			if e.offset > uint64(fileSize) || uint64(e.compLen) > uint64(fileSize)-e.offset {
				return nil, fmt.Errorf("chd: hunk %d extends past end of file", i)
			}
		}
	}
	return entries, nil
}
