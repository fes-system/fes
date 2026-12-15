// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

// HdmiPrShellController handles status and lifecycle actions for the
// DE25 persistent HDMI+PR static shell session.
type HdmiPrShellController interface {
	HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError)
	ActiveHdmiPrShellPackageID() string
}

// HdmiPrShellStore manages verified .fhshell bundles in persistent storage.
type HdmiPrShellStore interface {
	List(ctx context.Context) (protocol.KitHdmiPrShellInventory, error)
	Install(ctx context.Context, length int64, reader io.Reader) (protocol.HdmiPrShellBundleInfo, bool, error)
	Select(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error)
	Remove(ctx context.Context, packageID, activePackageID string) error
}

type hdmiPrShellHTTPHandler struct {
	ctrl                 HdmiPrShellController
	store                HdmiPrShellStore
	readOnly             bool
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newHdmiPrShellMux(
	fallback http.Handler,
	ctrl HdmiPrShellController,
	store HdmiPrShellStore,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	h := &hdmiPrShellHTTPHandler{
		ctrl:                 ctrl,
		store:                store,
		readOnly:             readOnly,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	if ctrl != nil {
		mux.Handle("GET /v1/session/hdmi-pr-shell", h.authenticate(http.HandlerFunc(h.handleSessionStatus)))
		if !readOnly {
			mux.Handle("POST /v1/session/hdmi-pr-shell", h.authenticate(http.HandlerFunc(h.handleSessionAction)))
		}
	}
	if store != nil {
		mux.Handle("GET /v1/hdmi-pr-shells", h.authenticate(http.HandlerFunc(h.handleList)))
		if !readOnly {
			mux.Handle("POST /v1/hdmi-pr-shells", h.authenticate(http.HandlerFunc(h.handleInstall)))
			mux.Handle("PUT /v1/hdmi-pr-shells/selection", h.authenticate(http.HandlerFunc(h.handleSelect)))
			mux.Handle("DELETE /v1/hdmi-pr-shells/{package_id}", h.authenticate(http.HandlerFunc(h.handleDelete)))
		}
	}
	mux.Handle("/", fallback)
	return mux
}

func (h *hdmiPrShellHTTPHandler) isAuthenticated(r *http.Request) bool {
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

func (h *hdmiPrShellHTTPHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.isAuthenticated(r) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func exactMediaType(r *http.Request, want string) bool {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		return false
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mediaType == want && len(params) == 0
}

func (h *hdmiPrShellHTTPHandler) handleSessionStatus(w http.ResponseWriter, r *http.Request) {
	st, apiErr := h.ctrl.HdmiPrShell(r.Context(), protocol.HdmiPrShellRequest{Action: "status"})
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *hdmiPrShellHTTPHandler) handleSessionAction(w http.ResponseWriter, r *http.Request) {
	if !exactMediaType(r, "application/json") || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, protocol.HdmiPrShellRequestError())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req protocol.HdmiPrShellRequest
	if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF || req.Action == "status" || !req.Valid() {
		writeProtocolError(w, http.StatusBadRequest, protocol.HdmiPrShellRequestError())
		return
	}
	st, apiErr := h.ctrl.HdmiPrShell(r.Context(), req)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *hdmiPrShellHTTPHandler) handleList(w http.ResponseWriter, r *http.Request) {
	inv, err := h.store.List(r.Context())
	if err != nil {
		writeHdmiPrShellStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func (h *hdmiPrShellHTTPHandler) handleInstall(w http.ResponseWriter, r *http.Request) {
	if !exactMediaType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > prshell.MaxArchiveSize {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "HDMI+PR shell installation requires a bounded application/octet-stream archive",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, prshell.MaxArchiveSize)
	info, created, err := h.store.Install(r.Context(), r.ContentLength, r.Body)
	if err != nil {
		writeHdmiPrShellStoreError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, protocol.KitHdmiPrShellInstall{Bundle: info, Created: created})
}

func (h *hdmiPrShellHTTPHandler) handleSelect(w http.ResponseWriter, r *http.Request) {
	if !exactMediaType(r, "application/json") || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "HDMI+PR shell selection requires one valid package_id object",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request protocol.KitHdmiPrShellSelectionRequest
	if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		!devPackageIDRE.MatchString(request.PackageID) {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "HDMI+PR shell selection requires one valid package_id object",
		})
		return
	}
	info, err := h.store.Select(r.Context(), request.PackageID)
	if err != nil {
		writeHdmiPrShellStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *hdmiPrShellHTTPHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	packageID := r.PathValue("package_id")
	if !devPackageIDRE.MatchString(packageID) {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "HDMI+PR shell removal requires a valid package identity",
		})
		return
	}
	active := ""
	if h.ctrl != nil {
		active = h.ctrl.ActiveHdmiPrShellPackageID()
	}
	if err := h.store.Remove(r.Context(), packageID, active); err != nil {
		writeHdmiPrShellStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeHdmiPrShellStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, prshell.ErrBundleSelected):
		writeProtocolError(w, http.StatusConflict, &protocol.APIError{Code: protocol.CodeHdmiPrShellSelected, Message: err.Error()})
	case errors.Is(err, prshell.ErrBundleInUse):
		writeProtocolError(w, http.StatusConflict, &protocol.APIError{Code: protocol.CodeHdmiPrShellInUse, Message: err.Error()})
	case errors.Is(err, prshell.ErrBundleNotFound), errors.Is(err, prshell.ErrNoSelection), errors.Is(err, os.ErrNotExist):
		writeProtocolError(w, http.StatusNotFound, &protocol.APIError{Code: protocol.CodeHdmiPrShellNotFound, Message: err.Error()})
	case errors.Is(err, prshell.ErrInvalidBundle), errors.Is(err, prshell.ErrSignatureRequired), errors.Is(err, prshell.ErrInvalidSignature):
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()})
	default:
		writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
			Code:    protocol.CodeHdmiPrShellStoreUnavailable,
			Message: "persistent HDMI+PR shell storage is unavailable",
		})
	}
}
