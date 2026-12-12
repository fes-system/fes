// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
)

const maxBootOSBodyBytes = 4096

// BootOSStatus describes the dual-boot selector state visible from TamaGo.
type BootOSStatus struct {
	Active  string `json:"active"`
	Default string `json:"default"`
	Next    string `json:"next"`
	Source  string `json:"source,omitempty"`
	Error   string `json:"error,omitempty"`
}

// BootOSRequest selects linux or tamago for the next reboot or persistently.
type BootOSRequest struct {
	Target  string `json:"target"`
	Persist bool   `json:"persist"`
	Reboot  bool   `json:"reboot"`
}

// BootOSResult reports the updated selector state after POST /v1/boot/os.
type BootOSResult struct {
	BootOSStatus
	Selected  string `json:"selected"`
	Persist   bool   `json:"persist"`
	Rebooting bool   `json:"rebooting"`
}

// BootSwitcher persists dual-boot selector queries and updates on writable storage.
type BootSwitcher interface {
	BootOSStatus(ctx context.Context) (BootOSStatus, error)
	SelectBootOS(ctx context.Context, req BootOSRequest) (BootOSResult, error)
}

type bootOSHandler struct {
	switcher             BootSwitcher
	onReboot             func()
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newBootOSMux(fallback http.Handler, switcher BootSwitcher, onReboot func(), token string, allowUnauthenticated bool) http.Handler {
	h := &bootOSHandler{
		switcher:             switcher,
		onReboot:             onReboot,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/boot/os", h.authenticate(http.HandlerFunc(h.handleStatus)))
	mux.Handle("POST /v1/boot/os", h.authenticate(http.HandlerFunc(h.handleSelect)))
	mux.Handle("/", fallback)
	return mux
}

func (h *bootOSHandler) isAuthenticated(r *http.Request) bool {
	if h.allowUnauthenticated {
		return true
	}
	if !h.hasToken {
		return false
	}
	authz := r.Header.Values("Authorization")
	if len(authz) != 1 {
		return false
	}
	provided, ok := parseBearerToken(authz[0])
	if !ok {
		return false
	}
	actual := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(actual[:], h.tokenDigest[:]) == 1
}

func (h *bootOSHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.isAuthenticated(r) {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *bootOSHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.switcher.BootOSStatus(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "boot_switch_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *bootOSHandler) handleSelect(w http.ResponseWriter, r *http.Request) {
	var req BootOSRequest
	hasBody, ok := decodeOptionalJSON(w, r, maxBootOSBodyBytes, &req)
	if !ok {
		return
	}
	if !hasBody || !bootconfig.ValidTarget(req.Target) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "target must be linux or tamago")
		return
	}
	res, err := h.switcher.SelectBootOS(r.Context(), req)
	if err != nil {
		if errors.Is(err, bootconfig.ErrInvalidTarget) || errors.Is(err, bootconfig.ErrInvalidConfig) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "boot_switch_error", err.Error())
		return
	}
	res.Rebooting = req.Reboot && h.onReboot != nil
	writeJSON(w, http.StatusOK, res)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if res.Rebooting {
		h.onReboot()
	}
}
