package agent

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellRuntime interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError)
}

// HdmiPrShell forwards opt-in DE25 persistent HDMI+PR shell queries and
// transitions under coordinator read/transition ownership.
func (c *Coordinator) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	var empty protocol.HdmiPrShellStatus
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}
	if req.Action == "status" {
		if !c.beginRead(ctx) {
			return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
		}
		defer c.endRead()
		rt, ok := c.runtime.(hdmiPrShellRuntime)
		if !ok {
			return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
		}
		return rt.HdmiPrShell(ctx, req)
	}
	if !c.beginContext(ctx) {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	status := c.Status()
	if status.State != protocol.StateIdle {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "persistent HDMI+PR shell requires an idle target"}
	}
	rt, ok := c.runtime.(hdmiPrShellRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	opCtx, cancel := context.WithCancel(c.operationContext)
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}
	got, apiErr := rt.HdmiPrShell(opCtx, req)
	if apiErr != nil || got.Poisoned {
		c.set(c.runtime.Reconcile(opCtx))
	}
	return got, apiErr
}
