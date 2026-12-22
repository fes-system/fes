package agent

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsRuntime interface {
	CoreOptions(context.Context, protocol.CoreOptionsRequest, protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError)
}

// CoreOptions reads or changes the settings of the running MiSTer port's own
// menu, bound to its package generation.
func (c *Coordinator) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError) {
	var empty protocol.CoreOptions
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CoreOptionsRequestError()
	}
	if !c.beginContext(ctx) {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	status := c.Status()
	if !b.MatchesCoreOptions(status) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	rt, ok := c.runtime.(coreOptionsRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	opCtx, cancel := context.WithCancel(c.operationContext)
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}
	return rt.CoreOptions(opCtx, req, b)
}
