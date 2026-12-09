package agent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiFakeRuntime struct {
	fakeRuntime
	calls []protocol.CpuHdmiRequest
}

func (r *cpuHdmiFakeRuntime) CpuHdmi(_ context.Context, req protocol.CpuHdmiRequest, _ protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	r.calls = append(r.calls, req)
	state := "running"
	if req.Action == "stop" {
		state = "stopped"
	}
	return protocol.CpuHdmiStatus{State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes}, nil
}

func TestCpuHdmiCoordinatorChecksIdentityAndDispatches(t *testing.T) {
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("d", 64), Generation: 12}
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID:          b.PackageID,
		Generation:         b.Generation,
		ProgrammingProfile: "de25-linux-computer-v1",
		ABI:                protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{
			{ID: "fes.video.session-display", Major: 1, Minor: 0},
			{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		},
	}}
	rt := &cpuHdmiFakeRuntime{fakeRuntime: fakeRuntime{reconciled: status}}
	c := agent.New(rt, time.Second, time.Second)
	c.Initialize(context.Background())

	start := protocol.CpuHdmiRequest{Action: "start", Mode: "beam", Scale: "bilinear", CRT: "crt_full", Stripes: 8}
	got, err := c.CpuHdmi(context.Background(), start, b)
	if err != nil || got.State != "running" || got.CRT != "crt_full" {
		t.Fatalf("start = (%+v, %v)", got, err)
	}
	if _, err := c.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "status"}, b); err != nil {
		t.Fatalf("status = %v", err)
	}
	if _, err := c.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "stop"}, b); err != nil {
		t.Fatalf("stop = %v", err)
	}
	if len(rt.calls) != 3 {
		t.Fatalf("calls=%d want=3", len(rt.calls))
	}

	stale := b
	stale.Generation++
	if _, err := c.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "status"}, stale); err == nil || err.Code != protocol.CodeBusy || len(rt.calls) != 3 {
		t.Fatalf("stale generation must fail with BUSY, got %v (calls=%d)", err, len(rt.calls))
	}

	missingCapture := status
	pkg := *status.CorePackage
	pkg.ActiveInterfaces = []protocol.RuntimeInterface{
		{ID: "fes.video.session-display", Major: 1, Minor: 0},
		{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
	}
	missingCapture.CorePackage = &pkg
	rtNoCap := &cpuHdmiFakeRuntime{fakeRuntime: fakeRuntime{reconciled: missingCapture}}
	cNoCap := agent.New(rtNoCap, time.Second, time.Second)
	cNoCap.Initialize(context.Background())
	if _, err := cNoCap.CpuHdmi(context.Background(), start, b); err == nil || err.Code != protocol.CodeBusy || len(rtNoCap.calls) != 0 {
		t.Fatalf("missing capture interface must fail with BUSY, got %v", err)
	}
}
