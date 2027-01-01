package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hiddenGameService interface {
	SetHidden(ctx context.Context, gameID, coreID string, hidden bool) error
}

// handleHiddenGame hides a game on one core, or keeps it in that core's list.
func handleHiddenGame(w http.ResponseWriter, r *http.Request, service Service) {
	var body struct {
		CoreID string `json:"core_id"`
		Hidden *bool  `json:"hidden"`
	}
	if decodeSingleJSON(w, r, &body) != nil {
		return
	}
	id := r.PathValue("id")
	if protocol.ValidateGameID(id) != nil || body.CoreID == "" || body.Hidden == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "a game ID, core_id and hidden are required")
		return
	}
	users, ok := service.(hiddenGameService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "hidden games are unavailable")
		return
	}
	if err := users.SetHidden(r.Context(), id, body.CoreID, *body.Hidden); err != nil {
		writeSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "core_id": body.CoreID, "hidden": *body.Hidden})
}
