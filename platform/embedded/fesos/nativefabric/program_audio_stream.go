// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"

	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programAudioStream struct {
	service *ProgramService
}

func (a programAudioStream) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	return a.service.CaptureAudio(ctx, afterSeq)
}

type windowPCM1Source struct {
	window *hpswindow.Window
	slice  []byte
}

func (w windowPCM1Source) Slice() []byte { return w.slice }
func (w windowPCM1Source) Barrier() {
	if w.window != nil {
		w.window.Barrier()
	}
}

func (p *programService) ensureAudioTap() *audiotap.Tap {
	p.audioMu.Lock()
	defer p.audioMu.Unlock()
	if p.audioTap == nil {
		p.audioTap = audiotap.New(audiotap.Config{
			FIFOReader:   p.readFPGAAudioCapture,
			CoreMetaFunc: p.currentAudioCoreMeta,
		})
		if p.audioPCM1 != nil {
			p.audioTap.SetPCM1Source(p.audioPCM1)
		}
	}
	return p.audioTap
}

func (p *programService) attachAudioPCM1(win *hpswindow.Window) {
	if win == nil || win.Config().Span < audiotap.PCM1WindowOffset+audiotap.PCM1ViewBytes {
		return
	}
	slice, err := win.GrantSlice(audiotap.PCM1WindowOffset, audiotap.PCM1ViewBytes)
	if err != nil {
		return
	}
	src := windowPCM1Source{window: win, slice: slice}
	p.audioMu.Lock()
	p.audioPCM1 = src
	tap := p.audioTap
	p.audioMu.Unlock()
	if tap != nil {
		tap.SetPCM1Source(src)
	}
}

// clearAudioPCM1 synchronously detaches the PCM1 ring slice before the HPS
// window is quiesced and released.
func (p *programService) clearAudioPCM1() {
	p.audioMu.Lock()
	p.audioPCM1 = nil
	tap := p.audioTap
	p.audioMu.Unlock()
	if tap != nil {
		tap.ClearPCM1Source()
	}
}

func (p *programService) setMisterShellAudio(d *mistershell.Driver) {
	p.audioDriverMu.Lock()
	p.misterShellDriver = d
	p.audioDriverMu.Unlock()
}

// clearMisterShellAudio synchronously detaches the active MiSTer shell driver
// before control closure or bridge release so FIFO polls never run during teardown.
func (p *programService) clearMisterShellAudio() {
	p.audioDriverMu.Lock()
	p.misterShellDriver = nil
	p.audioDriverMu.Unlock()
}

func (p *programService) stopAudioTap() {
	p.clearMisterShellAudio()
	p.audioMu.Lock()
	p.audioPCM1 = nil
	tap := p.audioTap
	p.audioTap = nil
	p.audioMu.Unlock()
	if tap != nil {
		tap.ClearPCM1Source()
		tap.Stop()
	}
}

func (p *programService) readFPGAAudioCapture(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus) {
	p.viewMu.Lock()
	sess := p.prShellSession
	prActive := p.prShellActive && p.prShellRunning
	p.viewMu.Unlock()
	if sess != nil && prActive {
		return sess.ReadAudioCapturePCM(dst, clearFirst)
	}
	if !p.audioDriverMu.TryLock() {
		return 0, prshell.AudioCaptureBusy
	}
	defer p.audioDriverMu.Unlock()
	if p.misterShellDriver != nil {
		return p.misterShellDriver.ReadAudioCapturePCM(dst, clearFirst)
	}
	return 0, prshell.AudioCaptureUnavailable
}

func (p *programService) currentAudioCoreMeta() (string, string, uint64) {
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State == ProgramRunning {
		return p.view.Identity.CoreID, p.view.Identity.PackageID, p.view.Generation
	}
	if p.view.State == ProgramReady && p.prShellActive && p.prShellRunning {
		return p.prShellDesc.Core.ID, p.prShellPackageID, p.prShellGen
	}
	return "", "", 0
}

// CaptureAudio returns the next 48 kHz stereo s16le audio chunk from the
// service's non-blocking audio tap without taking s.state.operation.
func (s *ProgramService) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	if s == nil || s.state == nil {
		return protocol.CapturedAudio{}, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "audio capture is unavailable",
			Phase:   "capture",
		}
	}
	return s.state.ensureAudioTap().CaptureAudio(ctx, afterSeq)
}
