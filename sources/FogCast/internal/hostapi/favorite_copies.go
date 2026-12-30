package hostapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/fes-system/fes/sources/software/fogcast"
)

type favoriteCopyService interface {
	FavoriteCopies(context.Context) (fogcast.FavoriteCopies, error)
	SetFavoriteCopies(context.Context, bool) (fogcast.FavoriteCopies, error)
	FavoriteCopy(context.Context, string) fogcast.FavoriteCopy
}

func registerFavoriteCopies(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/library/favorite-copies", func(w http.ResponseWriter, r *http.Request) {
		handleFavoriteCopies(w, r, service)
	})
	mux.HandleFunc("PUT /api/v1/library/favorite-copies", func(w http.ResponseWriter, r *http.Request) {
		handleFavoriteCopies(w, r, service)
	})
}

// handleFavoriteCopies answers GET and PUT {"enabled": bool}
// /api/v1/library/favorite-copies: the favourites on network shares that the
// kit keeps on its card too.
func handleFavoriteCopies(w http.ResponseWriter, r *http.Request, service any) {
	copies, ok := service.(favoriteCopyService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrNetworkSharesUnavailable.Error())
		return
	}
	var result fogcast.FavoriteCopies
	var err error
	if r.Method == http.MethodPut {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if decodeErr := decodeSingleJSON(w, r, &body); decodeErr != nil || body.Enabled == nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "say whether favourites are copied")
			return
		}
		result, err = copies.SetFavoriteCopies(r.Context(), *body.Enabled)
	} else {
		if err := rejectBody(w, r); err != nil || len(r.URL.Query()) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "favourite copies take no parameters")
			return
		}
		result, err = copies.FavoriteCopies(r.Context())
	}
	if errors.Is(err, fogcast.ErrNetworkSharesUnavailable) {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", err.Error())
		return
	}
	if err != nil {
		writeSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
