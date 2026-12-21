package hostapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type targetsTestService struct {
	displayHostService
	targets  []fogcast.TargetConfig
	selected fogcast.TargetConfig
}

func (s *targetsTestService) ConfiguredTargets() []fogcast.TargetConfig {
	out := make([]fogcast.TargetConfig, len(s.targets))
	copy(out, s.targets)
	return out
}

func (s *targetsTestService) SelectedTargetConfig() fogcast.TargetConfig {
	return s.selected
}

func TestTargetsEndpointIsPrivacySafe(t *testing.T) {
	svc := &targetsTestService{
		targets: []fogcast.TargetConfig{
			{
				Name:     "de25-j8g",
				TargetID: "id-j8g",
				Enabled:  true,
				Address:  "http://192.168.10.119:8182",
				Agent:    "super-secret-token-1",
				AgentSet: true,
			},
			{
				Name:     "de25-cbl",
				TargetID: "id-cbl",
				Enabled:  false,
				Address:  "http://192.168.10.20:8182",
				Agent:    "super-secret-token-2",
				AgentSet: true,
			},
		},
		selected: fogcast.TargetConfig{Name: "de25-j8g", TargetID: "id-j8g", Enabled: true},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/targets", nil)
	req.Host = "127.0.0.1:8787"
	rec := httptest.NewRecorder()
	hostapi.New(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	for _, secret := range []string{"192.168.10.119", "192.168.10.20", "super-secret-token", "agent", "address"} {
		if strings.Contains(strings.ToLower(raw), secret) {
			t.Fatalf("GET /api/v1/targets leaked %q: %s", secret, raw)
		}
	}
	var payload struct {
		Selected string `json:"selected"`
		Targets  []struct {
			Name     string `json:"name"`
			TargetID string `json:"target_id"`
			Enabled  bool   `json:"enabled"`
			Selected bool   `json:"selected"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v (raw=%s)", err, raw)
	}
	if payload.Selected != "de25-j8g" || len(payload.Targets) != 2 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if !payload.Targets[0].Selected || !payload.Targets[0].Enabled || payload.Targets[1].Selected || payload.Targets[1].Enabled {
		t.Fatalf("unexpected target flags: %+v", payload.Targets)
	}
}

func TestMonitorHandlerHeadersAndLoopbackGuard(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	req.Host = "127.0.0.1:8787"
	rec := httptest.NewRecorder()
	hostapi.MonitorHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache control = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
		t.Fatalf("csp = %q", got)
	}
	body := rec.Body.String()
	for _, token := range []string{"/api/v1/targets", "/api/v1/session/stream", "/api/v1/session/audio/stream", "/api/v1/session/av/stream", "/api/v1/session/frame", "/api/v1/status", "scheduleStreamRetry", "img.addEventListener(\"error\"", "wasOffline", "tile.disposed"} {
		if !strings.Contains(body, token) {
			t.Fatalf("monitor HTML missing %q", token)
		}
	}
	if strings.Contains(body, "innerHTML") {
		t.Fatalf("monitor HTML must not use innerHTML")
	}

	evil := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	evil.Host = "evil.example:8787"
	evilRec := httptest.NewRecorder()
	hostapi.MonitorHandler().ServeHTTP(evilRec, evil)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback host status = %d, want 403", evilRec.Code)
	}
}
