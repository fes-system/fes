// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programDisplayFrame struct {
	service     *ProgramService
	menuCapture agentapi.MenuFrameCapturer
}

func (p programDisplayFrame) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	return p.service.CaptureFrame(ctx, source, p.menuCapture)
}

func (p programDisplayFrame) CaptureFrameMonotonic(ctx context.Context, source string) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	return p.service.CaptureFrameMonotonic(ctx, source, p.menuCapture)
}

type displayFrameIdentity struct {
	coreID     string
	packageID  string
	generation uint64
	prShell    bool
	valid      bool
}

func (s *ProgramService) activeCpuHdmiWorker() *cpuhdmi.Worker {
	p := s.state
	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	p.cpuHdmi.mu.Unlock()
	return w
}

func (s *ProgramService) currentCpuHdmiIdentity() displayFrameIdentity {
	view := s.Status()
	if view.State == ProgramRunning {
		return displayFrameIdentity{
			coreID:     view.Identity.CoreID,
			packageID:  view.Identity.PackageID,
			generation: view.Generation,
			valid:      true,
		}
	}
	if view.State == ProgramReady {
		if desc, pkgID, _, gen, ok := s.prShellCoreStatus(); ok {
			return displayFrameIdentity{
				coreID:     desc.Core.ID,
				packageID:  pkgID,
				generation: gen,
				prShell:    true,
				valid:      true,
			}
		}
	}
	return displayFrameIdentity{}
}

func (s *ProgramService) captureFrameFromWorker(
	ctx context.Context,
	source string,
	w *cpuhdmi.Worker,
	before displayFrameIdentity,
	capture func(context.Context, string) (cpuhdmi.CapturedFrame, error),
) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	cf, err := capture(ctx, source)
	if err != nil {
		code := protocol.CodeUnavailable
		switch {
		case errors.Is(err, cpuhdmi.ErrCaptureBusy):
			code = protocol.CodeBusy
		case errors.Is(err, cpuhdmi.ErrCaptureInvalidSource):
			return protocol.CapturedFrame{}, 0, protocol.DisplayFrameRequestError(err.Error())
		}
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    code,
			Message: err.Error(),
			Phase:   "capture",
		}
	}
	afterID := s.currentCpuHdmiIdentity()
	afterW := s.activeCpuHdmiWorker()
	if afterW != w || !afterID.valid || afterID != before {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "active core changed during frame capture",
			Phase:   "capture",
		}
	}
	return protocolFrame(cf, before)
}

func protocolFrame(cf cpuhdmi.CapturedFrame, before displayFrameIdentity) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	return protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:        cf.Source,
			CaptureFormat: cf.CaptureFormat,
			PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
			Width:         cf.Width,
			Height:        cf.Height,
			Stride:        cf.Stride,
			Sequence:      cf.Sequence,
			CoreID:        before.coreID,
			PackageID:     before.packageID,
			Generation:    before.generation,
		},
		Data:        cf.RGB24,
		ContentType: "application/octet-stream",
	}, cf.MonotonicNS, nil
}

// A fes.core 2.0 machine can own HDMI directly. Hold its window across
// a single slot copy without opening or reconfiguring the display plane.
func (s *ProgramService) captureCoreFrame(ctx context.Context, view ProgramServiceStatus) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	p := s.state
	busy := func(reason string) (protocol.CapturedFrame, uint64, *protocol.APIError) {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{Code: protocol.CodeBusy, Message: reason, Phase: "capture"}
	}
	if ctx != nil && ctx.Err() != nil {
		return busy("native capture cancelled")
	}
	if !p.operation.TryLock() {
		return busy("native core operation in progress")
	}
	defer p.operation.Unlock()
	current := s.Status()
	if current.State != ProgramRunning || current.Generation != view.Generation || current.Identity != view.Identity {
		return busy("active core changed before capture")
	}
	p.viewMu.Lock()
	desc := p.activeDesc
	p.viewMu.Unlock()
	if !descriptorDeclaresInterface(desc, runtimeadmission.DE25NativeCaptureID) ||
		!descriptorDeclaresInterface(desc, runtimeadmission.DE25HPSWindowInterfaceID) {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code: protocol.CodeUnsupportedOperation, Message: "core does not declare native capture", Phase: "capture",
		}
	}
	if p.window == nil || p.window.Config().Generation != view.Generation {
		return busy("no capture window for the active generation")
	}
	slots, err := p.window.GrantSlice(cpuhdmi.CaptureWindowOffset, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)
	if err != nil {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "capture",
		}
	}
	reader := &de25CpuHdmiBackend{window: p.window, capSlice: slots}
	frame, err := cpuhdmi.CaptureNativeFrame(reader, reader.captureMapping())
	if err != nil {
		return busy(err.Error())
	}
	return protocolFrame(frame, displayFrameIdentity{coreID: view.Identity.CoreID,
		packageID: view.Identity.PackageID, generation: view.Generation, valid: true})
}

// CaptureFrame returns a read-only raw, display, or idle MENU RGB24 snapshot.
func (s *ProgramService) CaptureFrame(ctx context.Context, source string, menuCapture agentapi.MenuFrameCapturer) (protocol.CapturedFrame, *protocol.APIError) {
	frame, _, apiErr := s.CaptureFrameMonotonic(ctx, source, menuCapture)
	return frame, apiErr
}

// CaptureFrameMonotonic returns a read-only raw, display, or idle MENU RGB24
// snapshot paired with its capture-time monotonic nanosecond timestamp.
func (s *ProgramService) CaptureFrameMonotonic(ctx context.Context, source string, menuCapture agentapi.MenuFrameCapturer) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	if s == nil || s.state == nil {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "display frame capture is unavailable",
			Phase:   "capture",
		}
	}
	if source == "" {
		source = protocol.DisplayFrameSourceAuto
	}
	switch source {
	case protocol.DisplayFrameSourceAuto, protocol.DisplayFrameSourceRaw, protocol.DisplayFrameSourceDisplay:
	default:
		return protocol.CapturedFrame{}, 0, protocol.DisplayFrameRequestError("frame source must be auto, raw, or display")
	}

	w := s.activeCpuHdmiWorker()
	if w != nil && w.Status().State == "running" {
		beforeID := s.currentCpuHdmiIdentity()
		if !beforeID.valid || s.activeCpuHdmiWorker() != w {
			return protocol.CapturedFrame{}, 0, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: "core transition in progress",
				Phase:   "capture",
			}
		}
		return s.captureFrameFromWorker(ctx, source, w, beforeID, w.CaptureFrame)
	}

	view := s.Status()
	switch view.State {
	case ProgramLoading, ProgramReturning:
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "core transition in progress",
			Phase:   "capture",
		}
	case ProgramRunning:
		id := view.Identity
		if id.ProgrammingProfile == runtimeadmission.DE25CoreV2Profile && id.ABI == runtimeadmission.DE25CoreV2ABIID &&
			id.Major == 2 && id.Minor == 0 && source != protocol.DisplayFrameSourceDisplay {
			return s.captureCoreFrame(ctx, view)
		}
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "active core does not expose this capture source",
			Phase:   "capture",
		}
	case ProgramReady:
		if _, _, _, _, ok := s.prShellCoreStatus(); ok {
			return protocol.CapturedFrame{}, 0, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "active PR-shell persona does not run CPU-HDMI capture",
				Phase:   "capture",
			}
		}
		if menuCapture == nil {
			return protocol.CapturedFrame{}, 0, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "idle MENU frame capture is unavailable",
				Phase:   "capture",
			}
		}
		ctrl := agentapi.NewMenuDisplayFrameController(menuCapture)
		if monoCtrl, ok := ctrl.(agentapi.MonotonicDisplayFrameController); ok {
			return monoCtrl.CaptureFrameMonotonic(ctx, source)
		}
		f, apiErr := ctrl.CaptureFrame(ctx, source)
		return f, 0, apiErr
	default:
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "no active display or capture source",
			Phase:   "capture",
		}
	}
}
