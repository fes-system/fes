// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
)

type displayFrame struct {
	bgrx []byte
	crop bool
	seq  uint32
	err  error
}

// Snapshot the latched slot while publication is excluded. Bulk reads avoid
// three separate uncached bus transactions per pixel on the DMA mapping.
func copyDisplayed(output []byte, info Info, crop bool) displayFrame {
	if info.DisplayedSequence == 0 || info.State&(StateRevoked|StateUncertain|StatePending) != 0 || info.DisplayedSlot >= cpuhdmi.ScanoutSlotCount || len(output) < cpuhdmi.ScanoutSlotCount*cpuhdmi.ScanoutSlotBytes {
		return displayFrame{err: errors.New("scanout: no stable displayed frame")}
	}
	src := output[int(info.DisplayedSlot)*cpuhdmi.ScanoutSlotBytes:]
	width := cpuhdmi.OutWidth
	if crop {
		width = cpuhdmi.PictureWidth
	}
	pixels := make([]byte, width*cpuhdmi.OutHeight*4)
	copy(pixels, src[:len(pixels)])
	return displayFrame{bgrx: pixels, crop: crop, seq: info.DisplayedSequence}
}

// Convert from private memory after releasing the scanout lock.
func (f displayFrame) rgb24() []byte {
	if f.err != nil {
		return nil
	}
	src := f.bgrx
	rgb := make([]byte, cpuhdmi.OutWidth*cpuhdmi.OutHeight*3)
	width, left := cpuhdmi.OutWidth, 0
	if f.crop {
		width, left = cpuhdmi.PictureWidth, cpuhdmi.PictureLeft
	}
	for y := 0; y < cpuhdmi.OutHeight; y++ {
		dst := rgb[(y*cpuhdmi.OutWidth+left)*3:]
		for x := 0; x < width; x++ {
			dst[0], dst[1], dst[2] = src[2], src[1], src[0]
			dst = dst[3:]
			src = src[4:]
		}
	}
	return rgb
}
