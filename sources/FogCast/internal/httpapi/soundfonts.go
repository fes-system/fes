package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type soundFontController interface {
	SoundFont(context.Context, string) (protocol.SoundFontStatus, *protocol.APIError)
	StageSoundFont(context.Context, string, int64, io.Reader) (protocol.SoundFontStatus, *protocol.APIError)
}

// registerSoundFontRoutes adds the read-only probe and the lease-gated upload.
func registerSoundFontRoutes(mux *http.ServeMux, token string, controller DevelopmentController) {
	handle := func(path string, upload bool) {
		mux.Handle(path, authenticate(token, exactMethod(http.MethodPost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, ok := controller.(soundFontController)
			if !ok {
				writeAPIError(w, 400, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
				return
			}
			digests := r.Header.Values(protocol.SoundFontHeader)
			if r.URL.RawQuery != "" || len(digests) != 1 || protocol.ValidateDigest(digests[0]) != nil || len(r.TransferEncoding) != 0 {
				writeBadRequest(w, r, "SoundFont request requires one digest")
				return
			}
			var result protocol.SoundFontStatus
			var apiErr *protocol.APIError
			if upload {
				if !exactContentType(r, "application/octet-stream") || !protocol.AdmitSoundFontSize(r.ContentLength) {
					writeBadRequest(w, r, "SoundFont upload requires a valid .sf2 file up to 192 MiB")
					return
				}
				deadline := time.Now().Add(diskImageUploadBudget(r.ContentLength))
				rc := http.NewResponseController(w)
				if rc.SetReadDeadline(deadline) == nil {
					defer rc.SetReadDeadline(time.Time{})
				}
				if rc.SetWriteDeadline(deadline) == nil {
					defer rc.SetWriteDeadline(time.Time{})
				}
				r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
				result, apiErr = c.StageSoundFont(r.Context(), digests[0], r.ContentLength, r.Body)
			} else {
				if r.ContentLength > 0 {
					writeBadRequest(w, r, "SoundFont probe takes no body")
					return
				}
				result, apiErr = c.SoundFont(r.Context(), digests[0])
			}
			if apiErr != nil {
				setRequestError(r, apiErr.Code)
				writeAPIError(w, statusForError(apiErr.Code), apiErr)
				return
			}
			writeJSON(w, 200, result)
		}))))
	}
	handle("/v1/library/soundfonts/probe", false)
	handle("/v1/library/soundfonts", true)
}
