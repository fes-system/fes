package hostapi

import (
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type midiSettingsService interface {
	MidiSettings() protocol.MidiSettings
	SetMidiEnabled(bool) protocol.MidiSettings
}

func registerMidiSettingsRoutes(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/settings/midi", func(w http.ResponseWriter, r *http.Request) {
		if err := rejectBody(w, r); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "MIDI settings request body must be empty")
			return
		}
		svc, ok := service.(midiSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "MIDI settings are unavailable")
			return
		}
		writeJSON(w, http.StatusOK, svc.MidiSettings())
	})
	mux.HandleFunc("PUT /api/v1/settings/midi", func(w http.ResponseWriter, r *http.Request) {
		svc, ok := service.(midiSettingsService)
		if !ok {
			writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "MIDI settings are unavailable")
			return
		}
		var req protocol.MidiSettings
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		writeJSON(w, http.StatusOK, svc.SetMidiEnabled(req.Enabled))
	})
}
