// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"fmt"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"golang.org/x/sys/unix"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SetFrameTap installs or replaces the Engine's FrameCapturer safely under e.mu.
func (e *Engine) SetFrameTap(tap FrameCapturer) {
	e.mu.Lock()
	e.cfg.FrameTap = tap
	e.mu.Unlock()
}

// CaptureFrame captures one bounded RGB24 frame and returns its Protocol-2
// metadata alongside the raw pixel payload.
func (e *Engine) CaptureFrame(ctx context.Context, req Request) (Response, []byte) {
	source := req.Source
	if source == "" {
		source = "auto"
	}
	if source != "auto" && source != "raw" && source != "display" {
		return e.errorResponse("invalid_request", "capture_frame source must be auto, raw, or display", "request"), nil
	}
	e.mu.Lock()
	tap := e.cfg.FrameTap
	if tap == nil && source != "raw" && e.activePackage != nil {
		if reader, ok := e.arcadeDisplay.(interface {
			CaptureDisplay(context.Context) ([]byte, uint32, error)
		}); ok {
			// Keep the frame bound to its generation during capture.
			defer e.mu.Unlock()
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			pixels, seq, err := reader.CaptureDisplay(ctx)
			if err != nil || len(pixels) != cpuhdmi.OutWidth*cpuhdmi.OutHeight*3 || seq == 0 {
				return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: "no displayed frame", Phase: "capture"}), nil
			}
			var now unix.Timespec
			_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &now)
			resp := e.snapshotLocked(nil)
			resp.FrameCapture = &FrameCapture{Source: "display", CaptureFormat: "bgrx8888", PixelFormat: "rgb24", Width: cpuhdmi.OutWidth, Height: cpuhdmi.OutHeight, Stride: cpuhdmi.OutWidth * 3, Sequence: seq, MonotonicNS: uint64(now.Nano()), ByteCount: len(pixels)}
			return resp, pixels
		}
	}
	e.mu.Unlock()
	if tap == nil {
		return e.errorResponse("unsupported_interface", "frame capture is unavailable", "capture"), nil
	}
	meta, payload, capErr := tap.CaptureFrame(ctx, source)
	if capErr != nil {
		return e.errorResponse(capErr.Code, capErr.Message, capErr.Phase), nil
	}
	if meta.PixelFormat == "" {
		meta.PixelFormat = "rgb24"
	}
	meta.ByteCount = len(payload)
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.FrameCapture = &meta
	return resp, payload
}

// DisplayEDID returns the current sink EDID status and bytes (when complete).
func (e *Engine) DisplayEDID(ctx context.Context) Response {
	e.mu.Lock()
	reader := e.cfg.ReadEDID
	e.mu.Unlock()
	if reader == nil {
		return e.errorResponse("unsupported_interface", "display EDID is unavailable", "request")
	}
	edid, err := reader(ctx)
	if err != nil {
		return e.errorResponse("io_failed", fmt.Sprintf("read display EDID: %v", err), "request")
	}
	switch edid.Result {
	case "reading", "complete", "none", "no_acknowledge":
	default:
		return e.errorResponse("io_failed", fmt.Sprintf("invalid display EDID result %q", edid.Result), "request")
	}
	if edid.Result != "complete" {
		edid.EDIDHex = ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.DisplayEDID = &edid
	return resp
}

// InsertMedia validates the active binding, unit, path, and size and rejects
// insert_media for MiSTer shell cores (which have no unit media slot API).
func (e *Engine) InsertMedia(ctx context.Context, req Request) Response {
	_ = ctx
	if req.Unit > protocol.AtapiCdUnit || !validMediaPath(req.Path) || req.Size <= 0 {
		return e.errorResponse("invalid_request", "invalid media unit path or size", "request")
	}
	if req.Unit == protocol.AtapiCdUnit && !protocol.AdmitAtapiCdSize(req.Size) {
		return e.errorResponse("invalid_request", "invalid ATAPI CD media size", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "request"); err != nil {
		return e.snapshotLocked(err)
	}
	return e.snapshotLocked(&ErrorPayload{
		Code:    "unsupported_interface",
		Message: "MiSTer shell cores do not support unit media insertion via insert_media",
		Phase:   "request",
	})
}

// EjectMedia validates the active binding and unit and rejects eject_media for
// MiSTer shell cores (which have no unit media slot API).
func (e *Engine) EjectMedia(ctx context.Context, req Request) Response {
	_ = ctx
	if req.Unit > protocol.AtapiCdUnit {
		return e.errorResponse("invalid_request", "invalid media unit binding", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "request"); err != nil {
		return e.snapshotLocked(err)
	}
	return e.snapshotLocked(&ErrorPayload{
		Code:    "unsupported_interface",
		Message: "MiSTer shell cores do not support unit media ejection via eject_media",
		Phase:   "request",
	})
}
