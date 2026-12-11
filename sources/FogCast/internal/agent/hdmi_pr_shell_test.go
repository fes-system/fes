package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellFakeRuntime struct {
	fakeRuntime
	calls   []protocol.HdmiPrShellRequest
	reply   protocol.HdmiPrShellStatus
	failErr *protocol.APIError
}

func (r *hdmiPrShellFakeRuntime) HdmiPrShell(_ context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	r.calls = append(r.calls, req)
	if r.failErr != nil {
		return r.reply, r.failErr
	}
	out := r.reply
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
	case "shutdown":
		out.Active = false
		out.ScanoutActive = false
	}
	return out, nil
}

func TestHdmiPrShellCoordinatorLifecycleAndPoisonReconcile(t *testing.T) {
	rt := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{reconciled: protocol.Status{State: protocol.StateIdle}},
		reply:       protocol.HdmiPrShellStatus{Supported: true},
	}
	c := agent.New(rt, time.Second, time.Second)
	c.Initialize(context.Background())

	got, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"})
	if apiErr != nil || !got.Supported || got.Active {
		t.Fatalf("status = (%+v, %v)", got, apiErr)
	}
	got, apiErr = c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if apiErr != nil || !got.Active || got.ActivePersona != "idle" {
		t.Fatalf("start = (%+v, %v)", got, apiErr)
	}
	got, apiErr = c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true})
	if apiErr != nil || !got.WindowOpen || got.ActivePersona != "486sx" {
		t.Fatalf("switch = (%+v, %v)", got, apiErr)
	}
	if len(rt.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(rt.calls))
	}

	// Poisoned failure reconciles coordinator state from runtime.
	rt.reconciled = protocol.Status{State: protocol.StateFailed, Recovery: protocol.RecoveryRebootRequired}
	rt.reply.Poisoned = true
	rt.failErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "PR swap failed", Phase: "program"}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr == nil {
		t.Fatal("expected poisoned stop_to_idle error")
	}
	if st := c.Status(); st.State != protocol.StateFailed || st.Recovery != protocol.RecoveryRebootRequired {
		t.Fatalf("coordinator did not reconcile reboot_required: %+v", st)
	}
}
