package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	contractlease "github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
	"golang.org/x/sys/unix"
)

func claimKit(t *testing.T, manager *kitlease.Manager) kitlease.Grant {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		grant, err := manager.Claim(kitlease.ClaimRequest{RequestID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Owner: "tests", Purpose: "test"})
		if err == nil {
			return grant
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestKitLeaseGuardsPhysicalRoutes(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	controller := &fakeController{}
	handler := httpapi.New(controller, "bearer", "test", nil, httpapi.WithKitLease(manager))
	for _, path := range []string{"/v1/session/recording", "/v1/stop", "/v1/development/rbf", "/v1/development/core", "/v1/development/reboot", "/v1/kit/reboot", "/v1/kit/shutdown", "/v1/input/attach", "/v1/input/detach", "/v1/input/stream", "/v1/mesh/content/pull", "/v1/mesh/content/link"} {
		for _, token := range []string{"", "foreign"} {
			request := httptest.NewRequest(http.MethodPost, path, nil)
			request.Header.Set("Authorization", "Bearer bearer")
			request.Header.Set(httpapi.KitLeaseHeader, token)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden {
				t.Fatalf("%s: %d", path, response.Code)
			}
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/stop", nil)
	request.Header.Set("Authorization", "Bearer bearer")
	request.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 200 || controller.stopCalls != 1 {
		t.Fatalf("valid owner stop: %d calls %d", response.Code, controller.stopCalls)
	}
}

func TestHostlessOwnerCannotDirectLaunch(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	deadline := time.Now().Add(time.Second)
	var grant kitlease.Grant
	for {
		var err error
		grant, err = manager.Claim(kitlease.ClaimRequest{RequestID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Owner: kitlease.HostlessOwner, Purpose: kitlease.HostlessPurpose})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	content := &fakeContentController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithContent(content))
	for _, path := range []string{"/v1/session/recording", "/v1/development/rbf", "/v1/kit/reboot", "/v1/kit/shutdown", "/v1/mesh/content/pull", "/v1/mesh/content/link"} {
		request := httptest.NewRequest(http.MethodPost, path, nil)
		request.Header.Set("Authorization", "Bearer bearer")
		request.Header.Set(httpapi.KitLeaseHeader, grant.Token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", path, response.Code)
		}
	}
	launch := httptest.NewRequest(http.MethodPost, "/v2/launch", nil)
	launch.Header.Set("Authorization", "Bearer bearer")
	launch.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	launchResponse := httptest.NewRecorder()
	handler.ServeHTTP(launchResponse, launch)
	if launchResponse.Code != http.StatusNotFound {
		t.Fatal("retired cached launch route remains")
	}
	stop := httptest.NewRequest(http.MethodPost, "/v1/stop", nil)
	stop.Header.Set("Authorization", "Bearer bearer")
	stop.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	stopResponse := httptest.NewRecorder()
	handler.ServeHTTP(stopResponse, stop)
	if stopResponse.Code != 200 {
		t.Fatalf("hostless stop: %d", stopResponse.Code)
	}
	inputHandler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(&leaseStreamController{}))
	attach := httptest.NewRequest(http.MethodPost, "/v1/input/attach", strings.NewReader(`{"session":1,"token":"0123456789abcdef","core":"SNES"}`))
	attach.Header.Set("Authorization", "Bearer bearer")
	attach.Header.Set("Content-Type", "application/json")
	attach.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	attachResponse := httptest.NewRecorder()
	inputHandler.ServeHTTP(attachResponse, attach)
	if attachResponse.Code == http.StatusForbidden {
		t.Fatal("hostless owner denied local input attach")
	}
}

func TestKitLocalCorePurposeCannotUseHostRoutes(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	deadline := time.Now().Add(time.Second)
	var grant kitlease.Grant
	for {
		var err error
		grant, err = manager.Claim(kitlease.ClaimRequest{
			RequestID: "cccccccccccccccccccccccccccccccc",
			Owner:     kitlease.HostlessOwner,
			Purpose:   "kit-local-core",
		})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if grant.Status.Owner != kitlease.HostlessOwner || !kitlease.ForeignHID(grant.Status) {
		t.Fatalf("host must see kit-local lease as foreign: %+v", grant.Status)
	}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))
	for _, path := range []string{"/v1/stop", "/v1/input/attach", "/v1/development/rbf"} {
		request := httptest.NewRequest(http.MethodPost, path, nil)
		request.Header.Set("Authorization", "Bearer bearer")
		request.Header.Set(httpapi.KitLeaseHeader, grant.Token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", path, response.Code)
		}
	}
	listed := httptest.NewRequest(http.MethodGet, "/v1/local/cores", nil)
	listedResponse := httptest.NewRecorder()
	handler.ServeHTTP(listedResponse, listed)
	if listedResponse.Code != http.StatusNotFound {
		t.Fatalf("network list: %d", listedResponse.Code)
	}
	packageID := strings.Repeat("ab", 32)
	for _, check := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/local/stop"},
		{http.MethodPost, "/v1/local/cores/" + packageID + "/launch"},
		{http.MethodGet, "/v1/local/status"},
	} {
		for _, headers := range []map[string]string{
			{},
			{"Authorization": "Bearer bearer"},
			{"Authorization": "Bearer bearer", httpapi.KitLeaseHeader: grant.Token},
			{httpapi.KitLeaseHeader: grant.Token},
		} {
			request := httptest.NewRequest(check.method, check.path, nil)
			for key, value := range headers {
				request.Header.Set(key, value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Fatalf("%s %s headers %v: %d", check.method, check.path, headers, response.Code)
			}
		}
	}
}

type leaseStreamController struct{ backend net.Conn }

func (*leaseStreamController) Attach(context.Context, input.Spec) error { return nil }
func (*leaseStreamController) Detach(context.Context, uint64) error     { return nil }
func (c *leaseStreamController) OpenStream(context.Context, uint64) (net.Conn, error) {
	return c.backend, nil
}
func (*leaseStreamController) Close() error { return nil }

type localKeyboardGrantController struct {
	leaseStreamController
	calls      int
	generation string
	instance   string
}

func (c *localKeyboardGrantController) LocalKeyboardBinding() (input.KeyboardHIDBinding, bool) {
	return input.KeyboardHIDBinding{RuntimeInstance: c.instance, PackageID: strings.Repeat("c", 64), Generation: 3}, true
}
func (c *localKeyboardGrantController) GrantLocalKeyboard(ctx context.Context, session uint64, binding input.KeyboardHIDBinding) error {
	if !kitlease.Admitted(ctx) || session != 7 || binding.RuntimeInstance != c.instance || binding.PackageID != strings.Repeat("c", 64) || binding.Generation != 3 {
		return fmt.Errorf("not admitted")
	}
	c.calls++
	c.generation = kitlease.Generation(ctx)
	return nil
}

func TestLocalKeyboardGrantRequiresCurrentExecutionOwner(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	controller := &localKeyboardGrantController{instance: strings.Repeat("d", 32)}
	h := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(controller))
	for _, tc := range []struct {
		bearer, lease string
		want          int
	}{
		{"", grant.Token, http.StatusUnauthorized},
		{"bearer", "", http.StatusForbidden},
		{"bearer", "foreign", http.StatusForbidden},
		{"bearer", grant.Token, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/input/local-keyboard", strings.NewReader(fmt.Sprintf(`{"session":7,"runtime_instance":%q,"package_id":%q,"core_generation":3}`, strings.Repeat("d", 32), strings.Repeat("c", 64))))
		if tc.bearer != "" {
			r.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		if tc.lease != "" {
			r.Header.Set(httpapi.KitLeaseHeader, tc.lease)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("grant status %d want %d: %s", w.Code, tc.want, w.Body.String())
		}
	}
	if controller.calls != 1 || controller.generation != grant.Status.Generation {
		t.Fatalf("wrong admitted generation: calls=%d generation=%q", controller.calls, controller.generation)
	}
}

func TestLocalKeyboardGrantCarriesOfferedRuntimeInstance(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	old := strings.Repeat("d", 32)
	controller := &localKeyboardGrantController{instance: old}
	h := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(controller))
	send := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer bearer")
		r.Header.Set(httpapi.KitLeaseHeader, grant.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	attach := send("/v1/input/attach", fmt.Sprintf(`{"session":7,"token":%q,"core":"fes.c64"}`, strings.Repeat("ab", 16)))
	if attach.Code != http.StatusOK {
		t.Fatalf("attach: %d %s", attach.Code, attach.Body.String())
	}
	var offer struct {
		LocalKeyboard struct {
			RuntimeInstance string `json:"runtime_instance"`
			PackageID       string `json:"package_id"`
			Generation      uint64 `json:"core_generation"`
		} `json:"local_keyboard"`
	}
	if err := json.Unmarshal(attach.Body.Bytes(), &offer); err != nil || offer.LocalKeyboard.RuntimeInstance != old || offer.LocalKeyboard.PackageID != strings.Repeat("c", 64) || offer.LocalKeyboard.Generation != 3 {
		t.Fatalf("incorrect attached offer: %+v err=%v", offer, err)
	}
	for _, instance := range []string{"", strings.Repeat("0", 32), "invalid"} {
		body := fmt.Sprintf(`{"session":7,"runtime_instance":%q,"package_id":%q,"core_generation":3}`, instance, strings.Repeat("c", 64))
		if w := send("/v1/input/local-keyboard", body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid runtime status %d", w.Code)
		}
	}
	missing := fmt.Sprintf(`{"session":7,"package_id":%q,"core_generation":3}`, strings.Repeat("c", 64))
	if w := send("/v1/input/local-keyboard", missing); w.Code != http.StatusBadRequest {
		t.Fatalf("missing runtime status %d", w.Code)
	}
	body := fmt.Sprintf(`{"session":7,"runtime_instance":%q,"package_id":%q,"core_generation":3}`, old, strings.Repeat("c", 64))
	controller.instance = strings.Repeat("e", 32)
	if w := send("/v1/input/local-keyboard", body); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale runtime status %d", w.Code)
	}
	controller.instance = old
	if w := send("/v1/input/local-keyboard", body); w.Code != http.StatusOK || controller.calls != 1 {
		t.Fatalf("current grant: status=%d calls=%d", w.Code, controller.calls)
	}
}

func TestKitLeaseExpiryClosesHijackedInputBeforeCleanup(t *testing.T) {
	cleanup := make(chan struct{}, 2)
	manager := kitlease.New(150*time.Millisecond, func(context.Context) error { cleanup <- struct{}{}; return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	<-cleanup
	backend, peer := net.Pipe()
	defer peer.Close()
	server := httptest.NewServer(httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(&leaseStreamController{backend})))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(conn, "CONNECT /v1/input/stream HTTP/1.1\r\nHost: kit\r\nAuthorization: Bearer bearer\r\nX-FogCast-Input-Session: 1\r\n%s: %s\r\n\r\n", httpapi.KitLeaseHeader, grant.Token)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("CONNECT: %v %v", response, err)
	}
	if _, err := reader.ReadByte(); err == nil {
		t.Fatal("input connection remained usable")
	}
	select {
	case <-cleanup:
	case <-time.After(time.Second):
		t.Fatal("cleanup stuck behind stream")
	}
}

func TestReleasedOwnerCannotStopReplacement(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	old := claimKit(t, manager)
	if _, err := manager.Release(old.Token); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	var replacement kitlease.Grant
	for {
		var err error
		replacement, err = manager.Claim(kitlease.ClaimRequest{RequestID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Owner: "next", Purpose: "test"})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	controller := &fakeController{}
	handler := httpapi.New(controller, "bearer", "test", nil, httpapi.WithKitLease(manager))
	for _, token := range []string{old.Token, replacement.Token} {
		request := httptest.NewRequest(http.MethodPost, "/v1/stop", nil)
		request.Header.Set("Authorization", "Bearer bearer")
		request.Header.Set(httpapi.KitLeaseHeader, token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		want := http.StatusOK
		if token == old.Token {
			want = http.StatusForbidden
		}
		if response.Code != want {
			t.Fatalf("Stop returned %d want %d", response.Code, want)
		}
	}
	if controller.stopCalls != 1 {
		t.Fatalf("Stop calls %d", controller.stopCalls)
	}
}

func TestKitLeaseExpiryInterruptsStalledUpload(t *testing.T) {
	testLeaseExpiryInterruptsStalledUpload(t, "/v1/development/rbf")
}

func TestKitLeaseExpiryInterruptsStalledCoreUpload(t *testing.T) {
	testLeaseExpiryInterruptsStalledUpload(t, "/v1/development/core")
}

func testLeaseExpiryInterruptsStalledUpload(t *testing.T, path string) {
	t.Helper()
	cleanup := make(chan struct{}, 2)
	manager := kitlease.New(150*time.Millisecond, func(context.Context) error { cleanup <- struct{}{}; return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	<-cleanup
	server := httptest.NewServer(httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithDevelopment(&fakeDevelopmentController{})))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Announce an upload but deliberately never finish its body. Revocation must
	// unblock the handler before cleanup can acquire the physical controller.
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: kit\r\nAuthorization: Bearer bearer\r\n%s: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: 100\r\n\r\nx", path, httpapi.KitLeaseHeader, grant.Token)
	select {
	case <-cleanup:
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup stuck behind unfinished upload")
	}
}

func TestKitLeaseTakeoverRequiresReasonAndCurrentGeneration(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	old := claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))
	takeover := func(generation, reason string) int {
		body, _ := json.Marshal(map[string]string{"request_id": "cccccccccccccccccccccccccccccccc", "owner": "operator", "purpose": "recover", "expected_generation": generation, "reason": reason})
		request := httptest.NewRequest(http.MethodPost, "/v1/kit/takeover", strings.NewReader(string(body)))
		request.Header.Set("Authorization", "Bearer bearer")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if got := takeover(old.Status.Generation, ""); got != http.StatusBadRequest {
		t.Fatalf("missing reason: %d", got)
	}
	if got := takeover("stale", "operator intervention"); got != http.StatusForbidden {
		t.Fatalf("stale generation: %d", got)
	}
	if got := takeover(old.Status.Generation, "operator intervention"); got != http.StatusConflict {
		t.Fatalf("revocation: %d", got)
	}
	deadline := time.Now().Add(time.Second)
	for {
		got := takeover(old.Status.Generation, "operator intervention")
		if got == http.StatusOK {
			break
		}
		if got != http.StatusConflict || time.Now().After(deadline) {
			t.Fatalf("takeover retry: %d", got)
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, err := manager.Begin(old.Token); err == nil {
		t.Fatal("old owner admitted after takeover")
	}
}

func TestMaintenanceRoutesAuthenticateFenceAndFinish(t *testing.T) {
	root := t.TempDir()
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil }, kitlease.WithMaintenanceFile(filepath.Join(root, "kit-maintenance.json"), filepath.Join(root, "kit-maintenance.lock"), "12345678-1234-1234-1234-123456789abc"))
	defer manager.Close()
	execution := claimKit(t, manager)
	controller := &fakeController{}
	handler := httpapi.New(controller, "bearer", "test", nil, httpapi.WithKitLease(manager))
	request := func(method, path, body, bearer, lease string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		r.Header.Set(httpapi.KitLeaseHeader, lease)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	start := `{"request_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","purpose":"compatible software"}`
	for _, path := range []string{"/v1/kit/maintenance/start", "/v1/kit/maintenance/end", "/v1/kit/maintenance/resume"} {
		if w := request("POST", path, start, "", execution.Token); w.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", path, w.Code)
		}
	}
	if w := request("GET", "/v1/kit/maintenance", "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{}`, start + `{}`, `{"request_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","purpose":"compatible software","extra":1}`} {
		if w := request("POST", "/v1/kit/maintenance/start", body, "bearer", execution.Token); w.Code != 400 {
			t.Fatalf("invalid start: %d", w.Code)
		}
	}
	if w := request("POST", "/v1/kit/maintenance/start", start, "bearer", "foreign"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := request("POST", "/v1/kit/maintenance/start", start, "bearer", execution.Token)
	if w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var grant contractlease.MaintenanceGrant
	if err := json.Unmarshal(w.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for manager.MaintenanceStatus().State != "ready" {
		if time.Now().After(deadline) {
			t.Fatal(manager.MaintenanceStatus())
		}
		time.Sleep(time.Millisecond)
	}
	for _, lease := range []string{execution.Token, grant.Token, "foreign"} {
		if w := request("POST", "/v1/stop", "", "bearer", lease); w.Code != 403 {
			t.Fatalf("maintenance admitted stop: %d", w.Code)
		}
	}
	if controller.stopCalls != 0 {
		t.Fatal("physical mutation reached controller")
	}
	status := request("GET", "/v1/kit/maintenance", "", "bearer", "")
	if strings.Contains(status.Body.String(), grant.Token) || strings.Contains(status.Body.String(), execution.Token) {
		t.Fatal("status leaked private tokens")
	}
	endBody, err := json.Marshal(contractlease.MaintenanceEndRequest{OperationID: grant.Status.OperationID, ExpectedGeneration: grant.Status.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/v1/kit/maintenance/end", string(endBody), "bearer", execution.Token); w.Code != 403 {
		t.Fatal("execution token finished reservation", w.Code)
	}
	if w := request("POST", "/v1/kit/maintenance/resume", string(endBody), "bearer", grant.Token); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := request("POST", "/v1/kit/maintenance/end", string(endBody), "bearer", grant.Token); w.Code != 200 {
		t.Fatal(w.Code)
	}
	deadline = time.Now().Add(time.Second)
	for manager.Status().State != "free" {
		if time.Now().After(deadline) {
			t.Fatal(manager.Status())
		}
		time.Sleep(time.Millisecond)
	}
	if w := request("POST", "/v1/kit/maintenance/end", string(endBody), "bearer", grant.Token); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"none"`) {
		t.Fatal("finish retry", w.Code, w.Body)
	}
}

func TestMaintenanceStatusUnavailableUntilPersistedReservationLoaded(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "kit-maintenance.json")
	lockPath := filepath.Join(root, "kit-maintenance.lock")
	options := []kitlease.Option{kitlease.WithMaintenanceFile(marker, lockPath, "12345678-1234-1234-1234-123456789abc")}
	original := kitlease.New(time.Minute, func(context.Context) error { return nil }, options...)
	execution := claimKit(t, original)
	grant, err := original.StartMaintenance(execution.Token, contractlease.MaintenanceStartRequest{RequestID: strings.Repeat("b", 32), Purpose: "software maintenance"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for original.MaintenanceStatus().State != "ready" {
		if time.Now().After(deadline) {
			t.Fatal(original.MaintenanceStatus())
		}
		time.Sleep(time.Millisecond)
	}
	original.Close()
	lock, err := os.OpenFile(lockPath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	replacement := kitlease.New(time.Minute, func(context.Context) error { return nil }, options...)
	defer replacement.Close()
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(replacement))
	status := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/kit/maintenance", nil)
		r.Header.Set("Authorization", "Bearer bearer")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := status(); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), `"state":"none"`) {
		t.Fatal("pending persisted load reported no reservation", w.Code, w.Body)
	}
	unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	deadline = time.Now().Add(time.Second)
	for replacement.MaintenanceStatus().State != "blocked" {
		if time.Now().After(deadline) {
			t.Fatal(replacement.MaintenanceStatus())
		}
		time.Sleep(time.Millisecond)
	}
	w := status()
	var active contractlease.MaintenanceStatus
	if err = json.Unmarshal(w.Body.Bytes(), &active); err != nil || w.Code != 200 || active.OperationID != grant.Status.OperationID || active.Generation != grant.Status.Generation {
		t.Fatal("loaded reservation identity lost", w.Code, err)
	}
	replacement.Close()
	if err = os.WriteFile(marker, []byte(`{"schema":99}`), 0600); err != nil {
		t.Fatal(err)
	}
	corrupt := kitlease.New(time.Minute, func(context.Context) error { return nil }, options...)
	defer corrupt.Close()
	handler = httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(corrupt))
	deadline = time.Now().Add(time.Second)
	for corrupt.Status().State != "blocked" {
		if time.Now().After(deadline) {
			t.Fatal(corrupt.Status())
		}
		time.Sleep(time.Millisecond)
	}
	if w := status(); w.Code != http.StatusServiceUnavailable {
		t.Fatal("corrupt identity was reported as known", w.Code, w.Body)
	}
}

// Exercise real HTTP admission, including discovery and explicit Stop, across
// two clients representing successive kit-host processes.
func TestLocalHostLeaseSurvivesHostRestart(t *testing.T) {
	manager := kitlease.New(30*time.Millisecond, func(context.Context) error { return nil })
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := manager.Settled(ctx); err != nil {
		t.Fatal(err)
	}
	controller := &fakeController{status: protocol.Status{State: protocol.StateActive}}
	server := httptest.NewServer(httpapi.New(controller, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(&leaseStreamController{})))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	first := targetclient.NewLocalKitLease(base, "bearer", server.Client())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/launch", nil)
	if err := first.Authorize(req, true); err != nil {
		t.Fatal(err)
	}
	token := first.CurrentToken()
	if token == "" {
		t.Fatal("missing grant")
	}
	if err := first.Close(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // exceeds the ordinary remote lease TTL
	second := targetclient.NewLocalKitLease(base, "bearer", server.Client())
	defer second.Close(ctx)
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(second)
	ownership, err := client.AdoptEndpoint(ctx, base, false)
	if err != nil || !ownership.Owned || second.CurrentToken() != token {
		t.Fatalf("recovered ownership: %+v %v", ownership, err)
	}
	status, err := client.Status(ctx)
	if err != nil || status.State != protocol.StateActive {
		t.Fatalf("recovered status: %+v %v", status, err)
	}
	inputReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/input/attach", strings.NewReader(`{"session":1,"token":"0123456789abcdef0123456789abcdef","core":"SNES"}`))
	inputReq.Header.Set("Authorization", "Bearer bearer")
	inputReq.Header.Set("Content-Type", "application/json")
	if err := second.Authorize(inputReq, true); err != nil {
		t.Fatal(err)
	}
	inputResp, err := server.Client().Do(inputReq)
	if err != nil {
		t.Fatal(err)
	}
	inputResp.Body.Close()
	if inputResp.StatusCode != http.StatusOK {
		t.Fatalf("reattach input returned %d", inputResp.StatusCode)
	}
	if _, err := client.Stop(ctx); err != nil || controller.stopCalls != 1 {
		t.Fatalf("stop: calls=%d err=%v", controller.stopCalls, err)
	}
	if err := second.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Settled(ctx); err != nil {
		t.Fatal(err)
	}
	if manager.Status().State != "free" {
		t.Fatalf("lease remains: %+v", manager.Status())
	}
}

func TestLocalHostLeaseRequiresLoopbackAndDoesNotAdoptForeign(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	foreign := claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))
	for _, tc := range []struct {
		path, remote string
		want         int
	}{
		{"/v1/kit/local/resume", "127.0.0.1:1234", http.StatusForbidden},
		{"/v1/kit/local/claim", "192.0.2.1:1234", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("Authorization", "Bearer bearer")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want || strings.Contains(rec.Body.String(), foreign.Token) {
			t.Fatalf("%s from %s: %d %s", tc.path, tc.remote, rec.Code, rec.Body.String())
		}
	}
}

func TestRetiredCastRoutesAreAbsent(t *testing.T) {
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil)
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/v1/cast/start"},
		{http.MethodPost, "/v1/cast/stop"},
		{http.MethodGet, "/v1/cast/status"},
	} {
		request := httptest.NewRequest(route.method, route.path, nil)
		request.Header.Set("Authorization", "Bearer bearer")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", route.method, route.path, response.Code)
		}
	}
}

type lifetimeCapturingInput struct {
	leaseStreamController
	lifetime context.Context
}

func (c *lifetimeCapturingInput) Attach(ctx context.Context, _ input.Spec) error {
	if !kitlease.Admitted(ctx) {
		return fmt.Errorf("input attach was not admitted")
	}
	c.lifetime = kitlease.LeaseLifetime(ctx)
	if c.lifetime == nil {
		return fmt.Errorf("admitted input attach has no lease lifetime")
	}
	return nil
}

func TestKitLeaseGuardCarriesLifetimePastAttachRequest(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	controller := &lifetimeCapturingInput{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithInput(controller))
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	body := `{"session":1,"token":"` + strings.Repeat("ab", 16) + `","core":"SNES"}`
	request := httptest.NewRequest(http.MethodPost, "/v1/input/attach", strings.NewReader(body)).WithContext(requestCtx)
	request.Header.Set("Authorization", "Bearer bearer")
	request.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || controller.lifetime == nil {
		t.Fatalf("attach status=%d lifetime=%v", response.Code, controller.lifetime)
	}
	cancelRequest()
	select {
	case <-controller.lifetime.Done():
		t.Fatal("ending the attach request ended the execution lease lifetime")
	default:
	}
	if _, err := manager.Release(grant.Token); err != nil {
		t.Fatal(err)
	}
	select {
	case <-controller.lifetime.Done():
	case <-time.After(time.Second):
		t.Fatal("lease revocation did not cancel the admitted lifetime")
	}
}

func TestClaimEndpointWaitsForRevokingCleanupToSettle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		path  string
		body  string
		local bool
	}{
		{
			name: "remote",
			path: "/v1/kit/claim",
			body: `{"request_id":"` + strings.Repeat("c", 32) + `","owner":"next","purpose":"test"}`,
		},
		{
			name:  "local",
			path:  "/v1/kit/local/claim",
			local: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startup := true
			manager := kitlease.New(time.Minute, func(context.Context) error {
				if startup {
					startup = false
					return nil
				}
				time.Sleep(25 * time.Millisecond)
				return nil
			})
			defer manager.Close()
			if _, err := manager.Settled(context.Background()); err != nil {
				t.Fatal(err)
			}
			grant := claimKit(t, manager)
			handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))

			relReq := httptest.NewRequest(http.MethodPost, "/v1/kit/release", nil)
			relReq.Header.Set("Authorization", "Bearer bearer")
			relReq.Header.Set(httpapi.KitLeaseHeader, grant.Token)
			relResp := httptest.NewRecorder()
			handler.ServeHTTP(relResp, relReq)
			if relResp.Code != http.StatusOK {
				t.Fatalf("release status=%d body=%s", relResp.Code, relResp.Body.String())
			}
			var st kitlease.Status
			if err := json.Unmarshal(relResp.Body.Bytes(), &st); err != nil || st.State != "revoking" {
				t.Fatalf("release state=%+v err=%v, want revoking", st, err)
			}

			claimReq := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			claimReq.Header.Set("Authorization", "Bearer bearer")
			if tc.local {
				claimReq.RemoteAddr = "127.0.0.1:12345"
			}
			claimResp := httptest.NewRecorder()
			handler.ServeHTTP(claimResp, claimReq)
			if claimResp.Code != http.StatusOK {
				t.Fatalf("immediate claim after release status=%d body=%s", claimResp.Code, claimResp.Body.String())
			}
		})
	}
}

func TestClaimEndpointDoesNotWaitWhenHeldByAnotherSession(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	if _, err := manager.Settled(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))

	start := time.Now()
	claimBody := `{"request_id":"` + strings.Repeat("d", 32) + `","owner":"other","purpose":"test"}`
	claimReq := httptest.NewRequest(http.MethodPost, "/v1/kit/claim", strings.NewReader(claimBody))
	claimReq.Header.Set("Authorization", "Bearer bearer")
	claimResp := httptest.NewRecorder()
	handler.ServeHTTP(claimResp, claimReq)
	if elapsed := time.Since(start); claimResp.Code != http.StatusConflict || elapsed > 100*time.Millisecond {
		t.Fatalf("held claim status=%d elapsed=%v body=%s", claimResp.Code, elapsed, claimResp.Body.String())
	}
}

func TestClaimEndpointRespectsContextDuringRevoking(t *testing.T) {
	startup := true
	block := make(chan struct{})
	started := make(chan struct{})
	manager := kitlease.New(time.Minute, func(context.Context) error {
		if startup {
			startup = false
			return nil
		}
		close(started)
		<-block
		return nil
	})
	defer manager.Close()
	if _, err := manager.Settled(context.Background()); err != nil {
		t.Fatal(err)
	}
	grant := claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))

	relReq := httptest.NewRequest(http.MethodPost, "/v1/kit/release", nil)
	relReq.Header.Set("Authorization", "Bearer bearer")
	relReq.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	relResp := httptest.NewRecorder()
	handler.ServeHTTP(relResp, relReq)
	if relResp.Code != http.StatusOK {
		t.Fatalf("release status=%d body=%s", relResp.Code, relResp.Body.String())
	}
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	claimBody := `{"request_id":"` + strings.Repeat("e", 32) + `","owner":"next","purpose":"test"}`
	claimReq := httptest.NewRequest(http.MethodPost, "/v1/kit/claim", strings.NewReader(claimBody)).WithContext(ctx)
	claimReq.Header.Set("Authorization", "Bearer bearer")
	claimResp := httptest.NewRecorder()
	handler.ServeHTTP(claimResp, claimReq)
	if claimResp.Code != http.StatusConflict {
		t.Fatalf("claim with expired ctx status=%d body=%s, want 409", claimResp.Code, claimResp.Body.String())
	}
	close(block)
	settled, err := manager.Settled(context.Background())
	if err != nil || settled.State != "free" {
		t.Fatalf("settled=%+v err=%v, want free", settled, err)
	}
}

func TestClaimEndpointWaitsLongerThanTwoSecondsForRevokingCleanup(t *testing.T) {
	startup := true
	manager := kitlease.New(time.Minute, func(context.Context) error {
		if startup {
			startup = false
			return nil
		}
		time.Sleep(2200 * time.Millisecond)
		return nil
	})
	defer manager.Close()
	if _, err := manager.Settled(context.Background()); err != nil {
		t.Fatal(err)
	}
	grant := claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager))

	relReq := httptest.NewRequest(http.MethodPost, "/v1/kit/release", nil)
	relReq.Header.Set("Authorization", "Bearer bearer")
	relReq.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	relResp := httptest.NewRecorder()
	handler.ServeHTTP(relResp, relReq)
	if relResp.Code != http.StatusOK {
		t.Fatalf("release status=%d body=%s", relResp.Code, relResp.Body.String())
	}

	claimBody := `{"request_id":"` + strings.Repeat("f", 32) + `","owner":"next","purpose":"test"}`
	claimReq := httptest.NewRequest(http.MethodPost, "/v1/kit/claim", strings.NewReader(claimBody))
	claimReq.Header.Set("Authorization", "Bearer bearer")
	claimResp := httptest.NewRecorder()
	handler.ServeHTTP(claimResp, claimReq)
	if claimResp.Code != http.StatusOK {
		t.Fatalf("claim after 2.2s revoking cleanup status=%d body=%s, want 200", claimResp.Code, claimResp.Body.String())
	}
}
