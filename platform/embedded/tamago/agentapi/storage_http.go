// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/sources/software/hostclient"
)

// StorageExpander inspects and expands or creates the FESDATA3 ext4 partition.
type StorageExpander interface {
	DataPartitionStatus(ctx context.Context) (hostclient.DataPartitionStatus, error)
	ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error)
}

type storageHandler struct {
	expander             StorageExpander
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newStorageMux(fallback http.Handler, expander StorageExpander, token string, allowUnauthenticated bool) http.Handler {
	h := &storageHandler{
		expander:             expander,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/storage/data-partition", h.authenticate(http.HandlerFunc(h.handleStatus)))
	mux.Handle("POST /v1/storage/data-partition/expand", h.authenticate(http.HandlerFunc(h.handleExpand)))
	mux.Handle("/", fallback)
	return mux
}

func (h *storageHandler) isAuthenticated(r *http.Request) bool {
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

func (h *storageHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.isAuthenticated(r) {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *storageHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.expander.DataPartitionStatus(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "storage_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *storageHandler) handleExpand(w http.ResponseWriter, r *http.Request) {
	res, err := h.expander.ExpandDataPartition(r.Context())
	if err != nil {
		if errors.Is(err, ext4.ErrNothingToExpand) {
			writeAPIError(w, http.StatusConflict, "not_expandable", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "storage_expand_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
