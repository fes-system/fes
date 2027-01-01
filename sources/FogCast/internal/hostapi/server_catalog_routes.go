package hostapi

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/version"
	"github.com/fes-system/fes/sources/software/protocol"
)

func registerStatusAndCatalogRoutes(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		target, err := service.Health(r.Context())
		result := healthResult{
			Ready: true,
			Host:  hostIdentity{Version: version.Version, Revision: version.Revision, OS: runtime.GOOS, Arch: runtime.GOARCH},
			Mesh:  map[string]int{"major": 1, "minor": 0},
			Target: targetHealth{
				Reachable: err == nil, Ready: err == nil && target.Ready,
				Connection: targetConnection(service),
			},
		}
		if targetID := fogcast.PairedTargetFromContext(r.Context()); targetID != "" {
			state := "disconnected"
			if err == nil {
				state = "connected"
			}
			result.Target.Connection = &fogcast.TargetConnection{TargetID: targetID, State: state}
		}
		if err == nil {
			result.Target.APIVersion = target.APIVersion
			result.Target.Artifacts = target.Artifacts
			result.Target.Software = target.Software
		}
		writeJSON(w, http.StatusOK, result)
	})
	registerMonitorStatusRoutes(mux, service)
	registerNetSettingsRoutes(mux, service)
	mux.HandleFunc("GET /api/v1/mesh/nodes", func(w http.ResponseWriter, r *http.Request) {
		nodes := []fogcast.MeshNode{}
		if provider, ok := service.(interface{ MeshNodes() []fogcast.MeshNode }); ok {
			if listed := provider.MeshNodes(); len(listed) > 0 {
				nodes = listed
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
	})
	mux.HandleFunc("GET /api/v1/games", func(w http.ResponseWriter, r *http.Request) {
		handleGamesList(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/games/window", func(w http.ResponseWriter, r *http.Request) {
		handleGamesWindow(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/releases", func(w http.ResponseWriter, r *http.Request) {
		handleGameReleases(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/platforms", func(w http.ResponseWriter, r *http.Request) {
		handlePlatforms(w, r, service)
	})
	mux.HandleFunc("PUT /api/v1/library/favorites/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleFavorite(w, r, service, true)
	})
	mux.HandleFunc("DELETE /api/v1/library/favorites/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleFavorite(w, r, service, false)
	})
	mux.HandleFunc("PUT /api/v1/library/hidden-games/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleHiddenGame(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/collections", func(w http.ResponseWriter, r *http.Request) {
		handleCollections(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/edition-preferences", func(w http.ResponseWriter, r *http.Request) {
		handleEditionPreferences(w, r, service)
	})
	mux.HandleFunc("PUT /api/v1/library/edition-preferences", func(w http.ResponseWriter, r *http.Request) {
		handleSetEditionPreference(w, r, service)
	})
	mux.HandleFunc("PUT /api/v1/library/collections/{id}/{gameId}", func(w http.ResponseWriter, r *http.Request) {
		handleCollectionMember(w, r, service, true)
	})
	mux.HandleFunc("DELETE /api/v1/library/collections/{id}/{gameId}", func(w http.ResponseWriter, r *http.Request) {
		handleCollectionMember(w, r, service, false)
	})
	mux.HandleFunc("PUT /api/v1/library/collections/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleCollection(w, r, service, true)
	})
	mux.HandleFunc("DELETE /api/v1/library/collections/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleCollection(w, r, service, false)
	})
	mux.HandleFunc("GET /api/v1/library/attract", func(w http.ResponseWriter, r *http.Request) {
		handleAttract(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/cache", func(w http.ResponseWriter, r *http.Request) {
		handleLibraryCache(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/facets", func(w http.ResponseWriter, r *http.Request) {
		handleFacets(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/settings", func(w http.ResponseWriter, r *http.Request) {
		handleLibrarySettings(w, r, service)
	})
	mux.HandleFunc("PUT /api/v1/library/settings", func(w http.ResponseWriter, r *http.Request) {
		handleLibrarySettings(w, r, service)
	})
	mux.HandleFunc("PATCH /api/v1/library/settings", func(w http.ResponseWriter, r *http.Request) {
		handleLibrarySettings(w, r, service)
	})
	registerMidiSettingsRoutes(mux, service)
	registerSerialSettingsRoutes(mux, service)
	mux.HandleFunc("GET /api/v1/games/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
			return
		}
		var game catalog.Game
		var digest string
		var err error
		if r.URL.Query().Has("nds_card") {
			if fogcast.PairedTargetFromContext(r.Context()) == "" {
				writeError(w, http.StatusForbidden, "FORBIDDEN", "DS card selection requires a paired launcher")
				return
			}
			if r.Method != http.MethodGet || r.URL.RawQuery != "nds_card=1" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid DS card request")
				return
			}
			cards, ok := service.(interface {
				NDSGame(context.Context, string) (catalog.Game, string, error)
			})
			if !ok {
				writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "DS card selection unavailable")
				return
			}
			game, digest, err = cards.NDSGame(r.Context(), id)
			if err != nil || game.ID != id || game.System != protocol.NDSPlatform || game.Kind != catalog.SourceKindRaw ||
				!game.RootOnline || game.State != catalog.SourceStateAvailable || protocol.ValidateDigest(digest) != nil {
				writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "DS card unavailable")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
		} else {
			game, err = service.Game(r.Context(), id)
		}
		if err != nil {
			var apiErr *protocol.APIError
			if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeROMNotFound {
				writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "game was not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "INTERNAL", "catalog is unavailable")
			return
		}
		result, err := enrichGameResult(r.Context(), service, publicGameWithVariants(r.Context(), service, game))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "catalog is unavailable")
			return
		}
		result.NDSCardSHA256 = digest
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("DELETE /api/v1/games/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
			return
		}
		s, ok := service.(interface {
			RemoveScannedGame(context.Context, string) error
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "game removal is unavailable")
			return
		}
		if err := s.RemoveScannedGame(r.Context(), id); err != nil {
			var apiErr *protocol.APIError
			if errors.As(err, &apiErr) {
				switch apiErr.Code {
				case protocol.CodeBusy:
					writeJSON(w, http.StatusConflict, map[string]any{"error": apiError{Code: string(apiErr.Code), Phase: "game-remove", Message: "A kit may be playing this game. Stop it, then retry."}})
					return
				case protocol.CodeStaleRevision:
					writeJSON(w, http.StatusConflict, map[string]any{"error": apiError{Code: string(apiErr.Code), Phase: "game-remove", Message: "The game's file changed since the last scan. Rescan, then retry."}})
					return
				case protocol.CodeUnsupportedOperation:
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": apiError{Code: string(apiErr.Code), Phase: "game-remove", Message: "This host does not delete this game's files."}})
					return
				}
			}
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"game_id": id})
	})
}
