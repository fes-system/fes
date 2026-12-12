// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/maccontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/sources/software/corepackage"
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
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli)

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
