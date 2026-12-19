// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type targetWireDev struct {
	in  <-chan []byte
	out chan<- []byte
}

func (d targetWireDev) Receive(buf []byte) (int, error) {
	select {
	case frame := <-d.in:
		return copy(buf, frame), nil
	default:
		return 0, nil
	}
}

func (d targetWireDev) Transmit(frame []byte) error {
	select {
	case d.out <- bytes.Clone(frame):
		return nil
	default:
		return errors.New("target test wire queue full")
	}
}

func mustClaimTestLease(t *testing.T, ctx context.Context, cli *http.Client, base, bearer string) string {
	t.Helper()
	body := `{"request_id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","owner":"test@host","purpose":"nativefabric-test"}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/kit/claim", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/kit/claim: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /v1/kit/claim = %d %s", resp.StatusCode, raw)
	}
	var grant kitlease.Grant
	if err := json.NewDecoder(resp.Body).Decode(&grant); err != nil || grant.Token == "" {
		t.Fatalf("decode claim grant: err=%v grant=%+v", err, grant)
	}
	return grant.Token
}

func TestControllableTargetServiceLaunchStopAndLeaseParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	tapeData := []byte("zx81-tape-payload")
	tapeReq := packagestore.TapeRequest{
		Path:   "FES/TEST.P",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(tapeData)),
		Size:   int64(len(tapeData)),
	}
	req, files, _, _ := standardPackageFixture(t, loader, spec, 0, tapeReq, packagestore.TapeRequest{})
	files[tapeReq.Path] = tapeData
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	mockPort.mediaMin = cg.FesComputerZx81TapeMinBytes
	mockPort.mediaMax = cg.FesDe25ComputerZx81TapeMaxBytes
	mockPort.snapTag = uint16(cg.FesComputerZx81TapeLayoutTag)
	mockPort.snapMajor = uint16(cg.FesComputerZx81TapeLayoutMajor)
	mockPort.snapMinor = uint16(cg.FesComputerZx81TapeLayoutMinor)
	r.f.cpu.port = mockPort

	svc := r.f.s
	svc.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore

	sToC := make(chan []byte, 256)
	cToS := make(chan []byte, 256)
	const macSrv = "02:aa:00:00:02:01"
	const macCli = "02:aa:00:00:02:02"
	linkSrv, err := network.NewLink(nil, targetWireDev{in: cToS, out: sToC}, "192.0.2.10/24", macSrv, "")
	if err != nil {
		t.Fatal(err)
	}
	linkCli, err := network.NewLink(nil, targetWireDev{in: sToC, out: cToS}, "192.0.2.20/24", macCli, "")
	if err != nil {
		t.Fatal(err)
	}
	controller, err := network.NewController(linkSrv, network.DMAControl{
		Stop:  func(context.Context) error { return nil },
		Start: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "zx81-demo", Title: "ZX81 Demo", Request: req},
	})
	if err != nil {
		t.Fatal(err)
	}

	linkCtx, linkCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkSrv.Start(linkCtx) }()
	go func() { defer wg.Done(); _ = linkCli.Start(linkCtx) }()
	defer func() {
		linkCancel()
		wg.Wait()
	}()

	owner := svc.Status().Owner
	if _, err := backend.NewControllableTargetService(nil, agentapi.Provisioning{}, owner+1, testProgramBootID, nil); !errors.Is(err, ErrProgramSession) {
		t.Fatalf("expected foreign boot owner rejection, got %v", err)
	}

	cfg := agentapi.Provisioning{
		TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f8",
		Token:    "controller-secret",
		Port:     8282,
	}
	agentSvc, err := backend.NewControllableTargetService(agentapi.NewLinkEndpoint(linkSrv, macSrv), cfg, owner, testProgramBootID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentSvc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = agentSvc.Stop(stopCtx)
	}()

	client, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	base := "http://192.0.2.10:8282"
	var leaseTok string
	doReq := func(method, path, body string) *http.Response {
		t.Helper()
		var bodyReader *strings.Reader
		if body != "" {
			bodyReader = strings.NewReader(body)
		} else {
			bodyReader = strings.NewReader("")
		}
		var reqHTTP *http.Request
		var err error
		if body == "" {
			reqHTTP, err = http.NewRequestWithContext(ctx, method, base+path, nil)
		} else {
			reqHTTP, err = http.NewRequestWithContext(ctx, method, base+path, bodyReader)
			reqHTTP.Header.Set("Content-Type", "application/json")
		}
		if err != nil {
			t.Fatal(err)
		}
		reqHTTP.Header.Set("Authorization", "Bearer "+cfg.Token)
		if leaseTok != "" {
			reqHTTP.Header.Set(agentapi.KitLeaseHeader, leaseTok)
		}
		resp, err := client.Do(reqHTTP)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 1. Health / idle status / free lease before launch.
	hResp := doReq(http.MethodGet, "/v1/health", "")
	var health protocol.Health
	err = json.NewDecoder(hResp.Body).Decode(&health)
	_ = hResp.Body.Close()
	if err != nil || hResp.StatusCode != http.StatusOK || !health.Ready {
		t.Fatalf("/v1/health = %d err=%v %+v", hResp.StatusCode, err, health)
	}

	sResp := doReq(http.MethodGet, "/v1/status", "")
	var status protocol.Status
	err = json.NewDecoder(sResp.Body).Decode(&status)
	_ = sResp.Body.Close()
	if err != nil || sResp.StatusCode != http.StatusOK || status.State != protocol.StateIdle {
		t.Fatalf("/v1/status = %d err=%v %+v", sResp.StatusCode, err, status)
	}

	lResp := doReq(http.MethodGet, "/v1/kit/lease", "")
	var lease kitlease.Status
	err = json.NewDecoder(lResp.Body).Decode(&lease)
	_ = lResp.Body.Close()
	if err != nil || lResp.StatusCode != http.StatusOK || lease.State != "free" || !lease.TargetReady {
		t.Fatalf("/v1/kit/lease = %d err=%v %+v", lResp.StatusCode, err, lease)
	}

	// 2. Claim lease, then reject unknown launch target cleanly.
	leaseTok = mustClaimTestLease(t, ctx, client, base, cfg.Token)
	badResp := doReq(http.MethodPost, "/v1/launch", `{"core_id":"missing-core"}`)
	_, _ = io.Copy(io.Discard, badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown game launch = %d, want 400", badResp.StatusCode)
	}

	// 3. Launch DE25 standard core remotely via /v1/launch -> status=active, lease=held.
	launchBody := fmt.Sprintf(`{"package_id":%q,"game_id":"zx81-demo"}`, req.PackageID)
	launchResp := doReq(http.MethodPost, "/v1/launch", launchBody)
	var activeStatus protocol.Status
	err = json.NewDecoder(launchResp.Body).Decode(&activeStatus)
	_ = launchResp.Body.Close()
	if err != nil || launchResp.StatusCode != http.StatusOK || activeStatus.State != protocol.StateActive {
		t.Fatalf("POST /v1/launch = %d err=%v %+v", launchResp.StatusCode, err, activeStatus)
	}

	lResp = doReq(http.MethodGet, "/v1/kit/lease", "")
	err = json.NewDecoder(lResp.Body).Decode(&lease)
	_ = lResp.Body.Close()
	if err != nil || lResp.StatusCode != http.StatusOK || lease.State != "held" || !lease.TargetReady {
		t.Fatalf("/v1/kit/lease while running = %d err=%v %+v", lResp.StatusCode, err, lease)
	}

	// 4. Stop via /v1/stop -> status=idle, lease remains held until released.
	stopResp := doReq(http.MethodPost, "/v1/stop", "")
	var stoppedStatus protocol.Status
	err = json.NewDecoder(stopResp.Body).Decode(&stoppedStatus)
	_ = stopResp.Body.Close()
	if err != nil || stopResp.StatusCode != http.StatusOK || stoppedStatus.State != protocol.StateIdle {
		t.Fatalf("POST /v1/stop = %d err=%v %+v", stopResp.StatusCode, err, stoppedStatus)
	}

	// 5. Release lease -> lease=free.
	relResp := doReq(http.MethodPost, "/v1/kit/release", "")
	_, _ = io.Copy(io.Discard, relResp.Body)
	_ = relResp.Body.Close()
	if relResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/kit/release = %d, want 200", relResp.StatusCode)
	}
	leaseTok = ""
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		lResp = doReq(http.MethodGet, "/v1/kit/lease", "")
		err = json.NewDecoder(lResp.Body).Decode(&lease)
		_ = lResp.Body.Close()
		if err == nil && lResp.StatusCode == http.StatusOK && lease.State == "free" && lease.TargetReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || lResp.StatusCode != http.StatusOK || lease.State != "free" || !lease.TargetReady {
		t.Fatalf("/v1/kit/lease after release = %d err=%v %+v", lResp.StatusCode, err, lease)
	}
}

func TestControllableTargetServiceWithOptionsAndMenuOnlyLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var loader *ProgramLoader
	var req packagestore.Request
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		f.networkInMenuOnly = true
		var err error
		loader, err = f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		f.r.f.loader = loader
		spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
		if !ok {
			t.Fatal("missing fes.zx81 spec")
		}
		f.cpu.configuration.sharedShell = true
		var files map[string][]byte
		req, files, _, _ = standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for k, v := range files {
			f.r.f.files.files[k] = &fstest.MapFile{Data: v}
		}
	})
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(f.r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	f.r.f.cpu.port = mockPort
	svc := f.s
	nic, controller := newProgramNetwork(t)
	if err := svc.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "zx81-demo", Title: "ZX81 Demo", Request: req},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:03")}
	sw := &targetBootSwitcherStub{
		status: agentapi.BootOSStatus{Active: bootconfig.OSTamago, Default: bootconfig.OSLinux, Source: "file"},
	}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f9", Token: "controller-secret", Port: 8283}
	agentSvc, err := backend.NewControllableTargetServiceWithOptions(ep, cfg, svc.Status().Owner, testProgramBootID, TargetServiceOptions{
		BootSwitch: sw,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = agentSvc

	client := &http.Client{Transport: ep}
	bootReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://native.invalid/v1/boot/os", nil)
	bootReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	bResp, err := client.Do(bootReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = bResp.Body.Close()
	if bResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/boot/os = %d, want 200", bResp.StatusCode)
	}

	leaseTok := mustClaimTestLease(t, ctx, client, "http://native.invalid", cfg.Token)
	launchBody := fmt.Sprintf(`{"package_id":%q,"game_id":"zx81-demo"}`, req.PackageID)
	launchReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/v1/launch", strings.NewReader(launchBody))
	launchReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	launchReq.Header.Set("Content-Type", "application/json")
	launchReq.Header.Set(agentapi.KitLeaseHeader, leaseTok)
	lResp, err := client.Do(launchReq)
	if err != nil {
		t.Fatal(err)
	}
	var launchStatus protocol.Status
	err = json.NewDecoder(lResp.Body).Decode(&launchStatus)
	_ = lResp.Body.Close()
	if err != nil || lResp.StatusCode != http.StatusOK || launchStatus.State != protocol.StateLaunching {
		t.Fatalf("deferred POST /v1/launch = %d err=%v %+v", lResp.StatusCode, err, launchStatus)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if svc.Status().State == ProgramRunning {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if svc.Status().State != ProgramRunning {
		t.Fatalf("expected deferred launch to reach ProgramRunning, got %s (%s)", svc.Status().State, svc.Status().Error)
	}
	var stopStatus int
	var stopBody []byte
	for time.Now().Before(deadline) {
		stopReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
		stopResp, err := backend.RoundTrip(stopReq)
		if err != nil {
			t.Fatalf("backend stop error: %v", err)
		}
		stopStatus = stopResp.StatusCode
		stopBody, _ = io.ReadAll(stopResp.Body)
		_ = stopResp.Body.Close()
		if stopStatus == http.StatusConflict && strings.Contains(string(stopBody), `"BUSY"`) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		break
	}
	if stopStatus != http.StatusOK {
		t.Fatalf("backend stop failed: status=%d body=%s", stopStatus, string(stopBody))
	}
}

func TestControllableTargetServiceMenuOnlyStopCancelsPendingLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var loader *ProgramLoader
	var req packagestore.Request
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		f.networkInMenuOnly = true
		var err error
		loader, err = f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		f.r.f.loader = loader
		spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
		if !ok {
			t.Fatal("missing fes.zx81 spec")
		}
		f.cpu.configuration.sharedShell = true
		var files map[string][]byte
		req, files, _, _ = standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for k, v := range files {
			f.r.f.files.files[k] = &fstest.MapFile{Data: v}
		}
	})
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(f.r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	f.r.f.cpu.port = mockPort
	svc := f.s
	nic, controller := newProgramNetwork(t)
	if err := svc.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "zx81-demo", Title: "ZX81 Demo", Request: req},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:04")}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f9", Token: "controller-secret", Port: 8284}
	if _, err := backend.NewControllableTargetServiceWithOptions(ep, cfg, svc.Status().Owner, testProgramBootID, TargetServiceOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Transport: ep}
	leaseTok := mustClaimTestLease(t, ctx, client, "http://native.invalid", cfg.Token)
	doReq := func(method, path, body string) *http.Response {
		var r io.Reader = http.NoBody
		if body != "" {
			r = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://native.invalid"+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set(agentapi.KitLeaseHeader, leaseTok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	launchBody := fmt.Sprintf(`{"package_id":%q,"game_id":"zx81-demo"}`, req.PackageID)
	lResp := doReq(http.MethodPost, "/v1/launch", launchBody)
	var launchStatus protocol.Status
	err = json.NewDecoder(lResp.Body).Decode(&launchStatus)
	_ = lResp.Body.Close()
	if err != nil || lResp.StatusCode != http.StatusOK || launchStatus.State != protocol.StateLaunching {
		t.Fatalf("POST /v1/launch = %d err=%v %+v", lResp.StatusCode, err, launchStatus)
	}

	// While the deferred launch is pending, /v1/status reports launching and /v1/kit/lease is held.
	stResp := doReq(http.MethodGet, "/v1/status", "")
	var curStatus protocol.Status
	err = json.NewDecoder(stResp.Body).Decode(&curStatus)
	_ = stResp.Body.Close()
	if err != nil || stResp.StatusCode != http.StatusOK || curStatus.State != protocol.StateLaunching {
		t.Fatalf("GET /v1/status while pending = %d err=%v %+v", stResp.StatusCode, err, curStatus)
	}

	leaseResp := doReq(http.MethodGet, "/v1/kit/lease", "")
	var lease kitlease.Status
	err = json.NewDecoder(leaseResp.Body).Decode(&lease)
	_ = leaseResp.Body.Close()
	if err != nil || leaseResp.StatusCode != http.StatusOK || lease.State != "held" || lease.TargetReady {
		t.Fatalf("GET /v1/kit/lease while pending = %d err=%v %+v", leaseResp.StatusCode, err, lease)
	}

	// Duplicate launch while pending is rejected.
	dupResp := doReq(http.MethodPost, "/v1/launch", launchBody)
	_ = dupResp.Body.Close()
	if dupResp.StatusCode == http.StatusOK {
		t.Fatalf("duplicate POST /v1/launch while pending succeeded unexpectedly")
	}

	// Local Tenfoot session/launch while deferred remote launch is queued is rejected as BUSY.
	localReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"zx81-demo"}`))
	localResp, err := backend.RoundTrip(localReq)
	if err != nil {
		t.Fatalf("local RoundTrip error: %v", err)
	}
	_ = localResp.Body.Close()
	if localResp.StatusCode != http.StatusConflict {
		t.Fatalf("local launch while remote launch queued = %d, want 409", localResp.StatusCode)
	}

	// Immediate /v1/stop cancels the pending launch cleanly.
	stopResp := doReq(http.MethodPost, "/v1/stop", "")
	var stoppedStatus protocol.Status
	err = json.NewDecoder(stopResp.Body).Decode(&stoppedStatus)
	_ = stopResp.Body.Close()
	if err != nil || stopResp.StatusCode != http.StatusOK || stoppedStatus.State != protocol.StateIdle {
		t.Fatalf("POST /v1/stop while pending = %d err=%v %+v", stopResp.StatusCode, err, stoppedStatus)
	}

	// Confirm the cancelled goroutine does not start the core after the 250ms window.
	time.Sleep(350 * time.Millisecond)
	if st := svc.Status(); st.State != ProgramReady || st.Generation != 0 {
		t.Fatalf("service state after cancelled deferred launch = %s gen=%d, want ProgramReady gen=0", st.State, st.Generation)
	}
	if got := mockPort.fetches; got != 0 {
		t.Fatalf("expected 0 core fetches after cancelled pending launch, got %d", got)
	}
}

func TestControllableTargetServiceKitLeaseAndReboot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	tapeData := []byte("zx81-tape-payload")
	tapeReq := packagestore.TapeRequest{
		Path:   "FES/TEST.P",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(tapeData)),
		Size:   int64(len(tapeData)),
	}
	req, files, _, _ := standardPackageFixture(t, loader, spec, 0, tapeReq, packagestore.TapeRequest{})
	files[tapeReq.Path] = tapeData
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	mockPort.mediaMin = cg.FesComputerZx81TapeMinBytes
	mockPort.mediaMax = cg.FesDe25ComputerZx81TapeMaxBytes
	mockPort.snapTag = uint16(cg.FesComputerZx81TapeLayoutTag)
	mockPort.snapMajor = uint16(cg.FesComputerZx81TapeLayoutMajor)
	mockPort.snapMinor = uint16(cg.FesComputerZx81TapeLayoutMinor)
	r.f.cpu.port = mockPort

	svc := r.f.s
	svc.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore

	sToC := make(chan []byte, 256)
	cToS := make(chan []byte, 256)
	const macSrv = "02:aa:00:00:02:01"
	const macCli = "02:aa:00:00:02:02"
	linkSrv, err := network.NewLink(nil, targetWireDev{in: cToS, out: sToC}, "192.0.2.10/24", macSrv, "")
	if err != nil {
		t.Fatal(err)
	}
	linkCli, err := network.NewLink(nil, targetWireDev{in: sToC, out: cToS}, "192.0.2.20/24", macCli, "")
	if err != nil {
		t.Fatal(err)
	}
	controller, err := network.NewController(linkSrv, network.DMAControl{
		Stop:  func(context.Context) error { return nil },
		Start: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "zx81-demo", Title: "ZX81 Demo", Request: req},
	})
	if err != nil {
		t.Fatal(err)
	}

	linkCtx, linkCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkSrv.Start(linkCtx) }()
	go func() { defer wg.Done(); _ = linkCli.Start(linkCtx) }()
	defer func() {
		linkCancel()
		wg.Wait()
	}()

	owner := svc.Status().Owner
	var reboots atomic.Int32
	rebooted := make(chan struct{}, 2)
	cfg := agentapi.Provisioning{
		TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f8",
		Token:    "controller-secret",
		Port:     8284,
	}
	agentSvc, err := backend.NewControllableTargetServiceWithOptions(agentapi.NewLinkEndpoint(linkSrv, macSrv), cfg, owner, testProgramBootID, TargetServiceOptions{
		OnKitReboot: func() {
			reboots.Add(1)
			rebooted <- struct{}{}
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentSvc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = agentSvc.Stop(stopCtx)
	}()

	httpCli, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer httpCli.CloseIdleConnections()

	baseURL, _ := url.Parse("http://192.0.2.10:8284")
	lease := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "fogcast@test", "integration")
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease)

	// 1. Launch via /v1/launch authorized by KitLease.
	launchBody := fmt.Sprintf(`{"package_id":%q,"game_id":"zx81-demo"}`, req.PackageID)
	lReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL.String()+"/v1/launch", strings.NewReader(launchBody))
	lReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	lReq.Header.Set("Content-Type", "application/json")
	if err := client.AuthorizeMutation(lReq); err != nil {
		t.Fatalf("AuthorizeMutation: %v", err)
	}
	lResp, err := httpCli.Do(lReq)
	if err != nil {
		t.Fatalf("POST /v1/launch: %v", err)
	}
	_ = lResp.Body.Close()
	if lResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/launch = %d, want 200", lResp.StatusCode)
	}

	// 2. While active, RebootKit is rejected (409 BUSY).
	if err := client.RebootKit(ctx); err == nil {
		t.Fatalf("expected RebootKit while active to fail")
	}

	// 3. Release triggers cleanup which stops the active core back to idle.
	if err := lease.Close(ctx); err != nil {
		t.Fatalf("lease.Close: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := client.Status(ctx); err == nil && st.State == protocol.StateIdle {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if st, err := client.Status(ctx); err != nil || st.State != protocol.StateIdle {
		t.Fatalf("status after lease release = %+v err=%v, want idle", st, err)
	}

	// 4. Fresh lease can RebootKit when idle.
	lease2 := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "fogcast@test", "reboot")
	client2 := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease2)
	defer func() { _ = lease2.Close(context.Background()) }()
	if err := client2.RebootKit(ctx); err != nil {
		t.Fatalf("RebootKit when idle: %v", err)
	}
	select {
	case <-rebooted:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for reboot callback")
	}
	if reboots.Load() != 1 {
		t.Fatalf("reboot callback count = %d, want 1", reboots.Load())
	}
}
