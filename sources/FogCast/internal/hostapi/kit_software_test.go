package hostapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHealthProjectsActiveSoftwareWithoutOperationDetails(t *testing.T) {
	active, base, selected := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	status := &protocol.Identity{Selected: selected, Generation: 9, ActiveBundle: active, BaseIdentity: base}
	for _, tc := range []struct {
		name     string
		software *protocol.Identity
		err      error
		want     bool
	}{
		{"managed", status, nil, true}, {"unmanaged", nil, nil, false}, {"unreachable", status, errors.New("unreachable"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &fakeService{health: protocol.Health{APIVersion: "v1", Software: tc.software, Artifacts: &protocol.Artifacts{RuntimeCommit: strings.Repeat("d", 40)}}, healthErr: tc.err}
			response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/health")
			var out struct {
				Target struct {
					APIVersion string         `json:"api_version"`
					Software   map[string]any `json:"software"`
				} `json:"target"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if tc.want {
				expected := map[string]any{"active_bundle": active, "base_identity": base, "selected": selected, "generation": float64(9)}
				if !reflect.DeepEqual(out.Target.Software, expected) || out.Target.APIVersion != "v1" {
					t.Fatalf("unexpected projection: %+v", out)
				}
			} else if out.Target.Software != nil {
				t.Fatal("missing/failed target software synthesized")
			}
			if tc.err != nil && out.Target.APIVersion != "" {
				t.Fatal("failed health forwarded stale contract")
			}
		})
	}
}

type inventoryService struct {
	*fakeService
	releases []software.Release
	err      error
	calls    int
	paired   string
}

func (s *inventoryService) KitSoftwareReleases(ctx context.Context) ([]software.Release, error) {
	s.calls++
	s.paired = fogcast.PairedTargetFromContext(ctx)
	return s.releases, s.err
}
func TestSoftwareInventoryRouteIsReadOnlyAndScoped(t *testing.T) {
	service := &inventoryService{fakeService: &fakeService{}, releases: []software.Release{{ID: strings.Repeat("a", 64), Manifest: software.Manifest{Interfaces: map[string]string{"runtime-protocol": "2"}}}}}
	handler := hostapi.New(service)
	req := httptest.NewRequest("GET", "/api/v1/kit/software/releases", nil)
	req.Host = "127.0.0.1"
	req = req.WithContext(fogcast.WithPairedTarget(req.Context(), "paired-kit"))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	var releases []software.Release
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &releases) != nil || !reflect.DeepEqual(releases, service.releases) || service.paired != "paired-kit" {
		t.Fatalf("bad inventory: %s", response.Body.String())
	}
	// POST is the install route, tested with the control routes.
	for _, method := range []string{"PUT", "DELETE"} {
		response = serve(t, handler, method, "/api/v1/kit/software/releases")
		if response.Code != 405 {
			t.Fatalf("method %s status %d", method, response.Code)
		}
	}
	response = serve(t, handler, "GET", "/api/v1/kit/software/releases?target=other")
	if response.Code != 400 || service.calls != 1 {
		t.Fatal("query changed target selection")
	}
	service.err = errors.New("private upstream failure")
	response = serve(t, handler, "GET", "/api/v1/kit/software/releases")
	if response.Code < 400 || strings.Contains(response.Body.String(), "private upstream") {
		t.Fatal("upstream error leaked")
	}
	service.err = nil
	service.releases = nil
	response = serve(t, handler, "GET", "/api/v1/kit/software/releases")
	if strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatal("empty inventory must be an array")
	}
}

func TestSoftwareInventoryPairedListenerAuthenticatesAndScopes(t *testing.T) {
	service := &inventoryService{fakeService: &fakeService{}}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(service), hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token, target string
		want          int
	}{
		{"", launcherID, 401}, {launcherToken, "wrong", 403}, {launcherToken, launcherID, 200},
	} {
		req := launcherRequest("GET", "http://192.0.2.1:8789/api/v1/kit/software/releases", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("X-FogCast-Target-ID", tc.target)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != tc.want {
			t.Fatalf("status %d want %d: %s", out.Code, tc.want, out.Body.String())
		}
	}
	if service.calls != 1 || service.paired != launcherID {
		t.Fatalf("wrong authenticated scope: calls=%d paired=%s", service.calls, service.paired)
	}
}

func (s *inventoryService) LibrarySettings() fogcast.LibraryConfig {
	return fogcast.LibraryConfig{SelectedTarget: "other", Targets: []fogcast.TargetConfig{{Name: "other", Enabled: true, TargetID: launcherIDB}, {Name: "paired", Enabled: true, TargetID: launcherID}}}
}

type softwareControlService struct {
	*fakeService
	status    softwarecontrol.Status
	installed []byte
	expected  string
	candidate string
	requester string
	err       error
}

func (s *softwareControlService) KitSoftwareStatus(context.Context) (softwarecontrol.Status, error) {
	return s.status, s.err
}
func (s *softwareControlService) InstallKitSoftware(_ context.Context, size int64, r io.Reader, id string) (software.Release, error) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return software.Release{}, errors.New("short body")
	}
	s.installed, s.expected = data, id
	return software.Release{}, s.err
}
func (s *softwareControlService) QueueKitSoftware(_ context.Context, candidate, requester string) (softwarecontrol.Status, error) {
	s.candidate, s.requester = candidate, requester
	return s.status, s.err
}

func TestSoftwareControlRoutesValidateBeforeForwarding(t *testing.T) {
	id := strings.Repeat("a", 64)
	service := &softwareControlService{fakeService: &fakeService{}, status: softwarecontrol.Status{State: softwarecontrol.State{Version: 1, Generation: 4, Selected: id}}}
	server := httptest.NewServer(hostapi.New(service))
	defer server.Close()
	client := hostclient.NewClient(server.URL, server.Client())

	status, err := client.KitSoftwareStatus(context.Background())
	if err != nil || status.Generation != 4 || status.Selected != id {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if _, err := client.QueueKitSoftware(context.Background(), id, "catalog-updater"); err != nil || service.candidate != id || service.requester != "catalog-updater" {
		t.Fatalf("queue forwarded %q by %q: %v", service.candidate, service.requester, err)
	}

	post := func(header map[string]string, body string) int {
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/kit/software/releases", strings.NewReader(body))
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(map[string]string{"Content-Type": "application/octet-stream"}, "bundle"); code != 400 || service.installed != nil {
		t.Fatalf("install without an expected ID: %d", code)
	}
	if code := post(map[string]string{"Content-Type": "text/plain", hostapi.KitSoftwareIDHeader: id}, "bundle"); code != 400 || service.installed != nil {
		t.Fatalf("install as a simple browser request: %d", code)
	}
	if code := post(map[string]string{"Content-Type": "application/octet-stream", hostapi.KitSoftwareIDHeader: id}, "bundle"); code != 200 || string(service.installed) != "bundle" || service.expected != id {
		t.Fatalf("install: %d %q %q", code, service.installed, service.expected)
	}
	for _, body := range []string{`{"candidate":"nope","requester":"x"}`, `{"candidate":"` + id + `","requester":" x"}`, `{"candidate":"` + id + `","requester":"x","id":"chosen"}`} {
		service.candidate = ""
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/kit/software/activate", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 || service.candidate != "" {
			t.Fatalf("activation %s: status %d forwarded %q", body, resp.StatusCode, service.candidate)
		}
	}
	service.err = errors.New("private upstream failure")
	if _, err := client.KitSoftwareStatus(context.Background()); err == nil || strings.Contains(err.Error(), "private upstream") {
		t.Fatalf("upstream error: %v", err)
	}
}
