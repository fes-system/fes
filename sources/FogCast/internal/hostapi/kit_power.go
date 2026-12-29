package hostapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// kitPowerService restarts and shuts down the kit its host runs on.
type kitPowerService interface {
	KitHostMode() bool
	KitLocalForeignLease(context.Context, string) (bool, error)
	RestartKit(context.Context) error
	ShutDownKit(context.Context) error
}

// KitPowerRequest names what to do: "restart" or "shutdown".
type KitPowerRequest struct {
	Action string `json:"action"`
}

// registerKitPower adds the kit's own Restart and Shut down. Both first stop
// what the kit runs, the way Stop does, so a game's saves are written; a stop
// that fails leaves the kit running.
func registerKitPower(mux *http.ServeMux, service Service, session *sessionCoordinator) {
	mux.HandleFunc("POST /api/v1/kit/power", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		if r.URL.RawQuery != "" || len(types) != 1 || types[0] != "application/json" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "kit power requires one application/json object")
			return
		}
		var request KitPowerRequest
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		provider, ok := service.(kitPowerService)
		if !ok || !provider.KitHostMode() {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "restart and shutdown are only available on the kit itself")
			return
		}
		var run func(context.Context) error
		switch request.Action {
		case "restart":
			run = provider.RestartKit
		case "shutdown":
			run = provider.ShutDownKit
		default:
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", `kit power action must be "restart" or "shutdown"`)
			return
		}
		foreign, err := provider.KitLocalForeignLease(r.Context(), fogcast.KitHostTargetName)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		if foreign {
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeKitLeaseBusy, StatusCode: http.StatusConflict,
				Message: "Another session is using this FES; release it from that session before retrying."})
			return
		}
		if _, err := session.forTarget(fogcast.KitHostTargetName).stop(r.Context(), clientStamp{}, false, false, nil); err != nil {
			writeSessionError(w, err)
			return
		}
		if err := run(r.Context()); err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
	})
}
