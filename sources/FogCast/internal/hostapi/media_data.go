package hostapi

import (
	"context"
	"encoding/json"
	"github.com/fes-system/fes/sources/software/protocol"
	"io"
	"net/http"
)

type sessionMediaDataLoader interface {
	InsertLibraryDisk(context.Context, protocol.LibraryMediaBinding) (protocol.Status, error)
	SaveMedia(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

type sessionFloppyEjector interface {
	EjectPcFloppy(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

type sessionCdController interface {
	InsertPcCd(context.Context, protocol.MediaUnitBinding, string, string) (protocol.Status, error)
	EjectPcCd(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

func registerMediaDataSessionRoutes(mux *http.ServeMux, s *sessionCoordinator) {
	for _, save := range []bool{false, true} {
		path := "/api/v1/session/disk/insert"
		if save {
			path = "/api/v1/session/disk/save"
		}
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			b, valid := protocol.MediaUnitHeaders(r.Header)
			ids := r.Header.Values(protocol.HostSessionIDHeader)
			if !valid || len(ids) != 1 || ids[0] == "" || b.Target == "" || len(r.TransferEncoding) != 0 {
				writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
				return
			}
			library, name := protocol.LibraryMediaBinding{MediaUnitBinding: b}, ""
			r.Body = http.MaxBytesReader(w, r.Body, 1024)
			if save {
				body, err := io.ReadAll(r.Body)
				if err != nil || len(body) != 0 {
					writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
					return
				}
			} else {
				if !exactMediaJSON(r) {
					writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
					return
				}
				var req struct {
					GameID string `json:"game_id"`
					BaseID string `json:"base_media_id"`
					// Only pc386's A: and B: take it.
					WriteProtected bool `json:"write_protected"`
					// The disk's file name, shown for its drive.
					Name string `json:"media_name"`
				}
				decoder := json.NewDecoder(r.Body)
				decoder.DisallowUnknownFields()
				if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
					writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
					return
				}
				library.GameID = req.GameID
				library.BaseMediaID = req.BaseID
				library.WriteProtected = req.WriteProtected
				name = req.Name
				if !library.Valid() || name != "" && !protocol.AdmitLiveMediaName(name) {
					writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
					return
				}
			}
			c := s.forSessionID(ids[0])
			result, err := c.mediaData(r.Context(), ids[0], library, name, save)
			if err != nil {
				writeSessionError(w, err)
				return
			}
			writeJSON(w, 200, result)
		})
	}
	// pc386's A: or B: emptied; the bound unit header names the drive.
	mux.HandleFunc("POST /api/v1/session/disk/eject", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.MediaUnitHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		body, err := io.ReadAll(r.Body)
		if !valid || err != nil || len(body) != 0 || len(ids) != 1 || ids[0] == "" || b.Target == "" ||
			len(r.TransferEncoding) != 0 || !protocol.PcFloppyUnit(b.Unit) {
			writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
			return
		}
		result, err := s.forSessionID(ids[0]).floppyEject(r.Context(), ids[0], b)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
	mux.HandleFunc("POST /api/v1/session/cd/insert", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.MediaUnitHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		if !valid || len(ids) != 1 || ids[0] == "" || b.Target == "" || len(r.TransferEncoding) != 0 || b.Unit != protocol.AtapiCdUnit || !exactMediaJSON(r) {
			writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
			return
		}
		var req struct {
			GameID  string `json:"game_id"`
			MediaID string `json:"media_id"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			!protocol.ValidMediaGameID(req.GameID) || protocol.ValidateDigest(req.MediaID) != nil {
			writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
			return
		}
		result, err := s.forSessionID(ids[0]).cdInsert(r.Context(), ids[0], b, req.GameID, req.MediaID)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
	mux.HandleFunc("POST /api/v1/session/cd/eject", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.MediaUnitHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		body, err := io.ReadAll(r.Body)
		if !valid || err != nil || len(body) != 0 || len(ids) != 1 || ids[0] == "" || b.Target == "" ||
			len(r.TransferEncoding) != 0 || b.Unit != protocol.AtapiCdUnit {
			writeError(w, 400, "BAD_REQUEST", protocol.MediaUnitRequestError().Message)
			return
		}
		result, err := s.forSessionID(ids[0]).cdEject(r.Context(), ids[0], b)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
}

func (s *sessionCoordinator) cdInsert(ctx context.Context, id string, b protocol.MediaUnitBinding, gameID, mediaID string) (sessionResult, error) {
	dev := protocol.DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation, Target: b.Target, TargetID: b.TargetID}
	if !s.matchesSessionTargetBinding(ctx, dev) {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		return sessionResult{}, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctrl, ok := s.service.(sessionCdController)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status, err := ctrl.InsertPcCd(ctx, b, gameID, mediaID)
	if err == nil || !protocol.LiveMediaNoChange(err) {
		s.mu.Lock()
		s.clearLiveMediaUnitNameLocked(b.Unit)
		s.mu.Unlock()
	}
	if err != nil {
		return sessionResult{}, err
	}
	result := s.publicCurrentSession(status)
	s.recordStamp("session.cd", result, nil, clientStamp{})
	return result, nil
}

func (s *sessionCoordinator) cdEject(ctx context.Context, id string, b protocol.MediaUnitBinding) (sessionResult, error) {
	dev := protocol.DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation, Target: b.Target, TargetID: b.TargetID}
	if !s.matchesSessionTargetBinding(ctx, dev) {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		return sessionResult{}, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctrl, ok := s.service.(sessionCdController)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status, err := ctrl.EjectPcCd(ctx, b)
	if err == nil || !protocol.LiveMediaNoChange(err) {
		s.mu.Lock()
		s.clearLiveMediaUnitNameLocked(b.Unit)
		s.mu.Unlock()
	}
	if err != nil {
		return sessionResult{}, err
	}
	result := s.publicCurrentSession(status)
	s.recordStamp("session.cd", result, nil, clientStamp{})
	return result, nil
}

func (s *sessionCoordinator) floppyEject(ctx context.Context, id string, b protocol.MediaUnitBinding) (sessionResult, error) {
	dev := protocol.DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation, Target: b.Target, TargetID: b.TargetID}
	if !s.matchesSessionTargetBinding(ctx, dev) {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		return sessionResult{}, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ejector, ok := s.service.(sessionFloppyEjector)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status, err := ejector.EjectPcFloppy(ctx, b)
	if err == nil || !protocol.LiveMediaNoChange(err) {
		s.mu.Lock()
		s.clearLiveMediaUnitNameLocked(b.Unit)
		s.mu.Unlock()
	}
	if err != nil {
		return sessionResult{}, err
	}
	result := s.publicCurrentSession(status)
	s.recordStamp("session.disk", result, nil, clientStamp{})
	return result, nil
}
func exactMediaJSON(r *http.Request) bool {
	return len(r.Header.Values("Content-Type")) == 1 && r.Header.Get("Content-Type") == "application/json" && r.ContentLength > 0 && r.ContentLength <= 1024
}
func (s *sessionCoordinator) mediaData(ctx context.Context, id string, b protocol.LibraryMediaBinding, name string, save bool) (sessionResult, error) {
	dev := protocol.DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation, Target: b.Target, TargetID: b.TargetID}
	if !s.matchesSessionTargetBinding(ctx, dev) {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		return sessionResult{}, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.MediaUnitIdentityError()
	}
	loader, ok := s.service.(sessionMediaDataLoader)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	var status protocol.Status
	var err error
	if save {
		status, err = loader.SaveMedia(ctx, b.MediaUnitBinding)
	} else {
		status, err = loader.InsertLibraryDisk(ctx, b)
		if err == nil && name != "" {
			s.ensureFlight()
			s.mu.Lock()
			s.setLiveMediaUnitNameLocked(b.Unit, name, dev, s.flightID)
			s.mu.Unlock()
		} else if err == nil || !protocol.LiveMediaNoChange(err) {
			// Clear only the mutated unit's confirmed name when the loader does
			// not guarantee that a rejected operation left the unit unchanged.
			s.mu.Lock()
			s.clearLiveMediaUnitNameLocked(b.Unit)
			s.mu.Unlock()
		}
	}
	if err != nil {
		return sessionResult{}, err
	}
	result := s.publicCurrentSession(status)
	s.recordStamp("session.disk", result, nil, clientStamp{})
	return result, nil
}
