// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreDataInspector inspects per-core persistent data records.
type CoreDataInspector interface {
	InspectCoreData(ctx context.Context, size int64, r io.Reader, packageID string) (protocol.CoreDataInspection, *protocol.APIError)
}

// GameCoreDataInspector inspects per-game persistent data records.
type GameCoreDataInspector interface {
	InspectGameCoreData(ctx context.Context, size int64, r io.Reader, packageID, gameID string) (protocol.CoreDataInspection, *protocol.APIError)
}

// CoreSettingsController updates per-core or per-game persistent settings.
type CoreSettingsController interface {
	UpdateCoreSettings(ctx context.Context, size int64, r io.Reader, update protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError)
}

// MachineCoreController launches library cores with machine/disk/floppy/CD bindings.
type MachineCoreController interface {
	LoadLibraryMachineCore(ctx context.Context, size int64, r io.Reader, packageID string, machine protocol.LibraryMachineBinding) (protocol.Status, *protocol.APIError)
}

// DiskImageProbeController probes staged hard-disk, floppy, and CD base images.
type DiskImageProbeController interface {
	DiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError)
}

// DiskImageStageController stages hard-disk, floppy, and CD base images by digest.
type DiskImageStageController interface {
	StageDiskImage(ctx context.Context, sha string, size int64, r io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}

// DiscImageProbeController probes staged game discs by host source key.
type DiscImageProbeController interface {
	DiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, *protocol.APIError)
}

// DiscImageStageController stages game discs by host source key.
type DiscImageStageController interface {
	StageDiscImage(ctx context.Context, source string, size int64, r io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}

// SoundFontProbeController probes staged General MIDI SoundFont (.sf2) files by digest.
type SoundFontProbeController interface {
	SoundFont(ctx context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError)
}

// SoundFontStageController stages General MIDI SoundFont (.sf2) files by digest.
type SoundFontStageController interface {
	StageSoundFont(ctx context.Context, sha string, size int64, r io.Reader) (protocol.SoundFontStatus, *protocol.APIError)
}

// LibraryMediaController inserts durable library media and flushes live saves.
type LibraryMediaController interface {
	InsertLibraryMedia(ctx context.Context, size int64, r io.Reader, binding protocol.LibraryMediaBinding) (protocol.Status, *protocol.APIError)
	SaveMedia(ctx context.Context, binding protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError)
}

// MediaRecordReadController inspects and exports saved library media records.
type MediaRecordReadController interface {
	InspectMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, *protocol.APIError)
	ExportMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) ([]byte, *protocol.APIError)
}

// MediaRecordDiscardController discards saved library media records with CAS revision checks.
type MediaRecordDiscardController interface {
	DiscardMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, *protocol.APIError)
}

// ZX81TapeController captures and acknowledges pending ZX81 SAVE tape snapshots.
type ZX81TapeController interface {
	CaptureZX81Tape(ctx context.Context, packageID string, generation uint64) ([]byte, *protocol.APIError)
	AcknowledgeZX81Tape(ctx context.Context, packageID string, generation uint64) (protocol.Status, *protocol.APIError)
}

func diskImageUploadBudget(size int64) time.Duration {
	budget := time.Minute + time.Duration(size/(128*1024))*time.Second
	if budget < 6*time.Minute {
		return 6 * time.Minute
	}
	return budget
}

func (h *devHandler) parseCoreDataPackageRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	extendDevDeadlines(w, devUploadDeadline)
	limit := int64(corepackage.MaxArchiveSize)
	ids := r.Header.Values(protocol.CorePackageIDHeader)
	if r.URL.RawQuery != "" || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > limit || len(ids) != 1 || !devPackageIDRE.MatchString(ids[0]) {
		writeProtocolBadRequest(w, "core data requires an exact package identity and bounded archive")
		return "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return ids[0], true
}

func (h *devHandler) handleInspectCoreData(w http.ResponseWriter, r *http.Request) {
	pkgID, ok := h.parseCoreDataPackageRequest(w, r)
	if !ok {
		return
	}
	games := r.Header.Values(protocol.LibraryGameHeader)
	if len(games) > 1 || (len(games) == 1 && !protocol.ValidMediaGameID(games[0])) {
		writeProtocolBadRequest(w, "library game is invalid")
		return
	}
	if len(games) == 1 {
		gameData, ok := h.dev.(GameCoreDataInspector)
		if !ok {
			writeProtocolUnsupported(w)
			return
		}
		res, apiErr := gameData.InspectGameCoreData(r.Context(), r.ContentLength, r.Body, pkgID, games[0])
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	inspector, ok := h.dev.(CoreDataInspector)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	res, apiErr := inspector.InspectCoreData(r.Context(), r.ContentLength, r.Body, pkgID)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleUpdateCoreSettings(w http.ResponseWriter, r *http.Request) {
	pkgID, ok := h.parseCoreDataPackageRequest(w, r)
	if !ok {
		return
	}
	ctrl, ok := h.dev.(CoreSettingsController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	var update protocol.CoreSettingsUpdate
	if settings := r.Header.Values(protocol.MachineModelSettingsHeader); len(settings) != 0 {
		revisions, games := r.Header.Values("X-FogCast-Expected-Revision"), r.Header.Values(protocol.LibraryGameHeader)
		model, parsed := protocol.ParseMachineModelSettings(settings[0])
		update = protocol.CoreSettingsUpdate{ExpectedPackageID: pkgID, MachineModel: &model}
		if len(settings) == 1 && len(revisions) == 1 && len(games) == 1 &&
			len(r.Header.Values(protocol.MachineSettingsHeader)) == 0 &&
			len(r.Header.Values(protocol.PcxtMachineSettingsHeader)) == 0 &&
			len(r.Header.Values("X-FogCast-Paddle-Speed")) == 0 && parsed {
			update.ExpectedRevision, update.GameID = revisions[0], games[0]
		}
		if !update.Valid() {
			writeProtocolBadRequest(w, "machine model settings, revision or game are invalid")
			return
		}
	} else if settings := r.Header.Values(protocol.PcxtMachineSettingsHeader); len(settings) != 0 {
		revisions, games := r.Header.Values("X-FogCast-Expected-Revision"), r.Header.Values(protocol.LibraryGameHeader)
		pcxtMachine, parsed := protocol.ParsePcxtMachineSettings(settings[0])
		update = protocol.CoreSettingsUpdate{ExpectedPackageID: pkgID, PcxtMachine: &pcxtMachine}
		if len(settings) == 1 && len(revisions) == 1 && len(games) == 1 &&
			len(r.Header.Values(protocol.MachineSettingsHeader)) == 0 &&
			len(r.Header.Values("X-FogCast-Paddle-Speed")) == 0 && parsed {
			update.ExpectedRevision, update.GameID = revisions[0], games[0]
		}
		if !update.Valid() {
			writeProtocolBadRequest(w, "pcxt machine settings, revision or game are invalid")
			return
		}
	} else if settings := r.Header.Values(protocol.MachineSettingsHeader); len(settings) != 0 {
		revisions, games := r.Header.Values("X-FogCast-Expected-Revision"), r.Header.Values(protocol.LibraryGameHeader)
		machine, parsed := protocol.ParseMachineSettings(settings[0])
		update = protocol.CoreSettingsUpdate{ExpectedPackageID: pkgID, Machine: &machine}
		if len(settings) == 1 && len(revisions) == 1 && len(games) == 1 && len(r.Header.Values("X-FogCast-Paddle-Speed")) == 0 && parsed {
			update.ExpectedRevision, update.GameID = revisions[0], games[0]
		}
		if !update.Valid() {
			writeProtocolBadRequest(w, "machine settings, revision or game are invalid")
			return
		}
	} else {
		revisions, speeds := r.Header.Values("X-FogCast-Expected-Revision"), r.Header.Values("X-FogCast-Paddle-Speed")
		if len(revisions) != 1 || len(speeds) != 1 || !protocol.ValidCoreDataRevision(revisions[0]) || (speeds[0] != "0" && speeds[0] != "1" && speeds[0] != "2") {
			writeProtocolBadRequest(w, "core settings revision or speed is invalid")
			return
		}
		speed, _ := strconv.Atoi(speeds[0])
		update = protocol.CoreSettingsUpdate{
			ExpectedPackageID: pkgID,
			ExpectedRevision:  revisions[0],
			PaddleSpeed:       protocol.PaddleSpeed(speed),
		}
	}
	res, apiErr := ctrl.UpdateCoreSettings(r.Context(), r.ContentLength, r.Body, update)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleDiskImageProbe(w http.ResponseWriter, r *http.Request) {
	images := r.Header.Values(protocol.DiskImageHeader)
	if r.URL.RawQuery != "" || len(images) != 1 || protocol.ValidateDigest(images[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "disk image request requires one image digest")
		return
	}
	if r.ContentLength > 0 || !requireProtocolEmptyBody(r) {
		writeProtocolBadRequest(w, "disk image probe takes no body")
		return
	}
	ctrl, ok := h.dev.(DiskImageProbeController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	res, apiErr := ctrl.DiskImage(r.Context(), images[0])
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleDiskImageStage(w http.ResponseWriter, r *http.Request) {
	images := r.Header.Values(protocol.DiskImageHeader)
	if r.URL.RawQuery != "" || len(images) != 1 || protocol.ValidateDigest(images[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "disk image request requires one image digest")
		return
	}
	validSize := protocol.AdmitStagedDiskImageSize(r.ContentLength)
	if roles := r.Header.Values(protocol.ImageRoleHeader); len(roles) != 0 {
		validSize = len(roles) == 1 && roles[0] == string(protocol.NDSPlatform) && protocol.AdmitNDSCardSize(r.ContentLength)
	}
	if !exactDevContentType(r, "application/octet-stream") || !validSize {
		writeProtocolBadRequest(w, "disk image upload requires a valid image size and role")
		return
	}
	ctrl, ok := h.dev.(DiskImageStageController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	extendDevDeadlines(w, diskImageUploadBudget(r.ContentLength))
	r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
	res, apiErr := ctrl.StageDiskImage(r.Context(), images[0], r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleDiscImageProbe(w http.ResponseWriter, r *http.Request) {
	sources := r.Header.Values(protocol.DiscSourceHeader)
	if r.URL.RawQuery != "" || len(sources) != 1 || protocol.ValidateDigest(sources[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "disc image request requires one source digest")
		return
	}
	if r.ContentLength > 0 || !requireProtocolEmptyBody(r) {
		writeProtocolBadRequest(w, "disc image probe takes no body")
		return
	}
	ctrl, ok := h.dev.(DiscImageProbeController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	res, apiErr := ctrl.DiscImage(r.Context(), sources[0])
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleDiscImageStage(w http.ResponseWriter, r *http.Request) {
	sources := r.Header.Values(protocol.DiscSourceHeader)
	if r.URL.RawQuery != "" || len(sources) != 1 || protocol.ValidateDigest(sources[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "disc image request requires one source digest")
		return
	}
	if !exactDevContentType(r, "application/octet-stream") || !protocol.AdmitDiscImageSize(r.ContentLength) {
		writeProtocolBadRequest(w, "disc image upload requires a valid image size")
		return
	}
	ctrl, ok := h.dev.(DiscImageStageController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	extendDevDeadlines(w, diskImageUploadBudget(r.ContentLength))
	r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
	res, apiErr := ctrl.StageDiscImage(r.Context(), sources[0], r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleSoundFontProbe(w http.ResponseWriter, r *http.Request) {
	digests := r.Header.Values(protocol.SoundFontHeader)
	if r.URL.RawQuery != "" || len(digests) != 1 || protocol.ValidateDigest(digests[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "SoundFont request requires one digest")
		return
	}
	if r.ContentLength > 0 || !requireProtocolEmptyBody(r) {
		writeProtocolBadRequest(w, "SoundFont probe takes no body")
		return
	}
	ctrl, ok := h.dev.(SoundFontProbeController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	res, apiErr := ctrl.SoundFont(r.Context(), digests[0])
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleSoundFontStage(w http.ResponseWriter, r *http.Request) {
	digests := r.Header.Values(protocol.SoundFontHeader)
	if r.URL.RawQuery != "" || len(digests) != 1 || protocol.ValidateDigest(digests[0]) != nil || len(r.TransferEncoding) != 0 {
		writeProtocolBadRequest(w, "SoundFont request requires one digest")
		return
	}
	if !exactDevContentType(r, "application/octet-stream") || !protocol.AdmitSoundFontSize(r.ContentLength) {
		writeProtocolBadRequest(w, "SoundFont upload requires a valid .sf2 file up to 192 MiB")
		return
	}
	ctrl, ok := h.dev.(SoundFontStageController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	extendDevDeadlines(w, diskImageUploadBudget(r.ContentLength))
	r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
	res, apiErr := ctrl.StageSoundFont(r.Context(), digests[0], r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *devHandler) handleInsertLibraryMedia(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	b, valid := protocol.LibraryMediaHeaders(r.Header)
	if !valid || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 || !b.AdmitsSize(r.ContentLength) {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	ctrl, ok := h.dev.(LibraryMediaController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
	status, apiErr := ctrl.InsertLibraryMedia(r.Context(), r.ContentLength, r.Body, b)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleSaveMedia(w http.ResponseWriter, r *http.Request) {
	b, valid := protocol.MediaUnitHeaders(r.Header)
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	body, err := io.ReadAll(r.Body)
	if !valid || err != nil || len(body) != 0 || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	ctrl, ok := h.dev.(LibraryMediaController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	status, apiErr := ctrl.SaveMedia(r.Context(), b)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) decodeMediaRecordRequest(w http.ResponseWriter, r *http.Request, requireRevision bool) (protocol.MediaRecordDiscard, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req protocol.MediaRecordDiscard
	valid := exactDevContentType(r, "application/json") && len(r.TransferEncoding) == 0 &&
		decoder.Decode(&req) == nil && decoder.Decode(&struct{}{}) == io.EOF
	if valid {
		if requireRevision {
			valid = req.Valid()
		} else {
			valid = req.ExpectedRevision == "" && req.MediaRecordIdentity.Valid()
		}
	}
	if !valid {
		writeProtocolBadRequest(w, "saved media request is invalid")
		return protocol.MediaRecordDiscard{}, false
	}
	return req, true
}

func (h *devHandler) handleInspectMediaRecord(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeMediaRecordRequest(w, r, false)
	if !ok {
		return
	}
	ctrl, ok := h.dev.(MediaRecordReadController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	rec, apiErr := ctrl.InspectMediaRecord(r.Context(), req.MediaRecordIdentity)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (h *devHandler) handleDiscardMediaRecord(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeMediaRecordRequest(w, r, true)
	if !ok {
		return
	}
	ctrl, ok := h.dev.(MediaRecordDiscardController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	rec, apiErr := ctrl.DiscardMediaRecord(r.Context(), req)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (h *devHandler) handleExportMediaRecord(w http.ResponseWriter, r *http.Request) {
	req, ok := h.decodeMediaRecordRequest(w, r, true)
	if !ok {
		return
	}
	ctrl, ok := h.dev.(MediaRecordReadController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	data, apiErr := ctrl.ExportMediaRecord(r.Context(), req)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *devHandler) handleInspectMediaRecords(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req struct {
		Records []protocol.MediaRecordIdentity `json:"records"`
	}
	valid := exactDevContentType(r, "application/json") && len(r.TransferEncoding) == 0 &&
		decoder.Decode(&req) == nil && decoder.Decode(&struct{}{}) == io.EOF &&
		len(req.Records) > 0 && len(req.Records) <= protocol.MaxMediaRecordBatch
	for i := 0; valid && i < len(req.Records); i++ {
		valid = req.Records[i].Valid()
	}
	if !valid {
		writeProtocolBadRequest(w, "saved media request is invalid")
		return
	}
	ctrl, ok := h.dev.(MediaRecordReadController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	records := make([]protocol.MediaRecord, 0, len(req.Records))
	for _, id := range req.Records {
		rec, apiErr := ctrl.InspectMediaRecord(r.Context(), id)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		records = append(records, rec)
	}
	writeJSON(w, http.StatusOK, struct {
		Records []protocol.MediaRecord `json:"records"`
	}{records})
}

func (h *devHandler) handleCaptureZX81Tape(w http.ResponseWriter, r *http.Request) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	body, err := io.ReadAll(r.Body)
	if !valid || binding.Unit != protocol.Zx81TapeUnit || err != nil || len(body) != 0 || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	ctrl, ok := h.dev.(ZX81TapeController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	data, apiErr := ctrl.CaptureZX81Tape(r.Context(), binding.PackageID, binding.Generation)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	if len(data) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !protocol.AdmitZx81TapeSize(int64(len(data))) {
		writeProtocolError(w, http.StatusBadGateway, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "ZX81 tape capture is the wrong size"})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *devHandler) handleAcknowledgeZX81Tape(w http.ResponseWriter, r *http.Request) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	body, err := io.ReadAll(r.Body)
	if !valid || binding.Unit != protocol.Zx81TapeUnit || err != nil || len(body) != 0 || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	ctrl, ok := h.dev.(ZX81TapeController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	status, apiErr := ctrl.AcknowledgeZX81Tape(r.Context(), binding.PackageID, binding.Generation)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
