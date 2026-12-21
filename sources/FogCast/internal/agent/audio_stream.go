package agent

import (
	"context"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type audioStreamRuntime interface {
	CaptureAudio(context.Context, uint32) (protocol.CapturedAudio, *protocol.APIError)
}

// CaptureAudio copies the next read-only 48 kHz stereo PCM chunk from the
// runtime tap without taking the coordinator transition lock.
func (c *Coordinator) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	rt, ok := c.runtime.(audioStreamRuntime)
	if !ok {
		return protocol.CapturedAudio{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "audio capture is unsupported"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return rt.CaptureAudio(opCtx, afterSeq)
}
