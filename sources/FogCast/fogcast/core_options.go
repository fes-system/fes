package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsTarget interface {
	CoreOptions(context.Context, protocol.CoreOptionsRequest, protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error)
}

// CoreOptions reads or changes the running MiSTer port's settings on the target
// captured by b without consulting or disturbing any other foreground target.
func (s *Service) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error) {
	var empty protocol.CoreOptions
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CoreOptionsRequestError()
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
	if !b.MatchesCoreOptions(status) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	target, ok := client.(coreOptionsTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := target.CoreOptions(ctx, req, b)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}

// SavedCoreOptions reads or changes the settings a MiSTer port's next session
// on the kit starts with.
func (s *Service) SavedCoreOptions(parent context.Context, req protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, error) {
	var empty protocol.CoreOptions
	if !req.Valid() {
		return empty, protocol.CoreOptionsRequestError()
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return empty, err
	}
	defer release()
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err := s.refreshTargetAdmission(ctx); err != nil {
			return empty, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return empty, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	target, ok := client.(interface {
		SavedCoreOptions(context.Context, protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, error)
	})
	if !ok {
		return empty, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	out, err := target.SavedCoreOptions(ctx, req)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}
