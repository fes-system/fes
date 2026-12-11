package fogcast

import (
	"context"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellTarget interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error)
}

// HdmiPrShell queries or controls the opt-in DE25 persistent HDMI+PR shell on
// the selected target (or the explicitly named target when non-empty).
func (s *Service) HdmiPrShell(parent context.Context, target string, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	var empty protocol.HdmiPrShellStatus
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}
	target = strings.TrimSpace(target)
	timeout := s.requestTimeout
	if req.Action != "status" {
		timeout = s.uploadTimeout
	}
	ctx, cancel := serviceTimeout(parent, timeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return empty, err
	}
	defer release()
	if target != "" {
		ctx = WithSessionTarget(ctx, target)
		s.targetMu.Lock()
		cfg := targetByName(s.targets, target)
		_, avail := s.targetClientLocked(target)
		s.targetMu.Unlock()
		if cfg.Name == "" || !cfg.Enabled {
			return empty, canonicalError(protocol.CodeBadRequest, nil)
		}
		if !avail {
			return empty, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
	}
	if s.discoveryEnabledForContext(ctx) {
		if _, err := s.refreshTargetConnection(ctx); err != nil {
			return empty, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	var client serviceClient
	var ok bool
	if target != "" {
		client, ok = s.clientForSessionContextLocked(ctx)
	} else {
		client, ok = s.selectedClientLocked()
	}
	s.targetMu.RUnlock()
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target is unavailable"}
	}
	shellTarget, ok := client.(hdmiPrShellTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := shellTarget.HdmiPrShell(ctx, req)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}
