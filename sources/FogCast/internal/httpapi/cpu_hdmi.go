package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiController interface {
	CpuHdmi(context.Context, protocol.CpuHdmiRequest, protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError)
}

func cpuHdmiHandler(controller DevelopmentController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req protocol.CpuHdmiRequest
		if !valid || !exactContentType(r, "application/json") || len(r.TransferEncoding) != 0 ||
			decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			!req.Valid() || b.Stream {
			writeBadRequest(w, r, protocol.CpuHdmiRequestError().Message)
			return
		}
		control, ok := controller.(cpuHdmiController)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		status, apiErr := control.CpuHdmi(r.Context(), req, b)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}
