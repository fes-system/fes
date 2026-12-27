// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Exercise the paired wire and real library lifecycle. Only the two target
// agents are simulated. The launcher owns the second, non-default kit.
func TestNDSPairedLibraryLaunch(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	paths := fogcast.Paths{Config: filepath.Join(dir, "config.toml"), Index: filepath.Join(dir, "library.sqlite3"), Staging: filepath.Join(dir, "staging"), CorePackages: filepath.Join(dir, "installed")}
	data := bytes.Repeat([]byte{0x53}, 513)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	root := filepath.Join(dir, "cards")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Beacon.nds"), data, 0600); err != nil {
		t.Fatal(err)
	}

	raw, pkg, caps, interfaces := ndsLauncherPackage(t)
	dev := newRoutingKit("dev", launcherID, routingDevBoot, "token-dev")
	kit := newRoutingKit("paired", launcherIDB, routingBBoot, "token-paired")
	a := httptest.NewServer(dev)
	defer a.Close()
	var probes, uploads, loads atomic.Int32
	var binding atomic.Pointer[protocol.LibraryMachineBinding]
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+kit.token {
			t.Error("wrong target authorization")
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/capabilities":
			_ = json.NewEncoder(w).Encode(caps)
		case "POST /v1/library/disk-images/probe":
			probes.Add(1)
			_ = json.NewEncoder(w).Encode(protocol.DiskImageStatus{SHA256: digest})
		case "POST /v1/library/disk-images":
			uploads.Add(1)
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, data) || r.Header.Get(protocol.ImageRoleHeader) != "nds" || r.Header.Get(protocol.DiskImageHeader) != digest || r.Header.Get("X-FogCast-Kit-Lease") != kit.leaseToken {
				t.Error("wrong staged bytes, role, digest or target")
			}
			_ = json.NewEncoder(w).Encode(protocol.DiskImageStatus{SHA256: digest, Staged: true, Size: int64(len(got))})
		case "POST /v1/library/core/load":
			loads.Add(1)
			machine, ok := protocol.LibraryMachineHeaders(r.Header)
			binding.Store(machine)
			got, err := io.ReadAll(r.Body)
			if !ok || machine == nil || machine.NDSCard == nil || *machine.NDSCard != (protocol.NDSCard{SHA256: digest, SaveBytes: 8192}) ||
				err != nil || !bytes.Equal(got, raw) || r.Header.Get("X-FogCast-Package-ID") != pkg.PackageID || r.Header.Get("X-FogCast-Kit-Lease") != kit.leaseToken {
				t.Errorf("wrong package or binding %+v", machine)
			}
			active := routingActivePackageStatus(pkg.PackageID)
			core := protocol.NDSCore
			active.ObservedCore = &core
			p := active.CorePackage
			p.CoreID, p.ABI.ID, p.ActiveInterfaces = core, protocol.ComputerABIID, interfaces
			p.PersistenceMode, p.ProgrammingProfile = "persistent", protocol.NDSProfile
			active.RuntimeInput = &protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("f", 32), PackageID: pkg.PackageID, Generation: p.Generation}
			kit.mu.Lock()
			kit.status = active
			kit.mu.Unlock()
			_ = json.NewEncoder(w).Encode(active)
		default:
			kit.ServeHTTP(w, r)
		}
	}))
	defer b.Close()
	config := fmt.Sprintf(`selected_target = "dev"
request_timeout_seconds = 5
upload_timeout_seconds = 15
[[libraries]]
id = "nds"
system = "nds"
root = %q
[[targets]]
name = "dev"
enabled = true
address = %q
agent = "token-dev"
target_id = %q
[[targets]]
name = "paired"
enabled = true
address = %q
agent = "token-paired"
target_id = %q
`, root, a.URL, launcherID, b.URL, launcherIDB)
	if err := os.WriteFile(paths.Config, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	service, err := fogcast.Open(ctx, paths, &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if _, _, err := service.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	games, err := service.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatal("scan", games, err)
	}
	id := games[0].ID
	api, err := hostapi.NewLauncherHandler(hostapi.New(service), distinctKitConfig())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api)
	defer server.Close()
	wrong := pairedExpansionClient(server, launcherToken, launcherIDB)
	if _, err := wrong.NDSLaunchOptions(ctx, id); err == nil {
		t.Fatal("mismatched pairing accepted")
	}
	client := pairedExpansionClient(server, launcherTokenB, launcherIDB)
	opts, err := client.NDSLaunchOptions(ctx, id)
	if err != nil || opts.CardSHA256 != digest || opts.GameID != id || len(opts.Packages) != 1 || opts.Packages[0] != (hostclient.NDSPackage{ID: pkg.PackageID, Version: pkg.Descriptor.Core.Version}) {
		t.Fatalf("options %+v %v", opts, err)
	}
	sel := protocol.NDSSelection{PackageID: opts.Packages[0].ID, NDSCard: protocol.NDSCard{SHA256: opts.CardSHA256, SaveBytes: 8192}}
	if rejected, err := wrong.LaunchNDSStamped(ctx, id, sel, hostclient.ClientStampNow()); err != nil || rejected.HTTPStatus != http.StatusForbidden || rejected.ErrorCode != "TARGET_MISMATCH" {
		t.Fatalf("mismatched launch %+v %v", rejected, err)
	}
	stale := sel
	stale.SHA256 = strings.Repeat("d", 64)
	denied, err := client.LaunchNDSStamped(ctx, id, stale, hostclient.ClientStampNow())
	if err != nil || denied.ErrorCode != string(protocol.CodeDigestMismatch) || probes.Load() != 0 || uploads.Load() != 0 || loads.Load() != 0 {
		t.Fatalf("stale launch %+v %v", denied, err)
	}
	result, err := client.LaunchNDSStamped(ctx, id, sel, hostclient.ClientStampNow())
	if err != nil || result.ErrorCode != "" || !result.CoreKeyboardHID || result.ID == "" || result.GameID != id || result.TargetID != launcherIDB || result.Target != "paired" ||
		result.RuntimeInput == nil || result.RuntimeInput.PackageID != pkg.PackageID || result.CorePackage == nil ||
		result.RuntimeInput.Generation != result.CorePackage.Generation || result.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("launch %+v %v", result, err)
	}
	if binding.Load() == nil || binding.Load().GameID != id || probes.Load() != 1 || uploads.Load() != 1 ||
		loads.Load() != 1 || dev.count("POST /v1/kit/claim") != 0 || dev.count("GET /v1/capabilities") != 0 {
		t.Fatalf("binding %+v, probes/uploads/loads %d/%d/%d", binding.Load(), probes.Load(), uploads.Load(), loads.Load())
	}
	if stopped, err := client.StopExpectedStamped(ctx, result, hostclient.ClientStampNow()); err != nil || stopped.State != "idle" || kit.count("POST /v1/stop") != 1 {
		t.Fatalf("stop %+v %v", stopped, err)
	}
}

func ndsLauncherPackage(t *testing.T) ([]byte, corepackage.Inspection, protocol.TargetCapabilities, []protocol.RuntimeInterface) {
	t.Helper()
	// Format-2 DS declaration as emitted by the DE25 machine producer.
	d := corepackage.Descriptor{Format: 2, Core: corepackage.Core{ID: protocol.NDSCore, Name: "Nintendo DS", Description: "Synthetic DS package", Version: "0.1.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: protocol.NDSProfile},
		ABI:    corepackage.Contract{ID: protocol.ComputerABIID, Major: 1},
		Build:  corepackage.Build{ID: "0123456789abcdef0123456789abcdef", Repository: "https://example.invalid/fes", Revision: strings.Repeat("a", 40), RecipeSHA256: strings.Repeat("b", 64), Toolchain: "synthetic fixture"}}
	var active []protocol.RuntimeInterface
	abi := protocol.RuntimeABI{ID: protocol.ComputerABIID, Major: 1, Minor: 1}
	for _, id := range []string{"fes.audio.pcm-s16-stereo-48k", "fes.capture.de25-native", "fes.fabric.de25-hps-window", protocol.NDSLoaderInterface,
		"fes.fabric.de25-scanout", "fes.fabric.video.display-plane", "fes.gamepad.ports", "fes.keyboard.hid", "fes.memory.hps-ddr", "fes.video.fixed-720p60", "fes.video.session-display"} {
		minor := 0
		if id == "fes.fabric.de25-scanout" {
			minor = 3
		}
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: id, Major: 1, Minor: int64(minor), Required: id != "fes.capture.de25-native"})
		contract := protocol.RuntimeInterface{ID: id, Major: 1, Minor: uint16(minor)}
		active = append(active, contract)
		// The runtime negotiates optional native capture at activation.
		if id != "fes.capture.de25-native" {
			abi.Interfaces = append(abi.Interfaces, contract)
		}
	}
	raw, pkg, err := corepackage.BuildFormat2Archive(d, []byte("synthetic DS"))
	if err != nil {
		t.Fatal(err)
	}
	caps := protocol.TargetCapabilities{Platform: "de25_nano", ProgrammingProfiles: []string{protocol.NDSProfile}, ABIs: []protocol.RuntimeABI{abi}}
	return raw, pkg, caps, active
}
