package hostapi

import (
	"errors"
	"net/http"

	"github.com/fes-system/fes/sources/software/internal/kitdev"
)

// KitDevModeHandler serves the kit's developer mode to the kit's own screen:
//
//	GET /api/v1/kit/dev-mode  the choice in force and who is using the kit
//	PUT /api/v1/kit/dev-mode  {"enabled": bool, "hold": bool}
//
// Mount it only on a kit host's loopback API: it offers the kit to the pool.
func KitDevModeHandler(store *kitdev.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/kit/dev-mode", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || rejectBody(w, r) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "developer mode status takes no query or body")
			return
		}
		st, err := store.State()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DEV_MODE_UNREADABLE", "the saved developer mode could not be read")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("PUT /api/v1/kit/dev-mode", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "developer mode takes no query")
			return
		}
		var s kitdev.Settings
		if decodeSingleJSON(w, r, &s) != nil {
			return
		}
		st, err := store.Set(s)
		switch {
		case errors.Is(err, kitdev.ErrOff):
			writeError(w, http.StatusConflict, "DEV_MODE_OFF", err.Error())
		case err != nil:
			writeError(w, http.StatusInternalServerError, "DEV_MODE_SAVE_FAILED", "developer mode could not be saved")
		default:
			writeJSON(w, http.StatusOK, st)
		}
	})
	return noStore(mux)
}
