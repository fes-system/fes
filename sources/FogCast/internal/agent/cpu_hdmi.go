package agent

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiRuntime interface {
	CpuHdmi(context.Context, protocol.CpuHdmiRequest, protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError)
}

// CpuHdmi forwards validated CPU HDMI capture-to-scanout commands to the runtime
// while bound to the active DE25 capture-capable package generation.
func (c *Coordinator) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	var empty protocol.CpuHdmiStatus
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CpuHdmiRequestError()
	}
	if !c.beginContext(ctx) {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	status := c.Status()
	if !b.MatchesCpuHdmi(status) {
		return empty, protocol.CpuHdmiIdentityError()
	}
	rt, ok := c.runtime.(cpuHdmiRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	opCtx, cancel := context.WithCancel(c.operationContext)
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}
	return rt.CpuHdmi(opCtx, req, b)
}
