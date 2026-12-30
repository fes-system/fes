// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

type kitControlHandler struct {
	controller           targethttp.Controller
	leaseMgr             *KitLeaseManager
	flightDiag           *FlightRecorder
	onKitReboot          func()
	readOnly             bool
	allowUnauthenticated bool
	hasToken             bool
	tokenDigest          [32]byte
}

func newKitControlMux(
	fallback http.Handler,
	controller targethttp.Controller,
	leaseMgr *KitLeaseManager,
	flightDiag *FlightRecorder,
	onKitReboot func(),
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	h := &kitControlHandler{
		controller:           controller,
		leaseMgr:             leaseMgr,
		flightDiag:           flightDiag,
		onKitReboot:          onKitReboot,
		readOnly:             readOnly,
		allowUnauthenticated: allowUnauthenticated,
		hasToken:             token != "",
		tokenDigest:          sha256.Sum256([]byte(token)),
	}
	mux := http.NewServeMux()
	if leaseMgr != nil {
		mux.Handle("GET /v1/kit/lease", h.authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, leaseMgr.Status())
		})))
		mux.Handle("GET /v1/kit/maintenance", h.authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			st, err := leaseMgr.MaintenanceStatus()
			if err != nil {
				writeKitLeaseError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, st)
		})))
	}
	if flightDiag != nil {
		mux.Handle("GET /v1/kit/debug/events", h.authenticate(http.HandlerFunc(h.handleDebugEvents)))
	}
	if !readOnly {
		if leaseMgr != nil {
			for _, action := range []string{"claim", "renew", "release", "takeover"} {
				act := action
				mux.Handle("POST /v1/kit/"+act, h.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					h.handleLeaseAction(w, r, act)
				})))
			}
			for _, action := range []string{"start", "end", "resume"} {
				act := action
				mux.Handle("POST /v1/kit/maintenance/"+act, h.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					h.handleMaintenanceAction(w, r, act)
				})))
			}
		}
		if onKitReboot != nil || controller != nil {
			mux.Handle("POST /v1/kit/reboot", h.authenticate(http.HandlerFunc(h.handleKitReboot)))
		}
		if flightDiag != nil {
			mux.Handle("POST /v1/kit/debug/snapshot-before-reboot", h.authenticate(http.HandlerFunc(h.handleSnapshotBeforeReboot)))
		}
	}
	mux.Handle("/", fallback)
	if leaseMgr != nil {
		return h.guardKitLease(mux)
	}
	return mux
}

func (h *kitControlHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, h.allowUnauthenticated, h.hasToken, h.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeKitLeaseError(w http.ResponseWriter, err error) {
	status, code := http.StatusConflict, "KIT_LEASE_BUSY"
	switch {
	case errors.Is(err, ErrKitLeaseInvalid):
		status, code = http.StatusBadRequest, "KIT_LEASE_INVALID"
	case errors.Is(err, ErrKitLeaseRequired):
		status, code = http.StatusForbidden, "KIT_LEASE_REQUIRED"
	case errors.Is(err, ErrKitLeaseBlocked):
		status, code = http.StatusServiceUnavailable, "KIT_LEASE_BLOCKED"
	}
	writeProtocolError(w, status, &protocol.APIError{
		Code:    protocol.ErrorCode(code),
		Message: code,
	})
}

func (h *kitControlHandler) handleLeaseAction(w http.ResponseWriter, r *http.Request, action string) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var result any
	var err error
	switch action {
	case "claim":
		var req kitlease.ClaimRequest
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeKitLeaseError(w, ErrKitLeaseInvalid)
			return
		}
		result, err = h.leaseMgr.Claim(req)
	case "takeover":
		var req kitlease.TakeoverRequest
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeKitLeaseError(w, ErrKitLeaseInvalid)
			return
		}
		result, err = h.leaseMgr.Takeover(req)
	default:
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil || len(body) != 0 {
			writeKitLeaseError(w, ErrKitLeaseInvalid)
			return
		}
		if action == "renew" {
			result, err = h.leaseMgr.Renew(r.Header.Get(KitLeaseHeader))
		} else {
			result, err = h.leaseMgr.Release(r.Header.Get(KitLeaseHeader))
		}
	}
	if err != nil {
		writeKitLeaseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *kitControlHandler) handleMaintenanceAction(w http.ResponseWriter, r *http.Request, action string) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var result any
	var err error
	if action == "start" {
		var req kitlease.MaintenanceStartRequest
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeKitLeaseError(w, ErrKitLeaseInvalid)
			return
		}
		result, err = h.leaseMgr.StartMaintenance(r.Header.Get(KitLeaseHeader), req)
	} else {
		var req kitlease.MaintenanceEndRequest
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeKitLeaseError(w, ErrKitLeaseInvalid)
			return
		}
		if action == "resume" {
			result, err = h.leaseMgr.ResumeMaintenance(r.Header.Get(KitLeaseHeader), req)
		} else {
			result, err = h.leaseMgr.EndMaintenance(r.Header.Get(KitLeaseHeader), req)
		}
	}
	if err != nil {
		writeKitLeaseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *kitControlHandler) handleKitReboot(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) != 0 {
		writeProtocolBadRequest(w, "kit reboot request body must be empty")
		return
	}
	if h.flightDiag != nil {
		h.flightDiag.Append(FlightEvent{
			Layer:    FlightLayerTarget,
			Kind:     FlightKindFenceRecovery,
			Severity: "warn",
			Detail:   map[string]any{"operation": "kit_reboot"},
		})
	}
	if h.controller == nil || h.controller.Status().State != protocol.StateIdle {
		writeProtocolError(w, http.StatusConflict, &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "kit reboot requires an idle kit",
		})
		return
	}
	if h.onKitReboot == nil {
		writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
			Code:    protocol.CodeMiSTerUnavailable,
			Message: "kit reboot is unavailable",
		})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, "{\"rebooting\":true}\n")
	_ = http.NewResponseController(w).Flush()
	h.onKitReboot()
}

func (h *kitControlHandler) handleDebugEvents(w http.ResponseWriter, r *http.Request) {
	limit := MaxFlightEventLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxFlightEventLimit {
			writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
				Code:    "DIAGNOSTIC_LIMIT_INVALID",
				Message: "diagnostic event limit is invalid",
			})
			return
		}
		limit = n
	}
	events := h.flightDiag.Events(limit)
	writeJSON(w, http.StatusOK, struct {
		Events []FlightEvent `json:"events"`
		Count  int           `json:"count"`
	}{Events: events, Count: len(events)})
}

func (h *kitControlHandler) handleSnapshotBeforeReboot(w http.ResponseWriter, r *http.Request) {
	if h.leaseMgr == nil {
		writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
			Code:    "DIAGNOSTIC_UNAVAILABLE",
			Message: "kit lease is unavailable",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req FlightSnapshotRequest
	if err := dec.Decode(&req); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    "DIAGNOSTIC_REQUEST_INVALID",
			Message: "snapshot request is invalid",
		})
		return
	}
	if err := ValidateSnapshotRequest(req); err != nil {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    "DIAGNOSTIC_REQUEST_INVALID",
			Message: "snapshot request is invalid",
		})
		return
	}
	if req.LeaseGen != h.leaseMgr.Status().Generation {
		writeProtocolError(w, http.StatusConflict, &protocol.APIError{
			Code:    "KIT_LEASE_GENERATION_MISMATCH",
			Message: "snapshot lease generation is stale",
		})
		return
	}
	h.flightDiag.Append(FlightEvent{
		FlightID: req.FlightID,
		LeaseGen: req.LeaseGen,
		RunID:    req.RunID,
		Layer:    FlightLayerTarget,
		Kind:     FlightKindFenceRecovery,
		Severity: "ok",
		Detail:   map[string]any{"operation": "snapshot_before_reboot"},
	})
	res, err := h.flightDiag.SnapshotBeforeReboot(r.Context(), req)
	if err != nil {
		writeProtocolError(w, http.StatusInternalServerError, &protocol.APIError{
			Code:    "DIAGNOSTIC_SNAPSHOT_FAILED",
			Message: "diagnostic snapshot could not be persisted",
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func isKitLeaseGuardedRoute(r *http.Request) bool {
	if r.Method == http.MethodPost && (r.URL.Path == "/v1/session/hdmi-pr-shell" || r.URL.Path == "/v1/boot/os") {
		return true
	}
	switch r.URL.Path {
	case "/v1/launch",
		"/v2/launch",
		"/v1/stop",
		"/v1/boot/upload",
		"/v1/storage/data-partition/expand",
		"/v1/ota/stage",
		"/v1/ota/activate",
		"/v1/ota/confirm",
		"/v1/ota/rollback",
		"/v1/ota/cancel",
		"/v1/session/display",
		"/v1/session/cpu-hdmi",
		"/v1/session/recording",
		"/v1/development/media",
		"/v1/development/media-stream",
		"/v1/development/live-media",
		"/v1/development/clear-media",
		"/v1/development/insert-media",
		"/v1/development/eject-media",
		"/v1/development/rbf",
		"/v1/development/core",
		"/v1/development/core/parts",
		"/v1/development/reboot",
		"/v1/development/input/keyboard",
		"/v1/development/input/gamepad",
		"/v1/development/input/mouse",
		"/v1/development/input/reset",
		"/v1/library/media/insert",
		"/v1/library/media/save",
		"/v1/library/media/record/discard",
		"/v1/library/core/load",
		"/v1/library/core/compose",
		"/v1/library/core/parts",
		"/v1/library/core/settings",
		"/v1/library/disk-images",
		"/v1/library/disc-images",
		"/v1/library/soundfonts",
		"/v1/zx81-tape/capture",
		"/v1/zx81-tape/acknowledge",
		"/v1/input/attach",
		"/v1/input/local-keyboard",
		"/v1/input/detach",
		"/v1/input/stream",
		"/v1/mesh/content/pull",
		"/v1/mesh/content/link",
		"/v1/kit/reboot",
		"/v1/kit/debug/snapshot-before-reboot":
		return true
	default:
		return false
	}
}

func (h *kitControlHandler) guardKitLease(next http.Handler) http.Handler {
	guarded := h.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaseCtx, done, err := h.leaseMgr.Admit(r.Header.Get(KitLeaseHeader))
		if err != nil {
			writeKitLeaseError(w, err)
			return
		}
		defer done()
		if leaseCtx != nil {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			cancelled := make(chan struct{})
			stop := context.AfterFunc(leaseCtx, func() {
				defer close(cancelled)
				cancel()
				_ = http.NewResponseController(w).SetReadDeadline(time.Now())
			})
			defer func() {
				if !stop() {
					<-cancelled
				}
			}()
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isKitLeaseGuardedRoute(r) {
			guarded.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
