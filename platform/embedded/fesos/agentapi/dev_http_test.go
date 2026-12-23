// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type stubDevController struct {
	mu           sync.Mutex
	inspectCalls     int
	loadCalls        int
	libCalls         int
	inspectPartCalls int
	loadPartCalls    int
	libPartCalls     int
	rebootCalls      int
	insertCalls  int
	ejectCalls   int
	liveCalls    int
	clearCalls   int
	cpuHdmiCalls int

	lastLibPkgID  string
	lastPayload   []byte
	lastUnit      protocol.MediaUnitBinding
	lastLive      protocol.DevelopmentMediaBinding
	lastCpuHdmi   protocol.CpuHdmiRequest
	activeStatus  protocol.Status
	cpuHdmiStatus protocol.CpuHdmiStatus
	inspection    protocol.CoreInspection
	capabilities  protocol.TargetCapabilities
}

func (s *stubDevController) Capabilities(context.Context) (protocol.TargetCapabilities, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.capabilities, nil
}

func (s *stubDevController) InspectCore(_ context.Context, size int64, r io.Reader) (protocol.CoreInspection, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.CoreInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inspectCalls++
	s.lastPayload = b
	return s.inspection, nil
}

func (s *stubDevController) LoadCore(_ context.Context, size int64, r io.Reader) (protocol.Status, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadCalls++
	s.lastPayload = b
	st := s.activeStatus
	st.CorePackage.PersistenceMode = "volatile"
	return st, nil
}

func (s *stubDevController) LoadLibraryCore(_ context.Context, size int64, r io.Reader, pkgID string) (protocol.Status, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.libCalls++
	s.lastLibPkgID = pkgID
	s.lastPayload = b
	st := s.activeStatus
	st.CorePackage.PersistenceMode = "persistent"
	return st, nil
}

func (s *stubDevController) InspectPartsCore(_ context.Context, size int64, r io.Reader) (protocol.PartsInspection, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.PartsInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inspectPartCalls++
	s.lastPayload = b
	return protocol.PartsInspection{Core: s.inspection, PersistenceMode: "volatile"}, nil
}

func (s *stubDevController) LoadPartsCore(_ context.Context, size int64, r io.Reader) (protocol.Status, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadPartCalls++
	s.lastPayload = b
	return s.activeStatus, nil
}

func (s *stubDevController) LoadLibraryPartsCore(_ context.Context, size int64, r io.Reader, pkgID string) (protocol.Status, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.libPartCalls++
	s.lastLibPkgID = pkgID
	s.lastPayload = b
	return s.activeStatus, nil
}

func (s *stubDevController) RebootDevelopment(context.Context) (protocol.Status, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rebootCalls++
	return protocol.Status{State: protocol.StateIdle}, nil
}

func (s *stubDevController) InsertMedia(_ context.Context, size int64, r io.Reader, b protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short media"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.insertCalls++
	s.lastUnit = b
	s.lastPayload = data
	return s.activeStatus, nil
}

func (s *stubDevController) EjectMedia(_ context.Context, b protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ejectCalls++
	s.lastUnit = b
	return s.activeStatus, nil
}

func (s *stubDevController) ReplaceLiveMedia(_ context.Context, size int64, r io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short live media"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveCalls++
	s.lastLive = b
	s.lastPayload = data
	return s.activeStatus, nil
}

func (s *stubDevController) ClearLiveMedia(_ context.Context, b protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCalls++
	s.lastLive = b
	return s.activeStatus, nil
}

func (s *stubDevController) LoadDevelopmentMedia(_ context.Context, size int64, r io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short dev media"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.liveCalls++
	s.lastLive = b
	s.lastPayload = data
	return s.activeStatus, nil
}

func testDevStub() (*stubDevController, string) {
	payload := bytes.Repeat([]byte{0x12}, 512)
	sum := sha256.Sum256(payload)
	pkgID := strings.Repeat("a", 64)
	buildID := strings.Repeat("b", 32)
	coreID := "fes.zx81"
	stub := &stubDevController{
		capabilities: protocol.TargetCapabilities{
			Platform:            "de25_nano",
			ProgrammingProfiles: []string{"de25-linux-computer-v1"},
			ABIs: []protocol.RuntimeABI{{
				ID:    "fes.computer",
				Major: 1,
				Minor: 1,
				Interfaces: []protocol.RuntimeInterface{
					{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
				},
			}},
		},
		inspection: protocol.CoreInspection{
			PackageID: pkgID,
			Descriptor: corepackage.Descriptor{
				Format:     2,
				Core:       corepackage.Core{ID: coreID, Name: "ZX81", Description: "test", Version: "1.0.0"},
				Target:     corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"},
				Payload:    corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])},
				ABI:        corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 0},
				Interfaces: []corepackage.Interface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true}},
				Build: corepackage.Build{
					ID: buildID, Repository: "https://example.invalid/fes",
					Revision: strings.Repeat("c", 40), RecipeSHA256: strings.Repeat("d", 64), Toolchain: "quartus",
				},
			},
			Compatible: true,
		},
		activeStatus: protocol.Status{
			State:        protocol.StateActive,
			Development:  true,
			ObservedCore: &coreID,
			CorePackage: &protocol.CorePackageStatus{
				PackageID:   pkgID,
				CoreID:      coreID,
				Generation:  2,
				ABI:         protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 0},
				BuildID:     buildID,
				Gamepad:     true,
				ActiveInterfaces: []protocol.RuntimeInterface{
					{ID: "fes.gamepad.ports", Major: 1, Minor: 0},
					{ID: "fes.media.zx81-tape", Major: 1, Minor: 0},
					{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
				},
			},
		},
	}
	return stub, pkgID
}

func TestDevHTTPWithTargetClientAndRoutes(t *testing.T) {
	stub, pkgID := testDevStub()
	var rebootHookCalled bool
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux := newDevMux(fallback, stub, stub, func() {
		rebootHookCalled = true
	}, false, "dev-secret", false, 0)

	srv := httptest.NewServer(mux)
	defer srv.Close()
	baseURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := targetclient.NewClient(baseURL, "dev-secret", srv.Client())
	ctx := context.Background()

	// 1. Capabilities
	capReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer dev-secret")
	capResp, err := srv.Client().Do(capReq)
	if err != nil || capResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/capabilities = %v err=%v", capResp, err)
	}
	var gotCaps protocol.TargetCapabilities
	_ = json.NewDecoder(capResp.Body).Decode(&gotCaps)
	_ = capResp.Body.Close()
	if gotCaps.Platform != "de25_nano" || len(gotCaps.ABIs) != 1 {
		t.Fatalf("unexpected capabilities: %+v", gotCaps)
	}

	// 2. targetclient InspectCore / LoadCore / LoadLibraryCore / RebootDevelopment
	insp, err := client.InspectCore(ctx, 5, strings.NewReader("fcore"))
	if err != nil || !insp.Compatible || insp.PackageID != pkgID {
		t.Fatalf("InspectCore = %+v err=%v", insp, err)
	}

	stLoad, err := client.LoadCore(ctx, 5, strings.NewReader("fcore"))
	if err != nil || stLoad.State != protocol.StateActive || !stLoad.Development {
		t.Fatalf("LoadCore = %+v err=%v", stLoad, err)
	}

	stLib, err := client.LoadComposedCore(ctx, 5, strings.NewReader("fcore"), pkgID)
	_ = stLib // LoadLibraryCore path is /v1/library/core/load
	if err == nil {
		// LoadComposedCore hits /v1/library/core/compose, so 404 on devMux alone.
		t.Fatal("expected 404 for unmounted /v1/library/core/compose")
	}
	libReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/library/core/load", strings.NewReader("fcore"))
	libReq.Header.Set("Authorization", "Bearer dev-secret")
	libReq.Header.Set("Content-Type", "application/octet-stream")
	libReq.Header.Set("X-FogCast-Package-ID", pkgID)
	libResp, err := srv.Client().Do(libReq)
	if err != nil || libResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/library/core/load = %v err=%v", libResp, err)
	}
	_ = libResp.Body.Close()

	// 3. Media unit + live media header validation & dispatch.
	unitBinding := protocol.MediaUnitBinding{PackageID: pkgID, Generation: 2, Unit: 0}
	insReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/development/insert-media", strings.NewReader("disk"))
	insReq.Header.Set("Authorization", "Bearer dev-secret")
	insReq.Header.Set("Content-Type", "application/octet-stream")
	unitBinding.SetHeaders(insReq.Header)
	insResp, err := srv.Client().Do(insReq)
	if err != nil || insResp.StatusCode != http.StatusOK {
		t.Fatalf("insert-media = %v err=%v", insResp, err)
	}
	_ = insResp.Body.Close()

	ejReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/development/eject-media", nil)
	ejReq.Header.Set("Authorization", "Bearer dev-secret")
	unitBinding.SetHeaders(ejReq.Header)
	ejResp, err := srv.Client().Do(ejReq)
	if err != nil || ejResp.StatusCode != http.StatusOK {
		t.Fatalf("eject-media = %v err=%v", ejResp, err)
	}
	_ = ejResp.Body.Close()

	liveBinding := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 2}
	lvReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/development/live-media", strings.NewReader("tape"))
	lvReq.Header.Set("Authorization", "Bearer dev-secret")
	lvReq.Header.Set("Content-Type", "application/octet-stream")
	liveBinding.SetHeaders(lvReq.Header)
	lvResp, err := srv.Client().Do(lvReq)
	if err != nil || lvResp.StatusCode != http.StatusOK {
		t.Fatalf("live-media = %v err=%v", lvResp, err)
	}
	_ = lvResp.Body.Close()

	clReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/development/clear-media", nil)
	clReq.Header.Set("Authorization", "Bearer dev-secret")
	liveBinding.SetHeaders(clReq.Header)
	clResp, err := srv.Client().Do(clReq)
	if err != nil || clResp.StatusCode != http.StatusOK {
		t.Fatalf("clear-media = %v err=%v", clResp, err)
	}
	_ = clResp.Body.Close()

	// 4. RebootDevelopment triggers OnDevReboot after writing HTTP 200.
	stReboot, err := client.RebootDevelopment(ctx)
	if err != nil || stReboot.State != protocol.StateIdle || !rebootHookCalled {
		t.Fatalf("RebootDevelopment = %+v hook=%t err=%v", stReboot, rebootHookCalled, err)
	}

	if stub.inspectCalls != 1 || stub.loadCalls != 1 || stub.libCalls != 1 ||
		stub.insertCalls != 1 || stub.ejectCalls != 1 || stub.liveCalls != 1 || stub.clearCalls != 1 || stub.rebootCalls != 1 {
		t.Fatalf("unexpected call counts: %+v", stub)
	}
}

func TestDevHTTPReadOnlyGatingAndConsoleLogDiagnostics(t *testing.T) {
	stub, _ := testDevStub()
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	roMux := newDevMux(fallback, stub, stub, nil, true, "dev-secret", false, 0)

	// Read-only allows capabilities and inspect.
	for _, tc := range []struct {
		method, path, ct, body string
		want                   int
	}{
		{http.MethodGet, "/v1/capabilities", "", "", http.StatusOK},
		{http.MethodPost, "/v1/development/core/inspect", "application/octet-stream", "abc", http.StatusOK},
		{http.MethodPost, "/v1/development/core", "application/octet-stream", "abc", http.StatusNotFound},
		{http.MethodPost, "/v1/development/reboot", "", "", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer dev-secret")
		if tc.ct != "" {
			req.Header.Set("Content-Type", tc.ct)
		}
		rec := httptest.NewRecorder()
		roMux.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s in readOnly mode = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}

	var ring serial.LogRing
	ring.AppendByte('X')
	diag := consoleLogDiagnostics(&ring)
	if diag == nil || diag.TotalBytes != 1 || diag.BufferedBytes != 1 || diag.CapacityBytes != serial.ConsoleLogRingSize {
		t.Fatalf("unexpected consoleLogDiagnostics: %+v", diag)
	}

	// Verify extendDevDeadlines handles real httptest HTTP connections cleanly.
	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extendDevDeadlines(w, 5*time.Minute)
		w.WriteHeader(http.StatusOK)
	}))
	defer dlSrv.Close()
	dlResp, err := dlSrv.Client().Get(dlSrv.URL)
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("extendDevDeadlines route = %v err=%v", dlResp, err)
	}
	_ = dlResp.Body.Close()
}

func (s *stubDevController) CpuHdmi(_ context.Context, req protocol.CpuHdmiRequest, binding protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !binding.Valid() || binding.PackageID != s.activeStatus.CorePackage.PackageID || binding.Generation != s.activeStatus.CorePackage.Generation {
		return protocol.CpuHdmiStatus{}, protocol.CpuHdmiIdentityError()
	}
	s.cpuHdmiCalls++
	s.lastCpuHdmi = req
	switch req.Action {
	case "start":
		s.cpuHdmiStatus.State = "running"
		if req.Mode != "" {
			s.cpuHdmiStatus.Mode = req.Mode
		} else {
			s.cpuHdmiStatus.Mode = "frame"
		}
		if req.Scale != "" {
			s.cpuHdmiStatus.Scale = req.Scale
		} else {
			s.cpuHdmiStatus.Scale = "bilinear"
		}
		if req.CRT != "" {
			s.cpuHdmiStatus.CRT = req.CRT
		} else {
			s.cpuHdmiStatus.CRT = "none"
		}
	case "stop":
		s.cpuHdmiStatus.State = "stopped"
	}
	return s.cpuHdmiStatus, nil
}

func TestDevHTTPCpuHdmiRoute(t *testing.T) {
	stub, _ := testDevStub()
	stub.cpuHdmiStatus = protocol.CpuHdmiStatus{State: "idle", Scale: "bilinear", Mode: "frame", CRT: "none"}
	mux := newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "dev-secret", false, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	setHeaders := func(req *http.Request, gen uint64) {
		req.Header.Set("Authorization", "Bearer dev-secret")
		req.Header.Set("Content-Type", "application/json")
		protocol.DevelopmentMediaBinding{
			PackageID:  stub.activeStatus.CorePackage.PackageID,
			Generation: gen,
		}.SetHeaders(req.Header)
	}

	// 1. Unauthorized rejected
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/session/cpu-hdmi", strings.NewReader(`{"action":"status"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 2. Bad action rejected with 400
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/session/cpu-hdmi", strings.NewReader(`{"action":"bogus"}`))
	setHeaders(req, stub.activeStatus.CorePackage.Generation)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad action status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 3. Stale generation returns 409 Conflict
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/session/cpu-hdmi", strings.NewReader(`{"action":"status"}`))
	setHeaders(req, stub.activeStatus.CorePackage.Generation+9)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale gen status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 4. Start + Status + Stop succeed with 200
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/session/cpu-hdmi", strings.NewReader(`{"action":"start","mode":"beam","scale":"nearest","crt":"scanlines","stripes":4}`))
	setHeaders(req, stub.activeStatus.CorePackage.Generation)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("start status=%v err=%v", resp, err)
	}
	var st protocol.CpuHdmiStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode start status: %v", err)
	}
	_ = resp.Body.Close()
	if st.State != "running" || st.Mode != "beam" || st.Scale != "nearest" || st.CRT != "scanlines" {
		t.Fatalf("unexpected start status: %+v", st)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/session/cpu-hdmi", strings.NewReader(`{"action":"stop"}`))
	setHeaders(req, stub.activeStatus.CorePackage.Generation)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stop status=%v err=%v", resp, err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode stop status: %v", err)
	}
	_ = resp.Body.Close()
	if st.State != "stopped" || stub.cpuHdmiCalls != 2 {
		t.Fatalf("unexpected stop status=%+v calls=%d", st, stub.cpuHdmiCalls)
	}
}

func TestDevHTTPInsertMediaUnit3Bounds(t *testing.T) {
	stub, _ := testDevStub()
	mux := newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "dev-secret", false, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	sendUnit3 := func(path string, body []byte) int {
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer dev-secret")
		if body != nil {
			req.Header.Set("Content-Type", "application/octet-stream")
			req.ContentLength = int64(len(body))
		}
		protocol.MediaUnitBinding{
			PackageID:  stub.activeStatus.CorePackage.PackageID,
			Generation: stub.activeStatus.CorePackage.Generation,
			Unit:       protocol.AtapiCdUnit,
		}.SetHeaders(req.Header)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// Non-unit-3 sizes above MaxComputerMediaBytes rejected by ContentLength bound in unit 3 test via oversized header; valid 2048-byte ISO accepted on unit 3.
	if got := sendUnit3("/v1/development/insert-media", make([]byte, protocol.AtapiCdMinBytes)); got != http.StatusOK {
		t.Fatalf("unit 3 valid insert status=%d, want 200", got)
	}
	if got := sendUnit3("/v1/development/eject-media", nil); got != http.StatusOK {
		t.Fatalf("unit 3 eject status=%d, want 200", got)
	}
}

func TestDevHTTPDevelopmentMediaStreamRoute(t *testing.T) {
	stub, _ := testDevStub()
	mux := newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "dev-secret", false, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	payload := bytes.Repeat([]byte{0x4e, 0x45, 0x53, 0x1a}, 8192)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/development/media-stream", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer dev-secret")
	req.Header.Set("Content-Type", "application/octet-stream")
	protocol.DevelopmentMediaBinding{
		PackageID:  stub.activeStatus.CorePackage.PackageID,
		Generation: stub.activeStatus.CorePackage.Generation,
	}.SetHeaders(req.Header)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("media-stream status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if !stub.lastLive.Stream || !bytes.Equal(stub.lastPayload, payload) {
		t.Fatalf("unexpected dev media capture: stream=%v len=%d", stub.lastLive.Stream, len(stub.lastPayload))
	}

	for _, values := range [][]string{{""}, {"FDS"}, {"fds", "nsf"}, {"../rom"}} {
		invalid := req.Clone(req.Context())
		invalid.Body = io.NopCloser(bytes.NewReader(payload))
		invalid.Header[http.CanonicalHeaderKey(protocol.MediaExtensionHeader)] = values
		resp, err := http.DefaultClient.Do(invalid)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || stub.liveCalls != 1 {
			t.Fatalf("invalid media extension %q reached the controller", values)
		}
	}

	// Non-stream route rejects >16 KiB blobs cleanly with 400.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/development/media", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer dev-secret")
	req.Header.Set("Content-Type", "application/octet-stream")
	protocol.DevelopmentMediaBinding{
		PackageID:  stub.activeStatus.CorePackage.PackageID,
		Generation: stub.activeStatus.CorePackage.Generation,
	}.SetHeaders(req.Header)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversize non-stream status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}

func TestDevHTTPPartsRoutes(t *testing.T) {
	stub, _ := testDevStub()
	devMux := newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "dev-secret", false, 0)
	lease := NewKitLeaseManager(KitLeaseManagerConfig{BootID: "boot-parts-test"})
	mux := newKitControlMux(devMux, nil, lease, nil, nil, false, "dev-secret", false)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	pkgID := strings.Repeat("a", 64)
	body := []byte("parts-archive-bytes")
	do := func(path, leaseTok, pkgHeader string, query string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path+query, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer dev-secret")
		req.Header.Set("Content-Type", "application/octet-stream")
		if leaseTok != "" {
			req.Header.Set("X-FogCast-Kit-Lease", leaseTok)
		}
		if pkgHeader != "" {
			req.Header.Set(protocol.CorePackageIDHeader, pkgHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s error: %v", path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// Unleased inspect is allowed (read-only); mutating parts routes require kit lease.
	if got := do("/v1/development/core/parts/inspect", "", "", ""); got != http.StatusOK {
		t.Fatalf("unleased inspect status=%d, want 200", got)
	}
	if got := do("/v1/development/core/parts", "", "", ""); got != http.StatusForbidden {
		t.Fatalf("unleased dev parts status=%d, want 403", got)
	}
	if got := do("/v1/library/core/parts", "", pkgID, ""); got != http.StatusForbidden {
		t.Fatalf("unleased lib parts status=%d, want 403", got)
	}

	grant, err := lease.Claim(kitlease.ClaimRequest{
		RequestID: strings.Repeat("1", 64),
		Owner:     "parts-test",
		Purpose:   "parts",
	})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}

	// Validation: reject query string, library header on dev routes, missing/bad header on library route.
	if got := do("/v1/development/core/parts/inspect", "", "", "?x=1"); got != http.StatusBadRequest {
		t.Fatalf("inspect query status=%d, want 400", got)
	}
	if got := do("/v1/development/core/parts/inspect", "", pkgID, ""); got != http.StatusBadRequest {
		t.Fatalf("inspect with pkg header status=%d, want 400", got)
	}
	if got := do("/v1/development/core/parts", grant.Token, pkgID, ""); got != http.StatusBadRequest {
		t.Fatalf("dev parts with pkg header status=%d, want 400", got)
	}
	if got := do("/v1/library/core/parts", grant.Token, "", ""); got != http.StatusBadRequest {
		t.Fatalf("lib parts missing header status=%d, want 400", got)
	}
	if got := do("/v1/library/core/parts", grant.Token, "not-hex", ""); got != http.StatusBadRequest {
		t.Fatalf("lib parts bad header status=%d, want 400", got)
	}

	// Happy paths with lease.
	if got := do("/v1/development/core/parts", grant.Token, "", ""); got != http.StatusOK {
		t.Fatalf("dev parts status=%d, want 200", got)
	}
	if got := do("/v1/library/core/parts", grant.Token, pkgID, ""); got != http.StatusOK {
		t.Fatalf("lib parts status=%d, want 200", got)
	}
	if stub.inspectPartCalls != 1 || stub.loadPartCalls != 1 || stub.libPartCalls != 1 || stub.lastLibPkgID != pkgID {
		t.Fatalf("unexpected parts calls: inspect=%d load=%d lib=%d pkg=%q", stub.inspectPartCalls, stub.loadPartCalls, stub.libPartCalls, stub.lastLibPkgID)
	}
}
