// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	stdimage "image"

	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A core that takes its game after its load stands with a black picture until
// the media stream completes (20 s and more for a large cartridge). Mirroring
// DE25 Linux (#2060), keep the menu's last non-black frame over the core load
// and show it as an opaque CPU HDMI overlay during the first media stream of
// that load. Nothing here may ever fail a launch.
func (p *programService) recordLoadingMenuFrame(frame *stdimage.RGBA) {
	if p == nil {
		return
	}
	p.loadingMu.Lock()
	p.loadingLastFrame = frame
	p.loadingMu.Unlock()
}

func (p *programService) clearLoadingPicture() {
	if p == nil {
		return
	}
	p.loadingMu.Lock()
	p.loadingPicture = nil
	p.loadingMu.Unlock()
}

func (p *programService) keepLoadingPicture(desc corepackage.Descriptor) {
	if p == nil {
		return
	}
	p.loadingMu.Lock()
	p.loadingPicture = nil
	src := p.loadingLastFrame
	p.loadingMu.Unlock()

	if !hasDE25CaptureInterface(desc) || !descriptorDeclaresInterface(desc, protocol.MediaStreamInterface().ID) {
		return
	}
	if validateOverlayFrame(src) != nil {
		return
	}

	const bytesNeeded = cpuhdmi.OutWidth * cpuhdmi.OutHeight * 4
	pix := make([]uint8, bytesNeeded)
	hasColor := false
	for i := 0; i < bytesNeeded; i += 4 {
		r, g, b := src.Pix[i], src.Pix[i+1], src.Pix[i+2]
		if r != 0 || g != 0 || b != 0 {
			hasColor = true
		}
		pix[i] = r
		pix[i+1] = g
		pix[i+2] = b
		pix[i+3] = 0xff
	}
	if !hasColor {
		return
	}
	pic := &stdimage.RGBA{
		Pix:    pix,
		Stride: cpuhdmi.OutWidth * 4,
		Rect:   stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight),
	}
	p.loadingMu.Lock()
	p.loadingPicture = pic
	p.loadingMu.Unlock()
}

// showLoadingPicture publishes the saved loading box once for the first media
// stream after a core load. It never holds cpuHdmi.mu across the transfer.
func (s *ProgramService) showLoadingPicture() bool {
	if s == nil || s.state == nil {
		return false
	}
	p := s.state
	p.loadingMu.Lock()
	pic := p.loadingPicture
	p.loadingPicture = nil
	p.loadingMu.Unlock()
	if pic == nil {
		return false
	}
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	w := p.cpuHdmi.worker
	if w == nil || w.Status().State != "running" || p.cpuHdmi.hasOverlay {
		return false
	}
	if err := p.presentOverlayLocked(pic, stdimage.Rectangle{}); err != nil {
		return false
	}
	p.cpuHdmi.loadingOverlayShown = true
	return true
}

// hideLoadingPicture removes the loading box overlay only if it is still the
// overlay being shown (so a real Tenfoot session-display frame is preserved).
func (s *ProgramService) hideLoadingPicture() {
	if s == nil || s.state == nil {
		return
	}
	p := s.state
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	if !p.cpuHdmi.loadingOverlayShown {
		return
	}
	p.cpuHdmi.forgetOverlayLocked()
	if p.cpuHdmi.worker != nil {
		p.cpuHdmi.worker.SetOverlay(nil)
	}
}
