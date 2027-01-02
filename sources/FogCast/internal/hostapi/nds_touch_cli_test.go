// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/fogcastcli"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/launcherconfig"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Exercise the actual paired listener, source claim, transport, bridge and
// sink receipts. A second command must work immediately after source close.
func TestNDSTouchCLIThroughBridge(t *testing.T) {
	rig := newStreamRig(t)
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("b", 64), Generation: 1<<60 + 3}
	pkg := &protocol.CorePackageStatus{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: id.PackageID, Generation: id.Generation, ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1}}
	for _, name := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window"} {
		pkg.ActiveInterfaces = append(pkg.ActiveInterfaces, protocol.RuntimeInterface{ID: name, Major: 1})
	}
	svc := &displayHostService{
		settings: fogcast.LibraryConfig{SelectedTarget: "other", Targets: []fogcast.TargetConfig{
			{Name: "other", Enabled: true, TargetID: launcherIDB}, {Name: "playing", Enabled: true, TargetID: launcherID},
		}},
		statusTargetHook: func(ctx context.Context, target string) (protocol.Status, error) {
			if target != "playing" || fogcast.PairedTargetFromContext(ctx) != launcherID {
				t.Error("wrong paired target")
			}
			return protocol.Status{State: protocol.StateActive, Development: true, RuntimeInput: &id, CorePackage: pkg}, nil
		},
	}
	api := hostapi.New(svc, hostapi.WithRemoteInputFactory(func(target string) (host.RemoteInputController, error) {
		if target != "playing" {
			t.Error("wrong input source")
		}
		return rig.input, nil
	}))
	handler, err := hostapi.NewLauncherHandler(api, hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	// The in-process test bridge has the lifetime of the initial request.
	// Open it as part of game activation, before the CLI polls over HTTP.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, launcherRequest("GET", "/api/v1/session", nil))
	session := sessionStreamID(t, rec)
	server := httptest.NewServer(handler)
	defer server.Close()
	file := filepath.Join(t.TempDir(), "launcher.json")
	data, _ := json.Marshal(launcherconfig.Config{API: server.URL, Token: launcherToken, TargetID: launcherID})
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(success bool, args ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := fogcastcli.Run(context.Background(), append([]string{"--json", "nds-touch", file}, args...), &out, &stderr, nil)
		if (code == 0) != success || strings.Contains(out.String()+stderr.String(), launcherToken) {
			t.Fatalf("args=%v exit=%d %s %s", args, code, out.String(), stderr.String())
		}
		if success && !strings.Contains(out.String(), `"session_id":"`+rig.input.Status().SessionID+`"`) {
			t.Fatalf("missing session %s", out.String())
		}
	}
	run(true, "status")
	run(false, "bad", "tap", "1", "1")
	owner, err := rig.input.ClaimSource(session)
	if err != nil {
		t.Fatal(err)
	}
	run(false, session, "tap", "4", "5")
	if err := owner.Check(); err != nil {
		t.Fatal("existing owner displaced", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	run(true, session, "tap", "0", "0")
	run(true, session, "drag", "255", "191", "239", "175", "247", "175")
	if rig.input.Status().Source != "" {
		t.Fatal("input source still occupied")
	}
	rig.sink.mu.Lock()
	defer rig.sink.mu.Unlock()
	want := [][2]int{{0, 0}, {-1, -1}, {255, 191}, {247, 183}, {239, 175}, {247, 175}, {-1, -1}}
	if len(rig.sink.events) != len(want) {
		t.Fatalf("events: %+v", rig.sink.events)
	}
	for i, f := range rig.sink.events {
		x, y, down, ok := f.NDSTouch()
		pixel := [2]int{-1, -1}
		if down {
			pixel = [2]int{(x - 400) * 256 / 480, (y - 360) * 192 / 360}
		}
		if !ok || f.ServerMonoNS != id.Generation || pixel != want[i] {
			t.Fatalf("event %d: %+v", i, f)
		}
	}
}
