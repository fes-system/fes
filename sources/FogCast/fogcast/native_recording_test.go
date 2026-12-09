package fogcast

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestNativeRecordingRequiresRetainedPlayAndOriginalGrant(t *testing.T) {
	ctx := context.Background()
	b := protocol.DevelopmentMediaBinding{Target: "kit", TargetID: "known-kit", PackageID: strings.Repeat("6", 64), Generation: 9}
	var claims, captures atomic.Int32
	var captureActive atomic.Bool
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/kit/claim":
			claims.Add(1)
			fmt.Fprint(w, `{"status":{"state":"held","generation":"lease-a","expires_in_ms":60000},"token":"grant"}`)
		case "/v1/status":
			active := &protocol.CorePackageStatus{PackageID: b.PackageID, CoreID: "fes.pc386", Generation: 9,
				ProgrammingProfile: "fes-gp-v1", ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}}
			if captureActive.Load() {
				active.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.capture.pc386-native", Major: 1}}
			}
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive, CorePackage: active})
		case "/v1/session/recording":
			if r.Header.Get(targetclient.KitLeaseHeader) != "grant" {
				t.Error("missing original grant")
			}
			var req protocol.NativeCaptureRequest
			json.NewDecoder(r.Body).Decode(&req)
			captures.Add(1)
			json.NewEncoder(w).Encode(protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: "running"})
		case "/v1/kit/release":
			fmt.Fprint(w, `{"state":"free"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer agent.Close()
	base, _ := url.Parse(agent.URL)
	lease := targetclient.NewKitLease(base, "bearer", agent.Client(), "host", "game")
	defer lease.Close(ctx)
	client := targetclient.NewClient(base, "bearer", agent.Client()).WithKitLease(lease)
	s := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	s.targets = []TargetConfig{{Name: b.Target, Enabled: true, TargetID: b.TargetID, Address: agent.URL}}
	s.targetClients[b.Target] = client
	play := targetPlay{execution: ExecutionFPGANative, gameID: "game", packageID: b.PackageID, packageGeneration: 9}
	s.plays[b.Target] = play
	if _, _, err := s.NativeRecordingTarget(ctx, b); err == nil || claims.Load() != 0 {
		t.Fatal("recording claimed or accepted a free kit")
	}
	claim, _ := http.NewRequest("POST", agent.URL+"/v1/launch", nil)
	if err := lease.Authorize(claim, true); err != nil {
		t.Fatal(err)
	}
	wrong := b
	wrong.TargetID = "other-kit"
	if _, _, err := s.NativeRecordingTarget(ctx, wrong); err == nil {
		t.Fatal("accepted wrong target")
	}
	if _, _, err := s.NativeRecordingTarget(ctx, b); err == nil {
		t.Fatal("accepted pc386 without an active native capture interface")
	}
	captureActive.Store(true)
	source, control, err := s.NativeRecordingTarget(ctx, b)
	if err != nil || source != (RecordingSource{Address: "127.0.0.1", SourceClock: "de10"}) {
		t.Fatalf("admit: %+v, %v", source, err)
	}
	req := protocol.NativeCaptureRequest{Action: "status", CaptureID: strings.Repeat("b", 64), PackageID: b.PackageID, CoreGeneration: 9}
	if _, err = control(ctx, req); err != nil {
		t.Fatal(err)
	}
	play.packageGeneration++
	s.plays[b.Target] = play
	if _, err = control(ctx, req); err == nil || claims.Load() != 1 || captures.Load() != 1 {
		t.Fatal("control survived generation replacement")
	}
	play.packageGeneration--
	s.plays[b.Target] = play
	if err := lease.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = control(ctx, req); err == nil || claims.Load() != 1 || captures.Load() != 1 {
		t.Fatal("control survived lease loss")
	}
}
