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
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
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

	// 2. Reject unknown launch target cleanly.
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

	// 4. Stop via /v1/stop -> status=idle, lease=free.
	stopResp := doReq(http.MethodPost, "/v1/stop", "")
	var stoppedStatus protocol.Status
	err = json.NewDecoder(stopResp.Body).Decode(&stoppedStatus)
	_ = stopResp.Body.Close()
	if err != nil || stopResp.StatusCode != http.StatusOK || stoppedStatus.State != protocol.StateIdle {
		t.Fatalf("POST /v1/stop = %d err=%v %+v", stopResp.StatusCode, err, stoppedStatus)
	}

	lResp = doReq(http.MethodGet, "/v1/kit/lease", "")
	err = json.NewDecoder(lResp.Body).Decode(&lease)
	_ = lResp.Body.Close()
	if err != nil || lResp.StatusCode != http.StatusOK || lease.State != "free" || !lease.TargetReady {
		t.Fatalf("/v1/kit/lease after stop = %d err=%v %+v", lResp.StatusCode, err, lease)
	}
}
