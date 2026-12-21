// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

// CorePackagePruner extends targethttp.PackageStore with durable deselection,
// removal, and pruning operations matching host httpapi semantics.
type CorePackagePruner interface {
	Deselect(ctx context.Context, coreID, expectedID string) (bool, *protocol.APIError)
	Remove(ctx context.Context, packageID string, protectedIDs map[string]struct{}) *protocol.APIError
	PruneUnselected(ctx context.Context, protectedIDs map[string]struct{}) ([]string, *protocol.APIError)
}

type bearerAuth struct {
	allowUnauthenticated bool
	hasToken             bool
	tokenDigest          [32]byte
}

func newBearerAuth(token string, allowUnauthenticated bool) bearerAuth {
	return bearerAuth{
		allowUnauthenticated: allowUnauthenticated,
		hasToken:             token != "",
		tokenDigest:          sha256.Sum256([]byte(token)),
	}
}

func (a bearerAuth) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, a.allowUnauthenticated, a.hasToken, a.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeStrictJSONRequest(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if !exactDevContentType(r, "application/json") || len(r.TransferEncoding) != 0 {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

func newCorePackageManageMux(
	fallback http.Handler,
	store targethttp.PackageStore,
	protected func() map[string]struct{},
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	if store == nil || readOnly {
		return fallback
	}
	pruner, ok := store.(CorePackagePruner)
	if !ok {
		return fallback
	}
	auth := newBearerAuth(token, allowUnauthenticated)
	protectedSet := func() map[string]struct{} {
		if protected == nil {
			return nil
		}
		return protected()
	}

	mux := http.NewServeMux()
	mux.Handle("DELETE /v1/core-selections/{core_id}", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		coreID := r.PathValue("core_id")
		var req protocol.KitCoreDeselectRequest
		if !isCoreID(coreID) || !decodeStrictJSONRequest(w, r, 4096, &req) {
			writeProtocolBadRequest(w, "core deselection requires a core ID and one request object")
			return
		}
		if req.ExpectedPackageID != "" && !isPackageID(req.ExpectedPackageID) {
			writeProtocolBadRequest(w, "deselection requires a valid expected package identity")
			return
		}
		removed, apiErr := pruner.Deselect(r.Context(), coreID, req.ExpectedPackageID)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, protocol.KitCoreDeselectResult{CoreID: coreID, Removed: removed})
	})))
	mux.Handle("DELETE /v1/core-packages/{package_id}", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		packageID := r.PathValue("package_id")
		if !isPackageID(packageID) {
			writeProtocolBadRequest(w, "core package removal requires a valid package identity")
			return
		}
		if apiErr := pruner.Remove(r.Context(), packageID, protectedSet()); apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	mux.Handle("POST /v1/core-packages/prune", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pruned, apiErr := pruner.PruneUnselected(r.Context(), protectedSet())
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		if pruned == nil {
			pruned = []string{}
		}
		writeJSON(w, http.StatusOK, protocol.KitCorePruneResult{RemovedPackageIDs: pruned})
	})))
	mux.Handle("/", fallback)
	return mux
}
