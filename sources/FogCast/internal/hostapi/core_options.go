package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsHostService interface {
	CoreOptions(context.Context, protocol.CoreOptionsRequest, protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error)
}

func registerCoreOptionsRoute(mux *http.ServeMux, s *sessionCoordinator) {
	mux.HandleFunc("POST /api/v1/session/core-options", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		types := r.Header.Values("Content-Type")
		if !valid || b.Stream || len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 {
			writeSessionError(w, protocol.CoreOptionsRequestError())
			return
		}
		var req protocol.CoreOptionsRequest
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		if !req.Valid() {
			writeSessionError(w, protocol.CoreOptionsRequestError())
			return
		}
		target := s
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		if len(ids) > 1 {
			writeSessionError(w, protocol.CoreOptionsIdentityError())
			return
		}
		if len(ids) == 1 {
			target = s.forSessionID(ids[0])
		} else {
			if resolver, ok := s.service.(interface{ TargetNameForID(string) string }); ok && b.Target == "" && b.TargetID != "" {
				target = s.forTarget(resolver.TargetNameForID(b.TargetID))
			} else if b.Target != "" {
				target = s.forTarget(b.Target)
			}
		}
		status, err := target.coreOptions(r.Context(), req, b, ids)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}

func (s *sessionCoordinator) coreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding, ids []string) (protocol.CoreOptions, error) {
	var empty protocol.CoreOptions
	if len(ids) == 1 && (ids[0] == "" || ids[0] != s.id) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	if !s.matchesSessionTargetBinding(ctx, b) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	if !s.begin() {
		return empty, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if len(ids) == 1 && ids[0] != s.id {
		return empty, protocol.CoreOptionsIdentityError()
	}
	svc, ok := s.service.(coreOptionsHostService)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return svc.CoreOptions(s.scoped(ctx), req, b)
}

type savedCoreOptionsService interface {
	SavedCoreOptions(context.Context, protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, error)
}

// registerSavedCoreOptions serves the settings a port's next session starts
// with. POST carries the whole request, a read included.
func registerSavedCoreOptions(mux *http.ServeMux, service Service) {
	mux.HandleFunc("POST "+savedCoreOptionsPath, func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(savedCoreOptionsService)
		if !ok {
			writeError(w, 501, "UNSUPPORTED_OPERATION", "core settings are unavailable")
			return
		}
		var req protocol.SavedCoreOptionsRequest
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		if !req.Valid() {
			writeError(w, 400, "BAD_REQUEST", protocol.CoreOptionsRequestError().Message)
			return
		}
		options, err := s.SavedCoreOptions(r.Context(), req)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, options)
	})
}

const savedCoreOptionsPath = "/api/v1/library/core-options"
