// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

const (
	deinterlaceMotionPerPixel = 18
	deinterlaceMaxFieldHeight = kernels.CpuHdmiMaxSrcHeight / 2
)

// deinterlacer turns committed interlaced fields into a phase-aligned
// progressive BGRX frame the existing scaler can consume. Progressive
// captures never enter this path.
//
// Static lines weave the previous opposite-parity field so 1-pixel
// horizontal detail (Amiga/PSX/CD-i text) does not flicker. Moving lines
// fall back to phase-aligned bob: even-field line i lands on woven row 2i
// and odd-field line i on woven row 2i+1, with the missing neighbour
// filled by vertical interpolation. That removes the 1-line bounce caused
// by scaling each 240-line field with the same LUT.
//
// Field pixels are copied into local history immediately after a
// sequence-checked capture read, so a later FPGA overwrite of a 3-slot
// ring cannot tear a woven frame.
type deinterlacer struct {
	woven    []uint32
	field    []uint32
	even     fieldHistory
	odd      fieldHistory
	lastSeq  uint32
	lastW    int
	lastH    int
	haveLast bool
	wovenW   int
	wovenH   int
}

type fieldHistory struct {
	valid  bool
	seq    uint32
	width  int
	height int
	pixels []uint32
}

func newDeinterlacer() *deinterlacer {
	n := kernels.CpuHdmiMaxSrcWidth * kernels.CpuHdmiMaxSrcHeight
	d := &deinterlacer{
		woven: make([]uint32, n),
		field: make([]uint32, kernels.CpuHdmiMaxSrcWidth*deinterlaceMaxFieldHeight),
	}
	d.even.pixels = make([]uint32, kernels.CpuHdmiMaxSrcWidth*deinterlaceMaxFieldHeight)
	d.odd.pixels = make([]uint32, kernels.CpuHdmiMaxSrcWidth*deinterlaceMaxFieldHeight)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&d.woven[0]), uintptr(len(d.woven))*4)
	return d
}

func (d *deinterlacer) Close() {
	if d == nil || d.woven == nil {
		return
	}
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&d.woven[0]))
	d.woven = nil
}

func (d *deinterlacer) wovenBase() uintptr {
	return uintptr(unsafe.Pointer(&d.woven[0]))
}

func (d *deinterlacer) scratchField() []uint32 {
	return d.field
}

func (d *deinterlacer) reset() {
	if d == nil {
		return
	}
	d.even.valid = false
	d.odd.valid = false
	d.haveLast = false
	d.lastSeq = 0
	d.lastW = 0
	d.lastH = 0
	d.wovenW = 0
	d.wovenH = 0
}

func previousSequence(seq uint32) uint32 {
	if seq <= 1 {
		return 0xFFFFFFFF
	}
	return seq - 1
}

func fieldLineMotion(cur, prev []uint32, width int) bool {
	if width <= 0 {
		return false
	}
	limit := width * deinterlaceMotionPerPixel
	return fieldSAD(cur[:width], prev[:width], limit) > limit
}
func sadTail(cur, prev []uint32, limit int) int {
	sad := 0
	for x := range cur {
		a := cur[x]
		b := prev[x]
		sad += absByte(int(a&0xFF) - int(b&0xFF))
		sad += absByte(int((a>>8)&0xFF) - int((b>>8)&0xFF))
		sad += absByte(int((a>>16)&0xFF) - int((b>>16)&0xFF))
		if sad > limit {
			break
		}
	}
	return sad
}

func absByte(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func avgBGRX(a, b uint32) uint32 {
	// Average each channel independently, rounding down.
	return (a & b & 0xffffff) + (((a ^ b) & 0xfefefe) >> 1)
}

// bobMissingNeighbors returns the field lines that sit immediately above and
// below woven row `missing`. Even fields occupy woven rows 2i, so the missing
// odd row 2y+1 is between field lines y and y+1. Odd fields occupy woven rows
// 2i+1, so the missing even row 2y is between field lines y-1 and y.
func bobMissingNeighbors(y, fieldH int, fieldOdd bool) (above, below int) {
	if fieldOdd {
		above = y - 1
		if above < 0 {
			above = 0
		}
		return above, y
	}
	below = y + 1
	if below >= fieldH {
		below = fieldH - 1
	}
	return y, below
}

func fillBobRow(dst, field []uint32, width, y, fieldH, wovenH int, fieldOdd bool) {
	src := field[y*width : (y+1)*width]
	var placed, missing int
	if fieldOdd {
		placed = 2*y + 1
		missing = 2 * y
	} else {
		placed = 2 * y
		missing = 2*y + 1
	}
	if placed < wovenH {
		copy(dst[placed*width:(placed+1)*width], src)
	}
	if missing >= wovenH {
		return
	}
	above, below := bobMissingNeighbors(y, fieldH, fieldOdd)
	rowA := field[above*width : (above+1)*width]
	rowB := field[below*width : (below+1)*width]
	out := dst[missing*width : (missing+1)*width]
	if above == below {
		copy(out, rowA)
		return
	}
	avgLine(out, rowA, rowB)
}
func avgTail(out, rowA, rowB []uint32) {
	for x := range out {
		out[x] = avgBGRX(rowA[x], rowB[x])
	}
}

func bobFillMissing(dst, field []uint32, width, fieldH, wovenH int, fieldOdd bool) {
	for y := 0; y < fieldH; y++ {
		fillBobRow(dst, field, width, y, fieldH, wovenH, fieldOdd)
	}
}

// Process weaves or bobs one decoded BGRX field into d.woven. The returned
// height is twice the field height, clamped to the scaler maximum.
func (d *deinterlacer) Process(seq uint32, width, fieldH int, fieldOdd bool, field []uint32) (wovenH int, ok bool) {
	if d == nil || width <= 0 || fieldH <= 0 || width > kernels.CpuHdmiMaxSrcWidth ||
		fieldH > deinterlaceMaxFieldHeight || len(field) < width*fieldH {
		return 0, false
	}
	wovenH = fieldH * 2
	if wovenH > kernels.CpuHdmiMaxSrcHeight {
		wovenH = kernels.CpuHdmiMaxSrcHeight
	}

	if d.haveLast && (d.lastW != width || d.lastH != fieldH) {
		d.reset()
	}

	same := &d.even
	opp := &d.odd
	if fieldOdd {
		same, opp = &d.odd, &d.even
	}

	adjacent := !d.haveLast || sequenceDistance(d.lastSeq, seq) == 1
	sameParityRepeat := d.haveLast && ((fieldOdd && d.odd.valid && d.odd.seq == d.lastSeq) ||
		(!fieldOdd && d.even.valid && d.even.seq == d.lastSeq))
	canWeave := adjacent && !sameParityRepeat && opp.valid &&
		opp.width == width && opp.height == fieldH &&
		opp.seq == previousSequence(seq)

	if !canWeave {
		bobFillMissing(d.woven, field, width, fieldH, wovenH, fieldOdd)
	} else {
		for y := 0; y < fieldH; y++ {
			cur := field[y*width : (y+1)*width]
			moving := same.valid && same.width == width && same.height == fieldH &&
				fieldLineMotion(cur, same.pixels[y*width:(y+1)*width], width)
			var evenRow, oddRow []uint32
			if fieldOdd {
				oddRow = cur
				evenRow = opp.pixels[y*width : (y+1)*width]
			} else {
				evenRow = cur
				oddRow = opp.pixels[y*width : (y+1)*width]
			}
			evenDstY := 2 * y
			oddDstY := 2*y + 1
			if moving {
				// Phase-aligned bob for this line pair only.
				fillBobRow(d.woven, field, width, y, fieldH, wovenH, fieldOdd)
				continue
			}
			if evenDstY < wovenH {
				copy(d.woven[evenDstY*width:(evenDstY+1)*width], evenRow)
			}
			if oddDstY < wovenH {
				copy(d.woven[oddDstY*width:(oddDstY+1)*width], oddRow)
			}
		}
	}

	// Transfer the private decoded field to history without copying it.
	// External inputs still belong to the caller.
	if &field[0] == &d.field[0] {
		same.pixels, d.field = d.field, same.pixels
	} else {
		copy(same.pixels[:width*fieldH], field[:width*fieldH])
	}
	same.valid, same.seq, same.width, same.height = true, seq, width, fieldH
	d.lastSeq = seq
	d.lastW = width
	d.lastH = fieldH
	d.haveLast = true
	d.wovenW = width
	d.wovenH = wovenH
	return wovenH, true
}

// RGB565 expansion is bitwise. Split the lookup into two cache-resident
// halves, including the green bits that straddle the byte boundary.
var rgb565Low, rgb565High = func() (lo, hi [256]uint32) {
	for i := range lo {
		x := uint32(i)
		lo[i] = (x&31)<<3 | (x&31)>>2 | (x&0xe0)<<5
		hi[i] = (x&0xf8)<<16 | (x&0xe0)<<11 | (x&7)<<13 | (x&6)<<7
	}
	return
}()

func expand565(v uint16) uint32 {
	return rgb565Low[uint8(v)] | rgb565High[v>>8]
}

func expandTail(row, packed []uint32) {
	for x := range row {
		row[x] = expand565(uint16(packed[x>>1] >> ((x & 1) * 16)))
	}
}

func decodeCaptureFieldBGRX(
	base uintptr, format CaptureFormat, width, height int, palette *[256]uint32, dst []uint32,
) bool {
	if base == 0 || width <= 0 || width > kernels.CpuHdmiMaxSrcWidth || height <= 0 || len(dst) < width*height {
		return false
	}
	// Read each packed word from the uncached capture window once. Convert
	// from a cacheable row and replicate high bits for full-range RGB.
	if format == FormatRGB565 {
		var packed [(kernels.CpuHdmiMaxSrcWidth + 1) / 2]uint32
		n := (width + 1) / 2
		for y := 0; y < height; y++ {
			addr := uint64(base) + uint64(y)*CaptureStrideWords(format)*4
			copy(packed[:n], unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(addr)), n))
			row := dst[y*width : (y+1)*width]
			expandPacked(row, packed[:n])
		}
		return true
	}
	if format != FormatBGR888 {
		return decodeStridedCapture(base, CaptureStrideWords(format), format, width, height, palette, dst)
	}
	// Packed MiSTer fields live in an uncached window. Copy each active row
	// in bulk before unpacking, while its committed slot is still valid.
	var row [kernels.CpuHdmiMaxSrcWidth * 3]byte
	for y := 0; y < height; y++ {
		addr := uint64(base) + uint64(y)*CaptureStrideWordsBGR888*4
		copy(row[:width*3], unsafe.Slice((*byte)(kernels.ResolveCpuHdmiPointer(addr)), width*3))
		unpackBGR888(dst[y*width:(y+1)*width], row[:width*3])
	}
	return true
}

// The field weaver returns tightly packed rows, unlike the original slot.
func decodeStridedCapture(base uintptr, strideWords uint64, format CaptureFormat, width, height int, palette *[256]uint32, dst []uint32) bool {
	for y := 0; y < height; y++ {
		rowAddr := uint64(base) + uint64(y)*strideWords*4
		out := dst[y*width : (y+1)*width]
		switch format {
		case FormatBGR888:
			row := unsafe.Slice((*byte)(kernels.ResolveCpuHdmiPointer(rowAddr)), width*3)
			unpackBGR888(out, row)
		case FormatIndex8:
			if palette == nil {
				return false
			}
			packedWords := (width + 3) >> 2
			words := unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(rowAddr)), packedWords)
			for x := 0; x < width; x++ {
				word := words[x>>2]
				idx := byte(word >> ((x & 3) * 8))
				out[x] = palette[idx] & 0x00FFFFFF
			}
		case FormatRGB565:
			packedWords := (width + 1) >> 1
			words := unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(rowAddr)), packedWords)
			for x := 0; x < width; x++ {
				word := words[x>>1]
				v := uint16(word >> ((x & 1) * 16))
				r5 := (v >> 11) & 0x1F
				g6 := (v >> 5) & 0x3F
				b5 := v & 0x1F
				r := uint32((r5 << 3) | (r5 >> 2))
				g := uint32((g6 << 2) | (g6 >> 4))
				b := uint32((b5 << 3) | (b5 >> 2))
				out[x] = b | g<<8 | r<<16
			}
		default:
			words := unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(rowAddr)), width)
			for x := 0; x < width; x++ {
				out[x] = words[x] & 0x00FFFFFF
			}
		}
	}
	return true
}

func unpackBGR888(out []uint32, row []byte) {
	for x := 0; x < len(out); x++ {
		i := 3 * x
		out[x] = uint32(row[i]) | uint32(row[i+1])<<8 | uint32(row[i+2])<<16
	}
}
