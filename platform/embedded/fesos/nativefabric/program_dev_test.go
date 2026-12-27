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
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestControllableTargetServiceDevAPIParityAndLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu

	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = sharedStore

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	mockPort.mediaMin = cg.FesComputerZx81TapeMinBytes
	mockPort.mediaMax = cg.FesDe25ComputerZx81TapeMaxBytes
	mockPort.snapTag = uint16(cg.FesComputerZx81TapeLayoutTag)
	mockPort.snapMajor = uint16(cg.FesComputerZx81TapeLayoutMajor)
	mockPort.snapMinor = uint16(cg.FesComputerZx81TapeLayoutMinor)
	r.f.cpu.port = mockPort

	// Build a valid format-2 fes.zx81 package and format-3 fes.spectrum ROMInput package.
	zxSpec, _ := runtimeadmission.FindDE25StandardCore("fes.zx81")
	zxReq, zxFiles, _, _ := standardPackageFixture(t, loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	zxBytes := zxFiles[zxReq.Path]

	spSpec, _ := runtimeadmission.FindDE25StandardCore("fes.spectrum")
	spReq, spFiles, _, _ := standardPackageFixture(t, loader, spSpec, int(spSpec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
	spPkgBytes := spFiles[spReq.Path]
	spROM := spFiles[spReq.Sources[0].Path]
	spROMInput, err := corepackage.WriteROMInput(corepackage.ROMInput{Package: spPkgBytes, ROM: spROM})
	if err != nil {
		t.Fatalf("WriteROMInput(spectrum): %v", err)
	}

	nic, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, []ProgramEntry{
		{ID: "zx81-demo", Title: "ZX81 Demo", Request: zxReq},
	})
	if err != nil {
		t.Fatal(err)
	}

	var logRing serial.LogRing
	for _, b := range []byte("FES_NATIVE_BOOT_OK\n") {
		logRing.AppendByte(b)
	}
	var rebooted bool

	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:09")}}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f9", Token: "controller-secret", Port: 8283}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	agentSvc, err := backend.NewControllableTargetServiceWithOptions(ep.rt, cfg, r.f.s.Status().Owner, testProgramBootID, TargetServiceOptions{
		ConsoleLog: &logRing,
		OnDevReboot: func() {
			rebooted = true
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = agentSvc

	httpCli := &http.Client{Transport: ep}
	baseURL, _ := url.Parse("http://native.invalid")
	lease := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "test@host", "dev-parity")
	defer func() { _ = lease.Close(context.Background()) }()
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease)

	// 1. Console logs endpoint over HTTP.
	logReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://native.invalid/v1/logs?since=0", nil)
	logReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	logResp, err := httpCli.Do(logReq)
	if err != nil || logResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/logs = %v err=%v", logResp, err)
	}
	var logBody agentapi.ConsoleLogResponse
	_ = json.NewDecoder(logResp.Body).Decode(&logBody)
	_ = logResp.Body.Close()
	if logBody.Text != "FES_NATIVE_BOOT_OK\n" || logBody.NextOffset != uint64(len("FES_NATIVE_BOOT_OK\n")) {
		t.Fatalf("unexpected /v1/logs body: %+v", logBody)
	}

	// 2. Capabilities endpoint.
	capReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://native.invalid/v1/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	capResp, err := httpCli.Do(capReq)
	if err != nil || capResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/capabilities = %v err=%v", capResp, err)
	}
	var gotCaps protocol.TargetCapabilities
	_ = json.NewDecoder(capResp.Body).Decode(&gotCaps)
	_ = capResp.Body.Close()
	if gotCaps.Platform != "de25_nano" || len(gotCaps.ABIs) == 0 {
		t.Fatalf("unexpected capabilities: %+v", gotCaps)
	}

	// 3. targetclient InspectCore -> LoadCore (format-2 ZX81) -> InsertMedia -> EjectMedia -> Stop.
	insp, err := client.InspectCore(ctx, int64(len(zxBytes)), bytes.NewReader(zxBytes))
	if err != nil || !insp.Compatible || insp.PackageID != zxReq.PackageID {
		t.Fatalf("InspectCore(zx81) = %+v err=%v", insp, err)
	}
	stLoad, err := client.LoadCore(ctx, int64(len(zxBytes)), bytes.NewReader(zxBytes))
	if err != nil || stLoad.State != protocol.StateActive || !stLoad.Development || stLoad.CorePackage.PackageID != zxReq.PackageID {
		t.Fatalf("LoadCore(zx81) = %+v err=%v", stLoad, err)
	}
	if _, ok := protocol.MediaUnit(stLoad.CorePackage, protocol.Zx81TapeUnit); !ok {
		t.Fatalf("expected valid zx81 unit 0 in CorePackage: %+v", stLoad.CorePackage.MediaUnits)
	}

	// InsertMedia & EjectMedia directly against live dev endpoint.
	unitBind := protocol.MediaUnitBinding{PackageID: zxReq.PackageID, Generation: stLoad.CorePackage.Generation, Unit: 0}
	tapeData := bytes.Repeat([]byte{0x42}, 1024)
	insReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/v1/development/insert-media", bytes.NewReader(tapeData))
	insReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	insReq.Header.Set("Content-Type", "application/octet-stream")
	insReq.Header.Set(agentapi.KitLeaseHeader, lease.CurrentToken())
	unitBind.SetHeaders(insReq.Header)
	insResp, err := httpCli.Do(insReq)
	if err != nil {
		t.Fatalf("insert-media err=%v", err)
	}
	var insRaw bytes.Buffer
	_, _ = insRaw.ReadFrom(insResp.Body)
	_ = insResp.Body.Close()
	if insResp.StatusCode != http.StatusOK {
		t.Fatalf("insert-media = %d body=%s", insResp.StatusCode, insRaw.String())
	}
	var insSt protocol.Status
	if err := json.Unmarshal(insRaw.Bytes(), &insSt); err != nil {
		t.Fatal(err)
	}
	if u, ok := protocol.MediaUnit(insSt.CorePackage, 0); !ok || u.State != protocol.MediaUnitReady {
		t.Fatalf("expected media unit 0 ready after insert, got %+v ok=%t", u, ok)
	}

	ejReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/v1/development/eject-media", nil)
	ejReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	ejReq.Header.Set(agentapi.KitLeaseHeader, lease.CurrentToken())
	unitBind.SetHeaders(ejReq.Header)
	ejResp, err := httpCli.Do(ejReq)
	if err != nil || ejResp.StatusCode != http.StatusOK {
		t.Fatalf("eject-media = %v err=%v", ejResp, err)
	}
	var ejSt protocol.Status
	_ = json.NewDecoder(ejResp.Body).Decode(&ejSt)
	_ = ejResp.Body.Close()
	if u, ok := protocol.MediaUnit(ejSt.CorePackage, 0); !ok || u.State != protocol.MediaUnitEmpty {
		t.Fatalf("expected media unit 0 empty after eject, got %+v ok=%t", u, ok)
	}

	stopped, err := client.Stop(ctx)
	if err != nil || stopped.State != protocol.StateIdle {
		t.Fatalf("Stop after dev LoadCore = %+v err=%v", stopped, err)
	}

	// 4. LoadCore with format-3 ROMInput (fes.spectrum) + RebootDevelopment.
	spMinor, spCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.spectrum")
	spPort := newStandardMockPort(r.f.cpu.computerCPU, spMinor, spCaps, "0123456789abcdef0123456789abcdef", 0)
	spPort.fwExpectedBytes = uint32(len(spROM))
	spPort.mediaMin = cg.FesComputerSpectrumTapeMinBytes
	spPort.mediaMax = cg.FesComputerSpectrumTapeMaxBytes
	r.f.cpu.port = spPort

	stSpectrum, err := client.LoadCore(ctx, int64(len(spROMInput)), bytes.NewReader(spROMInput))
	if err != nil || stSpectrum.State != protocol.StateActive || !stSpectrum.Development ||
		stSpectrum.CorePackage == nil || stSpectrum.CorePackage.ROMLink == nil ||
		stSpectrum.CorePackage.PackageID != spReq.PackageID {
		t.Fatalf("LoadCore(spectrum ROMInput) = %+v err=%v", stSpectrum, err)
	}

	// RebootDevelopment triggers OnDevReboot hook and returns current status.
	stReboot, err := client.RebootDevelopment(ctx)
	if err != nil || !rebooted || stReboot.State != protocol.StateActive {
		t.Fatalf("RebootDevelopment = %+v rebooted=%t err=%v", stReboot, rebooted, err)
	}

	// 5. Direct controller test for LoadLibraryCore mismatch vs match after Stop.
	_, err = client.Stop(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.f.cpu.port = mockPort
	if _, apiErr := target.LoadLibraryCore(ctx, int64(len(zxBytes)), bytes.NewReader(zxBytes), strings.Repeat("0", 64)); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected mismatch error for wrong X-FogCast-Package-ID, got %+v", apiErr)
	}
	stLib, apiErr := target.LoadLibraryCore(ctx, int64(len(zxBytes)), bytes.NewReader(zxBytes), zxReq.PackageID)
	if apiErr != nil || stLib.State != protocol.StateActive || !stLib.Development || stLib.CorePackage.PackageID != zxReq.PackageID {
		t.Fatalf("LoadLibraryCore(zx81) = %+v err=%v", stLib, apiErr)
	}

	// Keep unused imports clean; verify RebootRequested on ProgramSerialPlatform.
	sp, err := NewProgramSerialPlatform(r.f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !sp.RequestReboot() || !sp.RebootRequested() || sp.RequestReboot() {
		t.Fatal("unexpected RequestReboot state transition")
	}
}

type nonNilBodyTransport struct {
	rt *c64ScopeEndpoint
}

func (t *nonNilBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil {
		clone := r.Clone(r.Context())
		clone.Body = http.NoBody
		r = clone
	}
	return t.rt.RoundTrip(r)
}

func TestSwapAndEjectMediaWithScopedMACCoexistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var scopeCPU *standardScopedCPU
	var zxPort *standardMockPort
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		f.networkInMenuOnly = true
		sharedLoader, err := f.r.f.loader.WithSharedCoreShell()
		if err != nil {
			t.Fatal(err)
		}
		stdLoader, err := sharedLoader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		f.r.f.loader = stdLoader
		f.cpu.configuration.sharedShell = true
		scopeCPU = &standardScopedCPU{
			CPUTransport: f.r.f.loader.boot.cpu.(CPUTransport),
			system:       f.cpu,
			owner:        f.cpu.state.Owner,
			mac:          2,
			active:       true,
		}
		f.r.f.loader.boot.cpu = scopeCPU
		f.configureC64 = func(options *ProgramMenuOptions) {
			options.StandardMACReceipt = func() (maccontrol.Receipt, bool) {
				return maccontrol.Receipt{Owner: scopeCPU.owner, Generation: scopeCPU.mac, Active: scopeCPU.active, Confirmed: scopeCPU.active}, true
			}
		}
	})

	zxSpec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	zxReq, zxFiles, _, _ := standardPackageFixture(t, f.r.f.loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range zxFiles {
		f.r.f.files.files[k] = &fstest.MapFile{Data: v}
	}
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	zxPort = newStandardMockPort(f.r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	zxPort.mediaMin = cg.FesComputerZx81TapeMinBytes
	zxPort.mediaMax = cg.FesDe25ComputerZx81TapeMaxBytes
	zxPort.snapTag = uint16(cg.FesComputerZx81TapeLayoutTag)
	zxPort.snapMajor = uint16(cg.FesComputerZx81TapeLayoutMajor)
	zxPort.snapMinor = uint16(cg.FesComputerZx81TapeLayoutMinor)
	f.r.f.cpu.port = zxPort
	f.r.f.loader.boot.cpu = scopeCPU

	lan, control := newProgramNetwork(t)
	if err := f.s.AttachNetwork(control); err != nil {
		t.Fatal(err)
	}
	lan.stop = func() { scopeCPU.active = false; scopeCPU.mac++ }
	lan.start = func() {
		if f.s.Status().State == ProgramRunning {
			scopeCPU.mac += 2
		}
		scopeCPU.active = true
	}

	backend, err := NewProgramBackend(f.s, []ProgramEntry{
		{ID: "zx81", Title: "ZX81", Request: zxReq},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(lan.link, "02:00:00:00:00:11")}}
	cfg := agentapi.Provisioning{TargetID: "ae31209a-c49c-4add-a5b1-287b7ea4caf2", Token: "scoped-secret", Port: 8284}
	target := controllableProgramTarget{
		programTarget: programTarget{f.s, f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	agentSvc, err := backend.NewControllableTargetService(ep.rt, cfg, f.s.Status().Owner, testProgramBootID, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = agentSvc

	stLoad, apiErr := target.LoadCore(ctx, int64(len(zxFiles[zxReq.Path])), bytes.NewReader(zxFiles[zxReq.Path]))
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil {
		t.Fatalf("LoadCore under scoped MAC failed: st=%+v err=%v", stLoad, apiErr)
	}
	if !scopeCPU.active {
		t.Fatal("expected scoped MAC to be active after LoadCore")
	}

	binding := protocol.MediaUnitBinding{PackageID: stLoad.CorePackage.PackageID, Generation: stLoad.CorePackage.Generation, Unit: 0}
	macBefore := scopeCPU.mac
	tape := make([]byte, 64)
	stIns, apiErr := target.InsertMedia(ctx, int64(len(tape)), bytes.NewReader(tape), binding)
	if apiErr != nil || stIns.State != protocol.StateActive {
		t.Fatalf("InsertMedia under scoped MAC failed: st=%+v err=%v", stIns, apiErr)
	}
	if len(stIns.CorePackage.MediaUnits) == 0 || stIns.CorePackage.MediaUnits[0].State != protocol.MediaUnitReady {
		t.Fatalf("expected unit 0 ready after InsertMedia: %+v", stIns.CorePackage.MediaUnits)
	}
	if !scopeCPU.active || scopeCPU.mac <= macBefore {
		t.Fatalf("expected scoped MAC leave+reacquire during SwapMedia: active=%t before=%d after=%d", scopeCPU.active, macBefore, scopeCPU.mac)
	}

	macBeforeEject := scopeCPU.mac
	stEj, apiErr := target.EjectMedia(ctx, binding)
	if apiErr != nil || stEj.State != protocol.StateActive {
		t.Fatalf("EjectMedia under scoped MAC failed: st=%+v err=%v", stEj, apiErr)
	}
	if len(stEj.CorePackage.MediaUnits) == 0 || stEj.CorePackage.MediaUnits[0].State != protocol.MediaUnitEmpty {
		t.Fatalf("expected unit 0 empty after EjectMedia: %+v", stEj.CorePackage.MediaUnits)
	}
	if !scopeCPU.active || scopeCPU.mac <= macBeforeEject {
		t.Fatalf("expected scoped MAC leave+reacquire during EjectMedia: active=%t before=%d after=%d", scopeCPU.active, macBeforeEject, scopeCPU.mac)
	}
}

type liveBatchedScopedCPU struct {
	*standardScopedCPU
	port        *standardMockPort
	liveWrites  int
	infoBatches int
}

func (c *liveBatchedScopedCPU) WithSpectrumROMBatch(base uint64, send func(computer.IO) error) error {
	return send(c.port)
}

func (c *liveBatchedScopedCPU) WithHeldMediaBatch(base uint64, send func(computer.IO) error) error {
	return send(c.port)
}

func (c *liveBatchedScopedCPU) WithLiveMediaBatch(base uint64, send func(computer.IO) error) error {
	c.liveWrites++
	return send(c.port)
}

func (c *liveBatchedScopedCPU) WithMediaInfoBatch(base uint64, send func(computer.IO) error) error {
	c.infoBatches++
	return send(c.port)
}

func TestCombinedSpectrumAndC64LiveMediaKeepsScopedMACLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var scopeCPU *liveBatchedScopedCPU
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		f.networkInMenuOnly = true
		sharedLoader, err := f.r.f.loader.WithSharedCoreShell()
		if err != nil {
			t.Fatal(err)
		}
		stdLoader, err := sharedLoader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		f.r.f.loader = stdLoader
		f.cpu.configuration.sharedShell = true
		base := &standardScopedCPU{
			CPUTransport: f.r.f.loader.boot.cpu.(CPUTransport),
			system:       f.cpu,
			owner:        f.cpu.state.Owner,
			mac:          2,
			active:       true,
		}
		scopeCPU = &liveBatchedScopedCPU{standardScopedCPU: base}
		f.r.f.loader.boot.cpu = scopeCPU
		f.configureC64 = func(options *ProgramMenuOptions) {
			options.StandardMACReceipt = func() (maccontrol.Receipt, bool) {
				return maccontrol.Receipt{Owner: scopeCPU.owner, Generation: scopeCPU.mac, Active: scopeCPU.active, Confirmed: scopeCPU.active}, true
			}
		}
	})

	spSpec, ok := runtimeadmission.FindDE25StandardCore("fes.spectrum")
	if !ok {
		t.Fatal("missing fes.spectrum spec")
	}
	spReq, spFiles, _, _ := standardPackageFixture(t, f.r.f.loader, spSpec, int(spSpec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
	spROMInput, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: spFiles[spReq.Path],
		ROM:     spFiles[spReq.Sources[0].Path],
	})
	if err != nil {
		t.Fatal(err)
	}
	spMinor, spCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.spectrum")

	c64Spec, ok := runtimeadmission.FindDE25StandardCore("fes.c64")
	if !ok {
		t.Fatal("missing fes.c64 spec")
	}
	c64Req, c64Files, _, _ := standardPackageFixture(t, f.r.f.loader, c64Spec, int(c64Spec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
	c64ROMInput, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: c64Files[c64Req.Path],
		ROM:     c64Files[c64Req.Sources[0].Path],
	})
	if err != nil {
		t.Fatal(err)
	}
	c64Minor, c64Caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.c64")

	lan, control := newProgramNetwork(t)
	if err := f.s.AttachNetwork(control); err != nil {
		t.Fatal(err)
	}
	var macStops, macStarts int
	lan.stop = func() {
		macStops++
		scopeCPU.active = false
		scopeCPU.mac++
	}
	lan.start = func() {
		macStarts++
		if f.s.Status().State == ProgramRunning {
			scopeCPU.mac += 2
		}
		scopeCPU.active = true
	}

	backend, err := NewProgramBackend(f.s, []ProgramEntry{
		{ID: "spec", Title: "Spectrum", Request: spReq},
		{ID: "c64", Title: "C64", Request: c64Req},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(lan.link, "02:00:00:00:00:12")}}
	cfg := agentapi.Provisioning{TargetID: "ae31209a-c49c-4add-a5b1-287b7ea4caf3", Token: "scoped-live-secret", Port: 8285}
	target := controllableProgramTarget{
		programTarget: programTarget{f.s, f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	if _, err := backend.NewControllableTargetService(ep.rt, cfg, f.s.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}

	httpCli := &http.Client{Transport: ep}
	baseURL, _ := url.Parse("http://native.invalid")
	lease := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "test@host", "combined-live-media")
	defer func() { _ = lease.Close(context.Background()) }()
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease)

	postDevMedia := func(path string, binding protocol.MediaUnitBinding, body []byte) protocol.Status {
		t.Helper()
		before := scopeCPU.infoBatches
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid"+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		req.Header.Set(agentapi.KitLeaseHeader, lease.CurrentToken())
		binding.SetHeaders(req.Header)
		resp, err := httpCli.Do(req)
		if err != nil {
			t.Fatalf("%s err=%v", path, err)
		}
		var raw bytes.Buffer
		_, _ = raw.ReadFrom(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, resp.StatusCode, raw.String())
		}
		want := 0
		if path == "/v1/development/eject-media" {
			want = 1
		}
		if got := scopeCPU.infoBatches - before; got != want {
			t.Fatalf("%s used %d media info batches, want %d", path, got, want)
		}
		var st protocol.Status
		if err := json.Unmarshal(raw.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	// 1. Spectrum on the boot: insert PZX #1, eject, insert PZX #2, eject, Stop.
	spPort := newStandardMockPort(f.r.f.cpu.computerCPU, spMinor, spCaps, "0123456789abcdef0123456789abcdef", 0)
	spPort.fwExpectedBytes = uint32(spSpec.FirmwareBytes[0])
	spPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	spPort.mediaMin = cg.FesComputerSpectrumTapeMinBytes
	spPort.mediaMax = cg.FesComputerSpectrumTapeMaxBytes
	f.r.f.cpu.port = spPort
	scopeCPU.port = spPort
	f.r.f.loader.boot.cpu = scopeCPU

	stSp, err := client.LoadCore(ctx, int64(len(spROMInput)), bytes.NewReader(spROMInput))
	if err != nil || stSp.State != protocol.StateActive || stSp.CorePackage == nil {
		t.Fatalf("LoadCore(spectrum) failed: st=%+v err=%v", stSp, err)
	}
	spStops, spStarts, spMAC, spWrites := macStops, macStarts, scopeCPU.mac, scopeCPU.liveWrites
	pzx := append([]byte("PZXT\x01\x00\x00\x00"), make([]byte, 56)...)
	spBind := protocol.MediaUnitBinding{PackageID: stSp.CorePackage.PackageID, Generation: stSp.CorePackage.Generation, Unit: 0}
	for round := 0; round < 2; round++ {
		pzx[8] = byte(round + 1)
		stIns := postDevMedia("/v1/development/insert-media", spBind, pzx)
		if u, ok := protocol.MediaUnit(stIns.CorePackage, 0); !ok || u.State != protocol.MediaUnitReady {
			t.Fatalf("spectrum insert %d unit 0 = %+v ok=%t", round+1, u, ok)
		}
		stEj := postDevMedia("/v1/development/eject-media", spBind, nil)
		if u, ok := protocol.MediaUnit(stEj.CorePackage, 0); !ok || u.State != protocol.MediaUnitEmpty {
			t.Fatalf("spectrum eject %d unit 0 = %+v ok=%t", round+1, u, ok)
		}
	}
	if macStops != spStops || macStarts != spStarts || scopeCPU.mac != spMAC || scopeCPU.liveWrites == spWrites {
		t.Fatalf("spectrum media toggled scoped MAC: stops %d->%d starts %d->%d mac %d->%d liveWrites %d->%d",
			spStops, macStops, spStarts, macStarts, spMAC, scopeCPU.mac, spWrites, scopeCPU.liveWrites)
	}
	if stStop, err := client.Stop(ctx); err != nil || stStop.State != protocol.StateIdle {
		t.Fatalf("spectrum Stop = %+v err=%v", stStop, err)
	}

	// 2. Same boot: launch C64, insert blank D64 #1, eject, insert blank D64 #2, eject, Stop.
	c64Port := newStandardMockPort(f.r.f.cpu.computerCPU, c64Minor, c64Caps, "0123456789abcdef0123456789abcdef", 0)
	c64Port.fwExpectedBytes = uint32(c64Spec.FirmwareBytes[0])
	c64Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	c64Port.mediaMin = cg.FesComputerC64DiskBytes
	c64Port.mediaMax = cg.FesComputerC64DiskBytes
	f.r.f.cpu.port = c64Port
	scopeCPU.port = c64Port
	f.r.f.loader.boot.cpu = scopeCPU

	stC64, err := client.LoadCore(ctx, int64(len(c64ROMInput)), bytes.NewReader(c64ROMInput))
	if err != nil || stC64.State != protocol.StateActive || stC64.CorePackage == nil {
		t.Fatalf("LoadCore(c64) failed: st=%+v err=%v", stC64, err)
	}
	c64Stops, c64Starts, c64MAC, c64Checks, c64Writes := macStops, macStarts, scopeCPU.mac, scopeCPU.checks, scopeCPU.liveWrites
	d64 := make([]byte, cg.FesComputerC64DiskBytes)
	c64Bind := protocol.MediaUnitBinding{PackageID: stC64.CorePackage.PackageID, Generation: stC64.CorePackage.Generation, Unit: 0}
	for round := 0; round < 2; round++ {
		d64[0] = byte(round + 1)
		stIns := postDevMedia("/v1/development/insert-media", c64Bind, d64)
		if u, ok := protocol.MediaUnit(stIns.CorePackage, 0); !ok || u.State != protocol.MediaUnitReady {
			t.Fatalf("c64 insert %d unit 0 = %+v ok=%t", round+1, u, ok)
		}
		stEj := postDevMedia("/v1/development/eject-media", c64Bind, nil)
		if u, ok := protocol.MediaUnit(stEj.CorePackage, 0); !ok || u.State != protocol.MediaUnitEmpty {
			t.Fatalf("c64 eject %d unit 0 = %+v ok=%t", round+1, u, ok)
		}
	}
	if macStops != c64Stops || macStarts != c64Starts || scopeCPU.mac != c64MAC || scopeCPU.checks <= c64Checks || scopeCPU.liveWrites == c64Writes {
		t.Fatalf("c64 media toggled scoped MAC or bypassed batching: stops %d->%d starts %d->%d mac %d->%d checks %d->%d liveWrites %d->%d",
			c64Stops, macStops, c64Starts, macStarts, c64MAC, scopeCPU.mac, c64Checks, scopeCPU.checks, c64Writes, scopeCPU.liveWrites)
	}

	if stStopC64, err := client.Stop(ctx); err != nil || stStopC64.State != protocol.StateIdle {
		t.Fatalf("c64 Stop = %+v err=%v", stStopC64, err)
	}
	if err := lan.link.Available(); err != nil {
		t.Fatalf("expected network available in menu after C64 stop: %v", err)
	}
	_ = target
}

func TestLiveMediaFailsClosedWhenScopedMACRetired(t *testing.T) {
	for _, op := range []string{"swap", "eject"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			var scopeCPU *liveBatchedScopedCPU
			f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
				f.networkInMenuOnly = true
				sharedLoader, err := f.r.f.loader.WithSharedCoreShell()
				if err != nil {
					t.Fatal(err)
				}
				stdLoader, err := sharedLoader.WithDE25StandardCores()
				if err != nil {
					t.Fatal(err)
				}
				f.r.f.loader = stdLoader
				f.cpu.configuration.sharedShell = true
				base := &standardScopedCPU{
					CPUTransport: f.r.f.loader.boot.cpu.(CPUTransport),
					system:       f.cpu,
					owner:        f.cpu.state.Owner,
					mac:          2,
					active:       true,
				}
				scopeCPU = &liveBatchedScopedCPU{standardScopedCPU: base}
				f.r.f.loader.boot.cpu = scopeCPU
				f.configureC64 = func(options *ProgramMenuOptions) {
					options.StandardMACReceipt = func() (maccontrol.Receipt, bool) {
						return maccontrol.Receipt{Owner: scopeCPU.owner, Generation: scopeCPU.mac, Active: scopeCPU.active, Confirmed: scopeCPU.active}, true
					}
				}
			})

			c64Spec, _ := runtimeadmission.FindDE25StandardCore("fes.c64")
			c64Req, c64Files, _, _ := standardPackageFixture(t, f.r.f.loader, c64Spec, int(c64Spec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
			for k, v := range c64Files {
				f.r.f.files.files[k] = &fstest.MapFile{Data: v}
			}
			c64Minor, c64Caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.c64")
			c64Port := newStandardMockPort(f.r.f.cpu.computerCPU, c64Minor, c64Caps, "0123456789abcdef0123456789abcdef", 0)
			c64Port.fwExpectedBytes = uint32(c64Spec.FirmwareBytes[0])
			c64Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
			c64Port.mediaMin = cg.FesComputerC64DiskBytes
			c64Port.mediaMax = cg.FesComputerC64DiskBytes
			f.r.f.cpu.port = c64Port
			scopeCPU.port = c64Port
			f.r.f.loader.boot.cpu = scopeCPU

			lan, control := newProgramNetwork(t)
			if err := f.s.AttachNetwork(control); err != nil {
				t.Fatal(err)
			}
			lan.stop = func() { scopeCPU.active = false; scopeCPU.mac++ }
			lan.start = func() {
				if f.s.Status().State == ProgramRunning {
					scopeCPU.mac += 2
				}
				scopeCPU.active = true
			}

			sess, err := f.s.Launch(ctx, 0, c64Req)
			if err != nil {
				t.Fatalf("Launch(c64) = %v", err)
			}
			d64 := make([]byte, cg.FesComputerC64DiskBytes)
			if err := f.s.SwapMedia(ctx, sess, 0, packagestore.C64DiskFormat, d64); err != nil {
				t.Fatalf("initial live SwapMedia = %v", err)
			}

			f.s.state.computer.port.c64GrantPending = true
			writesBefore := scopeCPU.liveWrites
			if op == "swap" {
				err = f.s.SwapMedia(ctx, sess, 0, packagestore.C64DiskFormat, d64)
			} else {
				err = f.s.EjectMedia(ctx, sess, 0)
			}
			if !errors.Is(err, ErrProgramRetired) {
				t.Fatalf("%s with retired/uncertain MAC = %v, want ErrProgramRetired", op, err)
			}
			if scopeCPU.infoBatches != 0 {
				t.Fatalf("%s entered a media info batch with uncertain MAC ownership", op)
			}
			if f.s.Status().State != ProgramRebootRequired || scopeCPU.liveWrites != writesBefore {
				t.Fatalf("%s expected reboot-required containment without live writes: state=%v writes=%d/%d",
					op, f.s.Status().State, scopeCPU.liveWrites, writesBefore)
			}
		})
	}
}

type failSaveStandardFS struct {
	*rwStandardFS
	failWrite error
}

func (f *failSaveStandardFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if f.failWrite != nil {
		return f.failWrite
	}
	return f.rwStandardFS.ReplaceFile(ctx, name, data)
}

func setupDevPcxtPersistenceHarness(t *testing.T) (
	ctx context.Context,
	r *romProgramFixture,
	target controllableProgramTarget,
	pcxtPort *standardMockPort,
	fsWrap *failSaveStandardFS,
	pcxtPkg []byte,
	pcxtROM []byte,
	pcxtPkgID string,
) {
	t.Helper()
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)

	r, _ = mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	fsWrap = &failSaveStandardFS{rwStandardFS: &rwStandardFS{MapFS: r.f.files.files}}
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(fsWrap, sl)
	if err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	pcxtSpec, ok := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	if !ok {
		t.Fatal("missing fes.pcxt-dos spec")
	}
	floppyEmpty := bytes.Repeat([]byte{0x11, 0x22}, int(cg.FesComputerPcxtFloppyBytes)/2)
	floppyReq := packagestore.TapeRequest{
		Path:   "FES/PCXT_BASE.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppyEmpty)),
		Size:   int64(len(floppyEmpty)),
	}
	req, files, _, _ := standardPackageFixture(t, loader, pcxtSpec, int(pcxtSpec.FirmwareBytes[0]), floppyReq, packagestore.TapeRequest{})
	pcxtPkg = files[req.Path]
	pcxtROM = files[req.Sources[0].Path]
	pcxtPkgID = req.PackageID

	pcxtMinor, pcxtCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pcxt-dos")
	pcxtPort = newStandardMockPort(r.f.cpu.computerCPU, pcxtMinor, pcxtCaps, "0123456789abcdef0123456789abcdef", computer.PcxtMachineLayout.WordCount)
	pcxtPort.fwExpectedBytes = uint32(pcxtSpec.FirmwareBytes[0])
	pcxtPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pcxtPort.mediaMin = cg.FesComputerPcxtFloppyBytes
	pcxtPort.mediaMax = cg.FesComputerPcxtFloppyBytes
	pcxtPort.dataTag = uint16(cg.FesComputerPcxtMachineTag)
	pcxtPort.dataMajor = computer.PcxtMachineLayout.Major
	pcxtPort.dataMinor = computer.PcxtMachineLayout.Minor
	pcxtPort.snapTag = uint16(cg.FesComputerPcxtFloppyLayoutTag)
	pcxtPort.snapMajor = uint16(cg.FesComputerPcxtFloppyLayoutMajor)
	pcxtPort.snapMinor = uint16(cg.FesComputerPcxtFloppyLayoutMinor)
	r.f.cpu.port = pcxtPort
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pcxtPort}

	nic, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	if err := r.f.s.AttachPreferences(&ProgramPreferences{}); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:12")}}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f8", Token: "dev-persist-secret", Port: 8285}
	if _, err := backend.NewControllableTargetService(ep.rt, cfg, r.f.s.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}
	target = controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	return ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID
}

func countSaveFiles(files fstest.MapFS) int {
	n := 0
	for k, v := range files {
		if strings.HasPrefix(k, "FES/SAVES/") && v != nil && !v.Mode.IsDir() {
			n++
		}
	}
	return n
}

func TestDevVolatileSessionSuppressesMediaAndWordSaves(t *testing.T) {
	ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)

	floppyA := bytes.Repeat([]byte{0x21}, int(cg.FesComputerPcxtFloppyBytes))
	floppyASum := fmt.Sprintf("%x", sha256.Sum256(floppyA))
	romInA, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "pcxt-vol",
			BaseMediaID: floppyASum,
			Unit:        0,
			Bytes:       floppyA,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	stLoad, apiErr := target.LoadCore(ctx, int64(len(romInA)), bytes.NewReader(romInA))
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil || stLoad.CorePackage.PersistenceMode != "volatile" {
		t.Fatalf("LoadCore(pcxt volatile) = %+v err=%v", stLoad, apiErr)
	}
	preKey := r.f.s.state.mediaSaveKey(r.f.s.Status().Identity, 0, floppyASum)
	preSentinel := []byte("ordinary-save-must-stay-intact")
	fsWrap.MapFS["FES/SAVES/"+preKey+".BIN"] = &fstest.MapFile{Data: preSentinel, Mode: 0o644}

	// Dirty unit 0 media, verify SaveMedia is blocked on volatile session.
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xfe
	if _, _, err := r.f.s.SaveMedia(ctx, target.backend.session, 0); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("expected SaveMedia on volatile dev session to return ErrReadOnly, got %v", err)
	}
	if countSaveFiles(fsWrap.MapFS) != 1 || !bytes.Equal(fsWrap.MapFS["FES/SAVES/"+preKey+".BIN"].Data, preSentinel) {
		t.Fatalf("SaveMedia on volatile dev session modified FES/SAVES/")
	}

	// Also live-insert a second disk B in the volatile session and dirty it before Stop().
	floppyB := bytes.Repeat([]byte{0x42}, int(cg.FesComputerPcxtFloppyBytes))
	binding := protocol.MediaUnitBinding{PackageID: pcxtPkgID, Generation: stLoad.CorePackage.Generation, Unit: 0}
	if _, apiErr := target.InsertMedia(ctx, int64(len(floppyB)), bytes.NewReader(floppyB), binding); apiErr != nil {
		t.Fatalf("InsertMedia(floppyB) in volatile session: %v", apiErr)
	}
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xef

	if _, apiErr := target.Stop(ctx); apiErr != nil {
		t.Fatalf("Stop(volatile) = %v", apiErr)
	}
	if countSaveFiles(fsWrap.MapFS) != 1 || !bytes.Equal(fsWrap.MapFS["FES/SAVES/"+preKey+".BIN"].Data, preSentinel) {
		t.Fatalf("volatile dev session wrote saves on Stop: count=%d", countSaveFiles(fsWrap.MapFS))
	}
}

func TestLibraryPersistentSessionSavesBeforeEjectAndInsertMedia(t *testing.T) {
	ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)

	floppyA := bytes.Repeat([]byte{0x55}, int(cg.FesComputerPcxtFloppyBytes))
	floppyASum := fmt.Sprintf("%x", sha256.Sum256(floppyA))
	romInA, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "pcxt-lib",
			BaseMediaID: floppyASum,
			Unit:        0,
			Bytes:       floppyA,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	stLoad, apiErr := target.LoadLibraryCore(ctx, int64(len(romInA)), bytes.NewReader(romInA), pcxtPkgID)
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil || stLoad.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("LoadLibraryCore(pcxt persistent) = %+v err=%v", stLoad, apiErr)
	}
	id := r.f.s.Status().Identity
	binding := protocol.MediaUnitBinding{PackageID: pcxtPkgID, Generation: stLoad.CorePackage.Generation, Unit: 0}

	// Dirty unit 0 and inject save failure: EjectMedia must fail AND retain unit 0 mounted!
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0x99
	fsWrap.failWrite = fat.ErrNoSpace

	floppyB := bytes.Repeat([]byte{0x77}, int(cg.FesComputerPcxtFloppyBytes))
	floppyBSum := fmt.Sprintf("%x", sha256.Sum256(floppyB))
	if stErr, apiErr := target.EjectMedia(ctx, binding); apiErr == nil || stErr.CorePackage == nil || len(stErr.CorePackage.MediaUnits) == 0 || stErr.CorePackage.MediaUnits[0].State != protocol.MediaUnitReady {
		t.Fatalf("expected EjectMedia failure to retain mounted unit, st=%+v err=%v", stErr, apiErr)
	}
	if pcxtPort.mediaUnits[0].data[0] != 0x99 || !pcxtPort.mediaUnits[0].dirty {
		t.Fatalf("expected failed save to leave disk A intact in unit 0")
	}
	if pcxtPort.mediaUnits[0].frozen || pcxtPort.mediaUnits[0].resumeCount == 0 {
		t.Fatalf("expected recoverable save failure to resume disk A: frozen=%t resumes=%d", pcxtPort.mediaUnits[0].frozen, pcxtPort.mediaUnits[0].resumeCount)
	}

	// Re-enable writable storage: InsertMedia must persist dirty disk A and keep
	// it frozen right up until MediaBegin clears the freeze (no ResumeMedia in between).
	fsWrap.failWrite = nil
	resumesBeforeInsert := pcxtPort.mediaUnits[0].resumeCount
	pcxtPort.mediaUnits[0].frozenAtBegin = false
	stIns, apiErr := target.InsertMedia(ctx, int64(len(floppyB)), bytes.NewReader(floppyB), binding)
	if apiErr != nil || stIns.CorePackage == nil || len(stIns.CorePackage.MediaUnits) == 0 || stIns.CorePackage.MediaUnits[0].State != protocol.MediaUnitReady {
		t.Fatalf("InsertMedia(floppyB) failed: st=%+v err=%v", stIns, apiErr)
	}
	if !pcxtPort.mediaUnits[0].frozenAtBegin || pcxtPort.mediaUnits[0].frozen || pcxtPort.mediaUnits[0].resumeCount != resumesBeforeInsert {
		t.Fatalf("expected disk A to stay frozen until MediaBegin without ResumeMedia: atBegin=%t frozen=%t resumes=%d->%d",
			pcxtPort.mediaUnits[0].frozenAtBegin, pcxtPort.mediaUnits[0].frozen, resumesBeforeInsert, pcxtPort.mediaUnits[0].resumeCount)
	}
	savedA, _, presentA, recErr := r.f.s.state.store.LoadMediaRecord(ctx, protocol.MediaRecordIdentity{
		CoreID:      id.CoreID,
		GameID:      "pcxt-lib",
		BaseMediaID: floppyASum,
		Unit:        0,
	}, packagestore.LayoutPcxtFloppy)
	if recErr != nil || !presentA || len(savedA) != len(floppyA) || savedA[0] != 0x99 {
		t.Fatalf("expected InsertMedia to persist dirty disk A canonically before replacing unit 0, present=%t err=%v", presentA, recErr)
	}

	// Recoverable SwapMedia argument error must resume the frozen persistent unit
	// instead of leaving the mounted disk frozen.
	resumesBeforeBadSwap := pcxtPort.mediaUnits[0].resumeCount
	badFloppy := make([]byte, 512)
	if err := r.f.s.SwapMedia(ctx, target.backend.session, 0, "", badFloppy); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected SwapMedia with invalid floppy length to return ErrArgument, got %v", err)
	}
	if pcxtPort.mediaUnits[0].frozen || pcxtPort.mediaUnits[0].resumeCount != resumesBeforeBadSwap+1 || len(pcxtPort.mediaUnits[0].data) != len(floppyB) {
		t.Fatalf("expected failed SwapMedia ErrArgument to resume intact disk B: frozen=%t resumes=%d->%d len=%d",
			pcxtPort.mediaUnits[0].frozen, resumesBeforeBadSwap, pcxtPort.mediaUnits[0].resumeCount, len(pcxtPort.mediaUnits[0].data))
	}

	// Standalone SaveMedia on a dirty disk must resume on success.
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xa5
	resumesBeforeSave := pcxtPort.mediaUnits[0].resumeCount
	if savedBytes, dirty, err := r.f.s.SaveMedia(ctx, target.backend.session, 0); err != nil || !dirty || len(savedBytes) != len(floppyB) || savedBytes[0] != 0xa5 {
		t.Fatalf("standalone SaveMedia failed: len=%d dirty=%t err=%v", len(savedBytes), dirty, err)
	}
	if pcxtPort.mediaUnits[0].frozen || pcxtPort.mediaUnits[0].resumeCount != resumesBeforeSave+1 {
		t.Fatalf("expected standalone SaveMedia to resume cleanly: frozen=%t resumes=%d->%d",
			pcxtPort.mediaUnits[0].frozen, resumesBeforeSave, pcxtPort.mediaUnits[0].resumeCount)
	}

	// EjectMedia on the clean disk must freeze it through MarkMediaSaved and keep
	// it frozen right up until MediaEject without calling ResumeMedia.
	resumesBeforeEject := pcxtPort.mediaUnits[0].resumeCount
	pcxtPort.mediaUnits[0].frozenAtEject = false
	stEj, apiErr := target.EjectMedia(ctx, binding)
	if apiErr != nil || stEj.CorePackage == nil || len(stEj.CorePackage.MediaUnits) == 0 || stEj.CorePackage.MediaUnits[0].State != protocol.MediaUnitEmpty {
		t.Fatalf("EjectMedia(floppyB) failed: st=%+v err=%v", stEj, apiErr)
	}
	if !pcxtPort.mediaUnits[0].frozenAtEject || pcxtPort.mediaUnits[0].frozen || pcxtPort.mediaUnits[0].resumeCount != resumesBeforeEject {
		t.Fatalf("expected disk B to stay frozen through MediaEject without ResumeMedia: atEject=%t frozen=%t resumes=%d->%d",
			pcxtPort.mediaUnits[0].frozenAtEject, pcxtPort.mediaUnits[0].frozen, resumesBeforeEject, pcxtPort.mediaUnits[0].resumeCount)
	}
	keyB := r.f.s.state.mediaSaveKey(id, 0, floppyBSum)
	savedB := fsWrap.MapFS["FES/SAVES/"+keyB+".BIN"]
	if savedB == nil || len(savedB.Data) != len(floppyB) || savedB.Data[0] != 0xa5 {
		t.Fatalf("expected EjectMedia unit 0 save to match standalone saved disk B, savedB=%v", savedB != nil)
	}
}

func TestLoadUploadedDevCoreStoppableViaHostClient(t *testing.T) {
	ctx, r, target, _, _, pcxtPkg, pcxtROM, _ := setupDevPcxtPersistenceHarness(t)

	romIn, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
	})
	if err != nil {
		t.Fatalf("WriteROMInput: %v", err)
	}

	stLoad, apiErr := target.LoadCore(ctx, int64(len(romIn)), bytes.NewReader(romIn))
	if apiErr != nil || stLoad.State != protocol.StateActive {
		t.Fatalf("LoadCore = %+v err=%v", stLoad, apiErr)
	}
	if got := target.backend.PlayingGameID(); got != "" {
		t.Fatalf("PlayingGameID() = %q, want empty for dev upload", got)
	}
	if got, _ := target.backend.cached()["game_id"].(string); got != "" {
		t.Fatalf("cached game_id = %q, want empty for dev upload", got)
	}

	hc := hostclient.NewClient("http://native.invalid", &http.Client{Transport: target.backend})
	sess, err := hc.Session(ctx)
	if err != nil || sess.State != "active" || sess.GameID != "" || sess.CorePackage == nil {
		t.Fatalf("Session() = %+v err=%v", sess, err)
	}
	res, err := hc.StopExpectedStamped(ctx, sess, hostclient.ClientStamp{})
	if err != nil || res.ErrorCode != "" || res.State != "idle" {
		t.Fatalf("StopExpectedStamped() = %+v err=%v", res, err)
	}
	if st := r.f.s.Status().State; st != ProgramReady {
		t.Fatalf("service state after StopExpectedStamped = %v, want ProgramReady", st)
	}
}

func TestProgramBackendLockOperationWaitsForInputPoll(t *testing.T) {
	// (a) lockOperation waits for active input polling and respects cancellation.
	_, b, _ := backendFixture(t)
	unlockPoll, ok := b.tryLockPoll()
	if !ok {
		t.Fatal("tryLockPoll() failed on idle backend")
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- b.lockOperation(context.Background())
	}()
	select {
	case err := <-waitDone:
		unlockPoll()
		t.Fatalf("lockOperation returned early while poll held lock: %v", err)
	case <-time.After(15 * time.Millisecond):
	}

	cctx, ccancel := context.WithCancel(context.Background())
	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- b.lockOperation(cctx)
	}()
	time.Sleep(10 * time.Millisecond)
	ccancel()
	if err := <-cancelDone; !errors.Is(err, context.Canceled) {
		unlockPoll()
		t.Fatalf("canceled lockOperation = %v, want context.Canceled", err)
	}

	unlockPoll()
	if err := <-waitDone; err != nil {
		t.Fatalf("lockOperation after poll unlock = %v", err)
	}
	b.operation.Unlock()

	// (b) Real non-poll operation lock still returns ErrProgramBusy immediately.
	b.operation.Lock()
	if err := b.lockOperation(context.Background()); !errors.Is(err, ErrProgramBusy) {
		b.operation.Unlock()
		t.Fatalf("lockOperation under direct operation lock = %v, want ErrProgramBusy", err)
	}
	b.operation.Unlock()

	// (c) Tight input-poll loop under GOMAXPROCS(1) must not starve Stop/lockOperation.
	prevProcs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prevProcs)

	stopLoop := make(chan struct{})
	started := make(chan struct{})
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		var once sync.Once
		for {
			select {
			case <-stopLoop:
				return
			default:
			}
			unlock, locked := b.tryLockPoll()
			if locked {
				once.Do(func() { close(started) })
				runtime.Gosched()
				unlock()
			} else {
				runtime.Gosched()
			}
		}
	}()
	<-started

	req, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/stop", nil)
	resp, err := b.RoundTrip(req)
	close(stopLoop)
	<-loopDone
	if err != nil {
		t.Fatalf("RoundTrip(/api/v1/session/stop) under tight poll = %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("RoundTrip(/api/v1/session/stop) status = %d, want 200", resp.StatusCode)
	}
}

func TestDE25RuntimeCapabilities(t *testing.T) {
	noPR := DE25RuntimeCapabilities(false)
	withPR := DE25RuntimeCapabilities(true)
	if noPR.Platform != "de25_nano" || withPR.Platform != "de25_nano" {
		t.Fatalf("unexpected platform: noPR=%q withPR=%q", noPR.Platform, withPR.Platform)
	}
	if len(withPR.ProgrammingProfiles) != len(noPR.ProgrammingProfiles)+1 {
		t.Fatalf("PR shell profile delta mismatch: noPR=%v withPR=%v", noPR.ProgrammingProfiles, withPR.ProgrammingProfiles)
	}
	if len(noPR.ABIs) == 0 || len(noPR.ABIs[0].Interfaces) == 0 {
		t.Fatalf("expected non-empty ABIs and interfaces: %+v", noPR.ABIs)
	}
}

func TestProgramTargetPartsRoutes(t *testing.T) {
	ctx := context.Background()
	f, _, _ := newSharedMenuFixture(t)
	backend, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{service: f.s, owner: f.s.Status().Owner, bootID: testProgramBootID},
		backend:       backend,
	}

	// Malformed archive -> CodeInvalidArchive on all three endpoints.
	bad := []byte("not-a-parts-bundle")
	if _, apiErr := target.InspectPartsCore(ctx, int64(len(bad)), bytes.NewReader(bad)); apiErr == nil || apiErr.Code != protocol.CodeInvalidArchive {
		t.Fatalf("InspectPartsCore bad = %+v, want INVALID_ARCHIVE", apiErr)
	}
	if _, apiErr := target.LoadPartsCore(ctx, int64(len(bad)), bytes.NewReader(bad)); apiErr == nil || apiErr.Code != protocol.CodeInvalidArchive {
		t.Fatalf("LoadPartsCore bad = %+v, want INVALID_ARCHIVE", apiErr)
	}
	if _, apiErr := target.LoadLibraryPartsCore(ctx, int64(len(bad)), bytes.NewReader(bad), strings.Repeat("a", 64)); apiErr == nil || apiErr.Code != protocol.CodeInvalidArchive {
		t.Fatalf("LoadLibraryPartsCore bad = %+v, want INVALID_ARCHIVE", apiErr)
	}

	// Zero/oversized body -> CodeInvalidArchive.
	if _, apiErr := target.InspectPartsCore(ctx, 0, bytes.NewReader(nil)); apiErr == nil || apiErr.Code != protocol.CodeInvalidArchive {
		t.Fatalf("InspectPartsCore size=0 = %+v, want INVALID_ARCHIVE", apiErr)
	}

	// Non-idle / locked backend -> CodeBusy on mutating parts routes.
	backend.operation.Lock()
	if _, apiErr := target.LoadPartsCore(ctx, int64(len(bad)), bytes.NewReader(bad)); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		backend.operation.Unlock()
		t.Fatalf("LoadPartsCore locked = %+v, want BUSY", apiErr)
	}
	backend.operation.Unlock()
}

type blockingMidRead struct {
	data    []byte
	offset  int
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingMidRead) Read(p []byte) (int, error) {
	if r.offset == 0 && len(r.data) > 0 {
		n := len(r.data) / 2
		if n == 0 {
			n = 1
		}
		if n > len(p) {
			n = len(p)
		}
		copy(p, r.data[:n])
		r.offset += n
		return n, nil
	}
	r.once.Do(func() { close(r.entered) })
	<-r.release
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func TestUnlockAndPublishReleasesLockBeforePublishingWire(t *testing.T) {
	f, _, _ := newSharedMenuFixture(t)
	b, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	const iterations = 200
	var lastPtr uintptr
	if initWire := b.cached(); initWire != nil {
		lastPtr = reflect.ValueOf(initWire).Pointer()
	}
	for i := 1; i <= iterations; i++ {
		if err := b.lockOperation(context.Background()); err != nil {
			t.Fatalf("producer lockOperation iter %d: %v", i, err)
		}
		f.s.state.viewMu.Lock()
		f.s.state.view.Generation = uint64(i)
		f.s.state.viewMu.Unlock()

		stop := make(chan struct{})
		observed := make(chan error, 1)
		go func(prev uintptr) {
			for {
				select {
				case <-stop:
					return
				default:
				}
				w := b.cached()
				if w != nil {
					ptr := reflect.ValueOf(w).Pointer()
					if ptr != prev {
						if err := b.lockOperation(context.Background()); err != nil {
							observed <- err
							return
						}
						b.operation.Unlock()
						lastPtr = ptr
						observed <- nil
						return
					}
				}
				runtime.Gosched()
			}
		}(lastPtr)

		b.unlockAndPublish()
		if err := <-observed; err != nil {
			close(stop)
			t.Fatalf("consumer saw lock error after observing published wire (iter %d): %v", i, err)
		}
		close(stop)
	}
}
