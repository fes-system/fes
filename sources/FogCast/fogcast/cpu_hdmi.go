package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiTarget interface {
	CpuHdmi(context.Context, protocol.CpuHdmiRequest, protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error)
}

// CpuHdmi sends a CPU HDMI capture-to-scanout control request to the target
// captured by b without consulting or disturbing any other foreground target.
func (s *Service) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error) {
	var empty protocol.CpuHdmiStatus
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CpuHdmiRequestError()
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return empty, err
	}
	defer release()
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(ctx, b); err != nil {
		return empty, err
	}
	s.targetMu.RLock()
	client, ok := s.clientForSessionContextLocked(ctx)
	s.targetMu.RUnlock()
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target is unavailable"}
	}
	status, err := client.Status(ctx)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	if !b.MatchesCpuHdmi(status) {
		return empty, protocol.CpuHdmiIdentityError()
	}
	target, ok := client.(cpuHdmiTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := target.CpuHdmi(ctx, req, b)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}
