// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"image"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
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

func (p *arcadePicture) snapshot(src uintptr, stride uint64, width, height int, format CaptureFormat, palette *[256]uint32) bool {
	if width < 1 || height < 1 || width > smp.CpuHdmiMaxSrcWidth || height > smp.CpuHdmiMaxSrcHeight {
		return false
	}
	n := width * height
	if cap(p.input) < n {
		p.input = make([]uint32, n)
	}
	return decodeStridedCapture(src, stride, format, width, height, palette, p.input[:n])
}

func (p *arcadePicture) orient(width, height int, turn uint8) bool {
	w, h := width, height
	if turn != 4 {
		w, h = height, width
	}
	if w > smp.CpuHdmiMaxSrcWidth || h > smp.CpuHdmiMaxSrcHeight {
		return false
	}
	n := width * height
	if cap(p.output) < n {
		p.output = make([]uint32, n)
		smp.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&p.output[0]), uintptr(n)*4)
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
	p.source = uintptr(unsafe.Pointer(&p.output[0]))
	p.stride, p.width, p.height = uint64(w), w, h
	return true
}
