package whdload

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// WHDLoad packages are LhA archives: a chain of members, each a header and
// its packed bytes. Headers come in levels 0 to 2, and the data is stored or
// packed with one of the -lh5- family (LZSS with block-wise Huffman codes),
// which differ only in the size of the window.

var (
	errArchive = errors.New("the LhA archive is damaged")
	errMethod  = errors.New("the LhA archive uses an unknown compression")
)

// lhaMember is one file of an archive. Its name is in the Amiga's Latin-1,
// with slashes.
type lhaMember struct {
	name   string
	method string
	source io.ReaderAt
	at     int64
	packed int64
	size   int64
	crc    uint16
}

// lhaHeaderMax bounds one member's header with all its extensions.
const lhaHeaderMax = 4096

// isLHA reports whether data starts with an LhA member.
func isLHA(data []byte) bool {
	return len(data) >= 21 && data[2] == '-' && data[3] == 'l' && data[6] == '-' && data[20] <= 2
}

// lhaMembers lists the files in an archive of size bytes.
func lhaMembers(source io.ReaderAt, size int64) ([]lhaMember, error) {
	var out []lhaMember
	buffer := make([]byte, lhaHeaderMax)
	for at := int64(0); at < size; {
		data := buffer[:min(lhaHeaderMax, size-at)]
		if n, err := source.ReadAt(data, at); n < len(data) {
			return nil, err
		}
		if data[0] == 0 && !isLHA(data) {
			break
		}
		if !isLHA(data) {
			return nil, errArchive
		}
		m, header, ok := lhaHeader(data)
		if !ok {
			return nil, errArchive
		}
		m.source, m.at = source, at+int64(header)
		if m.packed < 0 || m.packed > size-m.at {
			return nil, errArchive
		}
		at = m.at + m.packed
		if m.method != "-lhd-" && !strings.HasSuffix(m.name, "/") {
			m.name = cleanPath(m.name)
			out = append(out, m)
		}
	}
	return out, nil
}

// lhaHeader reads the header at the start of data, and its length.
func lhaHeader(data []byte) (lhaMember, int, bool) {
	m := lhaMember{
		method: string(data[2:7]),
		packed: int64(binary.LittleEndian.Uint32(data[7:])),
		size:   int64(binary.LittleEndian.Uint32(data[11:])),
	}
	var name, dir []byte
	var at, length int
	level := data[20]
	if level == 2 {
		at, length = 24, int(binary.LittleEndian.Uint16(data))
		if length < 26 || length > len(data) {
			return m, 0, false
		}
		m.crc = binary.LittleEndian.Uint16(data[21:])
	} else {
		length = int(data[0]) + 2
		if length < 24 || length > len(data) {
			return m, 0, false
		}
		var sum byte
		for _, b := range data[2:length] {
			sum += b
		}
		nameEnd := 22 + int(data[21])
		if sum != data[1] || nameEnd+2 > length {
			return m, 0, false
		}
		name = data[22:nameEnd]
		m.crc = binary.LittleEndian.Uint16(data[nameEnd:])
		at = length - 2
	}
	for level > 0 {
		// Extension headers: each ends with the length of the next.
		if at+2 > len(data) {
			return m, 0, false
		}
		size := int(binary.LittleEndian.Uint16(data[at:]))
		at += 2
		if size == 0 {
			break
		}
		if size < 3 || at+size > len(data) {
			return m, 0, false
		}
		switch body := data[at+1 : at+size-2]; data[at] {
		case 1:
			name = body
		case 2:
			dir = body
		}
		at += size - 2
		if level == 1 {
			m.packed -= int64(size) // which counts them there
		}
	}
	if level == 1 {
		length = at
	}
	// An Amiga archiver keeps the file's comment behind a NUL.
	name, _, _ = bytes.Cut(name, []byte{0})
	full := string(dir) + "\xff" + string(name)
	m.name = strings.NewReplacer("\xff", "/", "\\", "/").Replace(full)
	return m, length, true
}

// unpack returns the member's bytes, checked against the archive's CRC.
func (m lhaMember) unpack() ([]byte, error) {
	packed := make([]byte, m.packed)
	if n, err := m.source.ReadAt(packed, m.at); n < len(packed) {
		return nil, err
	}
	var out []byte
	switch m.method {
	case "-lh0-", "-lz4-":
		out = packed
	case "-lh4-", "-lh5-":
		out = unpackLH(packed, int(m.size), 14, 4)
	case "-lh6-":
		out = unpackLH(packed, int(m.size), 16, 5)
	case "-lh7-":
		out = unpackLH(packed, int(m.size), 17, 5)
	default:
		return nil, fmt.Errorf("%w (%s)", errMethod, m.method)
	}
	if int64(len(out)) != m.size || crc16(out) != m.crc {
		return nil, errArchive
	}
	return out, nil
}

// crc16 is the CRC-16 (polynomial 0xa001) of LhA and ARC.
func crc16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc = crc>>8 ^ crcTable[byte(crc)^b]
	}
	return crc
}

var crcTable = func() (table [256]uint16) {
	for i := range table {
		c := uint16(i)
		for range 8 {
			if c&1 != 0 {
				c = c>>1 ^ 0xa001
			} else {
				c >>= 1
			}
		}
		table[i] = c
	}
	return table
}()

// lhBits reads bits, highest first. Past the end it reads zeros and counts
// them, so a cut archive ends.
type lhBits struct {
	data []byte
	at   int // in bits
}

func (b *lhBits) bit() int {
	i := b.at >> 3
	v := 0
	if i < len(b.data) {
		v = int(b.data[i]>>(7-b.at&7)) & 1
	}
	b.at++
	return v
}

func (b *lhBits) bits(n int) int {
	v := 0
	for range n {
		v = v<<1 | b.bit()
	}
	return v
}

func (b *lhBits) ended() bool { return b.at > 8*len(b.data)+32 }

// lhCode is a canonical Huffman code: the count of codes of each length, and
// the symbols in code order. With one symbol only it takes no bits.
type lhCode struct {
	counts  [20]int
	symbols []int
	single  bool
}

func newLHCode(lengths []int) (lhCode, bool) {
	var c lhCode
	for _, n := range lengths {
		if n >= len(c.counts) {
			return c, false
		}
		c.counts[n]++
	}
	c.counts[0] = 0
	for n := 1; n < len(c.counts); n++ {
		for symbol, length := range lengths {
			if length == n {
				c.symbols = append(c.symbols, symbol)
			}
		}
	}
	return c, true
}

func (c *lhCode) next(b *lhBits) int {
	if c.single {
		return c.symbols[0]
	}
	code, first, index := 0, 0, 0
	for n := 1; n < len(c.counts); n++ {
		code |= b.bit()
		count := c.counts[n]
		if code-first < count {
			return c.symbols[index+code-first]
		}
		index += count
		first = (first + count) << 1
		code <<= 1
	}
	return -1
}

// readLengths reads the code for code lengths (special 3) or for positions
// (special -1).
func readLengths(b *lhBits, countBits, special int) (lhCode, bool) {
	n := b.bits(countBits)
	if n == 0 {
		return lhCode{single: true, symbols: []int{b.bits(countBits)}}, true
	}
	lengths := make([]int, 0, n+3)
	for len(lengths) < n {
		length := b.bits(3)
		if length == 7 {
			for b.bit() == 1 {
				if length++; length > 19 {
					return lhCode{}, false
				}
			}
		}
		lengths = append(lengths, length)
		if len(lengths) == special {
			lengths = append(lengths, make([]int, b.bits(2))...)
		}
	}
	return newLHCode(lengths)
}

// unpackLH unpacks the -lh5- family into at most size bytes. positions is
// the number of position codes, and positionBits the width of their count.
// A damaged stream gives fewer bytes.
func unpackLH(packed []byte, size, positions, positionBits int) []byte {
	const literals = 256
	b := &lhBits{data: packed}
	var out []byte
	var chars, offsets lhCode
	for left := 0; len(out) < size && !b.ended(); left-- {
		if left == 0 {
			if left = b.bits(16); left == 0 {
				return out
			}
			lengthCode, ok := readLengths(b, 5, 3)
			if !ok {
				return out
			}
			if n := b.bits(9); n == 0 {
				chars = lhCode{single: true, symbols: []int{b.bits(9)}}
			} else {
				lengths := make([]int, 0, n+512)
				for len(lengths) < n {
					switch c := lengthCode.next(b); c {
					case -1:
						return out
					case 0:
						lengths = append(lengths, 0)
					case 1:
						lengths = append(lengths, make([]int, b.bits(4)+3)...)
					case 2:
						lengths = append(lengths, make([]int, b.bits(9)+20)...)
					default:
						lengths = append(lengths, c-2)
					}
				}
				if chars, ok = newLHCode(lengths); !ok {
					return out
				}
			}
			if offsets, ok = readLengths(b, positionBits, -1); !ok {
				return out
			}
		}
		c := chars.next(b)
		if c < 0 {
			return out
		}
		if c < literals {
			out = append(out, byte(c))
			continue
		}
		p := offsets.next(b)
		if p < 0 || p >= positions {
			return out
		}
		if p > 1 {
			p = 1<<(p-1) + b.bits(p-1)
		}
		for range c - literals + 3 {
			if len(out) == size {
				break
			}
			from := len(out) - p - 1
			if from < 0 {
				out = append(out, ' ') // the window starts as spaces
			} else {
				out = append(out, out[from])
			}
		}
	}
	return out
}
