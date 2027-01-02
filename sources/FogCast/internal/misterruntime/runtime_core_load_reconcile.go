package misterruntime

import (
	"context"
	"maps"
	"reflect"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func replacementBarrierError() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeInternal,
		Message: "remote input could not be safely transitioned", Phase: "recovery"}
}

func activationFromProtocol2(packageID string, descriptor corepackage.Descriptor, response Protocol2Response) CoreActivation {
	activation := CoreActivation{PackageID: packageID, Descriptor: descriptor, PersistenceMode: "volatile",
		MediaStream:      response.Capabilities.MediaStream,
		MediaUnits:       cloneMediaUnits(response.Capabilities.MediaUnits),
		PadActions:       maps.Clone(response.Capabilities.PadActions),
		ActiveInterfaces: append([]Protocol2Interface(nil), response.Capabilities.ActiveInterfaces...)}
	if response.ActivePackage != nil {
		activation.StaticComposition = cloneStaticComposition(response.ActivePackage.StaticComposition)
		activation.PartsComposition = clonePartsComposition(response.ActivePackage.PartsComposition)
		activation.Composition = cloneComposition(response.ActivePackage.Composition)
		activation.SlotComposition = cloneSlotComposition(response.ActivePackage.SlotComposition)
		activation.ROMLink = cloneROMLink(response.ActivePackage.ROMLink)
		activation.ROMLinks = cloneROMLinks(response.ActivePackage.ROMLinks)
	}
	if response.ActivePackage != nil && response.ActivePackage.PersistenceMode != "" {
		activation.PersistenceMode = response.ActivePackage.PersistenceMode
	}
	if response.Generation != nil {
		activation.Generation = *response.Generation
	}
	if response.OK && response.Error == nil && response.State == "running_development" && response.Execution == "development" && response.ActivePackage != nil && response.ActivePackage.PackageID == packageID && response.RuntimeInstance != nil && response.Generation != nil {
		identity := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: *response.RuntimeInstance, PackageID: packageID, Generation: *response.Generation}
		if identity.Validate() == nil {
			activation.RuntimeInstance = identity.RuntimeInstance
		}
	}
	if response.Core != nil {
		activation.ObservedCore = *response.Core
	}
	for _, contract := range activation.ActiveInterfaces {
		if (contract.ID == "fes.gamepad" || contract.ID == "fes.gamepad.ports") && contract.Major == 1 && contract.Minor == 0 {
			activation.Gamepad = true
		}
	}
	return activation
}

type coreLoadDisposition uint8

const (
	coreLoadUnresolved coreLoadDisposition = iota
	coreLoadConfirmed
	coreLoadPreserved
	coreLoadRecovery
)

func (r *Runtime) reconcileLostCoreLoad(observation, operationOwner context.Context,
	control protocol2StatusControl, staged corepackage.Staged, before Protocol2Response) (CoreActivation, coreLoadDisposition) {
	if activation, result := r.observeLostCoreLoad(observation, control, staged, before); result != coreLoadUnresolved {
		return activation, result
	}
	if operationOwner == nil || operationOwner.Err() != nil {
		return CoreActivation{}, coreLoadUnresolved
	}
	fallback, cancel := context.WithTimeout(operationOwner, r.healthTimeout)
	defer cancel()
	return r.observeLostCoreLoad(fallback, control, staged, before)
}

func (r *Runtime) observeLostCoreLoad(ctx context.Context, control protocol2StatusControl,
	staged corepackage.Staged, before Protocol2Response) (CoreActivation, coreLoadDisposition) {
	for ctx != nil && ctx.Err() == nil {
		response, err := control.Protocol2Status(ctx)
		if err != nil {
			return CoreActivation{}, coreLoadUnresolved
		}
		if response.State == "starting" {
			if !waitForPoll(ctx, r.pollInterval) {
				return CoreActivation{}, coreLoadUnresolved
			}
			continue
		}
		nds := protocol.DeclaresNDS(staged.Descriptor)
		if nds && !equalOptionalString(before.RuntimeInstance, response.RuntimeInstance) {
			return CoreActivation{}, coreLoadRecovery
		}
		if sameProtocol2RuntimeState(before, response) {
			return CoreActivation{}, coreLoadPreserved
		}
		// A DS status does not identify the loaded card. A new generation
		// alone cannot confirm which game acquired the backup.
		if nds {
			return CoreActivation{}, coreLoadRecovery
		}
		if response.State == "running_development" && response.ActivePackage != nil &&
			response.ActivePackage.PackageID == staged.PackageID && reflect.DeepEqual(response.ActivePackage.Descriptor, staged.Descriptor) && reflect.DeepEqual(response.ActivePackage.StaticComposition, staged.StaticComposition) && reflect.DeepEqual(response.ActivePackage.Composition, staged.Composition) && reflect.DeepEqual(response.ActivePackage.SlotComposition, staged.SlotComposition) && reflect.DeepEqual(response.ActivePackage.PartsComposition, staged.PartsComposition) && reflect.DeepEqual(response.ActivePackage.ROMLink, staged.ROMLink) && reflect.DeepEqual(response.ActivePackage.ROMLinks, staged.ROMLinks) && response.Generation != nil &&
			!sameGeneration(before.Generation, response.Generation) && initialMediaMatches(response, staged.InitialMedia) && initialMediaGenerationMatches(response, &before, staged.InitialMedia) {
			return activationFromProtocol2(staged.PackageID, staged.Descriptor, response), coreLoadConfirmed
		}
		return CoreActivation{}, coreLoadRecovery
	}
	return CoreActivation{}, coreLoadUnresolved
}

func sameProtocol2RuntimeState(left, right Protocol2Response) bool {
	if left.State != right.State || left.Execution != right.Execution ||
		!equalOptionalString(left.System, right.System) || !equalOptionalString(left.Core, right.Core) ||
		!sameGeneration(left.Generation, right.Generation) ||
		!reflect.DeepEqual(left.Capabilities.ActiveInterfaces, right.Capabilities.ActiveInterfaces) {
		return false
	}
	if left.ActivePackage == nil || right.ActivePackage == nil {
		return left.ActivePackage == nil && right.ActivePackage == nil
	}
	return left.ActivePackage.PackageID == right.ActivePackage.PackageID &&
		left.ActivePackage.PersistenceMode == right.ActivePackage.PersistenceMode &&
		reflect.DeepEqual(left.ActivePackage.Descriptor, right.ActivePackage.Descriptor) &&
		reflect.DeepEqual(left.ActivePackage.Observed, right.ActivePackage.Observed) &&
		reflect.DeepEqual(left.ActivePackage.StaticComposition, right.ActivePackage.StaticComposition) &&
		reflect.DeepEqual(left.ActivePackage.Composition, right.ActivePackage.Composition) &&
		reflect.DeepEqual(left.ActivePackage.SlotComposition, right.ActivePackage.SlotComposition) && reflect.DeepEqual(left.ActivePackage.PartsComposition, right.ActivePackage.PartsComposition) &&
		reflect.DeepEqual(left.ActivePackage.ROMLink, right.ActivePackage.ROMLink) &&
		reflect.DeepEqual(left.ActivePackage.ROMLinks, right.ActivePackage.ROMLinks)
}

func equalOptionalString(left, right *string) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func sameGeneration(left, right *uint64) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func protocol2PreMutationFailure(remote *Protocol2Error) bool {
	if remote == nil {
		return false
	}
	switch remote.Code {
	case "busy", "save_failed":
		return true
	}
	switch remote.Phase {
	case "request", "admission", "compatibility", "save":
		return true
	default:
		return false
	}
}

func (r *Runtime) retainRetired(staged corepackage.Staged) {
	r.packageMu.Lock()
	r.retiredPackages = append(r.retiredPackages, staged)
	r.packageMu.Unlock()
}

func (r *Runtime) replaceActivePackage(staged corepackage.Staged) {
	r.packageMu.Lock()
	previous := r.activePackage
	copy := staged
	r.activePackage = &copy
	r.packageMu.Unlock()
	if previous != nil {
		if err := previous.Cleanup(); err != nil {
			r.retainRetired(*previous)
		}
	}
}

func (r *Runtime) cleanupCorePackages() *protocol.APIError {
	r.packageMu.Lock()
	packages := append([]corepackage.Staged(nil), r.retiredPackages...)
	if r.activePackage != nil {
		packages = append(packages, *r.activePackage)
	}
	r.retiredPackages = nil
	r.activePackage = nil
	r.packageMu.Unlock()
	var failed []corepackage.Staged
	for _, staged := range packages {
		if err := staged.Cleanup(); err != nil {
			failed = append(failed, staged)
		}
	}
	if len(failed) != 0 {
		r.packageMu.Lock()
		r.retiredPackages = append(r.retiredPackages, failed...)
		r.packageMu.Unlock()
		return &protocol.APIError{Code: protocol.CodeInternal,
			Message: "staged core package could not be cleaned up", Phase: "recovery"}
	}
	return nil
}

func slotExpansionPaths(staged corepackage.Staged) []SlotExpansionPath {
	paths := make([]SlotExpansionPath, 0, len(staged.SlotDirectories))
	for _, directory := range staged.SlotDirectories {
		paths = append(paths, SlotExpansionPath{Slot: directory.Slot, Path: directory.Directory})
	}
	return paths
}

func cloneSlotComposition(value *expansion.SlotComposition) *expansion.SlotComposition {
	if value == nil {
		return nil
	}
	copy := *value
	copy.Expansions = append([]expansion.SlotExpansion(nil), value.Expansions...)
	return &copy
}

func cloneMediaUnits(value []protocol.MediaUnitStatus) []protocol.MediaUnitStatus {
	if len(value) == 0 {
		return nil
	}
	return protocol.CloneMediaUnits(value)
}

func cloneComposition(value *expansion.Composition) *expansion.Composition {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneROMLink(value *corepackage.ROMLinkIdentity) *corepackage.ROMLinkIdentity {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneROMLinks(value *corepackage.ROMLinksIdentity) *corepackage.ROMLinksIdentity {
	if value == nil {
		return nil
	}
	copy := *value
	copy.Sources = append([]corepackage.ROMSourceIdentity(nil), value.Sources...)
	return &copy
}
