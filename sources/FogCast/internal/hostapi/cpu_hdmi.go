package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiHostService interface {
	CpuHdmi(context.Context, protocol.CpuHdmiRequest, protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error)
}

func registerCpuHdmiRoute(mux *http.ServeMux, s *sessionCoordinator) {
	mux.HandleFunc("POST /api/v1/session/cpu-hdmi", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		types := r.Header.Values("Content-Type")
		if !valid || b.Stream || len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 {
			writeSessionError(w, protocol.CpuHdmiRequestError())
			return
		}
		var req protocol.CpuHdmiRequest
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		if !req.Valid() {
			writeSessionError(w, protocol.CpuHdmiRequestError())
			return
		}
		target := s
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		if len(ids) > 1 {
			writeSessionError(w, protocol.CpuHdmiIdentityError())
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
		status, err := target.cpuHdmi(r.Context(), req, b, ids)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}

func (s *sessionCoordinator) cpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding, ids []string) (protocol.CpuHdmiStatus, error) {
	var empty protocol.CpuHdmiStatus
	if len(ids) == 1 && (ids[0] == "" || ids[0] != s.id) {
		return empty, protocol.CpuHdmiIdentityError()
	}
	if !s.matchesSessionTargetBinding(ctx, b) {
		return empty, protocol.CpuHdmiIdentityError()
	}
	if !s.begin() {
		return empty, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	if len(ids) == 1 && ids[0] != s.id {
		return empty, protocol.CpuHdmiIdentityError()
	}
	svc, ok := s.service.(cpuHdmiHostService)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return svc.CpuHdmi(s.scoped(ctx), req, b)
}
