package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"

	"github.com/fes-system/fes/sources/software/protocol"
)

type nativeCaptureController interface {
	NativeCapture(context.Context, protocol.NativeCaptureRequest, string) (protocol.NativeCaptureResult, *protocol.APIError)
}

func nativeCaptureHandler(controller Controller) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		peer := addr.Addr().Unmap()
		if err != nil || !peer.Is4() || !peer.IsPrivate() {
			writeError(w, http.StatusForbidden, "KIT_LEASE_DENIED", "native capture requires a private IPv4 peer")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		req, ok := readNativeCaptureRequest(r.Body)
		if !ok || !exactContentType(r, "application/json") {
			writeBadRequest(w, r, "invalid native capture request")
			return
		}
		control, ok := controller.(nativeCaptureController)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "native capture is unavailable"})
			return
		}
		result, apiErr := control.NativeCapture(r.Context(), req, peer.String())
		if apiErr != nil {
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// Consume each field exactly once. Only start accepts a callback port and ticket.
func readNativeCaptureRequest(body io.Reader) (protocol.NativeCaptureRequest, bool) {
	var req protocol.NativeCaptureRequest
	d := json.NewDecoder(body)
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return req, false
	}
	fields := map[string]any{"action": &req.Action, "capture_id": &req.CaptureID, "package_id": &req.PackageID,
		"core_generation": &req.CoreGeneration, "port": &req.Port, "ticket": &req.Ticket}
	for d.More() {
		name, err := d.Token()
		key, ok := name.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return req, false
		}
		delete(fields, key)
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || d.Decode(&struct{}{}) != io.EOF || !req.Valid() {
		return req, false
	}
	if req.Action == "start" {
		return req, len(fields) == 0
	}
	return req, len(fields) == 2 && fields["port"] != nil && fields["ticket"] != nil
}
