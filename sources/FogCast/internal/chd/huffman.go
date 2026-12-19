package chd

import (
	"errors"
	"fmt"
	"io"
)

type bitReader struct {
	src []byte
	pos int
	buf uint64
	nb  int
}

func newBitReader(src []byte) *bitReader {
	return &bitReader{src: src}
}

func (r *bitReader) refill() {
	for r.nb <= 56 && r.pos < len(r.src) {
		r.buf = (r.buf << 8) | uint64(r.src[r.pos])
		r.pos++
		r.nb += 8
	}
}

func (r *bitReader) read(n int) (uint32, error) {
	if n == 0 {
		return 0, nil
	}
	if n > 32 {
		return 0, errors.New("chd: bit read exceeds 32 bits")
	}
	if r.nb < n {
		r.refill()
		if r.nb < n {
			return 0, io.ErrUnexpectedEOF
		}
	}
	r.nb -= n
	return uint32((r.buf >> r.nb) & ((uint64(1) << n) - 1)), nil
}

func (r *bitReader) read64(n int) (uint64, error) {
	if n <= 32 {
		v, err := r.read(n)
		return uint64(v), err
	}
	hi, err := r.read(n - 32)
	if err != nil {
		return 0, err
	}
	lo, err := r.read(32)
	if err != nil {
		return 0, err
	}
	return (uint64(hi) << 32) | uint64(lo), nil
}

type huffEntry struct {
	sym  uint16
	bits uint8
}

type huffDecoder struct {
	numCodes int
	maxBits  int
	lookup   []huffEntry
}

func newHuffDecoder(lengths []uint8, maxBits int) (*huffDecoder, error) {
	if maxBits <= 0 || maxBits > 16 {
		return nil, fmt.Errorf("chd: invalid huffman maxBits %d", maxBits)
	}
	var hist [17]int
	active := 0
	for _, l := range lengths {
		if int(l) > maxBits {
			return nil, fmt.Errorf("chd: huffman code length %d exceeds maxBits %d", l, maxBits)
		}
		if l > 0 {
			hist[l]++
			active++
		}
	}
	if active == 0 {
		return nil, errors.New("chd: empty huffman tree")
	}
	// MAME canonical order: longest codes start at 0, shortest at high bits.
	var start [17]uint32
	var cur uint32
	for bits := maxBits; bits > 0; bits-- {
		start[bits] = cur
		cur = (cur + uint32(hist[bits])) >> 1
	}
	tableSize := 1 << maxBits
	lookup := make([]huffEntry, tableSize)
	var written uint32
	for sym, l := range lengths {
		if l == 0 {
			continue
		}
		bits := int(l)
		code := start[bits]
		start[bits]++
		shift := maxBits - bits
		base := int(code << shift)
		count := 1 << shift
		if base+count > tableSize {
			return nil, errors.New("chd: oversubscribed huffman tree")
		}
		entry := huffEntry{sym: uint16(sym), bits: l}
		for i := range count {
			lookup[base+i] = entry
		}
		written += uint32(count)
	}
	// Allow complete trees (written == tableSize) and single-symbol degenerate trees.
	if written != uint32(tableSize) && active != 1 {
		return nil, errors.New("chd: incomplete huffman tree")
	}
	return &huffDecoder{
		numCodes: len(lengths),
		maxBits:  maxBits,
		lookup:   lookup,
	}, nil
}

func (h *huffDecoder) decode(r *bitReader) (uint16, error) {
	if r.nb < h.maxBits {
		r.refill()
	}
	if r.nb >= h.maxBits {
		idx := (r.buf >> (r.nb - h.maxBits)) & uint64((1<<h.maxBits)-1)
		e := h.lookup[idx]
		if e.bits == 0 {
			return 0, errors.New("chd: invalid huffman code")
		}
		r.nb -= int(e.bits)
		return e.sym, nil
	}
	// Near end of buffer: pad low bits with zero to peek lookup table, then
	// ensure we actually had enough bits for the matched code length.
	if r.nb == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	idx := (r.buf << (h.maxBits - r.nb)) & uint64((1<<h.maxBits)-1)
	e := h.lookup[idx]
	if e.bits == 0 {
		return 0, errors.New("chd: invalid huffman code")
	}
	if int(e.bits) > r.nb {
		return 0, io.ErrUnexpectedEOF
	}
	r.nb -= int(e.bits)
	return e.sym, nil
}

// importTreeRLE decodes MAME's bitbuf RLE Huffman tree (used for the v5 map header).
func importTreeRLE(r *bitReader, numCodes, maxBits int) (*huffDecoder, error) {
	var numBits int
	switch {
	case maxBits >= 16:
		numBits = 5
	case maxBits >= 8:
		numBits = 4
	default:
		numBits = 3
	}
	lengths := make([]uint8, numCodes)
	for cur := 0; cur < numCodes; {
		val, err := r.read(numBits)
		if err != nil {
			return nil, err
		}
		if val != 1 {
			lengths[cur] = uint8(val)
			cur++
			continue
		}
		val2, err := r.read(numBits)
		if err != nil {
			return nil, err
		}
		if val2 == 1 {
			lengths[cur] = 1
			cur++
			continue
		}
		count, err := r.read(numBits)
		if err != nil {
			return nil, err
		}
		run := int(count) + 3
		if cur+run > numCodes {
			return nil, errors.New("chd: RLE huffman tree overflow")
		}
		for range run {
			lengths[cur] = uint8(val2)
			cur++
		}
	}
	return newHuffDecoder(lengths, maxBits)
}

// importTreeHuffman decodes MAME's two-level Huffman tree (used for the huff codec).
func importTreeHuffman(r *bitReader, numCodes, maxBits int) (*huffDecoder, error) {
	// Small tree has 24 symbols, max 6 bits, coded with 3-bit values.
	var smallLengths [24]uint8
	first, err := r.read(3)
	if err != nil {
		return nil, err
	}
	smallLengths[0] = uint8(first)
	startIdx, err := r.read(3)
	if err != nil {
		return nil, err
	}
	start := int(startIdx) + 1
	for i := start; i < 24; i++ {
		v, err := r.read(3)
		if err != nil {
			return nil, err
		}
		if v == 7 {
			break
		}
		smallLengths[i] = uint8(v)
	}
	small, err := newHuffDecoder(smallLengths[:], 6)
	if err != nil {
		return nil, fmt.Errorf("chd: small huffman tree: %w", err)
	}

	lengths := make([]uint8, numCodes)
	var last uint8
	for cur := 0; cur < numCodes; {
		node, err := small.decode(r)
		if err != nil {
			return nil, err
		}
		if node != 0 {
			last = uint8(node - 1)
			lengths[cur] = last
			cur++
			continue
		}
		c, err := r.read(3)
		if err != nil {
			return nil, err
		}
		var run int
		if c == 7 {
			ext, err := r.read(8)
			if err != nil {
				return nil, err
			}
			run = int(ext) + 9
		} else {
			run = int(c) + 2
		}
		if cur+run > numCodes {
			return nil, errors.New("chd: huffman tree run overflow")
		}
		for range run {
			lengths[cur] = last
			cur++
		}
	}
	return newHuffDecoder(lengths, maxBits)
}

func decodeHuffHunk(dst, src []byte) error {
	r := newBitReader(src)
	tree, err := importTreeHuffman(r, 256, 16)
	if err != nil {
		return err
	}
	for i := range dst {
		sym, err := tree.decode(r)
		if err != nil {
			return err
		}
		dst[i] = byte(sym)
	}
	return nil
}
