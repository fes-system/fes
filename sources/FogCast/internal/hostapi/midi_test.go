package hostapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeMidiSettingsService struct {
	Service
	enabled bool
}

func (f *fakeMidiSettingsService) MidiSettings() protocol.MidiSettings {
	return protocol.MidiSettings{Enabled: f.enabled}
}

func (f *fakeMidiSettingsService) SetMidiEnabled(on bool) protocol.MidiSettings {
	f.enabled = on
	return protocol.MidiSettings{Enabled: f.enabled}
}

func TestMidiSettingsRoutes(t *testing.T) {
	t.Parallel()
	svc := &fakeMidiSettingsService{enabled: true}
	mux := http.NewServeMux()
	registerMidiSettingsRoutes(mux, svc)

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/settings/midi", nil))
	var got protocol.MidiSettings
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/midi", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rr, req)
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || got.Enabled || svc.enabled {
		t.Fatalf("PUT = %d %s", rr.Code, rr.Body.String())
	}
}
