package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	internallease "github.com/fes-system/fes/sources/software/internal/kitlease"
	contractlease "github.com/fes-system/fes/sources/software/kitlease"
)

const KitLeaseHeader = "X-FogCast-Kit-Lease"

func WithKitLease(manager *internallease.Manager) Option {
	return func(options *serverOptions) { options.kitLease = manager }
}

func leaseError(w http.ResponseWriter, err error) {
	status, code := http.StatusConflict, "KIT_LEASE_BUSY"
	switch {
	case errors.Is(err, internallease.ErrInvalid):
		status, code = http.StatusBadRequest, "KIT_LEASE_INVALID"
	case errors.Is(err, internallease.ErrLease):
		status, code = http.StatusForbidden, "KIT_LEASE_REQUIRED"
	case errors.Is(err, internallease.ErrBlocked):
		status, code = http.StatusServiceUnavailable, "KIT_LEASE_BLOCKED"
	}
	writeError(w, status, code, code)
}

const kitLeaseRevokingClaimWait = 2 * time.Second

func claimWithRevokingWait(ctx context.Context, manager *internallease.Manager, claim func() (contractlease.Grant, error)) (contractlease.Grant, error) {
	grant, err := claim()
	if !errors.Is(err, internallease.ErrBusy) {
		return grant, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, kitLeaseRevokingClaimWait)
	defer cancel()
	settled, settleErr := manager.Settled(waitCtx)
	if settleErr != nil || (settled.State != "free" && settled.State != "blocked") {
		return grant, err
	}
	return claim()
}

func registerKitLeaseRoutes(mux *http.ServeMux, token string, manager *internallease.Manager) {
	for _, action := range []string{"claim", "resume"} {
		mux.Handle("POST /v1/kit/local/"+action, authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			if err != nil || ip == nil || !ip.IsLoopback() {
				http.Error(w, "local access required", http.StatusForbidden)
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1))
			if err != nil || len(body) != 0 {
				leaseError(w, internallease.ErrInvalid)
				return
			}
			var grant contractlease.Grant
			if action == "claim" {
				grant, err = claimWithRevokingWait(r.Context(), manager, manager.ClaimLocal)
			} else {
				grant, err = manager.ResumeLocal()
			}
			if err != nil {
				leaseError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, grant)
		})))
	}
	mux.Handle("GET /v1/kit/lease", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, manager.Status()) })))
	mux.Handle("GET /v1/kit/maintenance", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, err := manager.MaintenanceStatusChecked()
		if err != nil {
			leaseError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})))
	for _, action := range []string{"start", "end", "resume"} {
		mux.Handle("POST /v1/kit/maintenance/"+action, authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			var result any
			var err error
			if action == "start" {
				var request contractlease.MaintenanceStartRequest
				if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF {
					leaseError(w, internallease.ErrInvalid)
					return
				}
				result, err = manager.StartMaintenance(r.Header.Get(KitLeaseHeader), request)
			} else {
				var request contractlease.MaintenanceEndRequest
				if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF {
					leaseError(w, internallease.ErrInvalid)
					return
				}
				if action == "resume" {
					result, err = manager.ResumeMaintenance(r.Header.Get(KitLeaseHeader), request)
				} else {
					result, err = manager.EndMaintenance(r.Header.Get(KitLeaseHeader), request)
				}
			}
			if err != nil {
				leaseError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, result)
		})))
	}
	for _, action := range []string{"claim", "renew", "release", "takeover"} {
		mux.Handle("POST /v1/kit/"+action, authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			var result any
			var err error
			switch action {
			case "claim":
				var request contractlease.ClaimRequest
				if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF {
					leaseError(w, internallease.ErrInvalid)
					return
				}
				result, err = claimWithRevokingWait(r.Context(), manager, func() (contractlease.Grant, error) {
					return manager.Claim(request)
				})
			case "takeover":
				var request contractlease.TakeoverRequest
				if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF {
					leaseError(w, internallease.ErrInvalid)
					return
				}
				result, err = manager.Takeover(request)
			default:
				body, readErr := io.ReadAll(r.Body)
				if readErr != nil || len(body) != 0 {
					leaseError(w, internallease.ErrInvalid)
					return
				}
				if action == "renew" {
					result, err = manager.Renew(r.Header.Get(KitLeaseHeader))
				} else {
					result, err = manager.Release(r.Header.Get(KitLeaseHeader))
				}
			}
			if err != nil {
				leaseError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, result)
		})))
	}
}

func hostlessMutationDenied(status contractlease.Status, path string) bool {
	if status.Owner != contractlease.HostlessOwner {
		return false
	}
	return !contractlease.HostlessAllows(status, path)
}

func guardKitLease(next http.Handler, token string, manager *internallease.Manager) http.Handler {
	guarded := authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaseContext, done, err := manager.Begin(r.Header.Get(KitLeaseHeader))
		if err != nil {
			leaseError(w, err)
			return
		}
		defer done()
		if hostlessMutationDenied(manager.Status(), r.URL.Path) {
			writeError(w, http.StatusForbidden, "KIT_LEASE_DENIED", "hostless owner cannot mutate this path")
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		// Cancellation must interrupt a stalled upload, including net/http body reads.
		cancelled := make(chan struct{})
		stop := context.AfterFunc(leaseContext, func() {
			defer close(cancelled)
			cancel()
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		})
		defer func() {
			if !stop() {
				<-cancelled
			}
		}()
		ctx = internallease.WithGeneration(ctx, internallease.Generation(leaseContext))
		ctx = internallease.WithLeaseLifetime(ctx, leaseContext)
		next.ServeHTTP(w, r.WithContext(internallease.WithAdmission(ctx)))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/session/hdmi-pr-shell" {
			guarded.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/session/recording", "/v1/launcher/pairing", "/v1/session/display", "/v1/session/cpu-hdmi", "/v1/session/core-options", "/v1/development/media-stream", "/v1/development/media", "/v1/development/live-media", "/v1/development/clear-media", "/v1/development/insert-media", "/v1/development/eject-media", "/v1/library/media/insert", "/v1/library/media/save", "/v1/library/media/record/discard", "/v1/library/core/load", "/v1/library/core/compose", "/v1/library/core/parts", "/v1/library/core/settings", "/v1/library/disk-images", "/v1/library/disc-images", "/v1/library/soundfonts", "/v1/stop", "/v1/development/rbf", "/v1/development/core", "/v1/development/core/parts", "/v1/development/reboot", "/v1/kit/reboot", "/v1/kit/shutdown", "/v1/kit/debug/snapshot-before-reboot", "/v1/input/attach", "/v1/input/local-keyboard", "/v1/input/detach", "/v1/input/stream", "/v1/update/stage", "/v1/update/activate", "/v1/update/confirm", "/v1/update/keep", "/v1/update/unkeep", "/v1/update/delete", "/v1/mesh/content/pull", "/v1/mesh/content/link":
			guarded.ServeHTTP(w, r)
		case "/v1/update/rollback":
			status := manager.Status()
			maintenance, err := manager.MaintenanceStatusChecked()
			if err == nil && status.State == "recovery-required" && maintenance.State == "blocked" {
				authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hostlessMutationDenied(manager.Status(), r.URL.Path) {
						writeError(w, http.StatusForbidden, "KIT_LEASE_DENIED", "hostless owner cannot mutate this path")
						return
					}
					// Appliance rollback has its own coordinator, which stops the
					// runtime and proves idle before requesting a reboot. It is the
					// recovery route for this exact stale maintenance state.
					next.ServeHTTP(w, r)
				})).ServeHTTP(w, r)
				return
			}
			guarded.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}
