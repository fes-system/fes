package hostapi

import (
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type serialSettingsService interface {
	SerialSettings() protocol.SerialSettings
	SetSerialSettings(protocol.SerialSettings) (protocol.SerialSettings, error)
}

func registerSerialSettingsRoutes(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/settings/serial", func(w http.ResponseWriter, r *http.Request) {
		if err := rejectBody(w, r); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "serial settings request body must be empty")
			return
		}
		svc, ok := service.(serialSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "serial settings are unavailable")
			return
		}
		writeJSON(w, http.StatusOK, svc.SerialSettings())
	})
	mux.HandleFunc("PUT /api/v1/settings/serial", func(w http.ResponseWriter, r *http.Request) {
		svc, ok := service.(serialSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "serial settings are unavailable")
			return
		}
		var req protocol.SerialSettings
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		updated, err := svc.SetSerialSettings(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	})
}
