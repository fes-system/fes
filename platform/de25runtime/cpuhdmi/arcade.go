// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"image"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

// A quarter turn exchanges the axes of the shell's 4:3 picture. The
// overlay and input coordinates stay in the original HDMI coordinate space.
var portraitPicture = image.Rect((OutWidth-PictureHeight*3/4)/2, 0, (OutWidth+PictureHeight*3/4)/2, PictureHeight)

// arcadePicture holds only the work space of a game that actually turns.
// Source pixels are decoded before rotation, the normal scaler then handles
// filtering, overlays and scanout. Never write into a live capture slot.
type arcadePicture struct {
	input, output []uint32
	source        uintptr
	stride        uint64
	width, height int
}

// Copy the active words in bulk from the non-cacheable FPGA window. Reading
// BGR888 one byte at a time can take longer than the producer keeps a slot.
// The output scratch is free until we have decoded this snapshot.
func (p *arcadePicture) snapshot(src uintptr, stride uint64, width, height int, format CaptureFormat) bool {
	if width < 1 || height < 1 || width > kernels.CpuHdmiMaxSrcWidth || height > kernels.CpuHdmiMaxSrcHeight {
		return false
	}
	rowWords := width
	switch format {
	case FormatBGR888:
		rowWords = (width*3 + 3) / 4
	case FormatRGB565:
		rowWords = (width + 1) / 2
	case FormatIndex8:
		rowWords = (width + 3) / 4
	case FormatBGRX8888:
	default:
		return false
	}
	if src == 0 || uint64(rowWords) > stride {
		return false
	}
	n := width * height
	if cap(p.output) < n {
		p.close()
		p.output = make([]uint32, n)
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&p.output[0]), uintptr(n)*4)
	}
	if cap(p.input) < n {
		p.input = make([]uint32, n)
	}
	dst := p.output
	if format == FormatRGB565 {
		dst = p.input
	}
	for y := 0; y < height; y++ {
		addr := uint64(src) + uint64(y)*stride*4
		row := unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(addr)), rowWords)
		copy(dst[y*rowWords:(y+1)*rowWords], row)
	}
	p.source = uintptr(unsafe.Pointer(&p.output[0]))
	p.stride = uint64(rowWords)
	return true
}

func (p *arcadePicture) orient(width, height int, turn uint8, format CaptureFormat, palette *[256]uint32) bool {
	w, h := width, height
	if turn != 4 {
		w, h = height, width
	}
	if w > kernels.CpuHdmiMaxSrcWidth || h > kernels.CpuHdmiMaxSrcHeight {
		return false
	}
	n := width * height
	if format == FormatRGB565 {
		p.rotate565(width, height, turn)
		p.stride, p.width, p.height = uint64(w), w, h
		return true
	}
	if !decodeStridedCapture(p.source, p.stride, format, width, height, palette, p.input[:n]) {
		return false
	}
	// A complete output row is contiguous even for quarter turns.
	for y := 0; y < h; y++ {
		row := p.output[y*w : (y+1)*w]
		index, step := (height-1)*width+y, -width // clockwise
		switch turn {
		case 3:
			index, step = width-1-y, width
		case 4:
			index, step = n-1-y*width, -1
		}
		for x := range row {
			row[x] = p.input[index]
			index += step
		}
	}
	p.stride, p.width, p.height = uint64(w), w, h
	return true
}

func (p *arcadePicture) close() {
	if len(p.output) > 0 {
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&p.output[0]))
	}
}

// Each packed input word supplies a pair of rows in the rotated output.
// Expand both together, avoiding a full-size intermediate BGRX image.
func (p *arcadePicture) rotate565(width, height int, turn uint8) {
	stride := int(p.stride)
	if turn == 4 {
		for y := 0; y < height; y++ {
			row := p.input[y*stride : (y+1)*stride]
			end := (height - y) * width
			for x := 0; x < width; x++ {
				p.output[end-1-x] = expand565(uint16(row[x>>1] >> ((x & 1) * 16)))
			}
		}
		return
	}
	for x := 0; x < width; x += 2 {
		a, b := x, x+1
		start, step := (height-1)*stride+x/2, -stride
		if turn == 3 {
			a, b = width-1-x, width-2-x
			start, step = x/2, stride
		}
		first := p.output[a*height : (a+1)*height]
		if x+1 == width {
			for i := range first {
				first[i] = expand565(uint16(p.input[start]))
				start += step
			}
			break
		}
		second := p.output[b*height : (b+1)*height]
		for i := range first {
			pair := p.input[start]
			start += step
			first[i] = expand565(uint16(pair))
			second[i] = expand565(uint16(pair >> 16))
		}
	}
}
