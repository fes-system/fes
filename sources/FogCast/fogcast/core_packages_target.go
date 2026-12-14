package fogcast

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type targetCapabilitiesClient interface {
	Capabilities(context.Context) (protocol.TargetCapabilities, error)
}

type targetCorePackagesClient interface {
	InstalledCorePackages(context.Context) (protocol.KitCorePackages, error)
}

type targetCoreSelectionClient interface {
	CoreSelections(context.Context) ([]protocol.KitCoreSelection, error)
	InstallCorePackage(context.Context, int64, io.Reader, string) (protocol.KitCoreInstall, error)
	SelectCorePackage(context.Context, string, string, string) (protocol.KitCoreSelection, error)
}

type targetCoreRemovalClient interface {
	DeselectCorePackage(context.Context, string, string) (protocol.KitCoreDeselectResult, error)
	RemoveCorePackage(context.Context, string) error
	PruneCorePackages(context.Context) (protocol.KitCorePruneResult, error)
}

var targetCoreIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)

func (s *Service) resolveTargetClientRead(parent context.Context) (context.Context, func(), serviceClient, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	if targetID := PairedTargetFromContext(ctx); targetID != "" {
		client, ok := s.pairedTargetClient(targetID)
		if !ok {
			cancel()
			return ctx, nil, nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
		return ctx, cancel, client, nil
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		cancel()
		return ctx, nil, nil, err
	}
	cleanup := func() {
		release()
		cancel()
	}
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err = s.refreshTargetAdmission(ctx); err != nil {
			cleanup()
			return ctx, nil, nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	client, ok := s.clientForSessionContextLocked(ctx)
	s.targetMu.RUnlock()
	if !ok {
		cleanup()
		return ctx, nil, nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return ctx, cleanup, client, nil
}

// TargetCapabilities returns the connected target runtime's live board and contract capabilities.
func (s *Service) TargetCapabilities(parent context.Context) (protocol.TargetCapabilities, error) {
	ctx, cancel, client, err := s.resolveTargetClientRead(parent)
	if err != nil {
		return protocol.TargetCapabilities{}, err
	}
	defer cancel()
	capClient, ok := client.(targetCapabilitiesClient)
	if !ok {
		return protocol.TargetCapabilities{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	caps, err := capClient.Capabilities(ctx)
	if err != nil {
		return protocol.TargetCapabilities{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return caps, nil
}

// TargetCoreSelections returns the connected target's active core-package selections.
func (s *Service) TargetCoreSelections(parent context.Context) ([]protocol.KitCoreSelection, error) {
	ctx, cancel, client, err := s.resolveTargetClientRead(parent)
	if err != nil {
		return nil, err
	}
	defer cancel()
	selClient, ok := client.(targetCoreSelectionClient)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	selections, err := selClient.CoreSelections(ctx)
	if err != nil {
		return nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if selections == nil {
		selections = []protocol.KitCoreSelection{}
	}
	return selections, nil
}

// TargetCorePackages returns the connected target's installed packages and active selections.
func (s *Service) TargetCorePackages(parent context.Context) (protocol.KitCorePackages, error) {
	ctx, cancel, client, err := s.resolveTargetClientRead(parent)
	if err != nil {
		return protocol.KitCorePackages{}, err
	}
	defer cancel()
	pkgClient, ok := client.(targetCorePackagesClient)
	if !ok {
		return protocol.KitCorePackages{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	result, err := pkgClient.InstalledCorePackages(ctx)
	if err != nil {
		return protocol.KitCorePackages{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if result.Packages == nil {
		result.Packages = []corepackage.Inspection{}
	}
	if result.Selections == nil {
		result.Selections = []protocol.KitCoreSelection{}
	}
	return result, nil
}

// SelectTargetCorePackage ensures packageID is durably installed on the selected
// target and updates the target's future-launch selection for coreID.
func (s *Service) SelectTargetCorePackage(parent context.Context, coreID, packageID string) (protocol.KitCoreSelection, error) {
	if !targetCoreIDPattern.MatchString(coreID) || !packageIDPattern.MatchString(packageID) {
		return protocol.KitCoreSelection{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	if SessionTargetFromContext(ctx) == "" {
		if targetID := PairedTargetFromContext(ctx); targetID != "" {
			if name := s.targetNameForID(targetID); name != "" {
				ctx = WithSessionTarget(ctx, name)
			}
		}
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.KitCoreSelection{}, err
	}
	defer release()

	ins, data, err := s.readInstalledCore(ctx, packageID)
	if err != nil {
		return protocol.KitCoreSelection{}, err
	}
	if ins.Descriptor.Core.ID != coreID {
		return protocol.KitCoreSelection{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err = s.refreshTargetAdmission(ctx); err != nil {
			return protocol.KitCoreSelection{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	client, ok := s.clientForSessionContextLocked(ctx)
	s.targetMu.RUnlock()
	if !ok {
		return protocol.KitCoreSelection{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	selClient, ok := client.(targetCoreSelectionClient)
	if !ok {
		return protocol.KitCoreSelection{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if _, err := selClient.InstallCorePackage(ctx, int64(len(data)), bytes.NewReader(data), packageID); err != nil {
		return protocol.KitCoreSelection{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	selections, err := selClient.CoreSelections(ctx)
	if err != nil {
		return protocol.KitCoreSelection{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	expected := ""
	for _, sel := range selections {
		if sel.CoreID == coreID {
			expected = sel.PackageID
			break
		}
	}
	if expected == packageID {
		return protocol.KitCoreSelection{CoreID: coreID, PackageID: packageID}, nil
	}
	selected, err := selClient.SelectCorePackage(ctx, coreID, expected, packageID)
	if err != nil {
		return protocol.KitCoreSelection{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return selected, nil
}

func (s *Service) resolveTargetClientMutation(parent context.Context, timeout time.Duration) (context.Context, func(), serviceClient, error) {
	ctx, cancel := serviceTimeout(parent, timeout)
	if SessionTargetFromContext(ctx) == "" {
		if targetID := PairedTargetFromContext(ctx); targetID != "" {
			if name := s.targetNameForID(targetID); name != "" {
				ctx = WithSessionTarget(ctx, name)
			}
		}
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		cancel()
		return ctx, nil, nil, err
	}
	cleanup := func() {
		release()
		cancel()
	}
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err = s.refreshTargetAdmission(ctx); err != nil {
			cleanup()
			return ctx, nil, nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	client, ok := s.clientForSessionContextLocked(ctx)
	s.targetMu.RUnlock()
	if !ok {
		cleanup()
		return ctx, nil, nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return ctx, cleanup, client, nil
}

// DeselectTargetCorePackage removes coreID's future-launch selection on the target.
func (s *Service) DeselectTargetCorePackage(parent context.Context, coreID, expectedPackageID string) (protocol.KitCoreDeselectResult, error) {
	if !targetCoreIDPattern.MatchString(coreID) || (expectedPackageID != "" && !packageIDPattern.MatchString(expectedPackageID)) {
		return protocol.KitCoreDeselectResult{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cleanup, client, err := s.resolveTargetClientMutation(parent, s.requestTimeout)
	if err != nil {
		return protocol.KitCoreDeselectResult{}, err
	}
	defer cleanup()
	rmClient, ok := client.(targetCoreRemovalClient)
	if !ok {
		return protocol.KitCoreDeselectResult{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	res, err := rmClient.DeselectCorePackage(ctx, coreID, expectedPackageID)
	if err != nil {
		return protocol.KitCoreDeselectResult{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return res, nil
}

// RemoveTargetCorePackage deletes an unselected, non-running durable core package from the target.
func (s *Service) RemoveTargetCorePackage(parent context.Context, packageID string) error {
	if !packageIDPattern.MatchString(packageID) {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cleanup, client, err := s.resolveTargetClientMutation(parent, s.requestTimeout)
	if err != nil {
		return err
	}
	defer cleanup()
	rmClient, ok := client.(targetCoreRemovalClient)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if err := rmClient.RemoveCorePackage(ctx, packageID); err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return nil
}

// PruneTargetCorePackages removes unselected, non-running durable core packages on the target.
func (s *Service) PruneTargetCorePackages(parent context.Context) (protocol.KitCorePruneResult, error) {
	ctx, cleanup, client, err := s.resolveTargetClientMutation(parent, s.requestTimeout)
	if err != nil {
		return protocol.KitCorePruneResult{}, err
	}
	defer cleanup()
	rmClient, ok := client.(targetCoreRemovalClient)
	if !ok {
		return protocol.KitCorePruneResult{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	res, err := rmClient.PruneCorePackages(ctx)
	if err != nil {
		return protocol.KitCorePruneResult{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if res.RemovedPackageIDs == nil {
		res.RemovedPackageIDs = []string{}
	}
	return res, nil
}
