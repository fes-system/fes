package hostapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

// KitNetwork is a kit's wired address choice (internal/kitnetwork).
type KitNetwork interface {
	State() kitnetwork.State
	Set(context.Context, kitnetwork.Settings) (kitnetwork.State, error)
	Confirm() (kitnetwork.State, error)
}

// KitNetworkHandler serves the kit's wired address to the kit's own screen:
//
//	GET  /api/v1/kit/network          the choice in force
//	PUT  /api/v1/kit/network          DHCP, or a static address on trial
//	POST /api/v1/kit/network/confirm  keep the static address on trial
//
// Mount it only on a kit host's loopback API: it changes the kit's address.
func KitNetworkHandler(n KitNetwork) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/kit/network", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || rejectBody(w, r) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "network status takes no query or body")
			return
		}
		writeJSON(w, http.StatusOK, n.State())
	})
	mux.HandleFunc("PUT /api/v1/kit/network", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "network settings take no query")
			return
		}
		var s kitnetwork.Settings
		if decodeSingleJSON(w, r, &s) != nil {
			return
		}
		st, err := n.Set(r.Context(), s)
		switch {
		case errors.Is(err, kitnetwork.ErrInvalid):
			writeError(w, http.StatusBadRequest, "INVALID_NETWORK", strings.TrimPrefix(err.Error(), kitnetwork.ErrInvalid.Error()+": "))
		case err != nil:
			writeError(w, http.StatusInternalServerError, "NETWORK_APPLY_FAILED", "the address could not be applied; your FES is back on DHCP")
		default:
			writeJSON(w, http.StatusOK, st)
		}
	})
	mux.HandleFunc("POST /api/v1/kit/network/confirm", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || rejectBody(w, r) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "confirm takes no query or body")
			return
		}
		st, err := n.Confirm()
		switch {
		case errors.Is(err, kitnetwork.ErrNoTrial):
			writeError(w, http.StatusConflict, "NO_NETWORK_TRIAL", err.Error())
		case err != nil:
			writeError(w, http.StatusInternalServerError, "NETWORK_SAVE_FAILED", "the address could not be saved")
		default:
			writeJSON(w, http.StatusOK, st)
		}
	})
	return noStore(mux)
}
