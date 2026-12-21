// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"crypto/sha256"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

const statusContentClientClosed = 499

type contentCacheHandler struct {
	cache                *ContentCache
	readOnly             bool
	allowUnauthenticated bool
	hasToken             bool
	tokenDigest          [32]byte
}

func newContentCacheMux(
	fallback http.Handler,
	cache *ContentCache,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	h := &contentCacheHandler{
		cache:                cache,
		readOnly:             readOnly,
		allowUnauthenticated: allowUnauthenticated,
		hasToken:             token != "",
		tokenDigest:          sha256.Sum256([]byte(token)),
	}
	mux := http.NewServeMux()
	mux.Handle("/v2/cache", h.authenticate(http.HandlerFunc(h.handleIndex)))
	mux.Handle("/v2/cache/{system}/{sha256}", h.authenticate(http.HandlerFunc(h.handleObject)))
	mux.Handle("/v2/hostless/identity/{game_id}", h.authenticate(http.HandlerFunc(h.handleIdentity)))
	mux.Handle("/", fallback)
	return mux
}

func (h *contentCacheHandler) authenticate(next http.Handler) http.Handler {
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

func (h *contentCacheHandler) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.RawQuery != "" {
		writeContentCacheError(w, r, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "cache index does not accept a query"})
		return
	}
	index, apiErr := h.cache.CacheIndex(r.Context())
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, index)
}

func (h *contentCacheHandler) handleObject(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.handleProbe(w, r)
	case http.MethodPut:
		if h.readOnly {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		h.handlePut(w, r)
	default:
		if h.readOnly {
			w.Header().Set("Allow", "GET")
		} else {
			w.Header().Set("Allow", "GET, PUT")
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (h *contentCacheHandler) handleProbe(w http.ResponseWriter, r *http.Request) {
	system, key, apiErr := parseContentKeyRequest(r)
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	res, apiErr := h.cache.Probe(r.Context(), system, key)
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *contentCacheHandler) handlePut(w http.ResponseWriter, r *http.Request) {
	system, key, apiErr := parseContentKeyRequest(r)
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	values := r.Header.Values("Content-Type")
	if len(values) != 1 || values[0] != "application/octet-stream" {
		writeContentCacheError(w, r, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content upload requires application/octet-stream"})
		return
	}
	if len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > protocol.MaxContentBytes {
		writeContentCacheError(w, r, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content upload requires a valid Content-Length"})
		return
	}
	identity := protocol.ContentIdentity{
		SHA256:    key.SHA256,
		Size:      r.ContentLength,
		Extension: key.Extension,
	}
	if err := protocol.ValidateContentIdentity(identity); err != nil {
		writeContentCacheError(w, r, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content upload identity is invalid"})
		return
	}
	extendDevDeadlines(w, devUploadDeadline)
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxContentBytes+1)
	res, apiErr := h.cache.Put(r.Context(), system, identity, r.Body)
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *contentCacheHandler) handleIdentity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	gameID := r.PathValue("game_id")
	if err := protocol.ValidateGameID(gameID); err != nil {
		writeContentCacheError(w, r, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"})
		return
	}
	res, apiErr := h.cache.LookupCachedIdentity(r.Context(), gameID)
	if apiErr != nil {
		writeContentCacheError(w, r, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func parseContentKeyRequest(r *http.Request) (protocol.System, protocol.ContentKey, *protocol.APIError) {
	system := protocol.System(r.PathValue("system"))
	if err := protocol.ValidateSystem(system); err != nil {
		return "", protocol.ContentKey{}, &protocol.APIError{Code: protocol.CodeUnsupportedSystem, Message: "system is not registered"}
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values) != 1 {
		return "", protocol.ContentKey{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content query must contain exactly one extension"}
	}
	exts, ok := values["extension"]
	if !ok || len(exts) != 1 {
		return "", protocol.ContentKey{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content query must contain exactly one extension"}
	}
	key := protocol.ContentKey{SHA256: r.PathValue("sha256"), Extension: exts[0]}
	if err := protocol.ValidateContentKey(key); err != nil {
		return "", protocol.ContentKey{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content key is invalid"}
	}
	return system, key, nil
}

func writeContentCacheError(w http.ResponseWriter, r *http.Request, apiErr *protocol.APIError) {
	status := statusForProtocolError(apiErr)
	if apiErr.Code == protocol.CodeTransferFailed && r.Context().Err() != nil {
		status = statusContentClientClosed
	}
	writeProtocolError(w, status, apiErr)
}
