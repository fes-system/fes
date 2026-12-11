package fogcast

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellServiceClient struct {
	fakeServiceClient
	calls int
	last  protocol.HdmiPrShellRequest
	err   error
}

func (c *hdmiPrShellServiceClient) HdmiPrShell(_ context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	c.calls++
	c.last = req
	if c.err != nil {
		return protocol.HdmiPrShellStatus{}, c.err
	}
	out := protocol.HdmiPrShellStatus{Supported: true}
	switch req.Action {
	case "start":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	case "switch":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = req.Persona
		out.WindowOpen = req.RequiresHpsWindow
		out.CoreRunning = true
	case "stop_to_idle":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	}
	return out, nil
}

func TestHdmiPrShellServiceRoutesExplicitAndSelectedTargets(t *testing.T) {
	a := &hdmiPrShellServiceClient{}
	b := &hdmiPrShellServiceClient{}
	s := &Service{
		requestTimeout: time.Second,
		uploadTimeout:  time.Second,
		selectedTarget: "kit-b",
		targets: []TargetConfig{
			{Name: "kit-a", TargetID: "target-a", Enabled: true},
			{Name: "kit-b", TargetID: "target-b", Enabled: true},
		},
		targetClients: map[string]serviceClient{"kit-a": a, "kit-b": b},
	}

	got, err := s.HdmiPrShell(context.Background(), "", protocol.HdmiPrShellRequest{Action: "status"})
	if err != nil || !got.Supported || b.calls != 1 || a.calls != 0 {
		t.Fatalf("selected status got=%+v err=%v a=%d b=%d", got, err, a.calls, b.calls)
	}
	got, err = s.HdmiPrShell(context.Background(), "kit-a", protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if err != nil || !got.Active || a.calls != 1 || b.calls != 1 {
		t.Fatalf("explicit start got=%+v err=%v a=%d b=%d", got, err, a.calls, b.calls)
	}
	if _, err := s.HdmiPrShell(context.Background(), "missing", protocol.HdmiPrShellRequest{Action: "status"}); err == nil {
		t.Fatal("unknown target must fail")
	}
}
