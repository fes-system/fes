package fogcast

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiServiceClient struct {
	fakeServiceClient
	calls int
	last  protocol.CpuHdmiRequest
	err   error
}

func (c *cpuHdmiServiceClient) CpuHdmi(_ context.Context, req protocol.CpuHdmiRequest, _ protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error) {
	c.calls++
	c.last = req
	if c.err != nil {
		return protocol.CpuHdmiStatus{}, c.err
	}
	state := "running"
	if req.Action == "stop" {
		state = "stopped"
	}
	return protocol.CpuHdmiStatus{State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes}, nil
}

func TestCpuHdmiServiceStaysOnCapturedTargetAndChecksIdentity(t *testing.T) {
	id := strings.Repeat("e", 64)
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID: id, Generation: 9, ProgrammingProfile: "de25-linux-computer-v1",
		ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{
			{ID: "fes.video.session-display", Major: 1, Minor: 0},
			{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		},
	}}
	a := &cpuHdmiServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status}}
	other := &cpuHdmiServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status}}
	s := &Service{
		uploadTimeout: time.Second, selectedTarget: "kit-b", activeTarget: "kit-b", activeExecution: ExecutionFPGANative,
		targets:       []TargetConfig{{Name: "kit-a", TargetID: "target-a", Enabled: true}, {Name: "kit-b", TargetID: "target-b", Enabled: true}},
		targetClients: map[string]serviceClient{"kit-a": a, "kit-b": other},
		plays:         map[string]targetPlay{"kit-a": {execution: ExecutionFPGADevelopment, gameID: "computer", system: "pc386", packageID: id, packageGeneration: 9}},
	}
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 9, Target: "kit-a", TargetID: "target-a"}
	req := protocol.CpuHdmiRequest{Action: "start", Mode: "beam", Scale: "bilinear", CRT: "scanlines", Stripes: 8}
	got, err := s.CpuHdmi(context.Background(), req, b)
	if err != nil || got.State != "running" || a.calls != 1 || other.calls != 0 || s.activeTarget != "kit-b" {
		t.Fatalf("got=%+v err=%v a.calls=%d other.calls=%d", got, err, a.calls, other.calls)
	}
	stale := b
	stale.Generation++
	if _, err := s.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "status"}, stale); err == nil || a.calls != 1 {
		t.Fatalf("stale generation reached target: err=%v calls=%d", err, a.calls)
	}
}
