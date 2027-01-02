// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	rag "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (e *Engine) menuPrepDeadline() time.Duration {
	if e.cfg.MenuFramePrepTimeout > 0 {
		return e.cfg.MenuFramePrepTimeout
	}
	return menuFramePrepDeadline
}

func isM11LowerHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < want; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isM11AbsPath(p string) bool {
	return len(p) > 0 && len(p) <= 4095 && strings.HasPrefix(p, "/") && !strings.ContainsRune(p, 0)
}

func isValidLibraryGameID(game string) bool {
	if len(game) == 0 || len(game) > 256 || game[0] == '-' || game[len(game)-1] == '-' {
		return false
	}
	hyphen := false
	for i := 0; i < len(game); i++ {
		c := game[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
		if c == '-' && hyphen {
			return false
		}
		hyphen = c == '-'
	}
	return true
}

func isValidPersonaName(persona string) bool {
	if len(persona) == 0 || len(persona) > 128 {
		return false
	}
	for i := 0; i < len(persona); i++ {
		c := persona[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// HandleNativeCapture validates and dispatches native_capture_{start,status,stop,abort} (ADR 0019 Stage 2b M11).
func (e *Engine) HandleNativeCapture(ctx context.Context, req Request) Response {
	action := strings.TrimPrefix(req.Operation, "native_capture_")
	if !isM11LowerHexLen(req.RuntimeInstance, 32) || !isM11LowerHexLen(req.CaptureID, 64) ||
		!isM11LowerHexLen(req.PackageID, 64) || req.CoreGeneration == 0 {
		return e.errorResponse("invalid_request", "invalid native capture binding", "request")
	}
	out := NativeCaptureRequest{
		Action:     action,
		CaptureID:  req.CaptureID,
		PackageID:  req.PackageID,
		Generation: req.CoreGeneration,
		Instance:   req.RuntimeInstance,
	}
	if action == "start" {
		if !isM11LowerHexLen(req.Ticket, 64) || req.Address == "" || req.Port == 0 {
			return e.errorResponse("invalid_request", "invalid native capture endpoint", "request")
		}
		out.Address = req.Address
		out.Port = req.Port
		out.Ticket = req.Ticket
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.InstanceID() != req.RuntimeInstance || req.CoreGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "native capture binding mismatch", Phase: "request"})
	}
	if e.cfg.NativeCapture == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "native capture is unavailable", Phase: "compatibility"})
	}
	receipt, errPayload := e.cfg.NativeCapture.HandleNativeCapture(ctx, out)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.CaptureID = receipt.CaptureID
	resp.CaptureState = receipt.CaptureState
	resp.CaptureError = receipt.CaptureError
	return resp
}

// HandleCPUHDMI validates and dispatches cpu_hdmi_{start,status,stop} (ADR 0019 Stage 2b M11).
func (e *Engine) HandleCPUHDMI(ctx context.Context, req Request) Response {
	var opts CPUHDMIStartOptions
	if req.Operation == "cpu_hdmi_start" {
		switch req.Scale {
		case "", "nearest", "bilinear":
			opts.Scale = req.Scale
		default:
			return e.errorResponse("invalid_request", "cpu_hdmi scale must be nearest or bilinear", "request")
		}
		switch req.Mode {
		case "", "frame", "stripe", "beam":
			opts.Mode = req.Mode
		default:
			return e.errorResponse("invalid_request", "cpu_hdmi mode must be frame, stripe, or beam", "request")
		}
		if req.Stripes != nil {
			if *req.Stripes < 1 || *req.Stripes > 16 {
				return e.errorResponse("invalid_request", "cpu_hdmi stripes must be an integer in 1..16", "request")
			}
			opts.Stripes = uint32(*req.Stripes)
		}
		switch req.CRT {
		case "", "none", "scanlines", "grille", "shadow_mask", "crt_full":
			opts.CRT = req.CRT
		default:
			return e.errorResponse("invalid_request", "cpu_hdmi crt must be none, scanlines, grille, shadow_mask, or crt_full", "request")
		}
		if req.CPU != nil {
			if *req.CPU < 0 || *req.CPU > 63 {
				return e.errorResponse("invalid_request", "cpu_hdmi cpu must be an integer in 0..63", "request")
			}
			opts.CPU = int(*req.CPU)
			opts.HasCPU = true
		}
		if req.Realtime != nil {
			opts.Realtime = *req.Realtime
		}
		if req.PollUS != nil {
			if *req.PollUS < 10 || *req.PollUS > 5000 {
				return e.errorResponse("invalid_request", "cpu_hdmi poll_us must be an integer in 10..5000", "request")
			}
			opts.PollUS = uint32(*req.PollUS)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if session, ok := e.arcadeDisplay.(interface{ Presenter() *cpuhdmi.Worker }); ok {
		w := session.Presenter()
		var err error
		switch req.Operation {
		case "cpu_hdmi_start":
			settings := protocol.CpuHdmiRequest{Action: "start", Mode: opts.Mode, Scale: opts.Scale, CRT: opts.CRT, Stripes: opts.Stripes, PollUS: opts.PollUS, Realtime: req.Realtime}
			if opts.HasCPU {
				settings.CPU = &opts.CPU
			}
			cfg, parseErr := cpuhdmi.ConfigFromRequest(settings)
			if parseErr != nil {
				return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: parseErr.Error(), Phase: "request"})
			}
			if !opts.HasCPU {
				cfg.CPU = -1
			}
			err = w.Start(ctx, cfg)
		case "cpu_hdmi_stop":
			err = w.Stop(ctx)
		}
		if err != nil {
			return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "display"})
		}
		resp := e.snapshotLocked(nil)
		st := cpuhdmi.ProtocolStatus(w.Status())
		resp.CPUHDMI = &st
		return resp
	}
	if e.cfg.CPUHDMI == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "cpu_hdmi is unavailable", Phase: "compatibility"})
	}
	var (
		st         *protocol.CpuHdmiStatus
		errPayload *ErrorPayload
	)
	switch req.Operation {
	case "cpu_hdmi_start":
		st, errPayload = e.cfg.CPUHDMI.StartCPUHDMI(ctx, opts)
	case "cpu_hdmi_status":
		st, errPayload = e.cfg.CPUHDMI.CPUHDMIStatus(ctx)
	default:
		st, errPayload = e.cfg.CPUHDMI.StopCPUHDMI(ctx)
	}
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.CPUHDMI = st
	return resp
}

// HandleHDMIPRShell validates and dispatches hdmi_pr_shell_* RPCs (ADR 0019 Stage 2b M11).
func (e *Engine) HandleHDMIPRShell(ctx context.Context, req Request) Response {
	action := strings.TrimPrefix(req.Operation, "hdmi_pr_shell_")
	out := HDMIPRShellRequest{Action: action}
	switch action {
	case "start":
		if req.BundlePath != "" {
			if !isM11AbsPath(req.BundlePath) {
				return e.errorResponse("invalid_request", "hdmi_pr_shell_start requires a valid bundle_path", "request")
			}
			out.BundlePath = req.BundlePath
		}
		if req.PackageID != "" {
			if !isM11LowerHexLen(req.PackageID, 64) {
				return e.errorResponse("invalid_request", "hdmi_pr_shell_start requires a valid package_id", "request")
			}
			out.PackageID = req.PackageID
		}
		if out.BundlePath == "" && out.PackageID == "" {
			return e.errorResponse("invalid_request", "hdmi_pr_shell_start requires bundle_path or package_id", "request")
		}
	case "switch":
		if !isValidPersonaName(req.Persona) {
			return e.errorResponse("invalid_request", "hdmi_pr_shell_switch requires a valid persona", "request")
		}
		if req.FirmwarePath != "" && !isM11AbsPath(req.FirmwarePath) {
			return e.errorResponse("invalid_request", "hdmi_pr_shell_switch requires a valid firmware_path", "request")
		}
		hasATADisk := len(req.ATADisk) > 0 && string(req.ATADisk) != "null"
		hasGameID := req.GameID != ""
		if hasATADisk != hasGameID {
			return e.errorResponse("invalid_request", "hdmi_pr_shell_switch requires both game_id and ata_disk", "request")
		}
		if hasGameID && !isValidLibraryGameID(req.GameID) {
			return e.errorResponse("invalid_request", "invalid hard-disk game identity", "request")
		}
		out.Persona = req.Persona
		out.FirmwarePath = req.FirmwarePath
		out.GameID = req.GameID
		if hasATADisk {
			out.ATADisk = append([]byte(nil), req.ATADisk...)
		}
		if req.RequiresHPSWindow != nil {
			out.RequiresHPSWindow = *req.RequiresHPSWindow
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.HDMIPRShell == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "hdmi_pr_shell is unavailable", Phase: "compatibility"})
	}
	st, errPayload := e.cfg.HDMIPRShell.HandleHDMIPRShell(ctx, out)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.HDMIPRShell = st
	return resp
}

// ConfigureMenu validates and dispatches configure_menu (ADR 0019 Stage 2b M11).
func (e *Engine) ConfigureMenu(ctx context.Context, req Request) Response {
	if !isM11AbsPath(req.PackagePath) || !isM11LowerHexLen(req.PackageID, 64) {
		return e.errorResponse("invalid_request", "invalid menu package request", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "menu display is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.MenuDisplay.ConfigureMenu(ctx, req.PackagePath, req.PackageID))
}

// MenuFrameGrant validates and dispatches menu_frame_grant (ADR 0019 Stage 2b M11).
func (e *Engine) MenuFrameGrant(ctx context.Context, req Request) Response {
	if req.ExpectedGeneration == 0 {
		return e.errorResponse("invalid_request", "menu frame needs a nonzero generation", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "menu generation mismatch", Phase: "request"})
	}
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "menu display is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.MenuDisplay.MenuFrameGrant(ctx, req.ExpectedGeneration, req.FrameMapping))
}

// MenuFrameBegin validates and dispatches menu_frame_begin (ADR 0019 Stage 2b M11).
func (e *Engine) MenuFrameBegin(ctx context.Context, req Request) Response {
	resp, prep := e.BeginMenuFrame(ctx, req)
	if prep != nil {
		prep.Abort()
	}
	return resp
}

// BeginMenuFrame opens a connection-scoped frame preparation for menu_frame_begin
// followed by menu_frame_commit on the same Unix socket connection.
func (e *Engine) BeginMenuFrame(ctx context.Context, req Request) (Response, MenuFramePreparation) {
	if req.ExpectedGeneration == 0 {
		return e.errorResponse("invalid_request", "menu frame needs a nonzero generation", "request"), nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "menu generation mismatch", Phase: "request"}), nil
	}
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "menu display is unavailable", Phase: "compatibility"}), nil
	}
	prep, errPayload := e.cfg.MenuDisplay.MenuFrameBegin(ctx, req.ExpectedGeneration)
	if errPayload != nil {
		return e.snapshotLocked(errPayload), nil
	}
	if prep == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: "menu frame begin returned no preparation", Phase: "display"}), nil
	}
	reply := prep.Reply()
	resp := e.snapshotLocked(nil)
	resp.MenuFrame = &reply
	return resp, prep
}

// CommitPreparedMenuFrame validates and commits a frame preparation opened by BeginMenuFrame.
func (e *Engine) CommitPreparedMenuFrame(ctx context.Context, expectedGen uint64, prep MenuFramePreparation, req Request) Response {
	if req.Generation == 0 || req.Slot == nil || *req.Slot < 0 || *req.Slot >= int64(rag.FesApplicationMenuSlotCount) {
		return e.errorResponse("invalid_request", "menu commit needs a nonzero generation and a slot", "request")
	}
	if req.Generation != expectedGen {
		return e.errorResponse("stale_revision", "menu commit generation does not match begin", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.Generation != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "menu generation mismatch", Phase: "request"})
	}
	reply, errPayload := prep.Commit(ctx, req.Generation, uint8(*req.Slot))
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.MenuFrame = &reply
	return resp
}

// MenuFrameCommit validates and dispatches menu_frame_commit (ADR 0019 Stage 2b M11).
func (e *Engine) MenuFrameCommit(ctx context.Context, req Request) Response {
	if req.Generation == 0 || req.Slot == nil || *req.Slot < 0 || *req.Slot >= int64(rag.FesApplicationMenuSlotCount) {
		return e.errorResponse("invalid_request", "menu commit needs a nonzero generation and a slot", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.Generation != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "menu generation mismatch", Phase: "request"})
	}
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "menu display is unavailable", Phase: "compatibility"})
	}
	reply, errPayload := e.cfg.MenuDisplay.MenuFrameCommit(ctx, req.Generation, uint8(*req.Slot))
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.MenuFrame = &reply
	return resp
}

// MenuAudio decodes base64 s16le stereo PCM (1..2048 frames) and forwards to MenuDisplay (ADR 0019 Stage 2b M11).
func (e *Engine) MenuAudio(ctx context.Context, req Request) Response {
	if req.PCMB64 == "" {
		return e.errorResponse("invalid_request", "menu_audio pcm_b64 is not valid base64", "request")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(req.PCMB64)
	if err != nil {
		return e.errorResponse("invalid_request", "menu_audio pcm_b64 is not valid base64", "request")
	}
	if len(raw) < 4 || len(raw) > 8192 || len(raw)%4 != 0 {
		return e.errorResponse("invalid_request", "menu_audio pcm_b64 must contain 1..2048 stereo 16-bit frames", "request")
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "menu audio is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.MenuDisplay.MenuAudio(ctx, pcm))
}

// SessionDisplay validates visibility/focus binding and forwards to MenuDisplay (ADR 0019 Stage 2b M11).
func (e *Engine) SessionDisplay(ctx context.Context, req Request) Response {
	if !isM11LowerHexLen(req.ExpectedPackageID, 64) || req.ExpectedGeneration == 0 ||
		req.Visible == nil || (req.Focus != "machine" && req.Focus != "launcher") ||
		(req.Focus == "launcher" && !*req.Visible) {
		return e.errorResponse("invalid_request", "invalid session display binding, visibility or focus", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activePackage == nil || e.activePackage.PackageID != req.ExpectedPackageID || req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "session display binding mismatch", Phase: "request"})
	}
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "session display is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.MenuDisplay.SessionDisplay(ctx, req.ExpectedPackageID, req.ExpectedGeneration, *req.Visible, req.Focus == "launcher"))
}

// DisplayRefresh validates refresh_hz (50 or 60) and forwards to MenuDisplay (ADR 0019 Stage 2b M11).
func (e *Engine) DisplayRefresh(ctx context.Context, req Request) Response {
	if req.RefreshHZ == nil || (*req.RefreshHZ != 50 && *req.RefreshHZ != 60) {
		return e.errorResponse("invalid_request", "display_refresh refresh_hz must be 50 or 60", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.MenuDisplay == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "display refresh is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.MenuDisplay.DisplayRefresh(ctx, uint32(*req.RefreshHZ)))
}
