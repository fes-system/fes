package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

// WithHdmiPrShellStore enables the target /v1/hdmi-pr-shells bundle store endpoints.
func WithHdmiPrShellStore(store *hdmiprshell.Store) Option {
	return func(options *serverOptions) {
		options.hdmiPrShellStoreEnabled = true
		options.hdmiPrShellStore = store
	}
}

func registerHdmiPrShellStoreRoutes(mux *http.ServeMux, token string, store *hdmiprshell.Store, activePackageID func() string) {
	mux.Handle("GET /v1/hdmi-pr-shells", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			hdmiPrShellStoreUnavailable(w)
			return
		}
		inv, err := store.List(r.Context())
		if err != nil {
			hdmiPrShellStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inv)
	})))

	mux.Handle("POST /v1/hdmi-pr-shells", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			hdmiPrShellStoreUnavailable(w)
			return
		}
		if !exactContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
			r.ContentLength < 1 || r.ContentLength > hdmiprshell.MaxArchiveSize {
			writeBadRequest(w, r, "HDMI+PR shell installation requires a bounded application/octet-stream archive")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, hdmiprshell.MaxArchiveSize)
		info, created, err := store.Install(r.Context(), r.ContentLength, r.Body)
		if err != nil {
			hdmiPrShellStoreError(w, err)
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, protocol.KitHdmiPrShellInstall{Bundle: info, Created: created})
	})))

	mux.Handle("PUT /v1/hdmi-pr-shells/selection", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			hdmiPrShellStoreUnavailable(w)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request protocol.KitHdmiPrShellSelectionRequest
		if !exactContentType(r, "application/json") || len(r.TransferEncoding) != 0 ||
			decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			!kitPackageIDPattern.MatchString(request.PackageID) {
			writeBadRequest(w, r, "HDMI+PR shell selection requires one valid package_id object")
			return
		}
		info, err := store.Select(r.Context(), request.PackageID)
		if err != nil {
			hdmiPrShellStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	})))

	mux.Handle("DELETE /v1/hdmi-pr-shells/{package_id}", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			hdmiPrShellStoreUnavailable(w)
			return
		}
		packageID := r.PathValue("package_id")
		if !kitPackageIDPattern.MatchString(packageID) {
			writeBadRequest(w, r, "HDMI+PR shell removal requires a valid package identity")
			return
		}
		active := ""
		if activePackageID != nil {
			active = activePackageID()
		}
		if err := store.Remove(r.Context(), packageID, active); err != nil {
			hdmiPrShellStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
}

func hdmiPrShellStoreUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, string(protocol.CodeHdmiPrShellStoreUnavailable), "persistent HDMI+PR shell storage is unavailable")
}

func hdmiPrShellStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hdmiprshell.ErrBundleSelected):
		writeError(w, http.StatusConflict, string(protocol.CodeHdmiPrShellSelected), err.Error())
	case errors.Is(err, hdmiprshell.ErrBundleInUse):
		writeError(w, http.StatusConflict, string(protocol.CodeHdmiPrShellInUse), err.Error())
	case errors.Is(err, hdmiprshell.ErrBundleNotFound), errors.Is(err, hdmiprshell.ErrNoSelection), errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, string(protocol.CodeHdmiPrShellNotFound), err.Error())
	case errors.Is(err, hdmiprshell.ErrInvalidBundle), errors.Is(err, hdmiprshell.ErrSignatureRequired), errors.Is(err, hdmiprshell.ErrInvalidSignature):
		writeError(w, http.StatusBadRequest, string(protocol.CodeBadRequest), err.Error())
	default:
		hdmiPrShellStoreUnavailable(w)
	}
}

type hdmiPrShellController interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError)
}

func hdmiPrShellHandler(controller DevelopmentController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.HdmiPrShellRequest
		switch r.Method {
		case http.MethodGet:
			req = protocol.HdmiPrShellRequest{Action: "status"}
		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if !exactContentType(r, "application/json") || len(r.TransferEncoding) != 0 ||
				decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
				req.Action == "status" || !req.Valid() {
				writeBadRequest(w, r, protocol.HdmiPrShellRequestError().Message)
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		control, ok := controller.(hdmiPrShellController)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		_ = kitlease.Admitted(r.Context())
		status, apiErr := control.HdmiPrShell(r.Context(), req)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}
