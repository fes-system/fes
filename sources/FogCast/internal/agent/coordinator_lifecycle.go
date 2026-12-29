package agent

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/flightdiag"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (c *Coordinator) Initialize(ctx context.Context) {
	c.set(c.runtime.Reconcile(ctx))
}

func (c *Coordinator) LoadDevelopmentRBF(parent context.Context, size int64, content io.Reader) (protocol.Status, *protocol.APIError) {
	c.record(flightdiag.KindFenceProgram, "ok", map[string]any{"operation": "development_rbf", "size": size})
	if !c.beginContext(parent) {
		return c.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	defer c.end()
	if !c.Health("").Ready {
		return c.Status(), &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable"}
	}
	previous := c.Status()
	c.set(protocol.Status{State: protocol.StateLaunching, Development: true})
	var observed string
	var dispatchAttempted bool
	var recovery string
	var apiErr *protocol.APIError
	if runtime, ok := c.runtime.(ownedDevelopmentRuntime); ok {
		observation, cancel := context.WithTimeout(c.operationContext, c.launchTimeout)
		defer cancel()
		if recoveryRuntime, ok := c.runtime.(ownedDevelopmentRecoveryRuntime); ok {
			observed, recovery, dispatchAttempted, apiErr = recoveryRuntime.LoadDevelopmentRBFOwnedWithRecovery(parent, observation, c.operationContext, size, content)
		} else {
			observed, dispatchAttempted, apiErr = runtime.LoadDevelopmentRBFOwned(parent, observation, c.operationContext, size, content)
		}
	} else {
		ctx, cancel := context.WithTimeout(parent, c.launchTimeout)
		defer cancel()
		observed, dispatchAttempted, apiErr = c.runtime.LoadDevelopmentRBF(ctx, size, content)
	}
	if recovery == protocol.RecoveryRebootRequired {
		pending := protocol.Status{State: protocol.StateStopping, Development: true, Recovery: recovery}
		if observed != "" {
			pending.ObservedCore = &observed
		}
		c.set(pending)
		if apiErr == nil {
			apiErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable"}
		}
		return c.Status(), apiErr
	}
	if apiErr != nil {
		if !dispatchAttempted && apiErr.Code == protocol.CodeUnsupportedOperation {
			c.set(previous)
			return c.Status(), apiErr
		}
		failed := protocol.Status{State: protocol.StateFailed, Development: true, LastError: cloneAPIError(apiErr)}
		if observed != "" {
			failed.ObservedCore = &observed
		}
		c.set(failed)
		return c.Status(), apiErr
	}
	c.setHdmiPrShellActive(false)
	active := protocol.Status{State: protocol.StateActive, Development: true}
	if observed != "" && observed != "MENU" {
		active.ObservedCore = &observed
	}
	c.set(active)
	return c.Status(), nil
}

func (c *Coordinator) LoadCore(parent context.Context, size int64, content io.Reader) (protocol.Status, *protocol.APIError) {
	return c.loadCore(parent, size, content, "")
}
func (c *Coordinator) loadCore(parent context.Context, size int64, content io.Reader, libraryID string, composition ...bool) (protocol.Status, *protocol.APIError) {
	return c.loadBoundCore(parent, size, content, libraryID, nil, composition...)
}

func (c *Coordinator) loadBoundCore(parent context.Context, size int64, content io.Reader, libraryID string, machine *protocol.LibraryMachineBinding, composition ...bool) (protocol.Status, *protocol.APIError) {
	c.record(flightdiag.KindFenceProgram, "ok", map[string]any{"operation": "core_package", "size": size})
	if !c.beginContext(parent) {
		return c.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(ownedCoreRuntime)
	if !ok {
		return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation,
			Message: "requested operation is unsupported"}
	}
	previous := c.Status()
	observation, cancel := context.WithTimeout(c.operationContext, c.coreLoadTimeout)
	defer cancel()
	var activation misterruntime.CoreActivation
	var attempted bool
	var apiErr *protocol.APIError
	if len(composition) == 2 && composition[1] {
		if libraryID != "" {
			parts, ok := c.runtime.(libraryPartsCoreRuntime)
			if !ok {
				return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
			}
			activation, attempted, apiErr = parts.LoadLibraryPartsCoreOwned(parent, observation, c.operationContext, size, content, libraryID)
		} else {
			parts, ok := c.runtime.(partsCoreRuntime)
			if !ok {
				return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
			}
			activation, attempted, apiErr = parts.LoadPartsCoreOwned(parent, observation, c.operationContext, size, content)
		}
	} else if len(composition) == 1 && composition[0] {
		composed, ok := c.runtime.(composedCoreRuntime)
		if !ok {
			return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
		}
		activation, attempted, apiErr = composed.LoadComposedCoreOwned(parent, observation, c.operationContext, size, content, libraryID)
	} else if machine != nil {
		games, ok := c.runtime.(machineCoreRuntime)
		if !ok {
			return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
		}
		activation, attempted, apiErr = games.LoadLibraryMachineCoreOwned(parent, observation, c.operationContext, size, content, libraryID, *machine)
	} else if libraryID != "" {
		library, ok := c.runtime.(libraryCoreRuntime)
		if !ok {
			return c.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
		}
		activation, attempted, apiErr = library.LoadLibraryCoreOwned(parent, observation, c.operationContext, size, content, libraryID)
	} else {
		activation, attempted, apiErr = runtime.LoadCoreOwned(parent, observation, c.operationContext, size, content)
	}
	if apiErr != nil {
		c.record(flightdiag.KindFenceABI, "error", map[string]any{"operation": "core_package", "ok": false})
		if !attempted {
			c.set(previous)
			return c.Status(), apiErr
		}
		if previous.CorePackage != nil && apiErr.Phase == "recovery" {
			check, cancel := context.WithTimeout(c.operationContext, c.launchTimeout)
			retained := c.runtime.Reconcile(check)
			cancel()
			if sameCoreGeneration(previous, retained) && retained.State == protocol.StateFailed && retained.Recovery != "" {
				c.set(retained)
				return c.Status(), apiErr
			}
		}
		if runtime, ok := c.runtime.(idleConfirmingRuntime); ok && runtime.ConfirmIdle(c.operationContext) {
			c.set(protocol.Status{State: protocol.StateIdle, LastError: cloneAPIError(apiErr)})
			return c.Status(), apiErr
		}
		failed := protocol.Status{State: protocol.StateFailed, Development: true,
			LastError: cloneAPIError(apiErr)}
		if activation.ObservedCore != "" {
			failed.ObservedCore = &activation.ObservedCore
		}
		c.set(failed)
		return c.Status(), apiErr
	}
	c.record(flightdiag.KindFenceABI, "ok", map[string]any{
		"operation": "core_package", "ok": true, "abi_id": activation.Descriptor.ABI.ID,
		"abi_major": activation.Descriptor.ABI.Major, "abi_minor": activation.Descriptor.ABI.Minor,
	})
	active := protocol.Status{State: protocol.StateActive, Development: true}
	if activation.ObservedCore != "" {
		active.ObservedCore = &activation.ObservedCore
	}
	interfaces := make([]protocol.RuntimeInterface, len(activation.ActiveInterfaces))
	for index, value := range activation.ActiveInterfaces {
		interfaces[index] = protocol.RuntimeInterface{ID: value.ID, Major: value.Major, Minor: value.Minor}
	}
	active.CorePackage = &protocol.CorePackageStatus{
		StaticComposition: activation.StaticComposition,
		ROMLink:           activation.ROMLink,
		ROMLinks:          activation.ROMLinks,
		Composition:       activation.Composition,
		PartsComposition:  activation.PartsComposition,
		SlotComposition:   activation.SlotComposition,
		ExpansionSocket:   misterruntime.ExpansionSocketReceipt(activation),
		MediaStream:       activation.MediaStream,
		MediaUnits:        activation.MediaUnits,
		PackageID:         activation.PackageID, CoreID: activation.Descriptor.Core.ID,
		ProgrammingProfile: activation.Descriptor.Target.ProgrammingProfile,
		CaptureSourceClock: protocol.NativeCaptureClockForActivation(activation.Descriptor.Target.ProgrammingProfile,
			activation.Descriptor.Core.ID, activation.Descriptor.Core.Description, interfaces),
		Generation: activation.Generation,
		ABI: protocol.RuntimeContract{ID: activation.Descriptor.ABI.ID,
			Major: uint16(activation.Descriptor.ABI.Major), Minor: uint16(activation.Descriptor.ABI.Minor)},
		BuildID: activation.Descriptor.Build.ID, ActiveInterfaces: interfaces,
		Gamepad: activation.Gamepad, PersistenceMode: activation.PersistenceMode,
	}
	identity := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: activation.RuntimeInstance, PackageID: activation.PackageID, Generation: activation.Generation}
	if identity.Validate() == nil {
		active.RuntimeInput = &identity
	}
	c.setHdmiPrShellActive(false)
	c.set(active)
	return c.Status(), nil
}

const (
	inspectCoreBusyWait      = 2 * time.Second
	inspectCoreRetryInterval = 25 * time.Millisecond
)

func (c *Coordinator) beginInspect(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, inspectCoreBusyWait)
	defer cancel()
	for {
		if c.beginContext(waitCtx) {
			return true
		}
		if waitCtx.Err() != nil {
			return false
		}
		timer := time.NewTimer(inspectCoreRetryInterval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

// InspectCore serializes the read-only runtime inspection with target
// transitions while leaving the published game/session state unchanged.
func (c *Coordinator) InspectCore(parent context.Context, size int64, content io.Reader) (protocol.CoreInspection, *protocol.APIError) {
	if !c.beginInspect(parent) {
		return protocol.CoreInspection{}, &protocol.APIError{Code: protocol.CodeBusy,
			Message: "another launch or stop transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(coreInspectingRuntime)
	if !ok {
		return protocol.CoreInspection{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation,
			Message: "requested operation is unsupported"}
	}
	return runtime.InspectCore(parent, size, content)
}

func (c *Coordinator) Stop(parent context.Context) (protocol.Status, *protocol.APIError) {
	c.record(flightdiag.KindFenceHandoff, "ok", map[string]any{"operation": "stop"})
	if !c.beginContext(parent) {
		return c.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	defer c.end()
	return c.stopLocked(parent)
}

func (c *Coordinator) stopLocked(parent context.Context) (protocol.Status, *protocol.APIError) {
	current := c.Status()
	shellActive := c.hdmiPrShellActiveState()
	if !shellActive && current.State == protocol.StateIdle && current.LastError == nil && current.Recovery == "" {
		return current, nil
	}
	if current.State == protocol.StateStopping && current.Development && current.Recovery == protocol.RecoveryRebootRequired {
		return current, nil
	}
	if current.Development {
		if _, native := c.runtime.(ownedDevelopmentRuntime); !native {
			stopping := cloneStatus(current)
			stopping.State = protocol.StateStopping
			stopping.LastError = nil
			stopping.Recovery = protocol.RecoveryRebootRequired
			c.set(stopping)
			return c.Status(), nil
		}
	}
	if !runtimeStopReady(c.runtime) {
		return current, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable"}
	}
	stopping := cloneStatus(current)
	stopping.State = protocol.StateStopping
	stopping.LastError = nil
	c.set(stopping)
	stopBudget := c.stopTimeout
	if protocol.SaveOnStop(current.CorePackage) {
		stopBudget = max(stopBudget, 135*time.Second)
	} else if current.CorePackage != nil && current.CorePackage.ProgrammingProfile == protocol.MegaCDProfile ||
		protocol.MisterShellActive(current.CorePackage) {
		// Stop reads the game's backup RAM or memory card and then loads MENU.
		stopBudget = max(stopBudget, 15*time.Second)
	}
	var observed string
	var recovery string
	var apiErr *protocol.APIError
	if runtime, ok := c.runtime.(ownedStopRuntime); ok {
		operation, cancel := context.WithTimeout(c.operationContext, stopBudget)
		defer cancel()
		if recoveryRuntime, ok := c.runtime.(ownedStopRecoveryRuntime); ok {
			observed, recovery, apiErr = recoveryRuntime.StopOwnedWithRecovery(parent, operation)
		} else {
			observed, apiErr = runtime.StopOwned(parent, operation)
		}
	} else {
		ctx, cancel := context.WithTimeout(parent, stopBudget)
		defer cancel()
		observed, apiErr = c.runtime.Stop(ctx)
	}
	if apiErr == nil && current.Development && recovery == protocol.RecoveryRebootRequired {
		stopping.Recovery = recovery
		if observed != "" {
			stopping.ObservedCore = &observed
		}
		c.set(stopping)
		return c.Status(), nil
	}
	if apiErr == nil && recovery != "" {
		apiErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable"}
	}
	if apiErr != nil && (apiErr.Code == protocol.CodeSaveFailed || apiErr.Phase == "recovery") && current.CorePackage != nil {
		checkCtx, cancel := context.WithTimeout(c.operationContext, c.stopTimeout)
		observed := c.runtime.Reconcile(checkCtx)
		cancel()
		if observed.State == protocol.StateActive && observed.Development && observed.Recovery == "" && observed.CorePackage != nil &&
			observed.CorePackage.PackageID == current.CorePackage.PackageID && observed.CorePackage.Generation == current.CorePackage.Generation &&
			(observed.LastError == nil || (observed.LastError.Code == protocol.CodeSaveFailed && observed.LastError.Phase == "save")) {
			current.LastError = cloneAPIError(apiErr)
			c.set(current)
			return c.Status(), apiErr
		}
		if sameCoreGeneration(current, observed) && observed.State == protocol.StateFailed && observed.Recovery != "" {
			c.set(observed)
			return c.Status(), apiErr
		}
	}
	if apiErr != nil {
		failed := cloneStatus(stopping)
		failed.Recovery = recovery
		failed.State = protocol.StateFailed
		failed.LastError = cloneAPIError(apiErr)
		if observed == "" {
			failed.ObservedCore = nil
		} else {
			failed.ObservedCore = &observed
		}
		c.set(failed)
		return c.Status(), apiErr
	}
	c.setHdmiPrShellActive(false)
	c.set(protocol.Status{State: protocol.StateIdle})
	return c.Status(), nil
}

func idleProgramFailed(apiErr *protocol.APIError) bool {
	return apiErr != nil && apiErr.Code == protocol.CodeMiSTerUnavailable && apiErr.Phase == "recovery"
}

func runtimeStopReady(runtime Runtime) bool {
	if operationReady, ok := runtime.(stopReadyRuntime); ok {
		return operationReady.StopReady()
	}
	return runtime.Health("").Ready
}

func (c *Coordinator) RebootDevelopment(parent context.Context) (protocol.Status, *protocol.APIError) {
	c.record(flightdiag.KindFenceRecovery, "warn", map[string]any{"operation": "development_reboot"})
	if !c.beginContext(parent) {
		return c.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	defer c.end()
	current := c.Status()
	if current.State != protocol.StateStopping || !current.Development || current.Recovery != protocol.RecoveryRebootRequired {
		return current, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "development reboot was not requested"}
	}
	ctx, cancel := context.WithTimeout(parent, c.stopTimeout)
	defer cancel()
	if idleRuntime, ok := c.runtime.(idleRecoveryRuntime); ok {
		idle, apiErr := idleRuntime.RecoverIdle(ctx)
		if apiErr == nil && idle {
			c.setHdmiPrShellActive(false)
			c.set(protocol.Status{State: protocol.StateIdle})
			return c.Status(), nil
		}
		if apiErr == nil || (apiErr.Code != protocol.CodeUnsupportedOperation && !idleProgramFailed(apiErr)) {
			if apiErr == nil {
				apiErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable"}
			}
			failed := cloneStatus(current)
			failed.State = protocol.StateFailed
			failed.LastError = cloneAPIError(apiErr)
			c.set(failed)
			return c.Status(), apiErr
		}
	}
	observed, apiErr := c.runtime.RecoverDevelopment(ctx)
	if apiErr != nil {
		failed := cloneStatus(current)
		failed.State = protocol.StateFailed
		failed.LastError = cloneAPIError(apiErr)
		if observed != "" {
			failed.ObservedCore = &observed
		}
		c.set(failed)
		return c.Status(), apiErr
	}
	return c.Status(), nil
}

// PrepareKitReboot validates idle state and reboot readiness under the exclusive
// transition lock, returning a finish function to invoke after flushing 202 Accepted.
func (c *Coordinator) PrepareKitReboot(ctx context.Context) (func(context.Context) error, *protocol.APIError) {
	return c.prepareKitPower(ctx, "reboot", c.kitRebootPrepare, c.kitRebootRun)
}

// PrepareKitShutdown is PrepareKitReboot for a shutdown that leaves the kit
// halted until its power is switched off and on.
func (c *Coordinator) PrepareKitShutdown(ctx context.Context) (func(context.Context) error, *protocol.APIError) {
	return c.prepareKitPower(ctx, "shutdown", c.kitShutdownPrepare, c.kitShutdownRun)
}

func (c *Coordinator) prepareKitPower(ctx context.Context, action string, prepare, run func(context.Context) error) (func(context.Context) error, *protocol.APIError) {
	c.record(flightdiag.KindFenceRecovery, "warn", map[string]any{"operation": "kit_" + action})
	if !c.beginContext(ctx) {
		return nil, &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(c.end) }
	if ctx != nil && ctx.Err() != nil {
		release()
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "kit " + action + " request was canceled"}
	}
	if c.Status().State != protocol.StateIdle {
		release()
		return nil, &protocol.APIError{Code: protocol.CodeBusy, Message: "kit " + action + " requires an idle kit"}
	}
	if prepare == nil || run == nil {
		release()
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "kit " + action + " is unavailable"}
	}
	if err := prepare(ctx); err != nil {
		release()
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "kit " + action + " is unavailable"}
	}
	var finishOnce sync.Once
	var finishErr error
	finish := func(finishCtx context.Context) error {
		finishOnce.Do(func() {
			if finishCtx != nil && finishCtx.Err() != nil {
				finishErr = finishCtx.Err()
				release()
				return
			}
			if finishErr = run(finishCtx); finishErr != nil {
				release()
				return
			}
			// A successful request retains the transition until process death.
		})
		return finishErr
	}
	return finish, nil
}

func cloneStatus(status protocol.Status) protocol.Status {
	copy := status
	if status.RuntimeInput != nil {
		identity := *status.RuntimeInput
		copy.RuntimeInput = &identity
	}
	if status.GameID != nil {
		value := *status.GameID
		copy.GameID = &value
	}
	if status.System != nil {
		value := *status.System
		copy.System = &value
	}
	if status.ExpectedCore != nil {
		value := *status.ExpectedCore
		copy.ExpectedCore = &value
	}
	if status.ObservedCore != nil {
		value := *status.ObservedCore
		copy.ObservedCore = &value
	}
	copy.LastError = cloneAPIError(status.LastError)
	if status.CorePackage != nil {
		packageCopy := *status.CorePackage
		if status.CorePackage.StaticComposition != nil {
			staticCopy := *status.CorePackage.StaticComposition
			packageCopy.StaticComposition = &staticCopy
		}
		if status.CorePackage.Composition != nil {
			compositionCopy := *status.CorePackage.Composition
			packageCopy.Composition = &compositionCopy
		}
		if status.CorePackage.PartsComposition != nil {
			partsCopy := *status.CorePackage.PartsComposition
			partsCopy.Parts = append([]expansion.PartSelection(nil), partsCopy.Parts...)
			packageCopy.PartsComposition = &partsCopy
		}
		if status.CorePackage.SlotComposition != nil {
			slotsCopy := *status.CorePackage.SlotComposition
			slotsCopy.Expansions = append([]expansion.SlotExpansion(nil), slotsCopy.Expansions...)
			packageCopy.SlotComposition = &slotsCopy
		}
		if status.CorePackage.MediaUnits != nil {
			packageCopy.MediaUnits = append([]protocol.MediaUnitStatus(nil), status.CorePackage.MediaUnits...)
		}
		if status.CorePackage.ActiveInterfaces != nil {
			packageCopy.ActiveInterfaces = append(make([]protocol.RuntimeInterface, 0, len(status.CorePackage.ActiveInterfaces)), status.CorePackage.ActiveInterfaces...)
		}
		if status.CorePackage.MediaStream != nil {
			streamCopy := *status.CorePackage.MediaStream
			packageCopy.MediaStream = &streamCopy
		}
		if status.CorePackage.ROMLink != nil {
			romCopy := *status.CorePackage.ROMLink
			packageCopy.ROMLink = &romCopy
		}
		if status.CorePackage.ROMLinks != nil {
			linksCopy := *status.CorePackage.ROMLinks
			linksCopy.Sources = append([]corepackage.ROMSourceIdentity(nil), linksCopy.Sources...)
			packageCopy.ROMLinks = &linksCopy
		}
		copy.CorePackage = &packageCopy
	}
	return copy
}

func cloneAPIError(apiErr *protocol.APIError) *protocol.APIError {
	if apiErr == nil {
		return nil
	}
	copy := *apiErr
	return &copy
}

func sameCoreGeneration(left, right protocol.Status) bool {
	return left.CorePackage != nil && right.CorePackage != nil && left.CorePackage.PackageID == right.CorePackage.PackageID && left.CorePackage.Generation == right.CorePackage.Generation
}
