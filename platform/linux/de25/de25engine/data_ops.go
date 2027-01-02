// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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

func (e *Engine) checkMediaDataStateLocked(requireIdle bool) *ErrorPayload {
	if e.state == "starting" || e.state == "reboot_required" {
		return &ErrorPayload{Code: "busy", Message: "runtime media-data access is busy", Phase: "request"}
	}
	if requireIdle && e.state != "idle" {
		return &ErrorPayload{Code: "busy", Message: "stop the running core before discarding saved media", Phase: "request"}
	}
	return nil
}

// InspectMediaData queries a persisted media record (ADR 0019 Stage 2b M10).
func (e *Engine) InspectMediaData(ctx context.Context, req Request) Response {
	q, errPayload := validateMediaDataQuery(req)
	if errPayload != nil {
		return e.errorResponse(errPayload.Code, errPayload.Message, errPayload.Phase)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if errPayload := e.checkMediaDataStateLocked(false); errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	if e.cfg.MediaData == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "media data inspection is unavailable", Phase: "compatibility"})
	}
	info, errPayload := e.cfg.MediaData.InspectMediaData(ctx, q)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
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
	defer e.mu.Unlock()
	if errPayload := e.checkMediaDataStateLocked(true); errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	if e.cfg.MediaData == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "media data discard is unavailable", Phase: "compatibility"})
	}
	info, errPayload := e.cfg.MediaData.DiscardMediaData(ctx, q, req.ExpectedRevision)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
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
	defer e.mu.Unlock()
	if errPayload := e.checkMediaDataStateLocked(false); errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	if e.cfg.MediaData == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "media data export is unavailable", Phase: "compatibility"})
	}
	info, errPayload := e.cfg.MediaData.ExportMediaData(ctx, q, req.ExpectedRevision, req.Path)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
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

func decodeStrictObject(raw json.RawMessage, dst any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return false
	}
	return true
}

func decodePC386Settings(raw json.RawMessage) (*PC386MachineSettings, bool) {
	var in struct {
		Preset      *int64 `json:"preset"`
		Frequency   *int64 `json:"frequency"`
		CodeProfile *int64 `json:"code_profile"`
		Turbo       *int64 `json:"turbo"`
		SBBase      *int64 `json:"sb_base"`
		SBIRQ       *int64 `json:"sb_irq"`
		SBDMA       *int64 `json:"sb_dma"`
		Gameport    *int64 `json:"gameport"`
	}
	if !decodeStrictObject(raw, &in) ||
		in.Preset == nil || in.Frequency == nil || in.CodeProfile == nil ||
		in.Turbo == nil || in.SBBase == nil || in.SBIRQ == nil || in.SBDMA == nil {
		return nil, false
	}
	for _, v := range []*int64{in.Preset, in.Frequency, in.CodeProfile, in.Turbo, in.SBBase, in.SBIRQ, in.SBDMA} {
		if *v < 0 || *v > 0xffff {
			return nil, false
		}
	}
	out := &PC386MachineSettings{
		Preset:      uint16(*in.Preset),
		Frequency:   uint16(*in.Frequency),
		CodeProfile: uint16(*in.CodeProfile),
		Turbo:       uint16(*in.Turbo),
		SBBase:      uint16(*in.SBBase),
		SBIRQ:       uint16(*in.SBIRQ),
		SBDMA:       uint16(*in.SBDMA),
	}
	if in.Gameport != nil {
		if *in.Gameport < 0 || *in.Gameport > 0xffff {
			return nil, false
		}
		out.Gameport = uint16(*in.Gameport)
	}
	return out, true
}

func decodePCXTSettings(raw json.RawMessage) (*PCXTMachineSettings, bool) {
	var in struct {
		VideoCard *int64 `json:"video_card"`
		MonoTint  *int64 `json:"mono_tint"`
	}
	if !decodeStrictObject(raw, &in) || in.VideoCard == nil || in.MonoTint == nil {
		return nil, false
	}
	if *in.VideoCard < 0 || *in.VideoCard > int64(cg.FesComputerPcxtVideoCardMax) ||
		*in.MonoTint < 0 || *in.MonoTint > int64(cg.FesComputerPcxtMonoTintMax) {
		return nil, false
	}
	return &PCXTMachineSettings{VideoCard: uint16(*in.VideoCard), MonoTint: uint16(*in.MonoTint)}, true
}

func decodeMachineModelSettings(raw json.RawMessage) (*MachineModelSettings, bool) {
	var in struct {
		Model  *int64 `json:"model"`
		Memory *int64 `json:"memory"`
	}
	if !decodeStrictObject(raw, &in) || in.Model == nil || in.Memory == nil {
		return nil, false
	}
	if *in.Model < 0 || *in.Model > int64(cg.FesComputerMachineModelModelMax) ||
		*in.Memory < 0 || *in.Memory > int64(cg.FesComputerMachineModelMemoryMax) {
		return nil, false
	}
	return &MachineModelSettings{Model: uint16(*in.Model), Memory: uint16(*in.Memory)}, true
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
	if len(req.Machine) > 0 {
		kinds++
	}
	if len(req.PCXTMachine) > 0 {
		kinds++
	}
	if len(req.MachineModel) > 0 {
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
	case len(req.PCXTMachine) > 0:
		m, ok := decodePCXTSettings(req.PCXTMachine)
		if !ok {
			return e.errorResponse("invalid_request", "invalid pcxt machine settings", "request")
		}
		update.PCXTMachine = m
	case len(req.MachineModel) > 0:
		m, ok := decodeMachineModelSettings(req.MachineModel)
		if !ok {
			return e.errorResponse("invalid_request", "invalid machine model settings", "request")
		}
		update.MachineModel = m
	case len(req.Machine) > 0:
		m, ok := decodePC386Settings(req.Machine)
		if !ok {
			return e.errorResponse("invalid_request", "invalid pc386 machine settings", "request")
		}
		update.Machine = m
	default:
		if *req.PaddleSpeed < 0 || *req.PaddleSpeed > 2 {
			return e.errorResponse("invalid_request", "invalid settings revision or paddle speed", "request")
		}
		speed := uint16(*req.PaddleSpeed)
		update.PaddleSpeed = &speed
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.CoreData == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "core settings update is unavailable", Phase: "compatibility"})
	}
	data, errPayload := e.cfg.CoreData.UpdateCoreSettings(ctx, update)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	resp := e.snapshotLocked(nil)
	resp.CoreData = &data
	return resp
}
