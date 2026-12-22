package hostapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type sessionLiveMediaLoader interface {
	ReplaceLiveMedia(context.Context, uint8, string, string, protocol.DevelopmentMediaBinding) (protocol.Status, error)
	ClearLiveMedia(context.Context, uint8, protocol.DevelopmentMediaBinding) (protocol.Status, error)
}

func registerLiveMediaSessionRoutes(mux *http.ServeMux, s *sessionCoordinator) {
	registerMediaDataSessionRoutes(mux, s)
	mux.HandleFunc("POST /api/v1/session/live-media", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		if !valid || len(ids) != 1 || ids[0] == "" || b.Target == "" ||
			len(r.Header.Values(protocol.HostTargetHeader)) != 1 ||
			len(r.Header.Values(protocol.HostTargetIDHeader)) > 1 ||
			!exactMediaJSON(r) || len(r.TransferEncoding) != 0 ||
			r.ContentLength < 1 || r.ContentLength > 1<<20 {
			writeSessionError(w, protocol.LiveMediaRequestError())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req protocol.LiveMediaRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			req.Unit == nil || !protocol.ValidMediaUnit(*req.Unit) ||
			protocol.ValidateDigest(req.MediaID) != nil || req.Name != "" && !protocol.AdmitLiveMediaName(req.Name) {
			writeSessionError(w, protocol.LiveMediaRequestError())
			return
		}
		coordinator := s.forSessionID(ids[0])
		result, err := coordinator.replaceLiveMedia(r.Context(), ids[0], *req.Unit, req.MediaID, req.Name, b)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST /api/v1/session/live-media/clear", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		if !valid || len(ids) != 1 || ids[0] == "" || b.Target == "" ||
			len(r.Header.Values(protocol.HostTargetHeader)) != 1 ||
			len(r.Header.Values(protocol.HostTargetIDHeader)) > 1 ||
			!exactMediaJSON(r) || len(r.TransferEncoding) != 0 ||
			r.ContentLength < 1 || r.ContentLength > 1024 {
			writeSessionError(w, protocol.LiveMediaRequestError())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		var req protocol.LiveMediaClearRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			req.Unit == nil || !protocol.ValidMediaUnit(*req.Unit) {
			writeSessionError(w, protocol.LiveMediaRequestError())
			return
		}
		coordinator := s.forSessionID(ids[0])
		result, err := coordinator.clearLiveMedia(r.Context(), ids[0], *req.Unit, b)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

func (s *sessionCoordinator) replaceLiveMedia(ctx context.Context, id string, unit uint8, mediaID, name string, b protocol.DevelopmentMediaBinding) (sessionResult, error) {
	if !s.matchesSessionTargetBinding(ctx, b) {
		return sessionResult{}, protocol.LiveMediaIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		rejected := busyError()
		rejected.NoChange = true
		return sessionResult{}, rejected
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.LiveMediaIdentityError()
	}
	loader, ok := s.service.(sessionLiveMediaLoader)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status, err := loader.ReplaceLiveMedia(ctx, unit, mediaID, name, b)
	if err != nil {
		if !protocol.LiveMediaNoChange(err) {
			s.mu.Lock()
			s.clearLiveMediaUnitNameLocked(unit)
			s.mu.Unlock()
		}
		return sessionResult{}, err
	}
	s.ensureFlight()
	s.mu.Lock()
	s.setLiveMediaUnitNameLocked(unit, name, b, s.flightID)
	s.mu.Unlock()
	result := s.publicCurrentSession(status)
	s.recordStamp("session.live_media", result, nil, clientStamp{})
	return result, nil
}

func (s *sessionCoordinator) clearLiveMedia(ctx context.Context, id string, unit uint8, b protocol.DevelopmentMediaBinding) (sessionResult, error) {
	if !s.matchesSessionTargetBinding(ctx, b) {
		return sessionResult{}, protocol.LiveMediaIdentityError()
	}
	ctx = s.scoped(ctx)
	if !s.begin() {
		rejected := busyError()
		rejected.NoChange = true
		return sessionResult{}, rejected
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if id != s.id {
		return sessionResult{}, protocol.LiveMediaIdentityError()
	}
	loader, ok := s.service.(sessionLiveMediaLoader)
	if !ok {
		return sessionResult{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status, err := loader.ClearLiveMedia(ctx, unit, b)
	if err != nil {
		if !protocol.LiveMediaNoChange(err) {
			s.mu.Lock()
			s.clearLiveMediaUnitNameLocked(unit)
			s.mu.Unlock()
		}
		return sessionResult{}, err
	}
	s.mu.Lock()
	if s.liveMediaBinding != b || s.liveMediaFlightID != s.flightID {
		s.liveMediaNames = nil
		s.liveMediaBinding = b
		s.liveMediaFlightID = s.flightID
	}
	s.clearLiveMediaUnitNameLocked(unit)
	if unit == 0 {
		s.liveMediaEjected = true
	}
	s.mu.Unlock()
	result := s.publicCurrentSession(status)
	s.recordStamp("session.live_media_clear", result, nil, clientStamp{})
	return result, nil
}
