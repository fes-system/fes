// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// Exercise the paired wire and real library lifecycle. Only the two target
// agents are simulated. The launcher owns the second, non-default kit.
func TestNDSPairedLibraryLaunch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	paths := fogcast.Paths{Config: filepath.Join(dir, "config.toml"), Index: filepath.Join(dir, "library.sqlite3"), Staging: filepath.Join(dir, "staging"), CorePackages: filepath.Join(dir, "installed")}
	first, second := bytes.Repeat([]byte{0x53}, 513), bytes.Repeat([]byte{0xa6}, 513)
	digest := fmt.Sprintf("%x", sha256.Sum256(first))
	root := filepath.Join(dir, "cards")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Beacon.nds")
	if err := os.WriteFile(path, first, 0600); err != nil {
		t.Fatal(err)
	}

	raw, pkg, caps, interfaces := ndsLauncherPackage(t)
	dev := newRoutingKit("dev", launcherID, routingDevBoot, "token-dev")
	kit := newRoutingKit("paired", launcherIDB, routingBBoot, "token-paired")
	a := httptest.NewServer(dev)
	defer a.Close()
	var probes, uploads, loads atomic.Int32
	var installed, selected atomic.Bool
	choice := protocol.KitCoreSelection{CoreID: protocol.NDSCore, PackageID: pkg.PackageID}
	var binding atomic.Pointer[protocol.LibraryMachineBinding]
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+kit.token {
			t.Error("wrong target authorization")
			w.WriteHeader(401)
			return
		}
		data := first
		if loads.Load() != 0 {
			data = second
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/core-packages":
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, raw) || installed.Swap(true) {
				t.Error("expected one install of the verified package")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(protocol.KitCoreInstall{Package: pkg, Created: true})
		case "GET /v1/core-selections":
			selections := []protocol.KitCoreSelection{}
			if selected.Load() {
				selections = append(selections, choice)
			}
			_ = json.NewEncoder(w).Encode(selections)
		case "PUT /v1/core-selections/fes.nds":
			var req protocol.KitCoreSelectionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PackageID != pkg.PackageID ||
				req.ExpectedPackageID != "" || !installed.Load() || selected.Swap(true) {
				t.Error("expected one selection of the installed package")
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(choice)
		case "GET /v1/display/frame":
			kit.mu.Lock()
			p := kit.status.CorePackage
			kit.mu.Unlock()
			if p == nil || r.URL.Query().Get("source") != "auto" || r.URL.Query().Get("format") != "raw" {
				t.Error("unexpected frame request", r.URL)
				http.Error(w, "wrong capture", 400)
				return
			}
			// Encode the horizontal position, row within the LCD, and panel
			// plus generation independently. The lower LCD starts at row 192.
			rgb := make([]byte, 0, 256*384*3)
			for y := 0; y < 384; y++ {
				for x := 0; x < 256; x++ {
					rgb = append(rgb, byte(x), byte(y%192), byte(p.Generation*10)+byte(y/192))
				}
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			protocol.SetDisplayFrameHeaders(w.Header(), protocol.DisplayFrameMetadata{
				Source: protocol.DisplayFrameSourceRaw, CaptureFormat: "fv56", PixelFormat: protocol.DisplayFramePixelFormatRGB24,
				Width: 256, Height: 384, Stride: 768, Sequence: uint32(p.Generation) + 40, CoreID: p.CoreID, PackageID: p.PackageID, Generation: p.Generation,
			})
			w.Write(rgb)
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
			p.Generation = uint64(loads.Add(1))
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
	if _, err := service.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	games, err := service.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatal("scan", games, err)
	}
	id := games[0].ID
	sink := &streamSink{}
	factory := ndsPairedBridge(t, kit, sink)
	api, err := hostapi.NewLauncherHandler(hostapi.New(service, factory), distinctKitConfig())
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
	// The launcher can discover the card before installing a core.
	// Follow the same import and target selection as the catalog.
	if before, err := client.NDSLaunchOptions(ctx, id); err != nil || before.CardSHA256 != digest || len(before.Packages) != 0 {
		t.Fatalf("before installation %+v %v", before, err)
	}
	imported, err := client.ImportCorePackageWithVideoParts(ctx, raw, nil)
	if err != nil || imported.PackageID != pkg.PackageID {
		t.Fatalf("import %q %v", imported.PackageID, err)
	}
	if got, err := client.SelectTargetCorePackage(ctx, protocol.NDSCore, imported.PackageID); err != nil || got != choice {
		t.Fatalf("select %+v %v", got, err)
	}
	selections, err := client.TargetCoreSelections(ctx)
	if err != nil || len(selections) != 1 || selections[0] != choice || probes.Load() != 0 || uploads.Load() != 0 || loads.Load() != 0 {
		t.Fatalf("selection before launch %+v %v", selections, err)
	}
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
		!hostclient.NDSFrameCapable(result) || result.FlightID == "" || result.RuntimeInput.PackageID != pkg.PackageID ||
		result.RuntimeInput.Generation != result.CorePackage.Generation || result.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("launch %+v %v", result, err)
	}
	if binding.Load() == nil || binding.Load().GameID != id || probes.Load() != 1 || uploads.Load() != 1 ||
		loads.Load() != 1 || dev.count("POST /v1/kit/claim") != 0 || dev.count("GET /v1/capabilities") != 0 {
		t.Fatalf("binding %+v, probes/uploads/loads %d/%d/%d", binding.Load(), probes.Load(), uploads.Load(), loads.Load())
	}

	open := func(ctx context.Context, path string, body io.Reader) (*http.Response, error) {
		req, err := client.NewRequest(ctx, http.MethodPost, path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-ndjson")
		req.Close = true
		return client.PreviewHTTPClient().Do(req)
	}
	checkPlay := func(s hostclient.SessionResult, gen byte) {
		t.Helper()
		observed, err := client.Session(ctx)
		if err != nil || !hostclient.NDSFrameCapable(observed) || observed.ID != s.ID || observed.GameID != s.GameID ||
			observed.TargetID != launcherIDB || observed.FlightID != s.FlightID || observed.Input.SessionID != s.Input.SessionID || *observed.RuntimeInput != *s.RuntimeInput {
			t.Fatalf("detached or changed play %+v %v", observed, err)
		}
		img, seq, err := client.NDSFrame(ctx, observed)
		if err != nil || seq != 40+uint32(gen) || img.Bounds() != image.Rect(0, 0, 256, 384) ||
			img.RGBAAt(7, 191) != (color.RGBA{7, 191, 10 * gen, 255}) || img.RGBAAt(228, 192) != (color.RGBA{228, 0, 10*gen + 1, 255}) {
			t.Fatalf("preview generation %d: seq=%d, err=%v", gen, seq, err)
		}

		// Hold A across a complete touch while waiting for every target receipt.
		before := sink.count()
		err = hostclient.RunNDSInput(ctx, s.Input.SessionID, open, func(in *hostclient.NDSInput) error {
			if err := in.Button(remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress), s.CoreKeyboardHID); err != nil {
				return err
			}
			if err := in.Touch(image.Pt(192, 128)); err != nil {
				return err
			}
			if err := in.Lift(); err != nil {
				return err
			}
			return in.Button(remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionRelease), s.CoreKeyboardHID)
		})
		if err != nil {
			t.Fatal(err)
		}
		sink.mu.Lock()
		events := append([]protocol.InputFrame(nil), sink.events[before:]...)
		sink.mu.Unlock()
		buttonA := func(f protocol.InputFrame, action remoteinput.Action) bool {
			return f.Player == 0 && f.Device == uint8(remoteinput.DeviceGamepad) && f.Kind == uint8(remoteinput.KindButton) &&
				f.Code == uint16(remoteinput.ButtonA) && f.Action == uint8(action)
		}
		if len(events) != 4 || !buttonA(events[0], remoteinput.ActionPress) || !buttonA(events[3], remoteinput.ActionRelease) {
			t.Fatalf("button did not span the stroke: %+v", events)
		}
		x, y, down, ok := events[1].NDSTouch()
		_, _, held, lift := events[2].NDSTouch()
		if !ok || !down || x != 760 || y != 600 || !lift || held ||
			events[1].ServerMonoNS != s.RuntimeInput.Generation || events[2].ServerMonoNS != s.RuntimeInput.Generation {
			t.Fatalf("wrong DS stroke: %+v", events)
		}
	}
	checkPlay(result, 1)
	if stopped, err := client.StopExpectedStamped(ctx, result, hostclient.ClientStampNow()); err != nil || stopped.State != "idle" || kit.count("POST /v1/stop") != 1 {
		t.Fatalf("stop %+v %v", stopped, err)
	}

	// Same path, game ID, package and backup capacity. The card digest
	// distinguishes these saves, and old controls must not reach the new play.
	if err := os.WriteFile(path, second, 0600); err != nil {
		t.Fatal(err)
	}
	// A rescan must see the replacement even on a coarse filesystem.
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, earlier, earlier); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	fresh, err := client.NDSLaunchOptions(ctx, id)
	if err != nil || fresh.GameID != id || fresh.CardSHA256 != fmt.Sprintf("%x", sha256.Sum256(second)) {
		t.Fatalf("replacement %+v %v", fresh, err)
	}
	if old, err := client.LaunchNDSStamped(ctx, id, sel, hostclient.ClientStampNow()); err != nil || old.ErrorCode != string(protocol.CodeDigestMismatch) || probes.Load() != 1 {
		t.Fatalf("old card selection %+v %v", old, err)
	}
	sel.SHA256 = fresh.CardSHA256
	next, err := client.LaunchNDSStamped(ctx, id, sel, hostclient.ClientStampNow())
	if err != nil || !hostclient.NDSFrameCapable(next) || next.GameID != id || next.FlightID == "" || next.FlightID == result.FlightID ||
		next.Input.SessionID == result.Input.SessionID || next.RuntimeInput.Generation != 2 || next.CorePackage.PersistenceMode != "persistent" ||
		binding.Load() == nil || binding.Load().GameID != id || probes.Load() != 2 || loads.Load() != 2 || uploads.Load() != 2 {
		t.Fatalf("second launch %+v %v", next, err)
	}
	if _, _, err := client.NDSFrame(ctx, result); err == nil {
		t.Fatal("old preview survived replacement")
	}
	oldInput, err := open(ctx, "/api/v1/launcher/input?receipts=1&session_id="+result.Input.SessionID, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	oldInput.Body.Close()
	if oldInput.StatusCode != http.StatusConflict {
		t.Fatalf("old input HTTP %d", oldInput.StatusCode)
	}
	if stale, err := client.StopExpectedStamped(ctx, result, hostclient.ClientStampNow()); err != nil || stale.HTTPStatus != http.StatusConflict || kit.count("POST /v1/stop") != 1 {
		t.Fatalf("old stop %+v %v", stale, err)
	}
	checkPlay(next, 2)
	if stopped, err := client.StopExpectedStamped(ctx, next, hostclient.ClientStampNow()); err != nil || stopped.State != "idle" || kit.count("POST /v1/stop") != 2 {
		t.Fatalf("second stop %+v %v", stopped, err)
	}
}

func ndsPairedBridge(t *testing.T, kit *routingKit, sink *streamSink) hostapi.ServerOption {
	t.Helper()
	input, err := host.NewRemoteInput(host.RemoteInputConfig{
		Starter: host.BridgeStarterFunc(func(_ context.Context, spec host.BridgeSpec) (host.BridgeHandle, error) {
			kit.mu.Lock()
			id := kit.status.RuntimeInput
			kit.mu.Unlock()
			if id == nil || spec.NDSTouch == nil || *spec.NDSTouch != *id {
				return nil, fmt.Errorf("input attached to wrong DS")
			}
			srv, err := bridge.New(bridge.Config{Addr: "127.0.0.1:0", Token: spec.Token, Session: spec.Session, Core: spec.Core}, sink)
			if err != nil {
				return nil, err
			}
			// The target bridge outlives the launch HTTP request.
			go func() { _ = srv.ListenAndServe(t.Context()) }()
			return &streamHandle{server: srv}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close() })
	return hostapi.WithRemoteInputFactory(func(target string) (host.RemoteInputController, error) {
		if target != "paired" {
			return nil, fmt.Errorf("unexpected target %q", target)
		}
		return input, nil
	})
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
