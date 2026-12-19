package chd

import (
	"errors"
	"io"
)

// Pure-Go raw LZMA1 decoder configured for MAME's CHD lzma/cdlz parameters
// (lc=3, lp=0, pb=2, no 5-byte property header).

const (
	lzmaNumStates      = 12
	lzmaNumPosStates   = 1 << 2 // pb = 2
	lzmaNumLenToPos    = 4
	lzmaNumPosSlotBits = 6
	lzmaStartPosModel  = 4
	lzmaEndPosModel    = 14
	lzmaNumFullDist    = 1 << (lzmaEndPosModel / 2) // 128
	lzmaNumAlignBits   = 4
	lzmaLC             = 3
	lzmaLP             = 0
	lzmaNumLitSubcoders = 1 << (lzmaLC + lzmaLP) // 8
	lzmaInitProb       = 1024
	lzmaTopValue       = 1 << 24
	lzmaMatchMinLen    = 2
)

type lzmaRangeDecoder struct {
	src   []byte
	pos   int
	rge   uint32
	code  uint32
}

func newLZMARangeDecoder(src []byte) (*lzmaRangeDecoder, error) {
	if len(src) < 5 {
		return nil, errors.New("chd: truncated LZMA range coder header")
	}
	r := &lzmaRangeDecoder{
		src: src,
		rge: 0xFFFFFFFF,
	}
	if src[0] != 0 {
		return nil, errors.New("chd: invalid LZMA stream leading byte")
	}
	for i := range 4 {
		r.code = (r.code << 8) | uint32(src[1+i])
	}
	r.pos = 5
	return r, nil
}

func (r *lzmaRangeDecoder) normalize() {
	if r.rge < lzmaTopValue {
		r.rge <<= 8
		var b byte
		if r.pos < len(r.src) {
			b = r.src[r.pos]
			r.pos++
		}
		r.code = (r.code << 8) | uint32(b)
	}
}

func (r *lzmaRangeDecoder) decodeBit(prob *uint16) int {
	p := uint32(*prob)
	bound := (r.rge >> 11) * p
	if r.code < bound {
		r.rge = bound
		*prob = uint16(p + ((2048 - p) >> 5))
		r.normalize()
		return 0
	}
	r.rge -= bound
	r.code -= bound
	*prob = uint16(p - (p >> 5))
	r.normalize()
	return 1
}

func (r *lzmaRangeDecoder) decodeDirectBits(numBits int) uint32 {
	var res uint32
	for range numBits {
		r.rge >>= 1
		r.code -= r.rge
		t := 0 - (r.code >> 31)
		r.code += r.rge & t
		res = (res << 1) | (t + 1)
		r.normalize()
	}
	return res
}

type lzmaBitTree struct {
	probs []uint16
	bits  int
}

func newLZMABitTree(bits int) lzmaBitTree {
	probs := make([]uint16, 1<<bits)
	for i := range probs {
		probs[i] = lzmaInitProb
	}
	return lzmaBitTree{probs: probs, bits: bits}
}

func (t *lzmaBitTree) decode(r *lzmaRangeDecoder) int {
	m := 1
	for range t.bits {
		m = (m << 1) | r.decodeBit(&t.probs[m])
	}
	return m - (1 << t.bits)
}

func (t *lzmaBitTree) reverseDecode(r *lzmaRangeDecoder) int {
	m := 1
	sym := 0
	for i := range t.bits {
		bit := r.decodeBit(&t.probs[m])
		m = (m << 1) | bit
		sym |= bit << i
	}
	return sym
}

func lzmaReverseDecodeAt(probs []uint16, base, bits int, r *lzmaRangeDecoder) uint32 {
	m := 1
	var sym uint32
	for i := range bits {
		bit := r.decodeBit(&probs[base+m])
		m = (m << 1) | bit
		sym |= uint32(bit) << i
	}
	return sym
}

type lzmaLenDecoder struct {
	choice  [2]uint16
	low     [lzmaNumPosStates]lzmaBitTree
	mid     [lzmaNumPosStates]lzmaBitTree
	high    lzmaBitTree
}

func newLZMALenDecoder() lzmaLenDecoder {
	d := lzmaLenDecoder{
		choice: [2]uint16{lzmaInitProb, lzmaInitProb},
		high:   newLZMABitTree(8),
	}
	for i := range lzmaNumPosStates {
		d.low[i] = newLZMABitTree(3)
		d.mid[i] = newLZMABitTree(3)
	}
	return d
}

func (d *lzmaLenDecoder) decode(r *lzmaRangeDecoder, posState int) int {
	if r.decodeBit(&d.choice[0]) == 0 {
		return d.low[posState].decode(r)
	}
	if r.decodeBit(&d.choice[1]) == 0 {
		return 8 + d.mid[posState].decode(r)
	}
	return 16 + d.high.decode(r)
}

func initProbs(s []uint16) {
	for i := range s {
		s[i] = lzmaInitProb
	}
}

func decodeLZMA(dst, src []byte) error {
	rc, err := newLZMARangeDecoder(src)
	if err != nil {
		return err
	}

	var (
		isMatch    [lzmaNumStates * lzmaNumPosStates]uint16
		isRep      [lzmaNumStates]uint16
		isRepG0    [lzmaNumStates]uint16
		isRepG1    [lzmaNumStates]uint16
		isRepG2    [lzmaNumStates]uint16
		isRep0Long [lzmaNumStates * lzmaNumPosStates]uint16
		litProbs   [lzmaNumLitSubcoders * 0x300]uint16
		posDecoders [lzmaNumFullDist - lzmaEndPosModel + 1]uint16
		posSlot    [lzmaNumLenToPos]lzmaBitTree
	)
	initProbs(isMatch[:])
	initProbs(isRep[:])
	initProbs(isRepG0[:])
	initProbs(isRepG1[:])
	initProbs(isRepG2[:])
	initProbs(isRep0Long[:])
	initProbs(litProbs[:])
	initProbs(posDecoders[:])
	for i := range posSlot {
		posSlot[i] = newLZMABitTree(lzmaNumPosSlotBits)
	}
	posAlign := newLZMABitTree(lzmaNumAlignBits)
	lenDec := newLZMALenDecoder()
	repLenDec := newLZMALenDecoder()

	state := 0
	var rep0, rep1, rep2, rep3 uint32
	outPos := 0
	outLen := len(dst)
	const posStateMask = lzmaNumPosStates - 1

	for outPos < outLen {
		posState := outPos & posStateMask
		if rc.decodeBit(&isMatch[state*lzmaNumPosStates+posState]) == 0 {
			var prevByte byte
			if outPos > 0 {
				prevByte = dst[outPos-1]
			}
			// lp = 0, lc = 3
			probs := litProbs[(int(prevByte)>>(8-lzmaLC))*0x300:]
			sym := 1
			if state >= 7 {
				if uint64(rep0) >= uint64(outPos) {
					return errors.New("chd: invalid LZMA literal match distance")
				}
				matchByte := dst[outPos-int(rep0)-1]
				for sym < 0x100 {
					matchBit := int((matchByte >> 7) & 1)
					matchByte <<= 1
					bit := rc.decodeBit(&probs[((1+matchBit)<<8)+sym])
					sym = (sym << 1) | bit
					if matchBit != bit {
						break
					}
				}
			}
			for sym < 0x100 {
				sym = (sym << 1) | rc.decodeBit(&probs[sym])
			}
			dst[outPos] = byte(sym)
			outPos++
			switch {
			case state < 4:
				state = 0
			case state < 10:
				state -= 3
			default:
				state -= 6
			}
		} else {
			var length int
			if rc.decodeBit(&isRep[state]) != 0 {
				if rc.decodeBit(&isRepG0[state]) == 0 {
					if rc.decodeBit(&isRep0Long[state*lzmaNumPosStates+posState]) == 0 {
						if state < 7 {
							state = 9
						} else {
							state = 11
						}
						if uint64(rep0) >= uint64(outPos) {
							return errors.New("chd: invalid LZMA short rep distance")
						}
						dst[outPos] = dst[outPos-int(rep0)-1]
						outPos++
						continue
					}
				} else {
					var dist uint32
					if rc.decodeBit(&isRepG1[state]) == 0 {
						dist = rep1
					} else {
						if rc.decodeBit(&isRepG2[state]) == 0 {
							dist = rep2
						} else {
							dist = rep3
							rep3 = rep2
						}
						rep2 = rep1
					}
					rep1 = rep0
					rep0 = dist
				}
				length = repLenDec.decode(rc, posState) + lzmaMatchMinLen
				if state < 7 {
					state = 8
				} else {
					state = 11
				}
			} else {
				rep3 = rep2
				rep2 = rep1
				rep1 = rep0
				length = lenDec.decode(rc, posState) + lzmaMatchMinLen
				if state < 7 {
					state = 7
				} else {
					state = 10
				}
				lenToPos := length - lzmaMatchMinLen
				if lenToPos >= lzmaNumLenToPos {
					lenToPos = lzmaNumLenToPos - 1
				}
				slot := posSlot[lenToPos].decode(rc)
				if slot >= lzmaStartPosModel {
					numDirectBits := (slot >> 1) - 1
					rep0 = uint32(2|(slot&1)) << numDirectBits
					if slot < lzmaEndPosModel {
						rep0 += lzmaReverseDecodeAt(posDecoders[:], int(rep0)-slot-1, numDirectBits, rc)
					} else {
						rep0 += rc.decodeDirectBits(numDirectBits-lzmaNumAlignBits) << lzmaNumAlignBits
						rep0 += uint32(posAlign.reverseDecode(rc))
						if rep0 == 0xFFFFFFFF {
							// End-of-stream marker
							if outPos != outLen {
								return io.ErrUnexpectedEOF
							}
							return nil
						}
					}
				} else {
					rep0 = uint32(slot)
				}
			}
			if uint64(rep0) >= uint64(outPos) || length > outLen-outPos {
				return errors.New("chd: LZMA match out of bounds")
			}
			for range length {
				dst[outPos] = dst[outPos-int(rep0)-1]
				outPos++
			}
		}
	}
	return nil
}
