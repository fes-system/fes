package misterruntime

import (
	"context"
	"encoding/json"
	"io"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const CoreDataRoot = "/media/fat/fogcast/core-data"

func validateCoreDataShape(raw json.RawMessage) error {
	if model, err := exactRawObject(raw, []string{"package_id", "core_id", "layout", "mode", "revision", "game_id", "machine_model"}, nil); err == nil {
		// A fes.machine.model record: the library game and its settings.
		if err := requireRawKinds(model, map[string]rawKind{"package_id": rawString, "core_id": rawString, "layout": rawObject, "mode": rawString, "revision": rawString, "game_id": rawString, "machine_model": rawObject}); err != nil {
			return err
		}
		settings, err := exactRawObject(model["machine_model"], []string{"model", "memory"}, nil)
		if err != nil {
			return err
		}
		if err := requireRawKinds(settings, map[string]rawKind{"model": rawUnsigned, "memory": rawUnsigned}); err != nil {
			return err
		}
		return validateSupportedInterfaceShape(model["layout"])
	}
	if pcxt, err := exactRawObject(raw, []string{"package_id", "core_id", "layout", "mode", "revision", "game_id", "pcxt_machine"}, nil); err == nil {
		// A fes.pcxt.machine record: the library game and its settings.
		if err := requireRawKinds(pcxt, map[string]rawKind{"package_id": rawString, "core_id": rawString, "layout": rawObject, "mode": rawString, "revision": rawString, "game_id": rawString, "pcxt_machine": rawObject}); err != nil {
			return err
		}
		settings, err := exactRawObject(pcxt["pcxt_machine"], []string{"video_card", "mono_tint"}, nil)
		if err != nil {
			return err
		}
		if err := requireRawKinds(settings, map[string]rawKind{"video_card": rawUnsigned, "mono_tint": rawUnsigned}); err != nil {
			return err
		}
		return validateSupportedInterfaceShape(pcxt["layout"])
	}
	if machine, err := exactRawObject(raw, []string{"package_id", "core_id", "layout", "mode", "revision", "game_id", "machine"}, nil); err == nil {
		// A fes.pc386.machine record: the library game and its settings.
		if err := requireRawKinds(machine, map[string]rawKind{"package_id": rawString, "core_id": rawString, "layout": rawObject, "mode": rawString, "revision": rawString, "game_id": rawString, "machine": rawObject}); err != nil {
			return err
		}
		settings, err := exactRawObject(machine["machine"], []string{"preset", "frequency", "code_profile", "turbo", "sb_base", "sb_irq", "sb_dma"}, []string{"gameport"})
		if err != nil {
			return err
		}
		if err := requireRawKinds(settings, map[string]rawKind{"preset": rawUnsigned, "frequency": rawUnsigned, "code_profile": rawUnsigned, "turbo": rawUnsigned, "sb_base": rawUnsigned, "sb_irq": rawUnsigned, "sb_dma": rawUnsigned}); err != nil {
			return err
		}
		if gameport, ok := settings["gameport"]; ok {
			if err := requireRawKind(gameport, rawUnsigned); err != nil {
				return err
			}
		}
		return validateSupportedInterfaceShape(machine["layout"])
	}
	fields, err := exactRawObject(raw, []string{"package_id", "core_id", "layout", "mode", "revision", "paddle_speed", "best_rally"}, nil)
	if err != nil {
		return err
	}
	if err = requireRawKinds(fields, map[string]rawKind{"package_id": rawString, "core_id": rawString, "layout": rawNullableObject, "mode": rawString, "revision": rawString, "paddle_speed": rawUnsigned, "best_rally": rawUnsigned}); err != nil {
		return err
	}
	if !isNull(fields["layout"]) {
		return validateSupportedInterfaceShape(fields["layout"])
	}
	return nil
}

type coreDataRequest struct {
	Protocol         int                   `json:"protocol"`
	Operation        string                `json:"operation"`
	PackagePath      string                `json:"package_path"`
	PackageID        string                `json:"package_id"`
	DataRoot         string                `json:"data_root"`
	ExpectedRevision string                `json:"expected_revision,omitempty"`
	PaddleSpeed      *protocol.PaddleSpeed `json:"paddle_speed,omitempty"`
	// A per-game record is keyed by its library game; its update carries the
	// machine, pcxt_machine or machine_model settings in place of paddle_speed.
	GameID       string                         `json:"game_id,omitempty"`
	Machine      *protocol.MachineSettings      `json:"machine,omitempty"`
	PcxtMachine  *protocol.PcxtMachineSettings  `json:"pcxt_machine,omitempty"`
	MachineModel *protocol.MachineModelSettings `json:"machine_model,omitempty"`
}

func (client *Client) InspectCoreData(ctx context.Context, path, id, root string) (Protocol2Response, error) {
	return client.coreData(ctx, coreDataRequest{Protocol: 2, Operation: "inspect_core_data", PackagePath: path, PackageID: id, DataRoot: root})
}
func (client *Client) UpdateCoreSettings(ctx context.Context, path, id, root, revision string, speed protocol.PaddleSpeed) (Protocol2Response, error) {
	if !protocol.ValidCoreDataRevision(revision) || !speed.Valid() {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	return client.coreData(ctx, coreDataRequest{Protocol: 2, Operation: "update_core_settings", PackagePath: path, PackageID: id, DataRoot: root, ExpectedRevision: revision, PaddleSpeed: &speed})
}
func (client *Client) coreData(ctx context.Context, req coreDataRequest) (Protocol2Response, error) {
	if !validRuntimePath(req.PackagePath) || !validRuntimePath(req.DataRoot) || !protocol2Hex64.MatchString(req.PackageID) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	line, _, err := client.callRawTracked(ctx, req) // Never replay a possibly applied settings mutation.
	if err != nil {
		return Protocol2Response{}, err
	}
	response, err := decodeProtocol2Response(line)
	if err != nil {
		return Protocol2Response{}, err
	}
	if response.OK && (response.CoreData == nil || response.CoreData.PackageID != req.PackageID) {
		return Protocol2Response{}, errInvalidRuntimeResponse
	}
	return response, nil
}
func (client *Client) LoadLibraryCore(ctx context.Context, path, id, root string) (Protocol2Response, error) {
	return client.loadCoreOperation(ctx, path, id, root)
}

type protocol2DataControl interface {
	InspectCoreData(context.Context, string, string, string) (Protocol2Response, error)
	UpdateCoreSettings(context.Context, string, string, string, string, protocol.PaddleSpeed) (Protocol2Response, error)
}
type protocol2LibraryControl interface {
	LoadLibraryCore(context.Context, string, string, string) (Protocol2Response, error)
}

func (r *Runtime) InspectCoreData(ctx context.Context, size int64, body io.Reader, id string) (protocol.CoreDataInspection, *protocol.APIError) {
	return r.coreDataOperation(ctx, size, body, id, "", nil)
}

// InspectGameCoreData reads a pc386 library game's machine record.
func (r *Runtime) InspectGameCoreData(ctx context.Context, size int64, body io.Reader, id, gameID string) (protocol.CoreDataInspection, *protocol.APIError) {
	if !protocol.ValidMediaGameID(gameID) {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library game is invalid", Phase: "request"}
	}
	return r.coreDataOperation(ctx, size, body, id, gameID, nil)
}
func (r *Runtime) UpdateCoreSettings(ctx context.Context, size int64, body io.Reader, update protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError) {
	if !update.Valid() {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core settings request is invalid", Phase: "request"}
	}
	return r.coreDataOperation(ctx, size, body, update.ExpectedPackageID, update.GameID, &update)
}
func (r *Runtime) coreDataOperation(ctx context.Context, size int64, body io.Reader, id, gameID string, update *protocol.CoreSettingsUpdate) (result protocol.CoreDataInspection, apiErr *protocol.APIError) {
	control, ok := r.control.(protocol2DataControl)
	if !ok || r.corePackageRoot == "" {
		return result, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(id) {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "package identity is invalid", Phase: "request"}
	}
	staged, err := corepackage.Stage(ctx, r.corePackageRoot, size, body)
	if err != nil {
		return result, &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: "core package is invalid", Phase: "admission"}
	}
	defer func() {
		if err := staged.Cleanup(); err != nil {
			r.retainRetired(staged)
			result = protocol.CoreDataInspection{}
			apiErr = &protocol.APIError{Code: protocol.CodeInternal, Message: "staged core package could not be cleaned up", Phase: "recovery"}
		}
	}()
	if staged.PackageID != id {
		return result, &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: "package identity differs from request", Phase: "admission"}
	}
	// A machine record is per library game; Pong's is per core.
	pc386 := protocol.DeclaresPc386Machine(staged.Descriptor)
	pcxt := protocol.DeclaresPcxtMachine(staged.Descriptor)
	model := protocol.DeclaresMachineModel(staged.Descriptor)
	machine := pc386 || pcxt || model
	if machine != (gameID != "") ||
		(update != nil && (pc386 != (update.Machine != nil) || pcxt != (update.PcxtMachine != nil) || model != (update.MachineModel != nil))) {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core data request does not match the package's record", Phase: "request"}
	}
	var response Protocol2Response
	switch {
	case pcxt:
		games, ok := r.control.(protocol2MachineDataControl)
		if !ok {
			return result, unsupportedOperationError()
		}
		if update == nil {
			response, err = games.InspectMachineCoreData(ctx, staged.Directory, id, CoreDataRoot, gameID)
		} else {
			response, err = games.UpdatePcxtMachineSettings(ctx, staged.Directory, id, CoreDataRoot, gameID, update.ExpectedRevision, *update.PcxtMachine)
		}
	case model:
		games, ok := r.control.(protocol2MachineDataControl)
		if !ok {
			return result, unsupportedOperationError()
		}
		if update == nil {
			response, err = games.InspectMachineCoreData(ctx, staged.Directory, id, CoreDataRoot, gameID)
		} else {
			response, err = games.UpdateMachineModelSettings(ctx, staged.Directory, id, CoreDataRoot, gameID, update.ExpectedRevision, *update.MachineModel)
		}
	case pc386:
		games, ok := r.control.(protocol2MachineDataControl)
		if !ok {
			return result, unsupportedOperationError()
		}
		if update == nil {
			response, err = games.InspectMachineCoreData(ctx, staged.Directory, id, CoreDataRoot, gameID)
		} else {
			response, err = games.UpdateMachineSettings(ctx, staged.Directory, id, CoreDataRoot, gameID, update.ExpectedRevision, *update.Machine)
		}
	case update == nil:
		response, err = control.InspectCoreData(ctx, staged.Directory, id, CoreDataRoot)
	default:
		response, err = control.UpdateCoreSettings(ctx, staged.Directory, id, CoreDataRoot, update.ExpectedRevision, update.PaddleSpeed)
	}
	if err != nil {
		return result, unavailableError()
	}
	// Successful data operations may carry a retained runtime status error.
	// Keep that diagnostic in status without turning this result into failure.
	if !response.OK {
		return result, mapCoreDataError(response.Error)
	}
	if response.CoreData == nil {
		return result, unavailableError()
	}
	result = protocol.CoreDataInspection{CoreData: *response.CoreData, Descriptor: staged.Descriptor}
	if result.PackageID != id || !result.Valid() || result.GameID != gameID || (update != nil && !update.Applied(result.CoreData)) {
		return protocol.CoreDataInspection{}, unavailableError()
	}
	return result, nil
}
func (r *Runtime) LoadLibraryCoreOwned(admission, observation, owner context.Context, size int64, body io.Reader, id string) (CoreActivation, bool, *protocol.APIError) {
	if !protocol2Hex64.MatchString(id) {
		return CoreActivation{}, false, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "package identity is invalid", Phase: "request"}
	}
	return r.loadCoreOwned(admission, observation, owner, size, body, id, nil)
}

// LoadLibraryMachineCoreOwned launches a pc386 library package with its game
// and its staged disk, if bound.
func (r *Runtime) LoadLibraryMachineCoreOwned(admission, observation, owner context.Context, size int64, body io.Reader, id string, machine protocol.LibraryMachineBinding) (CoreActivation, bool, *protocol.APIError) {
	if !protocol2Hex64.MatchString(id) || !protocol.ValidMediaGameID(machine.GameID) {
		return CoreActivation{}, false, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library machine launch is invalid", Phase: "request"}
	}
	return r.loadCoreOwned(admission, observation, owner, size, body, id, &machine)
}

func mapCoreDataError(remote *Protocol2Error) *protocol.APIError {
	result := mapProtocol2Error(remote)
	result.Expected = ""
	result.Observed = ""
	switch result.Code {
	case protocol.CodeMiSTerUnavailable:
		result.Message = unavailableMessage
	case protocol.CodeBadRequest:
		result.Message = "core data request is invalid"
	case protocol.CodeInvalidArchive:
		result.Message = "core package is invalid"
	case protocol.CodeBusy:
		result.Message = "target core data is busy"
	case protocol.CodeUnsupportedOperation:
		result.Message = unsupportedOperationMessage
	}
	return result
}

// Protocol2RecoverIdle asks the runtime to program idle again after
// reboot_required. It does not reboot the board.
func (client *Client) Protocol2RecoverIdle(ctx context.Context) (Protocol2Response, error) {
	line, _, err := client.callRawTracked(ctx, struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
	}{2, "recover_idle"})
	if err != nil {
		return Protocol2Response{}, err
	}
	response, err := decodeProtocol2Response(line)
	if err != nil {
		if rejection, ok := legacyRecoverIdleRejection(line); ok {
			return rejection, nil
		}
		return Protocol2Response{}, err
	}
	if response.InspectedPackage != nil || response.CoreData != nil {
		return Protocol2Response{}, errInvalidRuntimeResponse
	}
	return response, nil
}

// Protocol2Stop preserves described-package identity on persistence recovery.
func (client *Client) Protocol2Stop(ctx context.Context) (Protocol2Response, error) {
	line, _, err := client.callRawTracked(ctx, struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
	}{2, "stop"})
	if err != nil {
		return Protocol2Response{}, err
	}
	response, err := decodeProtocol2Response(line)
	if err != nil {
		return Protocol2Response{}, err
	}
	if response.InspectedPackage != nil || response.CoreData != nil {
		return Protocol2Response{}, errInvalidRuntimeResponse
	}
	return response, nil
}

type protocol2StopControl interface {
	Protocol2Stop(context.Context) (Protocol2Response, error)
}

func (r *Runtime) stopCorePackage(ctx context.Context, control protocol2StopControl) (string, string, *protocol.APIError) {
	response, err := control.Protocol2Stop(ctx)
	r.noteDispatch("stop", err == nil)
	if err != nil {
		// A lost Stop is observed once; it is never dispatched again.
		if ctx.Err() != nil {
			return "", "", unavailableError()
		}
		response, err = r.boundedStatus(ctx)
		if err != nil {
			return "", "", unavailableError()
		}
	}
	if response.State == "reboot_required" {
		if response.ActivePackage == nil {
			return optionalProtocol2Core(response), protocol.RecoveryRebootRequired, nil
		}
		return optionalProtocol2Core(response), protocol.RecoveryRebootRequired, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "core data recovery is required", Phase: "recovery"}
	}
	if response.Error != nil || !response.OK {
		return optionalProtocol2Core(response), "", mapProtocol2Error(response.Error)
	}
	if response.State != "idle" || response.Execution != "none" || response.Core != nil || response.System != nil || response.ActivePackage != nil || response.Generation != nil {
		return "", "", unavailableError()
	}
	if apiErr := r.cleanupCorePackages(); apiErr != nil {
		return "", "", apiErr
	}
	return "", "", nil
}
func optionalProtocol2Core(response Protocol2Response) string {
	if response.Core != nil {
		return *response.Core
	}
	return ""
}
