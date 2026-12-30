package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type libraryStorageService interface {
	LibraryStorage(context.Context) (fogcast.LibraryStorage, error)
	RemoveUnusedMedia(context.Context) (fogcast.UnusedMediaCleanup, error)
	RemoveUnusedMediaObject(context.Context, string) (fogcast.UnusedMediaCleanup, error)
}

type zx81SaveStorageService interface {
	ListAllZX81Saves(context.Context) ([]catalog.ZX81SaveEntry, error)
	DeleteZX81Save(context.Context, string, string) (fogcast.UnusedMediaCleanup, error)
}

// zx81SavedProgram is one program SAVE kept, as Settings › Storage lists it.
type zx81SavedProgram struct {
	GameID    string `json:"game_id"`
	MediaID   string `json:"media_id"`
	Name      string `json:"name"`
	Machine   string `json:"machine"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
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
	mux.HandleFunc("GET /api/v1/library/storage/zx81-saves", func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(zx81SaveStorageService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "saved programs are unavailable")
			return
		}
		saves, err := s.ListAllZX81Saves(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		programs := make([]zx81SavedProgram, 0, len(saves))
		for _, save := range saves {
			programs = append(programs, zx81SavedProgram{GameID: save.GameID, MediaID: save.MediaID, Name: save.Name,
				Machine: save.GameTitle, Size: save.Size, CreatedAt: save.CreatedAt})
		}
		writeJSON(w, http.StatusOK, struct {
			Programs []zx81SavedProgram `json:"programs"`
		}{programs})
	})
	mux.HandleFunc("DELETE /api/v1/library/storage/zx81-saves/{game_id}/{media_id}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(zx81SaveStorageService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "saved programs are unavailable")
			return
		}
		result, err := s.DeleteZX81Save(r.Context(), r.PathValue("game_id"), r.PathValue("media_id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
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
