package hostapi

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxHdmiPrShellArchiveSize = 64 << 20

type hdmiPrShellHostService interface {
	HdmiPrShell(context.Context, string, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error)
}

type hdmiPrShellStoreHostService interface {
	ListHdmiPrShells(context.Context, string) (protocol.KitHdmiPrShellInventory, error)
	InstallHdmiPrShell(context.Context, string, int64, io.Reader) (protocol.KitHdmiPrShellInstall, error)
	SelectHdmiPrShell(context.Context, string, string) (protocol.HdmiPrShellBundleInfo, error)
	DeleteHdmiPrShell(context.Context, string, string) error
}

type hostHdmiPrShellPostRequest struct {
	Target            string               `json:"target"`
	Action            string               `json:"action"`
	BundlePath        string               `json:"bundle_path,omitempty"`
	PackageID         string               `json:"package_id,omitempty"`
	Persona           string               `json:"persona,omitempty"`
	RequiresHpsWindow bool                 `json:"requires_hps_window,omitempty"`
	GameID            string               `json:"game_id,omitempty"`
	ATADisk           *protocol.StagedDisk `json:"ata_disk,omitempty"`
}

type hostHdmiPrShellSelectRequest struct {
	Target    string `json:"target"`
	PackageID string `json:"package_id"`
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
			PackageID:         body.PackageID,
			Persona:           body.Persona,
			RequiresHpsWindow: body.RequiresHpsWindow,
			GameID:            body.GameID,
			ATADisk:           body.ATADisk,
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

	mux.HandleFunc("GET /api/v1/session/hdmi-pr-shells", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		svc, ok := coordinator.service.(hdmiPrShellStoreHostService)
		if !ok {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		inv, err := svc.ListHdmiPrShells(coordinator.scoped(r.Context()), target)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inv)
	})

	mux.HandleFunc("POST /api/v1/session/hdmi-pr-shells", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || types[0] != "application/octet-stream" || len(r.TransferEncoding) != 0 ||
			r.ContentLength < 1 || r.ContentLength > maxHdmiPrShellArchiveSize {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "HDMI+PR shell installation requires a bounded application/octet-stream archive")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxHdmiPrShellArchiveSize)
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		svc, ok := coordinator.service.(hdmiPrShellStoreHostService)
		if !ok {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		res, err := svc.InstallHdmiPrShell(coordinator.scoped(r.Context()), target, r.ContentLength, r.Body)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		status := http.StatusOK
		if res.Created {
			status = http.StatusCreated
		}
		writeJSON(w, status, res)
	})

	mux.HandleFunc("PUT /api/v1/session/hdmi-pr-shells/selection", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "HDMI+PR shell selection requires application/json")
			return
		}
		var body hostHdmiPrShellSelectRequest
		if decodeSingleJSON(w, r, &body) != nil {
			return
		}
		if protocol.ValidateDigest(body.PackageID) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid HDMI+PR shell package_id")
			return
		}
		target := strings.TrimSpace(body.Target)
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		svc, ok := coordinator.service.(hdmiPrShellStoreHostService)
		if !ok {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		info, err := svc.SelectHdmiPrShell(coordinator.scoped(r.Context()), target, body.PackageID)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	})

	mux.HandleFunc("DELETE /api/v1/session/hdmi-pr-shells/{package_id}", func(w http.ResponseWriter, r *http.Request) {
		pkgID := r.PathValue("package_id")
		if protocol.ValidateDigest(pkgID) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid HDMI+PR shell package_id")
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		coordinator := requestSessionCoordinator(s, service, r, target, true)
		svc, ok := coordinator.service.(hdmiPrShellStoreHostService)
		if !ok {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		if err := svc.DeleteHdmiPrShell(coordinator.scoped(r.Context()), target, pkgID); err != nil {
			writeSessionError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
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
