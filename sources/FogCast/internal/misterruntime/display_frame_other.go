//go:build !linux

package misterruntime

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

func (r *Runtime) CaptureFrame(context.Context, string) (protocol.CapturedFrame, *protocol.APIError) {
	return protocol.CapturedFrame{}, unsupportedOperationError()
}
