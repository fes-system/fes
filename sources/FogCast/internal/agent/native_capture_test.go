package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type captureAgentRuntime struct {
	runtimeInputTestRuntime
	run func(protocol.NativeCaptureRequest, string, string) (protocol.NativeCaptureResult, *protocol.APIError)
}

func (rt *captureAgentRuntime) NativeCapture(_ context.Context, r protocol.NativeCaptureRequest, peer, instance string) (protocol.NativeCaptureResult, *protocol.APIError) {
	return rt.run(r, peer, instance)
}

func TestNativeCaptureBindsLeaseRuntimeAndCancelsAfterStartRequest(t *testing.T) {
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("d", 32), PackageID: strings.Repeat("6", 64), Generation: 8}
	rt := &captureAgentRuntime{}
	rt.observe = func(context.Context) (*protocol.RuntimeInputIdentity, error) { return &id, nil }
	actions := make(chan string, 8)
	rt.run = func(req protocol.NativeCaptureRequest, peer, instance string) (protocol.NativeCaptureResult, *protocol.APIError) {
		if instance != id.RuntimeInstance || req.PackageID != id.PackageID || req.CoreGeneration != id.Generation {
			t.Errorf("unbound call %q", req.Action)
		}
		if (req.Action == "start") != (peer == "10.0.0.1" && req.Port != 0 && req.Ticket != "") {
			t.Error("invalid callback scope")
		}
		actions <- req.Action
		res := protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: "running"}
		if req.Action == "abort" {
			res.CaptureState = "failed"
			res.CaptureError = "aborted"
		}
		return res, nil
	}
	c := New(rt, 0, 0)
	pkg := &protocol.CorePackageStatus{PackageID: id.PackageID, Generation: id.Generation, CoreID: "fes.pc386", ProgrammingProfile: "fes-gp-v1",
		ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}}
	status := protocol.Status{State: protocol.StateActive, CorePackage: pkg}
	c.set(status)
	lifetime, revoke := context.WithCancel(context.Background())
	defer revoke()
	bind := func(ctx context.Context, generation string) context.Context {
		return kitlease.WithAdmission(kitlease.WithLeaseLifetime(kitlease.WithGeneration(ctx, generation), lifetime))
	}
	req := protocol.NativeCaptureRequest{Action: "start", CaptureID: strings.Repeat("c", 64), PackageID: id.PackageID, CoreGeneration: id.Generation, Port: 80, Ticket: strings.Repeat("a", 64)}
	ctx, closeRequest := context.WithCancel(context.Background())
	if _, err := c.NativeCapture(bind(ctx, "one"), req, "10.0.0.1"); err == nil {
		t.Fatal("admitted start without active capture interface")
	}
	pkg.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.capture.pc386-native", Major: 1}}
	c.set(status)
	stale := req
	stale.CoreGeneration++
	if _, err := c.NativeCapture(bind(ctx, "one"), stale, "10.0.0.1"); err == nil {
		t.Fatal("admitted stale generation")
	}
	if _, err := c.NativeCapture(bind(ctx, "one"), req, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	closeRequest()
	if <-actions != "start" {
		t.Fatal("wrong initial operation")
	}
	if _, err := c.NativeCapture(bind(context.Background(), "one"), req, "10.0.0.1"); err != nil || <-actions != "status" {
		t.Fatal("retry started a new worker", err)
	}
	other := req
	other.Ticket = strings.Repeat("e", 64)
	if _, err := c.NativeCapture(bind(context.Background(), "one"), other, "10.0.0.1"); err == nil {
		t.Fatal("retry changed ticket")
	}
	req.Action, req.Port, req.Ticket = "status", 0, ""
	if _, err := c.NativeCapture(bind(context.Background(), "two"), req, "10.0.0.1"); err == nil {
		t.Fatal("foreign lease accessed active recording")
	}
	if _, err := c.NativeCapture(bind(context.Background(), "one"), req, "10.0.0.2"); err == nil {
		t.Fatal("different peer accessed active recording")
	}
	pkg.ActiveInterfaces = nil
	c.set(status)
	if _, err := c.NativeCapture(bind(context.Background(), "one"), req, "10.0.0.1"); err == nil {
		t.Fatal("admitted control after native capture became unavailable")
	}
	// Revocation still cleans up the original worker.
	revoke()
	select {
	case action := <-actions:
		if action != "abort" {
			t.Fatal(action)
		}
	case <-time.After(time.Second):
		t.Fatal("expired lease left worker running")
	}
}
