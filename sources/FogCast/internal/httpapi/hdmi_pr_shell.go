package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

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
