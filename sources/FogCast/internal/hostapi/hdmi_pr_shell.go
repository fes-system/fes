package hostapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellHostService interface {
	HdmiPrShell(context.Context, string, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error)
}

type hostHdmiPrShellPostRequest struct {
	Target            string `json:"target"`
	Action            string `json:"action"`
	BundlePath        string `json:"bundle_path,omitempty"`
	Persona           string `json:"persona,omitempty"`
	RequiresHpsWindow bool   `json:"requires_hps_window,omitempty"`
}

func registerHdmiPrShellRoute(mux *http.ServeMux, service Service, s *sessionCoordinator) {
	mux.HandleFunc("GET /api/v1/session/hdmi-pr-shell", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		svc, ok := coordinator.service.(hdmiPrShellHostService)
		if !ok {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		status, err := svc.HdmiPrShell(coordinator.scoped(r.Context()), target, protocol.HdmiPrShellRequest{Action: "status"})
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})

	mux.HandleFunc("POST /api/v1/session/hdmi-pr-shell", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 {
			writeSessionError(w, protocol.HdmiPrShellRequestError())
			return
		}
		var body hostHdmiPrShellPostRequest
		if decodeSingleJSON(w, r, &body) != nil {
			return
		}
		target := strings.TrimSpace(body.Target)
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		req := protocol.HdmiPrShellRequest{
			Action:            body.Action,
			BundlePath:        body.BundlePath,
			Persona:           body.Persona,
			RequiresHpsWindow: body.RequiresHpsWindow,
		}
		if req.Action == "status" || !req.Valid() {
			writeSessionError(w, protocol.HdmiPrShellRequestError())
			return
		}
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		status, err := coordinator.hdmiPrShell(r.Context(), target, req)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}

func (s *sessionCoordinator) hdmiPrShell(ctx context.Context, target string, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	var empty protocol.HdmiPrShellStatus
	if !s.begin() {
		return empty, busyError()
	}
	defer s.end()
	s.observationMu.Lock()
	defer s.observationMu.Unlock()
	svc, ok := s.service.(hdmiPrShellHostService)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return svc.HdmiPrShell(s.scoped(ctx), target, req)
}
