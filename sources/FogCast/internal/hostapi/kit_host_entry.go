package hostapi

import (
	"context"
	"net/http"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
)

type kitHostEntryService interface {
	KitHostEntryFrom(context.Context, []string, string, bool, protocol.KitHostModel) (catalog.CoreEntry, error)
	KitHostMachine(context.Context, string, protocol.System, protocol.KitHostModel) (catalog.CoreEntry, error)
}

func registerKitHostEntry(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/kit/local-cores", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		s, ok := service.(interface {
			KitHostCores(context.Context) ([]localcores.Core, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "kit host inventory unavailable")
			return
		}
		cores, err := s.KitHostCores(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Cores []localcores.Core `json:"cores"`
		}{cores})
	})
	mux.HandleFunc("POST /api/v1/library/local-core-entry", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PackageIDs []string `json:"package_ids"`
			GameID     string   `json:"game_id"`
			AnyCopy    bool     `json:"any_copy"`
			// System is the system id (a slug) of a computer started without a game.
			System protocol.System `json:"system"`
			// Model is the model of a family core to start.
			Model protocol.KitHostModel `json:"model"`
		}
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		if len(req.PackageIDs) == 0 || !req.Model.Valid() || len(req.PackageIDs) > protocol.MaxLocalCoreEntryPackages ||
			slices.ContainsFunc(req.PackageIDs, func(id string) bool { return protocol.ValidateDigest(id) != nil }) ||
			(req.GameID != "" && protocol.ValidateGameID(req.GameID) != nil) ||
			(req.System != "" && (req.GameID != "" || protocol.ValidateGameID(string(req.System)) != nil)) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid package or game identity")
			return
		}
		s, ok := service.(kitHostEntryService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "kit host entry unavailable")
			return
		}
		var entry catalog.CoreEntry
		var err error
		if req.GameID == "" {
			entry, err = s.KitHostMachine(r.Context(), req.PackageIDs[0], req.System, req.Model)
		} else {
			entry, err = s.KitHostEntryFrom(r.Context(), req.PackageIDs, req.GameID, req.AnyCopy, req.Model)
		}
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, entry)
	})
}
