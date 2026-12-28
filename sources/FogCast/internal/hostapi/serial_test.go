package hostapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeSerialSettingsService struct {
	Service
	cfg protocol.SerialSettings
}

func (f *fakeSerialSettingsService) SerialSettings() protocol.SerialSettings {
	return f.cfg
}

func (f *fakeSerialSettingsService) SetSerialSettings(req protocol.SerialSettings) (protocol.SerialSettings, error) {
	norm, err := req.Normalized()
	if err != nil {
		return protocol.SerialSettings{}, err
	}
	f.cfg = norm
	return norm, nil
}

func TestSerialSettingsRoutes(t *testing.T) {
	t.Parallel()
	svc := &fakeSerialSettingsService{cfg: protocol.SerialSettings{Mode: "off"}}
	mux := http.NewServeMux()
	registerSerialSettingsRoutes(mux, svc)

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/settings/serial", nil))
	var got protocol.SerialSettings
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || got.Mode != "off" {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/serial",
		bytes.NewBufferString(`{"mode":"modem","listen_port":2323,"turbo_baud":true}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rr, req)
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil ||
		got.Mode != "modem" || got.ListenPort != 2323 || !got.TurboBaud {
		t.Fatalf("PUT = %d %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/serial",
		bytes.NewBufferString(`{"mode":"tcp_client","remote":"bad"}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid PUT = %d %s", rr.Code, rr.Body.String())
	}
}
