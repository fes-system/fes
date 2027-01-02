// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"strings"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isValidAbsPath(p string) bool {
	return len(p) > 0 && len(p) <= 4095 && strings.HasPrefix(p, "/") && !strings.ContainsRune(p, 0)
}

func isValidDataCoreID(coreID string) bool {
	if len(coreID) == 0 || len(coreID) > 96 || coreID[0] < 'a' || coreID[0] > 'z' {
		return false
	}
	for i := 0; i < len(coreID); i++ {
		c := coreID[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validateMediaDataQuery(req Request) (MediaDataQuery, *ErrorPayload) {
	if !isValidAbsPath(req.DataRoot) || !isValidDataCoreID(req.CoreID) ||
		protocol.ValidateGameID(req.GameID) != nil || !isLowerHex64(req.BaseMediaID) || req.Unit != 0 {
		return MediaDataQuery{}, &ErrorPayload{
			Code:    "invalid_request",
			Message: "invalid media-data identity",
			Phase:   "request",
		}
	}
	return MediaDataQuery{
		DataRoot:    req.DataRoot,
		CoreID:      req.CoreID,
		GameID:      req.GameID,
		BaseMediaID: req.BaseMediaID,
		Unit:        req.Unit,
	}, nil
}

// InspectMediaData queries a persisted media record (ADR 0019 Stage 2b M10).
func (e *Engine) InspectMediaData(ctx context.Context, req Request) Response {
	q, errPayload := validateMediaDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	store := e.cfg.MediaData
	e.mu.Unlock()
	if store == nil {
		return e.errorResponse("unsupported_interface", "media data inspection is unavailable", "compatibility")
	}
	info, errPayload := store.InspectMediaData(ctx, q)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.MediaData = &info
	return resp
}

// DiscardMediaData deletes a persisted media record matching expected_revision (ADR 0019 Stage 2b M10).
func (e *Engine) DiscardMediaData(ctx context.Context, req Request) Response {
	q, errPayload := validateMediaDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	if !isLowerHex64(req.ExpectedRevision) {
		return e.errorResponse("invalid_request", "expected_revision must be exactly 64 lowercase hexadecimal characters", "request")
	}
	e.mu.Lock()
	store := e.cfg.MediaData
	e.mu.Unlock()
	if store == nil {
		return e.errorResponse("unsupported_interface", "media data discard is unavailable", "compatibility")
	}
	info, errPayload := store.DiscardMediaData(ctx, q, req.ExpectedRevision)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.MediaData = &info
	return resp
}

// ExportMediaData exports a persisted media record matching expected_revision to path (ADR 0019 Stage 2b M10).
func (e *Engine) ExportMediaData(ctx context.Context, req Request) Response {
	q, errPayload := validateMediaDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	if !isLowerHex64(req.ExpectedRevision) {
		return e.errorResponse("invalid_request", "expected_revision must be exactly 64 lowercase hexadecimal characters", "request")
	}
	if !isValidAbsPath(req.Path) {
		return e.errorResponse("invalid_request", "path must be an absolute path of at most 4095 bytes", "request")
	}
	e.mu.Lock()
	store := e.cfg.MediaData
	e.mu.Unlock()
	if store == nil {
		return e.errorResponse("unsupported_interface", "media data export is unavailable", "compatibility")
	}
	info, errPayload := store.ExportMediaData(ctx, q, req.ExpectedRevision, req.Path)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.MediaData = &info
	return resp
}

func validateCoreDataQuery(req Request) (CoreDataQuery, *ErrorPayload) {
	if !isValidAbsPath(req.PackagePath) || !isValidAbsPath(req.DataRoot) || !isLowerHex64(req.PackageID) {
		return CoreDataQuery{}, &ErrorPayload{
			Code:    "invalid_request",
			Message: "invalid core-data package or root",
			Phase:   "request",
		}
	}
	if req.GameID != "" && protocol.ValidateGameID(req.GameID) != nil {
		return CoreDataQuery{}, &ErrorPayload{
			Code:    "invalid_request",
			Message: "invalid core-data game identity",
			Phase:   "request",
		}
	}
	return CoreDataQuery{
		PackagePath: req.PackagePath,
		PackageID:   req.PackageID,
		DataRoot:    req.DataRoot,
		GameID:      req.GameID,
	}, nil
}

// InspectCoreData reads a persisted core-data record (ADR 0019 Stage 2b M10).
func (e *Engine) InspectCoreData(ctx context.Context, req Request) Response {
	q, errPayload := validateCoreDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	store := e.cfg.CoreData
	e.mu.Unlock()
	if store == nil {
		return e.errorResponse("unsupported_interface", "core data inspection is unavailable", "compatibility")
	}
	data, errPayload := store.InspectCoreData(ctx, q)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.CoreData = &data
	return resp
}

// UpdateCoreSettings validates and applies one update_core_settings payload (ADR 0019 Stage 2b M10).
func (e *Engine) UpdateCoreSettings(ctx context.Context, req Request) Response {
	q, errPayload := validateCoreDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	if req.ExpectedRevision != "absent" && !isLowerHex64(req.ExpectedRevision) {
		return e.errorResponse("invalid_request", "invalid settings revision", "request")
	}
	kinds := 0
	if req.Machine != nil {
		kinds++
	}
	if req.PCXTMachine != nil {
		kinds++
	}
	if req.MachineModel != nil {
		kinds++
	}
	if req.PaddleSpeed != nil {
		kinds++
	}
	if kinds != 1 {
		return e.errorResponse("invalid_request", "settings update carries one machine layout", "request")
	}
	update := CoreSettingsUpdate{
		CoreDataQuery:    q,
		ExpectedRevision: req.ExpectedRevision,
	}
	switch {
	case req.PCXTMachine != nil:
		if uint32(req.PCXTMachine.VideoCard) > cg.FesComputerPcxtVideoCardMax ||
			uint32(req.PCXTMachine.MonoTint) > cg.FesComputerPcxtMonoTintMax {
			return e.errorResponse("invalid_request", "invalid pcxt machine settings", "request")
		}
		m := *req.PCXTMachine
		update.PCXTMachine = &m
	case req.MachineModel != nil:
		if uint32(req.MachineModel.Model) > cg.FesComputerMachineModelModelMax ||
			uint32(req.MachineModel.Memory) > cg.FesComputerMachineModelMemoryMax {
			return e.errorResponse("invalid_request", "invalid machine model settings", "request")
		}
		m := *req.MachineModel
		update.MachineModel = &m
	case req.Machine != nil:
		m := *req.Machine
		update.Machine = &m
	default:
		if *req.PaddleSpeed < 0 || *req.PaddleSpeed > 2 {
			return e.errorResponse("invalid_request", "invalid settings revision or paddle speed", "request")
		}
		speed := uint16(*req.PaddleSpeed)
		update.PaddleSpeed = &speed
	}
	e.mu.Lock()
	store := e.cfg.CoreData
	e.mu.Unlock()
	if store == nil {
		return e.errorResponse("unsupported_interface", "core settings update is unavailable", "compatibility")
	}
	data, errPayload := store.UpdateCoreSettings(ctx, update)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.CoreData = &data
	return resp
}
