package chd

import (
	"errors"
	"fmt"
	"io"
)

// Pure-Go raw FLAC frame decoder for MAME's CHD flac and cdfl codecs.
// Returns the exact number of bytes consumed from src so cdfl can decode
// trailing DEFLATE-compressed CD subcode bytes immediately after the FLAC stream.

var flacCRC8Lut [256]byte
var flacCRC16Lut [256]uint16

func init() {
	for i := range 256 {
		c8 := byte(i)
		for range 8 {
			if c8&0x80 != 0 {
				c8 = (c8 << 1) ^ 0x07
			} else {
				c8 <<= 1
			}
		}
		flacCRC8Lut[i] = c8

		c16 := uint16(i) << 8
		for range 8 {
			if c16&0x8000 != 0 {
				c16 = (c16 << 1) ^ 0x8005
			} else {
				c16 <<= 1
			}
		}
		flacCRC16Lut[i] = c16
	}
}

func flacCRC8(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc = flacCRC8Lut[crc^b]
	}
	return crc
}

func flacCRC16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc = (crc << 8) ^ flacCRC16Lut[byte(crc>>8)^b]
	}
	return crc
}

type flacBitReader struct {
	src []byte
	pos int // byte index
	buf uint64
	nb  int // valid bits in buf (MSB-aligned in low nb bits)
}

func (r *flacBitReader) refill() {
	for r.nb <= 56 && r.pos < len(r.src) {
		r.buf = (r.buf << 8) | uint64(r.src[r.pos])
		r.pos++
		r.nb += 8
	}
}

func (r *flacBitReader) bytePos() int {
	return r.pos - r.nb/8
}

func (r *flacBitReader) readU(n int) (uint64, error) {
	if n == 0 {
		return 0, nil
	}
	if n > 32 {
		hi, err := r.readU(n - 32)
		if err != nil {
			return 0, err
		}
		lo, err := r.readU(32)
		if err != nil {
			return 0, err
		}
		return (hi << 32) | lo, nil
	}
	if r.nb < n {
		r.refill()
		if r.nb < n {
			return 0, io.ErrUnexpectedEOF
		}
	}
	r.nb -= n
	mask := (uint64(1) << n) - 1
	return (r.buf >> r.nb) & mask, nil
}

func (r *flacBitReader) readS(n int) (int64, error) {
	v, err := r.readU(n)
	if err != nil {
		return 0, err
	}
	if n == 0 || n == 64 {
		return int64(v), nil
	}
	shift := 64 - n
	return (int64(v) << shift) >> shift, nil
}

func (r *flacBitReader) readUnary() (uint64, error) {
	var count uint64
	for {
		if r.nb == 0 {
			r.refill()
			if r.nb == 0 {
				return 0, io.ErrUnexpectedEOF
			}
		}
		r.nb--
		if (r.buf>>r.nb)&1 != 0 {
			return count, nil
		}
		count++
	}
}

func (r *flacBitReader) alignByte() {
	r.nb -= r.nb & 7
}

func (r *flacBitReader) readUTF8(maxLen int) (uint64, error) {
	first, err := r.readU(8)
	if err != nil {
		return 0, err
	}
	if first&0x80 == 0 {
		return first, nil
	}
	var count int
	var val uint64
	switch {
	case first&0xE0 == 0xC0:
		count, val = 1, first&0x1F
	case first&0xF0 == 0xE0:
		count, val = 2, first&0x0F
	case first&0xF8 == 0xF0:
		count, val = 3, first&0x07
	case first&0xFC == 0xF8:
		count, val = 4, first&0x03
	case first&0xFE == 0xFC:
		count, val = 5, first&0x01
	case first == 0xFE && maxLen >= 7:
		count, val = 6, 0
	default:
		return 0, errors.New("chd: invalid FLAC UTF-8 number")
	}
	if count+1 > maxLen {
		return 0, errors.New("chd: FLAC UTF-8 number too long")
	}
	for range count {
		b, err := r.readU(8)
		if err != nil {
			return 0, err
		}
		if b&0xC0 != 0x80 {
			return 0, errors.New("chd: invalid FLAC UTF-8 continuation")
		}
		val = (val << 6) | (b & 0x3F)
	}
	return val, nil
}

func decodeFLACResidual(r *flacBitReader, out []int64, blockSize, predOrder int) error {
	method, err := r.readU(2)
	if err != nil {
		return err
	}
	if method != 0 && method != 1 {
		return fmt.Errorf("chd: unsupported FLAC residual method %d", method)
	}
	paramBits := 4
	escapeParam := uint64(0x0F)
	if method == 1 {
		paramBits = 5
		escapeParam = 0x1F
	}
	partOrder, err := r.readU(4)
	if err != nil {
		return err
	}
	numParts := 1 << partOrder
	if blockSize%numParts != 0 {
		return errors.New("chd: invalid FLAC Rice partition order")
	}
	partSamples := blockSize / numParts
	if partSamples < predOrder {
		return errors.New("chd: FLAC Rice partition smaller than predictor order")
	}
	idx := predOrder
	for p := range numParts {
		n := partSamples
		if p == 0 {
			n -= predOrder
		}
		param, err := r.readU(paramBits)
		if err != nil {
			return err
		}
		if param == escapeParam {
			bps, err := r.readU(5)
			if err != nil {
				return err
			}
			for range n {
				if bps == 0 {
					out[idx] = 0
				} else {
					v, err := r.readS(int(bps))
					if err != nil {
						return err
					}
					out[idx] = v
				}
				idx++
			}
			continue
		}
		pInt := int(param)
		for range n {
			q, err := r.readUnary()
			if err != nil {
				return err
			}
			rem, err := r.readU(pInt)
			if err != nil {
				return err
			}
			zz := (q << pInt) | rem
			// Zigzag decode: even -> positive, odd -> negative
			if zz&1 == 0 {
				out[idx] = int64(zz >> 1)
			} else {
				out[idx] = -int64(zz>>1) - 1
			}
			idx++
		}
	}
	return nil
}

func decodeFLACSubframe(r *flacBitReader, out []int64, blockSize, sampleBits int) error {
	hdr, err := r.readU(8)
	if err != nil {
		return err
	}
	if hdr&0x80 != 0 {
		return errors.New("chd: invalid FLAC subframe padding bit")
	}
	sfType := (hdr >> 1) & 0x3F
	wasted := 0
	if hdr&1 != 0 {
		w, err := r.readUnary()
		if err != nil {
			return err
		}
		wasted = int(w) + 1
		if wasted >= sampleBits {
			return errors.New("chd: invalid FLAC wasted bits")
		}
	}
	bps := sampleBits - wasted

	switch {
	case sfType == 0: // CONSTANT
		v, err := r.readS(bps)
		if err != nil {
			return err
		}
		for i := range blockSize {
			out[i] = v
		}
	case sfType == 1: // VERBATIM
		for i := range blockSize {
			v, err := r.readS(bps)
			if err != nil {
				return err
			}
			out[i] = v
		}
	case sfType >= 8 && sfType <= 12: // FIXED
		order := int(sfType & 7)
		if order > blockSize {
			return errors.New("chd: FLAC FIXED order exceeds block size")
		}
		for i := range order {
			v, err := r.readS(bps)
			if err != nil {
				return err
			}
			out[i] = v
		}
		if err := decodeFLACResidual(r, out, blockSize, order); err != nil {
			return err
		}
		for i := order; i < blockSize; i++ {
			var pred int64
			switch order {
			case 0:
			case 1:
				pred = out[i-1]
			case 2:
				pred = 2*out[i-1] - out[i-2]
			case 3:
				pred = 3*out[i-1] - 3*out[i-2] + out[i-3]
			case 4:
				pred = 4*out[i-1] - 6*out[i-2] + 4*out[i-3] - out[i-4]
			}
			out[i] += pred
		}
	case sfType >= 32: // LPC
		order := int(sfType&31) + 1
		if order > blockSize {
			return errors.New("chd: FLAC LPC order exceeds block size")
		}
		for i := range order {
			v, err := r.readS(bps)
			if err != nil {
				return err
			}
			out[i] = v
		}
		qlpPrecU, err := r.readU(4)
		if err != nil {
			return err
		}
		if qlpPrecU == 15 {
			return errors.New("chd: invalid FLAC LPC precision")
		}
		qlpPrec := int(qlpPrecU) + 1
		qlpShift, err := r.readS(5)
		if err != nil {
			return err
		}
		if qlpShift < 0 {
			return errors.New("chd: negative FLAC LPC shift")
		}
		var coeffs [32]int64
		for i := range order {
			c, err := r.readS(qlpPrec)
			if err != nil {
				return err
			}
			coeffs[i] = c
		}
		if err := decodeFLACResidual(r, out, blockSize, order); err != nil {
			return err
		}
		for i := order; i < blockSize; i++ {
			var sum int64
			for j := range order {
				sum += coeffs[j] * out[i-j-1]
			}
			out[i] += sum >> qlpShift
		}
	default:
		return fmt.Errorf("chd: unsupported FLAC subframe type %d", sfType)
	}

	if wasted > 0 {
		for i := range blockSize {
			out[i] <<= wasted
		}
	}
	return nil
}

// decodeFLACFrames decodes raw FLAC frames (no fLaC header or STREAMINFO) from
// src into dst as interleaved 16-bit stereo PCM (big-endian if bigEndian is
// true, little-endian otherwise). Returns the exact number of bytes consumed.
func decodeFLACFrames(dst, src []byte, bigEndian bool) (int, error) {
	if len(dst)%4 != 0 {
		return 0, errors.New("chd: FLAC output size must be a multiple of 4 bytes")
	}
	totalSamples := len(dst) / 4
	samplesDone := 0
	r := flacBitReader{src: src}
	var chBuf [2][]int64

	for samplesDone < totalSamples {
		frameStart := r.bytePos()
		sync, err := r.readU(14)
		if err != nil {
			return 0, err
		}
		if sync != 0x3FFE {
			return 0, fmt.Errorf("chd: invalid FLAC frame sync 0x%x", sync)
		}
		reserved, err := r.readU(1)
		if err != nil {
			return 0, err
		}
		if reserved != 0 {
			return 0, errors.New("chd: invalid FLAC reserved bit")
		}
		blockingStrategy, err := r.readU(1)
		if err != nil {
			return 0, err
		}
		bsCode, err := r.readU(4)
		if err != nil {
			return 0, err
		}
		srCode, err := r.readU(4)
		if err != nil {
			return 0, err
		}
		chAssign, err := r.readU(4)
		if err != nil {
			return 0, err
		}
		bpsCode, err := r.readU(3)
		if err != nil {
			return 0, err
		}
		reserved2, err := r.readU(1)
		if err != nil {
			return 0, err
		}
		if reserved2 != 0 {
			return 0, errors.New("chd: invalid FLAC header reserved bit")
		}
		// Frame or sample number
		if blockingStrategy == 0 {
			if _, err := r.readUTF8(6); err != nil {
				return 0, err
			}
		} else {
			if _, err := r.readUTF8(7); err != nil {
				return 0, err
			}
		}
		var blockSize int
		switch bsCode {
		case 0:
			return 0, errors.New("chd: reserved FLAC block size")
		case 1:
			blockSize = 192
		case 2, 3, 4, 5:
			blockSize = 576 << (bsCode - 2)
		case 6:
			v, err := r.readU(8)
			if err != nil {
				return 0, err
			}
			blockSize = int(v) + 1
		case 7:
			v, err := r.readU(16)
			if err != nil {
				return 0, err
			}
			blockSize = int(v) + 1
		default:
			blockSize = 256 << (bsCode - 8)
		}
		switch srCode {
		case 12:
			if _, err := r.readU(8); err != nil {
				return 0, err
			}
		case 13, 14:
			if _, err := r.readU(16); err != nil {
				return 0, err
			}
		case 15:
			return 0, errors.New("chd: invalid FLAC sample rate code")
		}
		hdrEnd := r.bytePos()
		hdrCRC, err := r.readU(8)
		if err != nil {
			return 0, err
		}
		if flacCRC8(src[frameStart:hdrEnd]) != byte(hdrCRC) {
			return 0, errors.New("chd: FLAC frame header CRC-8 mismatch")
		}
		if bpsCode != 4 {
			// Default in CHD CD/audio FLAC is 16-bit (code 4); refuse unexpected bps.
			return 0, fmt.Errorf("chd: unsupported FLAC sample bit depth code %d", bpsCode)
		}
		if chAssign != 1 && chAssign != 8 && chAssign != 9 && chAssign != 10 {
			return 0, fmt.Errorf("chd: unsupported FLAC channel assignment %d", chAssign)
		}
		if samplesDone+blockSize > totalSamples {
			return 0, errors.New("chd: FLAC decoded samples exceed hunk size")
		}
		if cap(chBuf[0]) < blockSize {
			chBuf[0] = make([]int64, blockSize)
			chBuf[1] = make([]int64, blockSize)
		}
		left := chBuf[0][:blockSize]
		right := chBuf[1][:blockSize]

		bps0, bps1 := 16, 16
		switch chAssign {
		case 8: // left-side
			bps1 = 17
		case 9: // right-side
			bps0 = 17
		case 10: // mid-side
			bps1 = 17
		}
		if err := decodeFLACSubframe(&r, left, blockSize, bps0); err != nil {
			return 0, err
		}
		if err := decodeFLACSubframe(&r, right, blockSize, bps1); err != nil {
			return 0, err
		}
		r.alignByte()
		crcEnd := r.bytePos()
		wantCRC, err := r.readU(16)
		if err != nil {
			return 0, err
		}
		if flacCRC16(src[frameStart:crcEnd]) != uint16(wantCRC) {
			return 0, errors.New("chd: FLAC frame CRC-16 mismatch")
		}

		// Undo stereo decorrelation.
		switch chAssign {
		case 8: // left-side
			for i := range blockSize {
				right[i] = left[i] - right[i]
			}
		case 9: // right-side
			for i := range blockSize {
				left[i] = right[i] + left[i]
			}
		case 10: // mid-side
			for i := range blockSize {
				mid := left[i] << 1
				side := right[i]
				mid |= side & 1
				left[i] = (mid + side) >> 1
				right[i] = (mid - side) >> 1
			}
		}

		outOff := samplesDone * 4
		if bigEndian {
			for i := range blockSize {
				l := uint16(int16(left[i]))
				rr := uint16(int16(right[i]))
				dst[outOff] = byte(l >> 8)
				dst[outOff+1] = byte(l)
				dst[outOff+2] = byte(rr >> 8)
				dst[outOff+3] = byte(rr)
				outOff += 4
			}
		} else {
			for i := range blockSize {
				l := uint16(int16(left[i]))
				rr := uint16(int16(right[i]))
				dst[outOff] = byte(l)
				dst[outOff+1] = byte(l >> 8)
				dst[outOff+2] = byte(rr)
				dst[outOff+3] = byte(rr >> 8)
				outOff += 4
			}
		}
		samplesDone += blockSize
	}
	return r.bytePos(), nil
}
