package agent

import (
	"context"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type displayFrameRuntime interface {
	CaptureFrame(context.Context, string) (protocol.CapturedFrame, *protocol.APIError)
}

// CaptureFrame captures a single read-only raw, display, or idle MENU frame
// from the runtime without taking the coordinator transition lock.
func (c *Coordinator) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	if source == "" {
		source = protocol.DisplayFrameSourceAuto
	}
	switch source {
	case protocol.DisplayFrameSourceAuto, protocol.DisplayFrameSourceRaw, protocol.DisplayFrameSourceDisplay:
	default:
		return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError("frame source must be auto, raw, or display")
	}
	rt, ok := c.runtime.(displayFrameRuntime)
	if !ok {
		return protocol.CapturedFrame{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "display frame capture is unsupported"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return rt.CaptureFrame(opCtx, source)
}
