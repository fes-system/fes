// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
)

type displayFrame struct {
	rgb []byte
	seq uint32
	err error
}

// Convert one committed BGRX slot to the display-frame RGB24 contract.
func copyDisplayed(output []byte, info Info, crop bool) displayFrame {
	if info.DisplayedSequence == 0 || info.State&(StateRevoked|StateUncertain|StatePending) != 0 || info.DisplayedSlot >= cpuhdmi.ScanoutSlotCount || len(output) < cpuhdmi.ScanoutSlotCount*cpuhdmi.ScanoutSlotBytes {
		return displayFrame{err: errors.New("scanout: no stable displayed frame")}
	}
	src := output[int(info.DisplayedSlot)*cpuhdmi.ScanoutSlotBytes:]
	rgb := make([]byte, cpuhdmi.OutWidth*cpuhdmi.OutHeight*3)
	width, left := cpuhdmi.OutWidth, 0
	if crop {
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
	return displayFrame{rgb: rgb, seq: info.DisplayedSequence}
}
