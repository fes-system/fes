//go:build !linux

package misterruntime

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

func (r *Runtime) CaptureAudio(context.Context, uint32) (protocol.CapturedAudio, *protocol.APIError) {
	return protocol.CapturedAudio{}, unsupportedOperationError()
}
