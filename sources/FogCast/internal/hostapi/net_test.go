package hostapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeNetService struct {
	Service
	net protocol.NetSettings
}

func (f *fakeNetService) NetSettings() protocol.NetSettings {
	if f.net.Mode == "" {
		return protocol.NetSettings{Mode: "off"}
	}
	return f.net
}

func (f *fakeNetService) SetNetSettings(req protocol.NetSettings) (protocol.NetSettings, error) {
	n, err := req.Normalized()
	if err != nil {
		return protocol.NetSettings{}, err
	}
	f.net = n
	return n, nil
}

func TestNetSettingsRoutes(t *testing.T) {
	svc := &fakeNetService{}
	mux := http.NewServeMux()
	registerNetSettingsRoutes(mux, svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/net", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	var got protocol.NetSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Mode != "off" {
		t.Fatalf("GET body = %s, err = %v", rec.Body.String(), err)
	}

	body := []byte(`{"mode":"ipx_client","remote":"127.0.0.1:213"}`)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/net", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rec.Code, rec.Body.String())
	}
	if svc.net.Mode != "ipx_client" || svc.net.Remote != "127.0.0.1:213" {
		t.Fatalf("unexpected saved net: %+v", svc.net)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/net", bytes.NewReader([]byte(`{"mode":"bogus"}`)))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid PUT status = %d, want 400", rec.Code)
	}
}
