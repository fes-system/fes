package chd

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	codecNone = 0
	codecZlib = 'z'<<24 | 'l'<<16 | 'i'<<8 | 'b'
	codecLZMA = 'l'<<24 | 'z'<<16 | 'm'<<8 | 'a'
	codecHuff = 'h'<<24 | 'u'<<16 | 'f'<<8 | 'f'
	codecFLAC = 'f'<<24 | 'l'<<16 | 'a'<<8 | 'c'
	codecCDZL = 'c'<<24 | 'd'<<16 | 'z'<<8 | 'l'
	codecCDLZ = 'c'<<24 | 'd'<<16 | 'l'<<8 | 'z'
	codecCDFL = 'c'<<24 | 'd'<<16 | 'f'<<8 | 'l'
)

func isSupportedCodec(tag uint32) bool {
	switch tag {
	case codecNone, codecZlib, codecLZMA, codecHuff, codecFLAC, codecCDZL, codecCDLZ, codecCDFL:
		return true
	default:
		return false
	}
}

func codecString(tag uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], tag)
	return string(b[:])
}

func decodeZlib(dst, src []byte) error {
	fr := flate.NewReader(bytes.NewReader(src))
	defer fr.Close()
	n, err := io.ReadFull(fr, dst)
	if err != nil {
		return fmt.Errorf("chd: deflate decode (%d/%d): %w", n, len(dst), err)
	}
	return nil
}

func decodeCDSubcode(dst, src []byte) error {
	if len(src) == 0 {
		clear(dst)
		return nil
	}
	return decodeZlib(dst, src)
}

func interleaveCDFrames(dst, base, sub []byte, frames int) {
	for f := range frames {
		dOff := f * FrameBytes
		bOff := f * SectorBytes
		sOff := f * SubcodeBytes
		copy(dst[dOff:dOff+SectorBytes], base[bOff:bOff+SectorBytes])
		copy(dst[dOff+SectorBytes:dOff+FrameBytes], sub[sOff:sOff+SubcodeBytes])
	}
}

func decodeCDCompressed(dst, src []byte, hunkBytes int, baseDecode func(baseDst, baseSrc []byte) error) error {
	frames := hunkBytes / FrameBytes
	eccBytes := (frames + 7) / 8
	complenBytes := 2
	if hunkBytes >= 65536 {
		complenBytes = 3
	}
	if len(src) < eccBytes+complenBytes {
		return errors.New("chd: truncated CD hunk header")
	}
	eccMask := src[:eccBytes]
	var baseLen int
	for i := range complenBytes {
		baseLen = (baseLen << 8) | int(src[eccBytes+i])
	}
	baseStart := eccBytes + complenBytes
	if baseStart+baseLen > len(src) {
		return errors.New("chd: truncated CD hunk base stream")
	}
	base := make([]byte, frames*SectorBytes)
	if err := baseDecode(base, src[baseStart:baseStart+baseLen]); err != nil {
		return err
	}
	for f := range frames {
		if eccMask[f/8]&(1<<uint(f%8)) != 0 {
			eccRestore(base[f*SectorBytes : (f+1)*SectorBytes])
		}
	}
	sub := make([]byte, frames*SubcodeBytes)
	if err := decodeCDSubcode(sub, src[baseStart+baseLen:]); err != nil {
		return err
	}
	interleaveCDFrames(dst, base, sub, frames)
	return nil
}

func decodeHunk(dst, src []byte, codec uint32, hunkBytes int) error {
	switch codec {
	case codecZlib:
		return decodeZlib(dst, src)
	case codecLZMA:
		return decodeLZMA(dst, src)
	case codecHuff:
		return decodeHuffHunk(dst, src)
	case codecFLAC:
		if len(src) < 1 {
			return errors.New("chd: truncated FLAC hunk")
		}
		var bigEndian bool
		switch src[0] {
		case 'B':
			bigEndian = true
		case 'L':
			bigEndian = false
		default:
			return fmt.Errorf("chd: invalid FLAC endianness tag 0x%02x", src[0])
		}
		if _, err := decodeFLACFrames(dst, src[1:], bigEndian); err != nil {
			return err
		}
		return nil
	case codecCDZL:
		return decodeCDCompressed(dst, src, hunkBytes, decodeZlib)
	case codecCDLZ:
		return decodeCDCompressed(dst, src, hunkBytes, decodeLZMA)
	case codecCDFL:
		frames := hunkBytes / FrameBytes
		base := make([]byte, frames*SectorBytes)
		consumed, err := decodeFLACFrames(base, src, true)
		if err != nil {
			return err
		}
		sub := make([]byte, frames*SubcodeBytes)
		if err := decodeCDSubcode(sub, src[consumed:]); err != nil {
			return err
		}
		interleaveCDFrames(dst, base, sub, frames)
		return nil
	default:
		return fmt.Errorf("chd: unsupported codec %q", codecString(codec))
	}
}
