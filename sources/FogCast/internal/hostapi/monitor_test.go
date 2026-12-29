package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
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

func TestMonitorHandlerAssetsHeadersAndLoopbackGuard(t *testing.T) {
	handler := hostapi.MonitorHandler()

	req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	req.Host = "127.0.0.1:8787"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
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
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") || !strings.Contains(got, "worker-src 'self'") || !strings.Contains(got, "img-src 'self' data: blob: http: https:") || !strings.Contains(got, "connect-src 'self' http: https:") {
		t.Fatalf("csp = %q", got)
	}
	body := rec.Body.String()
	for _, token := range []string{"/monitor/assets/monitor.css", "/monitor/assets/monitor.js", "modeSelect", "metersAllBtn", "showAllBtn", "addDirectBtn", "directKitPanel", "directKitForm", "directKitUrl", "directKitToken", `id="dock"`, `option value="auto" selected`} {
		if !strings.Contains(body, token) {
			t.Fatalf("monitor HTML missing %q", token)
		}
	}

	assets := map[string]string{
		"monitor.css":       "text/css; charset=utf-8",
		"monitor.js":        "text/javascript; charset=utf-8",
		"aspect.js":         "text/javascript; charset=utf-8",
		"webgl_renderer.js": "text/javascript; charset=utf-8",
		"fesf_stream.js":    "text/javascript; charset=utf-8",
		"fesa_audio.js":     "text/javascript; charset=utf-8",
		"pcm_worklet.js":    "text/javascript; charset=utf-8",
	}
	for name, wantCT := range assets {
		aReq := httptest.NewRequest(http.MethodGet, "/monitor/assets/"+name, nil)
		aReq.Host = "127.0.0.1:8787"
		aRec := httptest.NewRecorder()
		handler.ServeHTTP(aRec, aReq)
		if aRec.Code != http.StatusOK {
			t.Fatalf("asset %s status = %d", name, aRec.Code)
		}
		if got := aRec.Header().Get("Content-Type"); got != wantCT {
			t.Fatalf("asset %s content type = %q, want %q", name, got, wantCT)
		}
		if strings.Contains(aRec.Body.String(), "innerHTML") {
			t.Fatalf("asset %s must not use innerHTML", name)
		}
		if name == "monitor.css" && (!strings.Contains(aRec.Body.String(), ".screen canvas[hidden]") || !strings.Contains(aRec.Body.String(), "[hidden] { display: none") || !strings.Contains(aRec.Body.String(), ".tile:fullscreen") || !strings.Contains(aRec.Body.String(), ".badge.lease-busy") || !strings.Contains(aRec.Body.String(), ".screen.aspect-auto") || !strings.Contains(aRec.Body.String(), "object-fit: fill")) {
			t.Fatalf("monitor.css missing required visibility, fullscreen, lease, or aspect rules")
		}
		if name == "aspect.js" {
			for _, token := range []string{"resolveDisplayAspect", "fitDisplayBox", `"320x400"`, `"720x400"`} {
				if !strings.Contains(aRec.Body.String(), token) {
					t.Fatalf("aspect.js missing %q", token)
				}
			}
		}
		if name == "webgl_renderer.js" && (!strings.Contains(aRec.Body.String(), "uRot") || !strings.Contains(aRec.Body.String(), "setRotation")) {
			t.Fatalf("webgl_renderer.js must support rotation via uRot/setRotation")
		}
		if (name == "fesf_stream.js" || name == "fesa_audio.js") && !strings.Contains(aRec.Body.String(), "UNSUPPORTED_OPERATION") {
			t.Fatalf("%s must stop retrying on UNSUPPORTED_OPERATION", name)
		}
		if name == "monitor.js" {
			for _, token := range []string{
				"videoUnsupported",
				"probeMjpegUnsupported",
				"setTileViewState",
				"fogcast.monitor.tilePrefs.v1",
				"fogcast.monitor.settings.v1",
				"fogcast.monitor.tileDisplay.v1",
				"updateTileLeaseBadge",
				"toggleFullscreen",
				"formatSnapshotFilename",
				"setRotation",
				"resolveDisplayAspect",
				"syncDisplayGeometry",
				"TARGETS_POLL_INTERVAL_MS",
				"pollTargets",
				"reconcileServerTargets",
				"cleanupMonitor",
				"restoreMonitor",
				"pageshow",
				"persisted",
			} {
				if !strings.Contains(aRec.Body.String(), token) {
					t.Fatalf("monitor.js missing %q", token)
				}
			}
		}
	}

	trav := httptest.NewRequest(http.MethodGet, "/monitor/assets/..%2Fmonitor.go", nil)
	trav.Host = "127.0.0.1:8787"
	travRec := httptest.NewRecorder()
	handler.ServeHTTP(travRec, trav)
	if travRec.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d, want 404", travRec.Code)
	}

	evil := httptest.NewRequest(http.MethodGet, "/monitor", nil)
	evil.Host = "evil.example:8787"
	evilRec := httptest.NewRecorder()
	handler.ServeHTTP(evilRec, evil)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback host status = %d, want 403", evilRec.Code)
	}
}

func TestNewMonitorServerHandlerReadOnlyAndLANHost(t *testing.T) {
	svc := &displayFrameTestService{
		displayHostService: displayHostService{
			settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
				{Name: "kit-a", TargetID: launcherID, Enabled: true},
			}},
		},
		frame: protocol.CapturedFrame{
			Meta: protocol.DisplayFrameMetadata{
				Source:      protocol.DisplayFrameSourceRaw,
				PixelFormat: protocol.DisplayFramePixelFormatRGB24,
				Width:       2,
				Height:      1,
				Sequence:    7,
			},
			Data:        []byte{10, 20, 30, 40, 50, 60},
			ContentType: "application/octet-stream",
		},
	}
	handler := hostapi.NewMonitorServerHandler(svc, hostapi.NewStreamHub())

	// Root redirects to /monitor on a LAN Host header.
	rootReq := httptest.NewRequest(http.MethodGet, "/", nil)
	rootReq.Host = "powerboat:8788"
	rootRec := httptest.NewRecorder()
	handler.ServeHTTP(rootRec, rootReq)
	if rootRec.Code != http.StatusFound || rootRec.Header().Get("Location") != "/monitor" {
		t.Fatalf("root redirect = %d loc=%q", rootRec.Code, rootRec.Header().Get("Location"))
	}

	// Read-only routes work with non-loopback Host headers.
	for _, path := range []string{"/monitor", "/monitor/assets/monitor.js", "/api/v1/targets", "/api/v1/status?target=kit-a"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "192.168.10.5:8788"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Single frame and stream endpoints work.
	srv := httptest.NewServer(handler)
	defer srv.Close()
	frameResp, err := http.Get(srv.URL + "/api/v1/session/frame?target=kit-a&format=raw")
	if err != nil {
		t.Fatalf("frame GET: %v", err)
	}
	frameBody, _ := io.ReadAll(frameResp.Body)
	frameResp.Body.Close()
	if frameResp.StatusCode != http.StatusOK || !bytes.Equal(frameBody, svc.frame.Data) {
		t.Fatalf("frame unexpected: status=%d body=%x", frameResp.StatusCode, frameBody)
	}

	streamResp, err := http.Get(srv.URL + "/api/v1/session/stream?target=kit-a&format=raw&fps=10")
	if err != nil {
		t.Fatalf("stream GET: %v", err)
	}
	streamBody, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || !bytes.Equal(streamBody, svc.frame.Data) {
		t.Fatalf("stream unexpected: status=%d body=%x", streamResp.StatusCode, streamBody)
	}

	// Mutations and control routes are rejected.
	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/api/v1/session/launch", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/session/stop", http.StatusMethodNotAllowed},
		{http.MethodPost, "/monitor", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/games", http.StatusNotFound},
		{http.MethodGet, "/api/v1/health", http.StatusNotFound},
		{http.MethodGet, "/api/v1/library/core-entries", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Host = "powerboat:8788"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

type quietKitService struct{ displayFrameTestService }

func (*quietKitService) Status(context.Context) (protocol.Status, error) {
	return protocol.Status{State: protocol.StateActive, QuietJob: "psx-frames"}, nil
}

func (*quietKitService) OpenDisplayStream(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error) {
	return nil, &protocol.APIError{Code: protocol.CodeKitQuiet, Message: "remote text"}
}

type startingKitService struct{ displayFrameTestService }

func (*startingKitService) OpenDisplayStream(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error) {
	return nil, &protocol.APIError{Code: protocol.CodeKitStarting, Message: "remote text"}
}

func TestMonitorPassesOnAStartingKit(t *testing.T) {
	svc := &startingKitService{displayFrameTestService{displayHostService: displayHostService{
		settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{{Name: "kit-a", TargetID: launcherID, Enabled: true}}},
	}}}
	rec := httptest.NewRecorder()
	hostapi.NewMonitorServerHandler(svc, hostapi.NewStreamHub()).ServeHTTP(rec,
		httptest.NewRequest(http.MethodGet, "/api/v1/session/stream?target=kit-a", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"KIT_STARTING"`) {
		t.Fatalf("stream of a starting kit = %d %s", rec.Code, rec.Body.String())
	}
}

func TestMonitorPassesOnAQuietKit(t *testing.T) {
	svc := &quietKitService{displayFrameTestService{displayHostService: displayHostService{
		settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{{Name: "kit-a", TargetID: launcherID, Enabled: true}}},
	}}}
	handler := hostapi.NewMonitorServerHandler(svc, hostapi.NewStreamHub())
	for path, want := range map[string]struct {
		status int
		text   string
	}{
		"/api/v1/status?target=kit-a":         {http.StatusOK, `"quiet_job":"psx-frames"`},
		"/api/v1/session/stream?target=kit-a": {http.StatusServiceUnavailable, `"code":"KIT_QUIET"`},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want.status || !strings.Contains(rec.Body.String(), want.text) {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

// The page is part of fogcast-kit, and the system image build refuses every file
// with text such as "token =" in it, because that could be a secret. The page's
// own code must not look like one, and a real one in it must still be found.
func TestMonitorPageAndTheImageSecretScan(t *testing.T) {
	scanner, err := filepath.Abs("../../../../image/scripts/scan-target-image-secrets.sh")
	if err != nil {
		t.Fatal(err)
	}
	scan := func(root string) (string, error) {
		out, err := exec.Command("sh", scanner, root).CombinedOutput()
		return string(out), err
	}
	if out, err := scan("monitorassets"); err != nil {
		t.Fatalf("the image build would refuse the page: %v\n%s", err, out)
	}
	page, err := os.ReadFile("monitorassets/monitor.js")
	if err != nil {
		t.Fatal(err)
	}
	const place = "function directKit("
	for _, secret := range []string{`const token = "made-up-value";`, `  api_key: "made-up-value",`} {
		planted := strings.Replace(string(page), place, secret+"\n"+place, 1)
		if planted == string(page) {
			t.Fatalf("%q is no longer in the page", place)
		}
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "monitor.js"), []byte(planted), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := scan(root); err == nil || !strings.Contains(out, "secret assignment found") {
			t.Fatalf("a secret in the page was not found: %v\n%s", err, out)
		}
	}
}
