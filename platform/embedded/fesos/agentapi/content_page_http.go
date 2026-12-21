// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"crypto/sha256"
	"net/http"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

type contentPageHandler struct {
	provider             func() (port int, pin string)
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newContentPageMux(fallback http.Handler, provider func() (int, string), token string, allowUnauthenticated bool) http.Handler {
	h := &contentPageHandler{
		provider:             provider,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/content-page", h.authenticate(http.HandlerFunc(h.handleContentPage)))
	mux.Handle("/", fallback)
	return mux
}

func (h *contentPageHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, h.allowUnauthenticated, h.hasToken, h.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *contentPageHandler) handleContentPage(w http.ResponseWriter, _ *http.Request) {
	if h.provider == nil {
		writeProtocolError(w, http.StatusNotFound, &protocol.APIError{
			Code:    "CONTENT_PAGE_UNAVAILABLE",
			Message: "content page is not running",
		})
		return
	}
	port, pin := h.provider()
	if port <= 0 || pin == "" {
		writeProtocolError(w, http.StatusNotFound, &protocol.APIError{
			Code:    "CONTENT_PAGE_UNAVAILABLE",
			Message: "content page is not running",
		})
		return
	}
	writeJSON(w, http.StatusOK, hostclient.ContentPage{
		Port: port,
		PIN:  pin,
	})
}
