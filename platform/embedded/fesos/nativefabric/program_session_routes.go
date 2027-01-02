// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/atapicd"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (b *ProgramBackend) sessionRouteRequest(r *http.Request) (*http.Response, bool, error) {
	if b == nil || b.service == nil || r.Method != http.MethodPost {
		return nil, false, nil
	}
	switch r.URL.Path {
	case "/api/v1/session/disk/eject":
		resp, err := b.handleSessionDiskEject(r)
		return resp, true, err
	case "/api/v1/session/disk/save":
		resp, err := b.handleSessionDiskSave(r)
		return resp, true, err
	case "/api/v1/session/cd/insert":
		resp, err := b.handleSessionCdInsert(r)
		return resp, true, err
	case "/api/v1/session/cd/eject":
		resp, err := b.handleSessionCdEject(r)
		return resp, true, err
	case "/api/v1/session/live-media/clear":
		resp, err := b.handleSessionLiveMediaClear(r)
		return resp, true, err
	case "/api/v1/session/core-options":
		resp, err := b.handleSessionCoreOptions(r)
		return resp, true, err
	default:
		return nil, false, nil
	}
}

func (b *ProgramBackend) matchesMediaUnitSession(h http.Header, binding protocol.MediaUnitBinding, play programPlay) bool {
	ids := h.Values(protocol.HostSessionIDHeader)
	return len(ids) == 1 && ids[0] != "" && ids[0] == play.ID &&
		binding.Target != "" &&
		binding.PackageID == play.PackageID && binding.Generation == play.Generation &&
		binding.Target == play.Target && binding.TargetID == play.TargetID
}

func (b *ProgramBackend) matchesDevMediaSession(h http.Header, binding protocol.DevelopmentMediaBinding, play programPlay) bool {
	ids := h.Values(protocol.HostSessionIDHeader)
	if len(ids) > 1 {
		return false
	}
	if len(ids) == 1 && (ids[0] == "" || ids[0] != play.ID) {
		return false
	}
	return binding.Valid() && !binding.Stream &&
		binding.Target != "" &&
		binding.PackageID == play.PackageID && binding.Generation == play.Generation &&
		binding.Target == play.Target && binding.TargetID == play.TargetID
}

func (b *ProgramBackend) clearInsertedDiskName(unit uint8) {
	b.viewMu.Lock()
	delete(b.amigaDisks, unit)
	b.viewMu.Unlock()
}

func readEmptySessionBody(r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(body) == 0
}

func decodeStrictSessionJSON(r *http.Request, limit int64, dst any) bool {
	types := r.Header.Values("Content-Type")
	if len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 || r.Body == nil {
		return false
	}
	if r.ContentLength == 0 || r.ContentLength > limit {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || len(raw) == 0 || !uniqueProgramJSON(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	return errors.Is(dec.Decode(&struct{}{}), io.EOF)
}

func (b *ProgramBackend) handleSessionDiskEject(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	ids := r.Header.Values(protocol.HostSessionIDHeader)
	if !valid || len(ids) != 1 || ids[0] == "" || binding.Target == "" ||
		len(r.TransferEncoding) != 0 || !readEmptySessionBody(r) || !protocol.PcFloppyUnit(binding.Unit) {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.MediaUnitRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	if !b.matchesMediaUnitSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.MediaUnitIdentityError().Message)
	}
	if err := b.withInputPaused(r.Context(), func() error {
		return b.service.EjectMedia(r.Context(), b.session, binding.Unit)
	}); err != nil {
		return programError(r, http.StatusConflict, "MEDIA_EJECT_FAILED", err.Error())
	}
	b.clearInsertedDiskName(binding.Unit)
	return programResponse(r, http.StatusOK, b.snapshot())
}

func (b *ProgramBackend) handleSessionDiskSave(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	ids := r.Header.Values(protocol.HostSessionIDHeader)
	if !valid || len(ids) != 1 || ids[0] == "" || binding.Target == "" ||
		len(r.TransferEncoding) != 0 || !readEmptySessionBody(r) {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.MediaUnitRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	if !b.matchesMediaUnitSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.MediaUnitIdentityError().Message)
	}
	if err := b.withInputPaused(r.Context(), func() error {
		_, _, sErr := b.service.SaveMedia(r.Context(), b.session, binding.Unit)
		return sErr
	}); err != nil {
		return programError(r, http.StatusConflict, "MEDIA_SAVE_FAILED", err.Error())
	}
	return programResponse(r, http.StatusOK, b.snapshot())
}

func (b *ProgramBackend) handleSessionCdInsert(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	ids := r.Header.Values(protocol.HostSessionIDHeader)
	if !valid || len(ids) != 1 || ids[0] == "" || binding.Target == "" ||
		len(r.TransferEncoding) != 0 || binding.Unit != protocol.AtapiCdUnit {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.MediaUnitRequestError().Message)
	}
	var req struct {
		GameID  string `json:"game_id"`
		MediaID string `json:"media_id"`
	}
	if !decodeStrictSessionJSON(r, 1024, &req) ||
		!protocol.ValidMediaGameID(req.GameID) || protocol.ValidateDigest(req.MediaID) != nil {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.MediaUnitRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	if !b.matchesMediaUnitSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.MediaUnitIdentityError().Message)
	}
	b.viewMu.RLock()
	var entry ProgramEntry
	found := false
	for _, e := range b.entries {
		if e.ID == req.GameID {
			entry = e
			found = true
			break
		}
	}
	b.viewMu.RUnlock()
	if !found {
		return programError(r, http.StatusNotFound, "GAME_NOT_FOUND", "CD game not found")
	}
	var cdReq packagestore.TapeRequest
	for _, cand := range []packagestore.TapeRequest{entry.Request.Disk, entry.Request.Tape} {
		if cand.Format == packagestore.AtapiCdFormat && cand.SHA256 == req.MediaID {
			cdReq = cand
			break
		}
	}
	if cdReq.Path == "" {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "CD image does not match catalog entry")
	}
	if b.service.state == nil || b.service.state.store == nil {
		return programError(r, http.StatusConflict, "SOURCE_UNAVAILABLE", "storage unavailable")
	}
	var disc *atapicd.Disc
	defer func() {
		if disc != nil {
			_ = disc.Close()
		}
	}()
	if err := b.service.RunWithStorage(r.Context(), func(rCtx context.Context) error {
		openFn := b.service.state.store.OpenBaseImage
		if strings.HasPrefix(cdReq.Path, SMBMountPrefix+"/") {
			openFn = b.service.state.store.OpenDeferredBaseImage
		}
		baseImg, closer, openErr := openFn(rCtx, cdReq)
		if openErr != nil {
			return openErr
		}
		opened, discErr := atapicd.FromImage(atapicd.NewReaderAtImage(baseImg, baseImg.Size(), closer))
		if discErr != nil {
			_ = closer.Close()
			return discErr
		}
		disc = opened
		return nil
	}); err != nil {
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	if err := b.withInputPaused(r.Context(), func() error {
		d := disc
		disc = nil
		return b.service.SwapATAPICD(r.Context(), b.session, d, req.MediaID, int(cdReq.Size))
	}); err != nil {
		if errors.Is(err, atapicd.ErrTrayLocked) {
			return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.CDTrayLockedMessage)
		}
		return programError(r, http.StatusConflict, "MEDIA_SWAP_FAILED", err.Error())
	}
	return programResponse(r, http.StatusOK, b.snapshot())
}

func (b *ProgramBackend) handleSessionCdEject(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	ids := r.Header.Values(protocol.HostSessionIDHeader)
	if !valid || len(ids) != 1 || ids[0] == "" || binding.Target == "" ||
		len(r.TransferEncoding) != 0 || !readEmptySessionBody(r) || binding.Unit != protocol.AtapiCdUnit {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.MediaUnitRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	if !b.matchesMediaUnitSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.MediaUnitIdentityError().Message)
	}
	if err := b.withInputPaused(r.Context(), func() error {
		return b.service.EjectMedia(r.Context(), b.session, protocol.AtapiCdUnit)
	}); err != nil {
		if errors.Is(err, atapicd.ErrTrayLocked) {
			return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.CDTrayLockedMessage)
		}
		return programError(r, http.StatusConflict, "MEDIA_EJECT_FAILED", err.Error())
	}
	return programResponse(r, http.StatusOK, b.snapshot())
}

func (b *ProgramBackend) handleSessionLiveMediaClear(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	ids := r.Header.Values(protocol.HostSessionIDHeader)
	if !valid || len(ids) != 1 || ids[0] == "" || binding.Target == "" ||
		len(r.Header.Values(protocol.HostTargetHeader)) != 1 ||
		len(r.Header.Values(protocol.HostTargetIDHeader)) > 1 {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.LiveMediaRequestError().Message)
	}
	var req protocol.LiveMediaClearRequest
	if !decodeStrictSessionJSON(r, 1024, &req) || req.Unit == nil || !protocol.ValidMediaUnit(*req.Unit) {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.LiveMediaRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		if errors.Is(err, ErrProgramBusy) {
			return programResponse(r, http.StatusConflict, map[string]*protocol.APIError{
				"error": {Code: protocol.CodeBusy, Message: "another native operation is active", NoChange: true},
			})
		}
		return nil, err
	}
	defer b.unlockAndPublish()
	if !b.matchesDevMediaSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.LiveMediaIdentityError().Message)
	}
	if err := b.withInputPaused(r.Context(), func() error {
		return b.service.EjectMedia(r.Context(), b.session, *req.Unit)
	}); err != nil {
		if errors.Is(err, atapicd.ErrTrayLocked) {
			return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.CDTrayLockedMessage)
		}
		return programError(r, http.StatusConflict, "MEDIA_EJECT_FAILED", err.Error())
	}
	b.clearInsertedDiskName(*req.Unit)
	return programResponse(r, http.StatusOK, b.snapshot())
}

func (b *ProgramBackend) handleSessionCoreOptions(r *http.Request) (*http.Response, error) {
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	if !valid || binding.Stream || len(r.Header.Values(protocol.HostSessionIDHeader)) > 1 {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.CoreOptionsRequestError().Message)
	}
	var req protocol.CoreOptionsRequest
	if !decodeStrictSessionJSON(r, 4096, &req) || !req.Valid() {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.CoreOptionsRequestError().Message)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	if !b.matchesDevMediaSession(r.Header, binding, b.play) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.CoreOptionsIdentityError().Message)
	}
	if req.GameID != "" || req.Reset {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), protocol.CoreOptionsRequestError().Message)
	}
	var out protocol.CoreOptions
	if err := b.withInputPaused(r.Context(), func() error {
		var opErr error
		out, opErr = b.service.CoreOptions(r.Context(), b.session, req)
		return opErr
	}); err != nil {
		if errors.Is(err, ErrProgramSession) {
			return programError(r, http.StatusConflict, string(protocol.CodeBusy), protocol.CoreOptionsIdentityError().Message)
		}
		if errors.Is(err, computer.ErrArgument) {
			return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), err.Error())
		}
		return programError(r, http.StatusConflict, string(protocol.CodeMiSTerUnavailable), err.Error())
	}
	return programResponse(r, http.StatusOK, out)
}

// CoreOptions reads or updates one option on the running MiSTer shell core.
func (s *ProgramService) CoreOptions(ctx context.Context, session ProgramSession, req protocol.CoreOptionsRequest) (out protocol.CoreOptions, result error) {
	if !req.Valid() || req.GameID != "" || req.Reset {
		return out, computer.ErrArgument
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return out, err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return out, ErrProgramSession
	}
	m := p.computer.MisterShell()
	if m == nil {
		return out, ErrProgramSession
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return out, err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var opts []protocol.CoreOption
	if req.Set != nil {
		opts, err = m.SetCoreOption(bounded, req.Set.ID, req.Set.Value)
	} else {
		opts, err = m.CoreOptions(bounded)
	}
	if err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return out, err
		}
		return out, p.fail(err)
	}
	if opts == nil {
		opts = []protocol.CoreOption{}
	}
	return protocol.CoreOptions{Options: opts}, nil
}
