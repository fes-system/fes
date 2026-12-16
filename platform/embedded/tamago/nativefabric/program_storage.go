// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/sources/software/hostclient"
)

// ProgramStorageHandler serves Tenfoot Settings > Storage queries and
// data-partition expand/create requests over ProgramBackend.
type ProgramStorageHandler interface {
	StorageStatus(ctx context.Context) (hostclient.LibraryStorage, error)
	ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error)
}

// ProgramUnusedMediaCleaner deletes unused/orphaned staged media objects for
// Tenfoot Settings > Storage > Remove unused media.
type ProgramUnusedMediaCleaner interface {
	RemoveUnusedMedia(ctx context.Context) (hostclient.UnusedMediaCleanup, error)
}

// ProgramContentPageProvider supplies the active LAN content upload port and PIN
// to Tenfoot Settings > Storage when the target is running a :8080 content page.
type ProgramContentPageProvider interface {
	ContentPageInfo() hostclient.ContentPage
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

// SetContentPageProvider attaches an optional LAN content-page PIN/port provider to b.
func (b *ProgramBackend) SetContentPageProvider(p ProgramContentPageProvider) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	b.contentPage = p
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

func (b *ProgramBackend) contentPageProvider() ProgramContentPageProvider {
	if b == nil {
		return nil
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	return b.contentPage
}

func isFESData3UserGameEntry(e ProgramEntry) bool {
	for _, p := range []string{e.Request.Tape.Path, e.Request.Disk.Path} {
		if strings.HasPrefix(p, FESData3GamesRoot+"/") || strings.HasPrefix(p, FESData3DiskImagesRoot+"/") {
			return true
		}
	}
	return false
}

// RefreshFESData3Games re-scans user games on FESDATA3 and atomically replaces
// the user-game portion of b.entries while preserving base cores and non-FESDATA3 entries.
func (b *ProgramBackend) RefreshFESData3Games(ctx context.Context, store *packagestore.Store) error {
	if b == nil || store == nil || ctx == nil {
		return ErrProgramSession
	}
	b.viewMu.RLock()
	baseEntries := make([]ProgramEntry, 0, len(b.entries))
	for _, e := range b.entries {
		if !isFESData3UserGameEntry(e) {
			baseEntries = append(baseEntries, e)
		}
	}
	b.viewMu.RUnlock()

	refreshed, err := ReadFESData3GamesLibrary(ctx, store, baseEntries)
	if err != nil {
		return err
	}
	b.viewMu.Lock()
	b.entries = refreshed
	b.viewMu.Unlock()
	return nil
}

// PlayingGameID returns the catalog ID of the currently running game, or "".
func (b *ProgramBackend) PlayingGameID() string {
	if b == nil {
		return ""
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	if state, _ := b.wire["state"].(string); state == "active" {
		id, _ := b.wire["game_id"].(string)
		return id
	}
	return ""
}

func (b *ProgramBackend) runReadyStorageOp(r *http.Request, action func() (*http.Response, error)) (*http.Response, bool, error) {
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
	resp, err := action()
	return resp, true, err
}

func (b *ProgramBackend) storageRequest(r *http.Request) (*http.Response, bool, error) {
	if r == nil || r.URL == nil {
		return nil, false, nil
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/content-page":
		p := b.contentPageProvider()
		if p == nil {
			resp, rerr := programError(r, http.StatusNotFound, "CONTENT_PAGE_UNAVAILABLE", "the content page is not running")
			return resp, true, rerr
		}
		info := p.ContentPageInfo()
		if info.Port == 0 {
			resp, rerr := programError(r, http.StatusNotFound, "CONTENT_PAGE_UNAVAILABLE", "the content page is not running")
			return resp, true, rerr
		}
		resp, rerr := programResponse(r, http.StatusOK, info)
		return resp, true, rerr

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
		return b.runReadyStorageOp(r, func() (*http.Response, error) {
			res, err := h.ExpandDataPartition(r.Context())
			if err != nil {
				status := http.StatusInternalServerError
				code := "STORAGE_EXPAND_FAILED"
				if errors.Is(err, ext4.ErrNothingToExpand) || errors.Is(err, ErrProgramSession) {
					status = http.StatusConflict
					code = "NOT_EXPANDABLE"
				}
				return programError(r, status, code, err.Error())
			}
			return programResponse(r, http.StatusOK, res)
		})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/unused-media/cleanup":
		cleaner, ok := b.storageHandler().(ProgramUnusedMediaCleaner)
		if !ok || cleaner == nil {
			return nil, false, nil
		}
		return b.runReadyStorageOp(r, func() (*http.Response, error) {
			res, err := cleaner.RemoveUnusedMedia(r.Context())
			if err != nil {
				return programError(r, http.StatusInternalServerError, "STORAGE_CLEANUP_FAILED", err.Error())
			}
			return programResponse(r, http.StatusOK, res)
		})
	}
	return nil, false, nil
}
