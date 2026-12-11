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
		fakeRuntime: fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateIdle},
		},
		reply: protocol.HdmiPrShellStatus{Supported: true},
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

	// Ordinary Stop / lease cleanup tears down an active shell session even while Coordinator state is idle.
	if st, apiErr := c.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt.stopCalls != 1 {
		t.Fatalf("stop active shell = (%+v, %v) stopCalls=%d", st, apiErr, rt.stopCalls)
	}
	if st, apiErr := c.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt.stopCalls != 1 {
		t.Fatalf("second idle stop = (%+v, %v) stopCalls=%d", st, apiErr, rt.stopCalls)
	}

	// Status discovery also arms Coordinator teardown for an active shell.
	rt2 := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateIdle},
		},
		reply: protocol.HdmiPrShellStatus{Supported: true, Active: true, ScanoutActive: true, ActivePersona: "zx81", CoreRunning: true},
	}
	c2 := agent.New(rt2, time.Second, time.Second)
	c2.Initialize(context.Background())
	if _, apiErr := c2.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"}); apiErr != nil {
		t.Fatalf("status error = %v", apiErr)
	}
	if st, apiErr := c2.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt2.stopCalls != 1 {
		t.Fatalf("discovered shell stop = (%+v, %v) stopCalls=%d", st, apiErr, rt2.stopCalls)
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
