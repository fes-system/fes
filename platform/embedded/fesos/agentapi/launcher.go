// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

// LaunchPlan describes the resolved package and target metadata passed to
// PackageLauncherConfig.Execute when handling POST /v1/launch.
type LaunchPlan struct {
	CoreID     string
	PackageID  string
	GameID     string
	Inspection corepackage.Inspection
}

// PackageLauncherConfig configures a PackageLauncher. All required dependencies
// including Execute must be supplied explicitly so callers cannot report fake
// hardware activation.
type PackageLauncherConfig struct {
	Controller *StateController
	Packages   targethttp.PackageStore
	Execute    func(ctx context.Context, plan LaunchPlan) *protocol.APIError
	Stop       func(ctx context.Context) *protocol.APIError
}

// PackageLauncher implements targethttp.Controller and targethttp.Launcher
// over a StateController, a targethttp.PackageStore, and explicit execution hooks.
type PackageLauncher struct {
	ctrl    *StateController
	pkgs    targethttp.PackageStore
	execute func(ctx context.Context, plan LaunchPlan) *protocol.APIError
	stop    func(ctx context.Context) *protocol.APIError

	opMu sync.Mutex
}

// NewPackageLauncher validates cfg and returns a serialized PackageLauncher.
func NewPackageLauncher(cfg PackageLauncherConfig) (*PackageLauncher, error) {
	if cfg.Controller == nil {
		return nil, fmt.Errorf("%w: StateController required for PackageLauncher", ErrInvalidConfig)
	}
	if cfg.Packages == nil {
		return nil, fmt.Errorf("%w: PackageStore required for PackageLauncher", ErrInvalidConfig)
	}
	if cfg.Execute == nil {
		return nil, fmt.Errorf("%w: Execute hook required for PackageLauncher", ErrInvalidConfig)
	}
	return &PackageLauncher{
		ctrl:    cfg.Controller,
		pkgs:    cfg.Packages,
		execute: cfg.Execute,
		stop:    cfg.Stop,
	}, nil
}

// Health implements targethttp.Controller.
func (l *PackageLauncher) Health(agentVersion string) protocol.Health {
	return l.ctrl.Health(agentVersion)
}

// Status implements targethttp.Controller.
func (l *PackageLauncher) Status() protocol.Status {
	return l.ctrl.Status()
}

// Launch resolves req against Packages (by package_id or current core
// selection), serializes runtime transitions, runs Execute, and updates the
// underlying StateController.
func (l *PackageLauncher) Launch(ctx context.Context, req targethttp.LaunchRequest) (protocol.Status, *protocol.APIError) {
	if err := ctxErrOrNil(ctx); err != nil {
		return l.ctrl.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	if req.CoreID == "" && req.PackageID == "" {
		return l.ctrl.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "launch request requires core_id or package_id"}
	}
	if req.CoreID != "" && !isCoreID(req.CoreID) {
		return l.ctrl.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "invalid core_id"}
	}
	if req.PackageID != "" && !isPackageID(req.PackageID) {
		return l.ctrl.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "invalid package_id"}
	}

	if !l.opMu.TryLock() {
		return l.ctrl.Status(), &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "another launch or stop transition is in progress",
		}
	}
	defer l.opMu.Unlock()

	if st := l.ctrl.Status(); st.State != protocol.StateIdle {
		return st, &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "target already has an active or transitioning core",
		}
	}

	insp, apiErr := l.resolvePackage(ctx, req)
	if apiErr != nil {
		return l.ctrl.Status(), apiErr
	}

	coreID := insp.Descriptor.Core.ID
	l.ctrl.SetState(protocol.StateLaunching, coreID)
	if execErr := l.execute(ctx, LaunchPlan{
		CoreID:     coreID,
		PackageID:  insp.PackageID,
		GameID:     req.GameID,
		Inspection: insp,
	}); execErr != nil {
		l.ctrl.SetState(protocol.StateIdle, "")
		return l.ctrl.Status(), execErr
	}

	l.ctrl.SetState(protocol.StateActive, coreID)
	return l.ctrl.Status(), nil
}

// Stop serializes shutdown, calls the optional Stop hook while in StateStopping,
// and transitions the StateController back to StateIdle on success.
func (l *PackageLauncher) Stop(ctx context.Context) (protocol.Status, *protocol.APIError) {
	if err := ctxErrOrNil(ctx); err != nil {
		return l.ctrl.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	if !l.opMu.TryLock() {
		return l.ctrl.Status(), &protocol.APIError{
			Code:    protocol.CodeBusy,
			Message: "another launch or stop transition is in progress",
		}
	}
	defer l.opMu.Unlock()

	prev := l.ctrl.Status()
	if prev.State == protocol.StateIdle {
		return prev, nil
	}
	var prevCore string
	if prev.ObservedCore != nil {
		prevCore = *prev.ObservedCore
	}

	l.ctrl.SetState(protocol.StateStopping, prevCore)
	if l.stop != nil {
		if stopErr := l.stop(ctx); stopErr != nil {
			l.ctrl.SetState(prev.State, prevCore)
			return l.ctrl.Status(), stopErr
		}
	}
	l.ctrl.SetState(protocol.StateIdle, "")
	return l.ctrl.Status(), nil
}

func (l *PackageLauncher) resolvePackage(ctx context.Context, req targethttp.LaunchRequest) (corepackage.Inspection, *protocol.APIError) {
	if req.PackageID != "" {
		insp, err := l.pkgs.Read(ctx, req.PackageID)
		if err != nil {
			return corepackage.Inspection{}, apiErrorFromPackageErr(err)
		}
		if req.CoreID != "" && insp.Descriptor.Core.ID != req.CoreID {
			return corepackage.Inspection{}, &protocol.APIError{
				Code:    protocol.CodeBadRequest,
				Message: "selected package belongs to another core",
			}
		}
		return insp, nil
	}

	selections, err := l.pkgs.Selections(ctx)
	if err != nil {
		return corepackage.Inspection{}, apiErrorFromPackageErr(err)
	}
	var selectedPkgID string
	for _, sel := range selections {
		if sel.CoreID == req.CoreID {
			selectedPkgID = sel.PackageID
			break
		}
	}
	if selectedPkgID == "" {
		return corepackage.Inspection{}, &protocol.APIError{
			Code:    protocol.CodeCorePackageNotFound,
			Message: "no core package selected for core",
		}
	}
	insp, err := l.pkgs.Read(ctx, selectedPkgID)
	if err != nil {
		return corepackage.Inspection{}, apiErrorFromPackageErr(err)
	}
	if insp.Descriptor.Core.ID != req.CoreID {
		return corepackage.Inspection{}, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "selected package belongs to another core",
		}
	}
	return insp, nil
}

func apiErrorFromPackageErr(err error) *protocol.APIError {
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	if errors.Is(err, corepackage.ErrPackageNotFound) {
		return &protocol.APIError{Code: protocol.CodeCorePackageNotFound, Message: "core package is not installed"}
	}
	if errors.Is(err, corepackage.ErrInvalidPackage) || errors.Is(err, corepackage.ErrInvalidPackageID) {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
	}
	return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
}
