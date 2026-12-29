package hostapi

import (
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type netSettingsService interface {
	NetSettings() protocol.NetSettings
	SetNetSettings(protocol.NetSettings) (protocol.NetSettings, error)
}

func registerNetSettingsRoutes(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/settings/net", func(w http.ResponseWriter, r *http.Request) {
		if err := rejectBody(w, r); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "net settings request body must be empty")
			return
		}
		svc, ok := service.(netSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "net settings are unavailable")
			return
		}
		writeJSON(w, http.StatusOK, svc.NetSettings())
	})
	mux.HandleFunc("PUT /api/v1/settings/net", func(w http.ResponseWriter, r *http.Request) {
		svc, ok := service.(netSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "net settings are unavailable")
			return
		}
		var req protocol.NetSettings
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		updated, err := svc.SetNetSettings(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	})
}
