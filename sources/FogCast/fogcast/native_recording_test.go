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
	// Verify DE25 CaptureSourceClock propagates cleanly and rejects invalid clocks.
	for _, tc := range []struct {
		name, clock string
		wantErr     bool
	}{
		{name: "486dx", clock: "de25-486dx"},
		{name: "pcp5", clock: "de25-pcp5"},
		{name: "invalid", clock: "de25-bad", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			active := protocol.CorePackageStatus{PackageID: b.PackageID, CoreID: "fes.pc386", Generation: 9,
				ProgrammingProfile: "de25-linux-computer-v1", CaptureSourceClock: tc.clock,
				ABI:              protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1},
				ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.capture.pc386-native", Major: 1}}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/status" {
					json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive, CorePackage: &active})
					return
				}
				if r.URL.Path == "/v1/kit/claim" {
					fmt.Fprint(w, `{"status":{"state":"held","generation":"lease-b","expires_in_ms":60000},"token":"grant-b"}`)
					return
				}
				fmt.Fprint(w, `{"state":"free"}`)
			}))
			defer srv.Close()
			srvURL, _ := url.Parse(srv.URL)
			l := targetclient.NewKitLease(srvURL, "bearer", srv.Client(), "host", "game")
			defer l.Close(ctx)
			c := targetclient.NewClient(srvURL, "bearer", srv.Client()).WithKitLease(l)
			svc := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, c)
			svc.targets = []TargetConfig{{Name: b.Target, Enabled: true, TargetID: b.TargetID, Address: srv.URL}}
			svc.targetClients[b.Target] = c
			svc.plays[b.Target] = targetPlay{execution: ExecutionFPGANative, gameID: "game", packageID: b.PackageID, packageGeneration: 9}
			req, _ := http.NewRequest("POST", srv.URL+"/v1/launch", nil)
			if err := l.Authorize(req, true); err != nil {
				t.Fatal(err)
			}
			got, _, gotErr := svc.NativeRecordingTarget(ctx, b)
			if tc.wantErr {
				if gotErr == nil {
					t.Fatal("accepted invalid capture_source_clock")
				}
				return
			}
			if gotErr != nil || got.SourceClock != tc.clock {
				t.Fatalf("got=%+v err=%v want=%q", got, gotErr, tc.clock)
			}
		})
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
