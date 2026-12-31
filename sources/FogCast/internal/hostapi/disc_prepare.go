package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type discPreparer interface {
	PrepareDisc(context.Context, string) error
	DiscProgress() fogcast.DiscProgress
}

// registerDiscRoutes copies a game's disc to the kit ahead of its launch, and
// reports how far a copy is.
func registerDiscRoutes(mux *http.ServeMux, service Service) {
	discs, ok := service.(discPreparer)
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/session/disc", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, discs.DiscProgress())
	})
	mux.HandleFunc("POST /api/v1/session/disc", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			GameID string `json:"game_id"`
		}
		if err := decodeSingleJSON(w, r, &request); err != nil {
			return
		}
		if protocol.ValidateGameID(request.GameID) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
			return
		}
		if err := discs.PrepareDisc(r.Context(), request.GameID); err != nil {
			writeSessionError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
