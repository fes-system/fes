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

type savedCoreOptionsRuntime interface {
	SavedCoreOptions(context.Context, protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, *protocol.APIError)
}

// SavedCoreOptions reads or changes the choices a port's next session starts
// with. A change waits its turn like any transition; a read does not.
func (c *Coordinator) SavedCoreOptions(ctx context.Context, req protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, *protocol.APIError) {
	var empty protocol.CoreOptions
	if !req.Valid() {
		return empty, protocol.CoreOptionsRequestError()
	}
	begin, end := c.beginRead, c.endRead
	if req.Set != nil {
		begin, end = c.beginContext, c.end
	}
	if !begin(ctx) {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer end()
	rt, ok := c.runtime.(savedCoreOptionsRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return rt.SavedCoreOptions(ctx, req)
}
