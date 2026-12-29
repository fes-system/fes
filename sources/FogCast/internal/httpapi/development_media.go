package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/fes-system/fes/sources/software/protocol"
)

type developmentMediaController interface {
	LoadDevelopmentMedia(context.Context, int64, io.Reader, protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError)
}

func developmentMediaHandler(controller DevelopmentController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
		limit := protocol.MaxDevelopmentMediaBytes
		size := r.ContentLength
		binding.Stream = r.URL.Path == "/v1/development/media-stream"
		if binding.Stream {
			games, bases := r.Header.Values(protocol.MediaGameHeader), r.Header.Values(protocol.MediaBaseHeader)
			if len(games) != 0 || len(bases) != 0 {
				if len(games) != 1 || len(bases) != 1 || !protocol.ValidMediaGameID(games[0]) || protocol.ValidateDigest(bases[0]) != nil {
					valid = false
				} else {
					binding.GameID, binding.BaseMediaID = games[0], bases[0]
				}
			}
			if extensions := r.Header.Values(protocol.MediaExtensionHeader); len(extensions) != 0 {
				binding.Extension = extensions[0]
				valid = valid && len(extensions) == 1 && binding.Extension != "" && binding.Valid()
			}
			if staged := r.Header.Values(protocol.StagedMediaHeader); len(staged) != 0 {
				var err error
				size, err = strconv.ParseInt(staged[0], 10, 64)
				binding.Staged = true
				valid = valid && len(staged) == 1 && err == nil && r.ContentLength == 0 && binding.Valid()
			}
			limit = binding.StreamTransportLimit()
		}
		if !valid || !exactContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 || size < 1 || size > limit {
			writeBadRequest(w, r, protocol.DevelopmentMediaRequestError().Message)
			return
		}
		loader, ok := controller.(developmentMediaController)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		status, apiErr := loader.LoadDevelopmentMedia(r.Context(), size, r.Body, binding)
		setRequestState(r, status)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeStatus(w, r, status)
	})
}
