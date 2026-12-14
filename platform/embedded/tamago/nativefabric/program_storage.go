// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"net/http"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/sources/software/hostclient"
)

// ProgramStorageHandler serves Tenfoot Settings > Storage queries and
// data-partition expand/create requests over ProgramBackend.
type ProgramStorageHandler interface {
	StorageStatus(ctx context.Context) (hostclient.LibraryStorage, error)
	ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error)
}

// SetStorageHandler attaches an optional data-partition storage handler to b.
func (b *ProgramBackend) SetStorageHandler(h ProgramStorageHandler) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	b.storage = h
	b.viewMu.Unlock()
}

func (b *ProgramBackend) storageHandler() ProgramStorageHandler {
	if b == nil {
		return nil
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	return b.storage
}

func (b *ProgramBackend) storageRequest(r *http.Request) (*http.Response, bool, error) {
	if r == nil || r.URL == nil {
		return nil, false, nil
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
		h := b.storageHandler()
		if h == nil {
			return nil, false, nil
		}
		st, err := h.StorageStatus(r.Context())
		if err != nil {
			resp, rerr := programError(r, http.StatusInternalServerError, "STORAGE_ERROR", err.Error())
			return resp, true, rerr
		}
		resp, rerr := programResponse(r, http.StatusOK, st)
		return resp, true, rerr

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/expand":
		h := b.storageHandler()
		if h == nil {
			return nil, false, nil
		}
		if !b.operation.TryLock() {
			resp, rerr := programError(r, http.StatusConflict, "BUSY", "another native operation is active")
			return resp, true, rerr
		}
		defer b.operation.Unlock()
		if b.hasQueuedLaunch() {
			resp, rerr := programError(r, http.StatusConflict, "BUSY", "a deferred launch is already pending")
			return resp, true, rerr
		}
		if b.service.Status().State != ProgramReady {
			resp, rerr := programError(r, http.StatusConflict, "NOT_READY", "native service is not ready")
			return resp, true, rerr
		}
		res, err := h.ExpandDataPartition(r.Context())
		if err != nil {
			status := http.StatusInternalServerError
			code := "STORAGE_EXPAND_FAILED"
			if errors.Is(err, ext4.ErrNothingToExpand) || errors.Is(err, ErrProgramSession) {
				status = http.StatusConflict
				code = "NOT_EXPANDABLE"
			}
			resp, rerr := programError(r, status, code, err.Error())
			return resp, true, rerr
		}
		resp, rerr := programResponse(r, http.StatusOK, res)
		return resp, true, rerr
	}
	return nil, false, nil
}
