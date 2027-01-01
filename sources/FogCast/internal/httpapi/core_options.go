package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsController interface {
	CoreOptions(context.Context, protocol.CoreOptionsRequest, protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError)
}

func coreOptionsHandler(controller DevelopmentController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req protocol.CoreOptionsRequest
		if !valid || !exactContentType(r, "application/json") || len(r.TransferEncoding) != 0 ||
			decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			!req.Valid() || b.Stream {
			writeBadRequest(w, r, protocol.CoreOptionsRequestError().Message)
			return
		}
		control, ok := controller.(coreOptionsController)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		status, apiErr := control.CoreOptions(r.Context(), req, b)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}

// savedCoreOptionsHandler serves the settings a port's next session starts
// with: reading needs no kit lease, a change does.
func savedCoreOptionsHandler(controller DevelopmentController, change bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req protocol.SavedCoreOptionsRequest
		if r.URL.RawQuery != "" || !exactContentType(r, "application/json") || len(r.TransferEncoding) != 0 ||
			decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF || !req.Valid() || change != (req.Set != nil) {
			writeBadRequest(w, r, protocol.CoreOptionsRequestError().Message)
			return
		}
		control, ok := controller.(interface {
			SavedCoreOptions(context.Context, protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, *protocol.APIError)
		})
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		options, apiErr := control.SavedCoreOptions(r.Context(), req)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, options)
	})
}
