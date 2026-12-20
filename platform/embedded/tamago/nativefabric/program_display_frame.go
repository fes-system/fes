// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/cpuhdmi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programDisplayFrame struct {
	service     *ProgramService
	menuCapture agentapi.MenuFrameCapturer
}

func (p programDisplayFrame) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	return p.service.CaptureFrame(ctx, source, p.menuCapture)
}

// CaptureFrame returns a read-only raw, display, or idle MENU RGB24 snapshot
// without taking the program lifecycle mutex (s.state.operation).
func (s *ProgramService) CaptureFrame(ctx context.Context, source string, menuCapture agentapi.MenuFrameCapturer) (protocol.CapturedFrame, *protocol.APIError) {
	if s == nil || s.state == nil {
		return protocol.CapturedFrame{}, &protocol.APIError{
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
		return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError("frame source must be auto, raw, or display")
	}

	p := s.state
	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	p.cpuHdmi.mu.Unlock()
	if w != nil && w.Status().State == "running" {
		cf, err := w.CaptureFrame(ctx, source)
		if err != nil {
			code := protocol.CodeUnavailable
			switch {
			case errors.Is(err, cpuhdmi.ErrCaptureBusy):
				code = protocol.CodeBusy
			case errors.Is(err, cpuhdmi.ErrCaptureInvalidSource):
				return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError(err.Error())
			}
			return protocol.CapturedFrame{}, &protocol.APIError{
				Code:    code,
				Message: err.Error(),
				Phase:   "capture",
			}
		}
		out := protocol.CapturedFrame{
			Meta: protocol.DisplayFrameMetadata{
				Source:        cf.Source,
				CaptureFormat: cf.CaptureFormat,
				PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
				Width:         cf.Width,
				Height:        cf.Height,
				Stride:        cf.Stride,
				Sequence:      cf.Sequence,
			},
			Data:        cf.RGB24,
			ContentType: "application/octet-stream",
		}
		view := s.Status()
		if view.State == ProgramRunning {
			out.Meta.CoreID = view.Identity.CoreID
			out.Meta.PackageID = view.Identity.PackageID
			out.Meta.Generation = view.Generation
		} else if desc, pkgID, _, gen, ok := s.prShellCoreStatus(); ok {
			out.Meta.CoreID = desc.Core.ID
			out.Meta.PackageID = pkgID
			out.Meta.Generation = gen
		}
		return out, nil
	}

	view := s.Status()
	switch view.State {
	case ProgramLoading, ProgramReturning:
		return protocol.CapturedFrame{}, &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "core transition in progress",
			Phase:   "capture",
		}
	case ProgramRunning:
		return protocol.CapturedFrame{}, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "active core does not run CPU-HDMI capture",
			Phase:   "capture",
		}
	case ProgramReady:
		if _, _, _, _, ok := s.prShellCoreStatus(); ok {
			return protocol.CapturedFrame{}, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "active PR-shell persona does not run CPU-HDMI capture",
				Phase:   "capture",
			}
		}
		if menuCapture == nil {
			return protocol.CapturedFrame{}, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "idle MENU frame capture is unavailable",
				Phase:   "capture",
			}
		}
		return agentapi.NewMenuDisplayFrameController(menuCapture).CaptureFrame(ctx, source)
	default:
		return protocol.CapturedFrame{}, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "no active display or capture source",
			Phase:   "capture",
		}
	}
}
