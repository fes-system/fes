package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type libraryStorageService interface {
	LibraryStorage(context.Context) (fogcast.LibraryStorage, error)
	RemoveUnusedMedia(context.Context) (fogcast.UnusedMediaCleanup, error)
	RemoveUnusedMediaObject(context.Context, string) (fogcast.UnusedMediaCleanup, error)
}

type dataPartitionExpandService interface {
	ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error)
}

func registerLibraryStorage(mux *http.ServeMux, service Service) {
	withStorage := func(fn func(http.ResponseWriter, *http.Request, libraryStorageService)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s, ok := service.(libraryStorageService)
			if !ok {
				writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "library storage is unavailable")
				return
			}
			fn(w, r, s)
		}
	}
	mux.HandleFunc("GET /api/v1/library/storage", withStorage(func(w http.ResponseWriter, r *http.Request, s libraryStorageService) {
		result, err := s.LibraryStorage(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}))
	mux.HandleFunc("POST /api/v1/library/storage/unused-media/cleanup", withStorage(func(w http.ResponseWriter, r *http.Request, s libraryStorageService) {
		result, err := s.RemoveUnusedMedia(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}))
	// A route of its own: a host without it answers 404, where a list in the
	// cleanup's body would be ignored and everything unused deleted.
	mux.HandleFunc("DELETE /api/v1/library/storage/unused-media/{id}", withStorage(func(w http.ResponseWriter, r *http.Request, s libraryStorageService) {
		result, err := s.RemoveUnusedMediaObject(r.Context(), r.PathValue("id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}))
	mux.HandleFunc("POST /api/v1/library/storage/expand", func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(dataPartitionExpandService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "data partition expansion is unavailable")
			return
		}
		result, err := s.ExpandDataPartition(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}
