package fogcast

import (
	"context"
	"io"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellTarget interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error)
}

type hdmiPrShellStoreTarget interface {
	ListHdmiPrShells(context.Context) (protocol.KitHdmiPrShellInventory, error)
	InstallHdmiPrShell(context.Context, int64, io.Reader) (protocol.KitHdmiPrShellInstall, error)
	SelectHdmiPrShell(context.Context, string) (protocol.HdmiPrShellBundleInfo, error)
	DeleteHdmiPrShell(context.Context, string) error
}

func (s *Service) resolveHdmiPrShellTarget(parent context.Context, target string, useUploadTimeout bool) (context.Context, func(), serviceClient, error) {
	target = strings.TrimSpace(target)
	timeout := s.requestTimeout
	if useUploadTimeout {
		timeout = s.uploadTimeout
	}
	ctx, cancel := serviceTimeout(parent, timeout)
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	cleanup := func() {
		release()
		cancel()
	}
	if target != "" {
		ctx = WithSessionTarget(ctx, target)
		s.targetMu.Lock()
		cfg := targetByName(s.targets, target)
		_, avail := s.targetClientLocked(target)
		s.targetMu.Unlock()
		if cfg.Name == "" || !cfg.Enabled {
			cleanup()
			return nil, nil, nil, canonicalError(protocol.CodeBadRequest, nil)
		}
		if !avail {
			cleanup()
			return nil, nil, nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
	}
	if s.discoveryEnabledForContext(ctx) {
		if _, err := s.refreshTargetConnection(ctx); err != nil {
			cleanup()
			return nil, nil, nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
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
		cleanup()
		return nil, nil, nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target is unavailable"}
	}
	return ctx, cleanup, client, nil
}

// HdmiPrShell queries or controls the opt-in DE25 persistent HDMI+PR shell on
// the selected target (or the explicitly named target when non-empty).
func (s *Service) HdmiPrShell(parent context.Context, target string, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	var empty protocol.HdmiPrShellStatus
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}
	ctx, cleanup, client, err := s.resolveHdmiPrShellTarget(parent, target, req.Action != "status")
	if err != nil {
		return empty, err
	}
	defer cleanup()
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

// ListHdmiPrShells queries the target's verified HDMI+PR shell inventory.
func (s *Service) ListHdmiPrShells(parent context.Context, target string) (protocol.KitHdmiPrShellInventory, error) {
	var empty protocol.KitHdmiPrShellInventory
	ctx, cleanup, client, err := s.resolveHdmiPrShellTarget(parent, target, false)
	if err != nil {
		return empty, err
	}
	defer cleanup()
	storeTarget, ok := client.(hdmiPrShellStoreTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := storeTarget.ListHdmiPrShells(ctx)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}

// InstallHdmiPrShell uploads a .fhshell tar archive to the target's verified store.
func (s *Service) InstallHdmiPrShell(parent context.Context, target string, size int64, content io.Reader) (protocol.KitHdmiPrShellInstall, error) {
	var empty protocol.KitHdmiPrShellInstall
	ctx, cleanup, client, err := s.resolveHdmiPrShellTarget(parent, target, true)
	if err != nil {
		return empty, err
	}
	defer cleanup()
	storeTarget, ok := client.(hdmiPrShellStoreTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := storeTarget.InstallHdmiPrShell(ctx, size, content)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}

// SelectHdmiPrShell selects a verified HDMI+PR shell bundle by package_id on the target.
func (s *Service) SelectHdmiPrShell(parent context.Context, target, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	var empty protocol.HdmiPrShellBundleInfo
	ctx, cleanup, client, err := s.resolveHdmiPrShellTarget(parent, target, false)
	if err != nil {
		return empty, err
	}
	defer cleanup()
	storeTarget, ok := client.(hdmiPrShellStoreTarget)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	out, err := storeTarget.SelectHdmiPrShell(ctx, packageID)
	if err != nil {
		return empty, preserveCorePackageError(err)
	}
	return out, nil
}

// DeleteHdmiPrShell removes an unselected, non-active installed shell bundle on the target.
func (s *Service) DeleteHdmiPrShell(parent context.Context, target, packageID string) error {
	ctx, cleanup, client, err := s.resolveHdmiPrShellTarget(parent, target, false)
	if err != nil {
		return err
	}
	defer cleanup()
	storeTarget, ok := client.(hdmiPrShellStoreTarget)
	if !ok {
		return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	if err := storeTarget.DeleteHdmiPrShell(ctx, packageID); err != nil {
		return preserveCorePackageError(err)
	}
	return nil
}
