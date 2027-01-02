// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"strings"
)

func isM12LowerHexLen(s string, want int) bool {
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

func isM12AbsPath(p string) bool {
	return len(p) > 0 && len(p) <= 4095 && strings.HasPrefix(p, "/") && !strings.ContainsRune(p, 0)
}

func isM12ValidLibraryGameID(game string) bool {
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

func isValidNDSSaveBytes(v int64) bool {
	switch v {
	case 512, 8192, 65536, 262144, 524288, 1048576:
		return true
	default:
		return false
	}
}

func (e *Engine) ensureIdleForSpecializedLoadLocked() *ErrorPayload {
	if e.rebootRequired {
		return &ErrorPayload{
			Code:    "idle_failed",
			Message: "runtime requires reboot before loading another core",
			Phase:   "recovery",
		}
	}
	if e.state != "idle" || e.hasActiveBitmap {
		return &ErrorPayload{
			Code:    "busy",
			Message: "stop the active runtime session before loading a core",
			Phase:   "request",
		}
	}
	return nil
}

func (e *Engine) publishSpecializedLoadLocked(expectedPkgID string, pkg *ActivePackage, errPayload *ErrorPayload) Response {
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	if pkg == nil || pkg.PackageID != expectedPkgID {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "core_mismatch",
			Message: "specialized core backend did not return matching active package metadata",
			Phase:   "identity",
		})
	}
	copied := *pkg
	e.activePackage = &copied
	if copied.Descriptor.Core.ID != "" {
		core := copied.Descriptor.Core.ID
		e.activeCore = &core
	} else {
		e.activeCore = nil
	}
	e.activeInterfaces = nil
	e.mediaUnits = nil
	e.hasActiveBitmap = true
	e.specializedActive = true
	e.generation++
	e.state = "running_development"
	e.execution = "development"
	e.lastError = nil
	return e.snapshotLocked(nil)
}

// LoadDreamcastCore validates and dispatches load_dreamcast_core (ADR 0019 Stage 2b M12).
func (e *Engine) LoadDreamcastCore(ctx context.Context, req Request) Response {
	var files DreamcastLaunchFiles
	if req.ImagePath != "" {
		if req.BIOSPath != "" || req.GDIPath != "" || req.FlashPath != "" ||
			!isM12AbsPath(req.PackagePath) || !isM12LowerHexLen(req.PackageID, 64) || !isM12AbsPath(req.ImagePath) {
			return e.errorResponse("invalid_request", "invalid staged Dreamcast launch request", "request")
		}
		files.ImagePath = req.ImagePath
	} else {
		validGDI := req.GDIPath == "--no-disc" || isM12AbsPath(req.GDIPath)
		validFlash := req.FlashPath == "" || isM12AbsPath(req.FlashPath)
		if !isM12AbsPath(req.PackagePath) || !isM12LowerHexLen(req.PackageID, 64) ||
			!isM12AbsPath(req.BIOSPath) || !validGDI || !validFlash {
			return e.errorResponse("invalid_request", "invalid local Dreamcast launch request", "request")
		}
		files = DreamcastLaunchFiles{
			BIOSPath:  req.BIOSPath,
			GDIPath:   req.GDIPath,
			FlashPath: req.FlashPath,
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureIdleForSpecializedLoadLocked(); err != nil {
		return e.snapshotLocked(err)
	}
	if e.cfg.SpecializedCores == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "Dreamcast loader is unavailable", Phase: "compatibility"})
	}
	pkg, errPayload := e.cfg.SpecializedCores.LoadDreamcastCore(ctx, req.PackagePath, req.PackageID, files)
	return e.publishSpecializedLoadLocked(req.PackageID, pkg, errPayload)
}

// LoadNDSCore validates and dispatches load_nds_core (ADR 0019 Stage 2b M12).
func (e *Engine) LoadNDSCore(ctx context.Context, req Request) Response {
	if !isM12AbsPath(req.PackagePath) || !isM12LowerHexLen(req.PackageID, 64) ||
		!isM12AbsPath(req.ImagePath) || req.SaveBytes == nil || !isValidNDSSaveBytes(*req.SaveBytes) {
		return e.errorResponse("invalid_request", "invalid DS launch request", "request")
	}
	if (req.BIOS7Path == "") != (req.BIOS9Path == "") ||
		(req.BIOS7Path != "" && (!isM12AbsPath(req.BIOS7Path) || !isM12AbsPath(req.BIOS9Path))) ||
		(req.FirmwarePath != "" && !isM12AbsPath(req.FirmwarePath)) ||
		(req.DataRoot != "" && !isM12AbsPath(req.DataRoot)) {
		return e.errorResponse("invalid_request", "invalid DS system files or data root", "request")
	}
	if req.GameID != "" || req.DataRoot != "" {
		if req.DataRoot == "" || !isM12ValidLibraryGameID(req.GameID) {
			return e.errorResponse("invalid_request", "DS backup needs data_root and game_id", "request")
		}
	}
	files := NDSLaunchFiles{
		ImagePath:    req.ImagePath,
		SaveBytes:    uint32(*req.SaveBytes),
		FirmwarePath: req.FirmwarePath,
		BIOS7Path:    req.BIOS7Path,
		BIOS9Path:    req.BIOS9Path,
		DataRoot:     req.DataRoot,
		GameID:       req.GameID,
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureIdleForSpecializedLoadLocked(); err != nil {
		return e.snapshotLocked(err)
	}
	if e.cfg.SpecializedCores == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "DS loader is unavailable", Phase: "compatibility"})
	}
	pkg, errPayload := e.cfg.SpecializedCores.LoadNDSCore(ctx, req.PackagePath, req.PackageID, files)
	return e.publishSpecializedLoadLocked(req.PackageID, pkg, errPayload)
}

// LoadModel3Core validates and dispatches load_model3_core (ADR 0019 Stage 2b M12).
func (e *Engine) LoadModel3Core(ctx context.Context, req Request) Response {
	if !isM12AbsPath(req.PackagePath) || !isM12LowerHexLen(req.PackageID, 64) || !isM12AbsPath(req.ImagePath) {
		return e.errorResponse("invalid_request", "invalid Model 3 launch request", "request")
	}
	if req.DataRoot != "" && !isM12AbsPath(req.DataRoot) {
		return e.errorResponse("invalid_request", "invalid Model 3 data_root", "request")
	}
	if req.GameID != "" && !isM12ValidLibraryGameID(req.GameID) {
		return e.errorResponse("invalid_request", "invalid Model 3 game_id", "request")
	}
	files := Model3LaunchFiles{
		ImagePath: req.ImagePath,
		DataRoot:  req.DataRoot,
		GameID:    req.GameID,
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureIdleForSpecializedLoadLocked(); err != nil {
		return e.snapshotLocked(err)
	}
	if e.cfg.SpecializedCores == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "Model 3 loader is unavailable", Phase: "compatibility"})
	}
	pkg, errPayload := e.cfg.SpecializedCores.LoadModel3Core(ctx, req.PackagePath, req.PackageID, files)
	return e.publishSpecializedLoadLocked(req.PackageID, pkg, errPayload)
}

// DreamcastFramebuffer validates the active runtime/package/generation binding
// and returns the sealed PPM payload for dreamcast_framebuffer (ADR 0019 Stage 2b M12).
func (e *Engine) DreamcastFramebuffer(ctx context.Context, req Request) (Response, []byte) {
	if !isM12LowerHexLen(req.RuntimeInstance, 32) || !isM12LowerHexLen(req.PackageID, 64) || req.ExpectedGeneration == 0 {
		return e.errorResponse("invalid_request", "Dreamcast framebuffer needs the active runtime, package and generation", "request"), nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.InstanceID() != req.RuntimeInstance || e.activePackage == nil ||
		e.activePackage.PackageID != req.PackageID || req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "Dreamcast framebuffer binding mismatch", Phase: "request"}), nil
	}
	if e.cfg.SpecializedCores == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "Dreamcast framebuffer capture is unavailable", Phase: "compatibility"}), nil
	}
	ppm, errPayload := e.cfg.SpecializedCores.CaptureDreamcastFrame(ctx, req.RuntimeInstance, req.PackageID, req.ExpectedGeneration)
	if errPayload != nil {
		return e.snapshotLocked(errPayload), nil
	}
	if len(ppm) == 0 {
		return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: "could not seal Dreamcast field", Phase: "capture"}), nil
	}
	return e.snapshotLocked(nil), ppm
}

// StopDreamcast dispatches stop_dreamcast under e.mu and clears active session state (ADR 0019 Stage 2b M12).
func (e *Engine) StopDreamcast(ctx context.Context) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.SpecializedCores == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "Dreamcast stop is unavailable", Phase: "compatibility"})
	}
	if errPayload := e.cfg.SpecializedCores.StopDreamcast(ctx); errPayload != nil {
		e.state = "reboot_required"
		e.execution = "none"
		e.rebootRequired = true
		e.lastError = errPayload
		return e.snapshotLocked(errPayload)
	}
	e.hasActiveBitmap = false
	e.specializedActive = false
	e.activePackage = nil
	e.activeCore = nil
	e.activeInterfaces = nil
	e.mediaUnits = nil
	e.state = "idle"
	e.execution = "none"
	e.lastError = nil
	return e.snapshotLocked(nil)
}
