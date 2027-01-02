// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/model3loader"
	"github.com/fes-system/fes/platform/de25runtime/mpu401"
	"github.com/fes-system/fes/platform/de25runtime/ndsloader"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

var errZX81NoPendingAck = errors.New("ZX81 SAVE snapshot is not awaiting acknowledgement")

// CaptureZX81Tape captures a pending dirty ZX81 SAVE snapshot into host memory
// while keeping the guest snapshot frozen until AcknowledgeZX81Tape runs.
func (s *ProgramService) CaptureZX81Tape(ctx context.Context, session ProgramSession) (_ []byte, result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return nil, ErrProgramSession
	}
	c := p.computer.Computer()
	if c.Capabilities()&cg.FesComputerCapabilityMediaZx81TapeWrite == 0 {
		return nil, computer.ErrArgument
	}
	if p.pendingZX81Frozen {
		return bytes.Clone(p.pendingZX81Tape), nil
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return nil, err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, dirty, frozen, err := c.CaptureWritableMediaFrozen(bounded, 0)
	if err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return nil, err
		}
		return nil, p.fail(err)
	}
	if !dirty || len(data) == 0 {
		if frozen {
			if rErr := c.ResumeMedia(bounded, 0); rErr != nil {
				return nil, p.fail(rErr)
			}
		}
		return nil, nil
	}
	p.pendingZX81Tape = bytes.Clone(data)
	p.pendingZX81Frozen = true
	return data, nil
}

// AcknowledgeZX81Tape marks a captured ZX81 SAVE snapshot durably stored and resumes it.
func (s *ProgramService) AcknowledgeZX81Tape(ctx context.Context, session ProgramSession) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	c := p.computer.Computer()
	if c.Capabilities()&cg.FesComputerCapabilityMediaZx81TapeWrite == 0 {
		return computer.ErrArgument
	}
	if !p.pendingZX81Frozen {
		return errZX81NoPendingAck
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := c.MarkMediaSaved(bounded, 0); err != nil {
		return p.fail(err)
	}
	p.pendingZX81Tape = nil
	p.pendingZX81Frozen = false
	return nil
}

func (t programTarget) lockLibraryStore() (*packagestore.Store, func(), *protocol.APIError) {
	if t.service == nil || t.service.state == nil || t.service.state.store == nil {
		return nil, nil, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "library storage is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	p := t.service.state
	store := p.store
	unlock := p.lockSharedStorage()
	v := t.service.Status()
	if v.Owner != t.owner {
		unlock()
		releaseBulk()
		return nil, nil, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "target runtime is unavailable"}
	}
	if v.State != ProgramReady && !store.Shared() {
		unlock()
		releaseBulk()
		return nil, nil, &protocol.APIError{Code: protocol.CodeBusy, Message: "library storage is unavailable while a core is running"}
	}
	return store, func() {
		unlock()
		releaseBulk()
	}, nil
}

func apiErrorFromStore(err error, noSpaceMsg string) *protocol.APIError {
	switch {
	case errors.Is(err, packagestore.ErrCorruptData):
		return &protocol.APIError{Code: protocol.CodeCorruptData, Message: err.Error(), Phase: "persistence"}
	case errors.Is(err, packagestore.ErrIncompatibleData):
		return &protocol.APIError{Code: protocol.CodeIncompatibleData, Message: err.Error(), Phase: "persistence"}
	case errors.Is(err, packagestore.ErrStaleRevision):
		return &protocol.APIError{Code: protocol.CodeStaleRevision, Message: err.Error(), Phase: "request"}
	case errors.Is(err, packagestore.ErrTransferFailed):
		return &protocol.APIError{Code: protocol.CodeTransferFailed, Message: err.Error(), Phase: "request"}
	case errors.Is(err, packagestore.ErrDigestMismatch):
		return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: err.Error(), Phase: "request"}
	case errors.Is(err, packagestore.ErrInvalidSoundFont):
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont must be a valid RIFF sfbk file", Phase: "request"}
	case errors.Is(err, packagestore.ErrNoSpace):
		msg := err.Error()
		if noSpaceMsg != "" {
			msg = noSpaceMsg
		}
		return &protocol.APIError{Code: protocol.CodeCacheFull, Message: msg, Phase: "request"}
	case errors.Is(err, packagestore.ErrBusy):
		return &protocol.APIError{Code: protocol.CodeBusy, Message: err.Error(), Phase: "request"}
	case errors.Is(err, block.ErrReadOnly):
		return &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "persistence"}
	default:
		return &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "persistence"}
	}
}

func admitLibraryArchive(ctx context.Context, size int64, r io.Reader, expectedPkgID string) (packagestore.UploadedSelection, *protocol.APIError) {
	if ctx == nil {
		ctx = context.Background()
	}
	uploaded, err := packagestore.ParseInspectedCore(ctx, size, r)
	if err != nil {
		return packagestore.UploadedSelection{}, &protocol.APIError{
			Code:    protocol.CodeInvalidArchive,
			Message: "core package is invalid",
			Phase:   "admission",
		}
	}
	insp := uploaded.Archive.Inspection()
	if insp.PackageID != expectedPkgID {
		return packagestore.UploadedSelection{}, &protocol.APIError{
			Code:    protocol.CodeInvalidArchive,
			Message: "package identity differs from request",
			Phase:   "admission",
		}
	}
	compat, err := runtimeadmission.NewDE25Compatibility()
	if err != nil {
		return packagestore.UploadedSelection{}, &protocol.APIError{
			Code:    protocol.CodeUnavailable,
			Message: err.Error(),
			Phase:   "compatibility",
		}
	}
	if err := compat.CheckArchive(uploaded.Archive, insp.PackageID); err != nil {
		return packagestore.UploadedSelection{}, apiErrorFromAdmission(err)
	}
	return uploaded, nil
}

func descriptorContract(desc corepackage.Descriptor, id string) *protocol.RuntimeContract {
	for _, iface := range desc.Interfaces {
		if iface.Required && iface.ID == id {
			c := protocol.RuntimeContract{ID: iface.ID, Major: uint16(iface.Major), Minor: uint16(iface.Minor)}
			return &c
		}
	}
	return nil
}

func (t programTarget) InspectCoreData(ctx context.Context, size int64, r io.Reader, packageID string) (protocol.CoreDataInspection, *protocol.APIError) {
	return t.inspectCoreData(ctx, size, r, packageID, "")
}

func (t programTarget) InspectGameCoreData(ctx context.Context, size int64, r io.Reader, packageID, gameID string) (protocol.CoreDataInspection, *protocol.APIError) {
	if !protocol.ValidMediaGameID(gameID) {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library game is invalid", Phase: "request"}
	}
	return t.inspectCoreData(ctx, size, r, packageID, gameID)
}

func (t programTarget) inspectCoreData(ctx context.Context, size int64, r io.Reader, packageID, gameID string) (protocol.CoreDataInspection, *protocol.APIError) {
	if t.service != nil {
		releaseBulk := t.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	uploaded, apiErr := admitLibraryArchive(ctx, size, r, packageID)
	if apiErr != nil {
		return protocol.CoreDataInspection{}, apiErr
	}
	insp := uploaded.Archive.Inspection()
	desc := insp.Descriptor
	pc386 := protocol.DeclaresPc386Machine(desc)
	pcxt := protocol.DeclaresPcxtMachine(desc)
	model := protocol.DeclaresMachineModel(desc)
	pong := hasPongPersistence(desc)
	if (pc386 || pcxt || model) != (gameID != "") {
		return protocol.CoreDataInspection{}, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "core data request does not match the package's record",
			Phase:   "request",
		}
	}
	if !pong && !pc386 && !pcxt && !model {
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   insp.PackageID,
				CoreID:      desc.Core.ID,
				Mode:        "volatile",
				Revision:    protocol.MediaRecordAbsent,
				PaddleSpeed: protocol.PaddleNormal,
			},
			Descriptor: desc,
		}, nil
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.CoreDataInspection{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if fErr := t.service.state.flushPendingPersistenceLocked(ctx); fErr != nil && t.service.state.hasPendingCoreCaptureFor(desc.Core.ID, gameID) {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: fErr.Error(), Phase: "save"}
	}
	switch {
	case pong:
		rec, err := store.ReadCoreData(ctx, desc.Core.ID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   insp.PackageID,
				CoreID:      desc.Core.ID,
				Layout:      descriptorContract(desc, "fes.pong.progress"),
				Mode:        "persistent",
				Revision:    rec.Revision,
				PaddleSpeed: rec.PaddleSpeed,
				BestRally:   rec.BestRally,
			},
			Descriptor: desc,
		}, nil
	case pc386:
		rec, err := store.ReadGameCoreData(ctx, desc.Core.ID, gameID, cg.FesComputerInterfacePc386MachineID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromPc386Words(rec.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID: insp.PackageID,
				CoreID:    desc.Core.ID,
				Layout:    descriptorContract(desc, cg.FesComputerInterfacePc386MachineID),
				Mode:      "persistent",
				Revision:  rec.Revision,
				GameID:    gameID,
				Machine:   &settings,
			},
			Descriptor: desc,
		}, nil
	case model:
		rec, err := store.ReadGameCoreData(ctx, desc.Core.ID, gameID, cg.FesComputerInterfaceMachineModelID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromMachineModelWords(rec.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:    insp.PackageID,
				CoreID:       desc.Core.ID,
				Layout:       descriptorContract(desc, cg.FesComputerInterfaceMachineModelID),
				Mode:         "persistent",
				Revision:     rec.Revision,
				GameID:       gameID,
				MachineModel: &settings,
			},
			Descriptor: desc,
		}, nil
	default: // pcxt
		rec, err := store.ReadGameCoreData(ctx, desc.Core.ID, gameID, cg.FesComputerInterfacePcxtMachineID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromPcxtWords(rec.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   insp.PackageID,
				CoreID:      desc.Core.ID,
				Layout:      descriptorContract(desc, cg.FesComputerInterfacePcxtMachineID),
				Mode:        "persistent",
				Revision:    rec.Revision,
				GameID:      gameID,
				PcxtMachine: &settings,
			},
			Descriptor: desc,
		}, nil
	}
}

func (t programTarget) InspectMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, *protocol.APIError) {
	if !id.Valid() {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "saved media request is invalid", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.MediaRecord{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if fErr := t.service.state.flushPendingPersistenceLocked(ctx); fErr != nil && t.service.state.hasPendingMediaCaptureFor(id) {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: fErr.Error(), Phase: "save"}
	}
	rec, err := store.InspectMediaRecord(ctx, id)
	if err != nil {
		return protocol.MediaRecord{}, apiErrorFromStore(err, "")
	}
	return rec, nil
}

func (t programTarget) ExportMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) ([]byte, *protocol.APIError) {
	if !d.Valid() {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "saved media request is invalid", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return nil, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if fErr := t.service.state.flushPendingPersistenceLocked(ctx); fErr != nil && t.service.state.hasPendingMediaCaptureFor(d.MediaRecordIdentity) {
		return nil, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: fErr.Error(), Phase: "save"}
	}
	data, err := store.ExportMediaRecord(ctx, d)
	if err != nil {
		return nil, apiErrorFromStore(err, "")
	}
	return data, nil
}

func (t programTarget) DiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError) {
	if protocol.ValidateDigest(sha) != nil {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disk image identity is invalid", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.DiskImageStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.ProbeDiskImage(ctx, sha)
	if err != nil {
		return protocol.DiskImageStatus{}, apiErrorFromStore(err, "")
	}
	return st, nil
}

func (t programTarget) SoundFont(ctx context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError) {
	if protocol.ValidateDigest(sha) != nil {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont identity is invalid", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.SoundFontStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.ProbeSoundFont(ctx, sha)
	if err != nil {
		return protocol.SoundFontStatus{}, apiErrorFromStore(err, "")
	}
	return st, nil
}

func (t controllableProgramTarget) UpdateCoreSettings(ctx context.Context, size int64, r io.Reader, update protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError) {
	if !update.Valid() {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core settings request is invalid", Phase: "request"}
	}
	if t.service != nil {
		releaseBulk := t.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	uploaded, apiErr := admitLibraryArchive(ctx, size, r, update.ExpectedPackageID)
	if apiErr != nil {
		return protocol.CoreDataInspection{}, apiErr
	}
	insp := uploaded.Archive.Inspection()
	desc := insp.Descriptor
	pc386 := protocol.DeclaresPc386Machine(desc)
	pcxt := protocol.DeclaresPcxtMachine(desc)
	model := protocol.DeclaresMachineModel(desc)
	pong := hasPongPersistence(desc)
	if (pc386 != (update.Machine != nil)) || (pcxt != (update.PcxtMachine != nil)) || (model != (update.MachineModel != nil)) || ((pc386 || pcxt || model) != (update.GameID != "")) {
		if !pong && !pc386 && !pcxt && !model {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package has no persistent settings record", Phase: "request"}
		}
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core data request does not match the package's record", Phase: "request"}
	}
	if !pong && !pc386 && !pcxt && !model {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package has no persistent settings record", Phase: "request"}
	}

	if t.backend == nil || t.service == nil || t.service.state == nil {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return protocol.CoreDataInspection{}, apiBusyOrLockError(err)
	}
	defer t.backend.operation.Unlock()

	p := t.service.state
	store := p.store
	if store == nil {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "library storage is unavailable"}
	}
	v := t.service.Status()
	if v.Owner != t.owner {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "target runtime is unavailable"}
	}
	if v.State != ProgramReady {
		if !store.Shared() {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "library storage is unavailable while a core is running"}
		}
		if v.Identity.CoreID == desc.Core.ID {
			if update.GameID == "" {
				return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "core settings cannot change while that core is running", Phase: "request"}
			}
			activeGame := p.dataGameID
			if activeGame == "" && p.launchOptions != nil {
				activeGame = p.launchOptions.GameID
			}
			if activeGame == update.GameID {
				return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "game settings cannot change while that game is running", Phase: "request"}
			}
		}
	}

	unlock := p.lockSharedStorage()
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if fErr := p.flushPendingPersistenceLocked(ctx); fErr != nil && p.hasPendingCoreCaptureFor(desc.Core.ID, update.GameID) {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: fErr.Error(), Phase: "save"}
	}
	switch {
	case pong:
		cur, err := store.ReadCoreData(ctx, desc.Core.ID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		if cur.Revision != update.ExpectedRevision {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: packagestore.ErrStaleRevision.Error(), Phase: "request"}
		}
		updated, err := store.WriteCoreData(ctx, desc.Core.ID, update.ExpectedRevision, update.PaddleSpeed, cur.BestRally)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   insp.PackageID,
				CoreID:      desc.Core.ID,
				Layout:      descriptorContract(desc, "fes.pong.progress"),
				Mode:        "persistent",
				Revision:    updated.Revision,
				PaddleSpeed: updated.PaddleSpeed,
				BestRally:   updated.BestRally,
			},
			Descriptor: desc,
		}, nil
	case pc386:
		cur, err := store.ReadGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfacePc386MachineID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		if cur.Revision != update.ExpectedRevision {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: packagestore.ErrStaleRevision.Error(), Phase: "request"}
		}
		merged, err := packagestore.ApplyPc386SettingsWords(cur.Words, *update.Machine)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		updated, err := store.WriteGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfacePc386MachineID, update.ExpectedRevision, merged)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromPc386Words(updated.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID: insp.PackageID,
				CoreID:    desc.Core.ID,
				Layout:    descriptorContract(desc, cg.FesComputerInterfacePc386MachineID),
				Mode:      "persistent",
				Revision:  updated.Revision,
				GameID:    update.GameID,
				Machine:   &settings,
			},
			Descriptor: desc,
		}, nil
	case model:
		cur, err := store.ReadGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfaceMachineModelID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		if cur.Revision != update.ExpectedRevision {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: packagestore.ErrStaleRevision.Error(), Phase: "request"}
		}
		words, err := packagestore.MachineModelWords(*update.MachineModel)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		updated, err := store.WriteGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfaceMachineModelID, update.ExpectedRevision, words)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromMachineModelWords(updated.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:    insp.PackageID,
				CoreID:       desc.Core.ID,
				Layout:       descriptorContract(desc, cg.FesComputerInterfaceMachineModelID),
				Mode:         "persistent",
				Revision:     updated.Revision,
				GameID:       update.GameID,
				MachineModel: &settings,
			},
			Descriptor: desc,
		}, nil
	default: // pcxt
		cur, err := store.ReadGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfacePcxtMachineID)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		if cur.Revision != update.ExpectedRevision {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: packagestore.ErrStaleRevision.Error(), Phase: "request"}
		}
		merged, err := packagestore.ApplyPcxtSettingsWords(cur.Words, *update.PcxtMachine)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		updated, err := store.WriteGameCoreData(ctx, desc.Core.ID, update.GameID, cg.FesComputerInterfacePcxtMachineID, update.ExpectedRevision, merged)
		if err != nil {
			return protocol.CoreDataInspection{}, apiErrorFromStore(err, "")
		}
		settings := packagestore.SettingsFromPcxtWords(updated.Words)
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   insp.PackageID,
				CoreID:      desc.Core.ID,
				Layout:      descriptorContract(desc, cg.FesComputerInterfacePcxtMachineID),
				Mode:        "persistent",
				Revision:    updated.Revision,
				GameID:      update.GameID,
				PcxtMachine: &settings,
			},
			Descriptor: desc,
		}, nil
	}
}

func (t controllableProgramTarget) DiscardMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, *protocol.APIError) {
	if !d.Valid() {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "saved media request is invalid", Phase: "request"}
	}
	if t.backend == nil || t.service == nil || t.service.state == nil {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return protocol.MediaRecord{}, apiBusyOrLockError(err)
	}
	defer t.backend.operation.Unlock()

	p := t.service.state
	store := p.store
	if store == nil {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "library storage is unavailable"}
	}
	v := t.service.Status()
	if v.Owner != t.owner {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "target runtime is unavailable"}
	}
	if v.State != ProgramReady {
		if !store.Shared() {
			return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "library storage is unavailable while a core is running"}
		}
		if v.Identity.CoreID == d.CoreID {
			p.viewMu.Lock()
			units := p.mediaUnits
			p.viewMu.Unlock()
			for u, st := range units {
				if !st.mounted || !st.persistent || st.gameID != d.GameID || st.baseSHA256 != d.BaseMediaID {
					continue
				}
				recordUnit := uint8(0)
				if protocol.PcFloppyUnit(uint8(u)) {
					recordUnit = protocol.PcFloppyRecordUnit
				}
				if recordUnit == d.Unit {
					return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "saved media cannot be discarded while mounted", Phase: "request"}
				}
			}
		}
	}

	unlock := p.lockSharedStorage()
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if fErr := p.flushPendingPersistenceLocked(ctx); fErr != nil && p.hasPendingMediaCaptureFor(d.MediaRecordIdentity) {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: fErr.Error(), Phase: "save"}
	}
	rec, err := store.DiscardMediaRecord(ctx, d)
	if err != nil {
		return protocol.MediaRecord{}, apiErrorFromStore(err, "")
	}
	return rec, nil
}

func (t controllableProgramTarget) StageDiskImage(ctx context.Context, sha string, size int64, body io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	if protocol.ValidateDigest(sha) != nil || !protocol.AdmitStagedDiskImageSize(size) || body == nil {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disk image upload is invalid", Phase: "request"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.DiskImageStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.StageDiskImage(ctx, sha, size, body)
	if err != nil {
		return protocol.DiskImageStatus{}, apiErrorFromStore(err, protocol.DiskImageStorageFullMessage)
	}
	return st, nil
}

func (t controllableProgramTarget) StageSoundFont(ctx context.Context, sha string, size int64, body io.Reader) (protocol.SoundFontStatus, *protocol.APIError) {
	if protocol.ValidateDigest(sha) != nil || !protocol.AdmitSoundFontSize(size) || body == nil {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont upload is invalid", Phase: "request"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.SoundFontStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.StageSoundFont(ctx, sha, size, body)
	if err != nil {
		return protocol.SoundFontStatus{}, apiErrorFromStore(err, protocol.SoundFontStorageFullMessage)
	}
	return st, nil
}

func validateLibraryMachineRequest(m protocol.LibraryMachineBinding) bool {
	if !protocol.ValidMediaGameID(m.GameID) || len(m.Floppies) > 2 {
		return false
	}
	if m.Model3Image != "" {
		return m.Valid()
	}
	if len(m.Floppies) == 2 && m.Floppies[0].Unit == m.Floppies[1].Unit {
		return false
	}
	if m.Disk != nil && protocol.ValidateDigest(m.Disk.SHA256) != nil {
		return false
	}
	if m.CD != nil && protocol.ValidateDigest(m.CD.SHA256) != nil {
		return false
	}
	if m.SoundFont != nil && (!m.SoundFont.Valid() || (m.MidiEnabled != nil && !*m.MidiEnabled)) {
		return false
	}
	if m.Net != nil && !m.Net.Valid() {
		return false
	}
	for _, f := range m.Floppies {
		if !protocol.PcFloppyUnit(f.Unit) || protocol.ValidateDigest(f.SHA256) != nil {
			return false
		}
	}
	return true
}

func (t controllableProgramTarget) LoadLibraryMachineCore(
	ctx context.Context,
	size int64,
	r io.Reader,
	packageID string,
	machine protocol.LibraryMachineBinding,
) (protocol.Status, *protocol.APIError) {
	if !validateLibraryMachineRequest(machine) {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library game or disk binding is invalid", Phase: "request"}
	}
	if t.service != nil {
		releaseBulk := t.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	return t.loadUploaded(ctx, size, r, packageID, true, LibraryLaunchOptions{
		Persistent: true,
		GameID:     machine.GameID,
	}, func(desc corepackage.Descriptor, opts *LibraryLaunchOptions) *protocol.APIError {
		store := t.service.state.store
		if store == nil {
			return &protocol.APIError{Code: protocol.CodeUnavailable, Message: "library storage is unavailable"}
		}
		unlock := t.service.state.lockSharedStorage()
		defer unlock()
		lctx := ctx
		if lctx == nil {
			lctx = context.Background()
		}

		if machine.Disk != nil {
			if !protocol.DeclaresAtaDisk(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare an ATA hard disk", Phase: "request"}
			}
			probe, err := store.ProbeDiskImage(lctx, machine.Disk.SHA256)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			if !probe.Staged {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "hard-disk image is not staged on the kit", Phase: "admission"}
			}
			maxBytes := protocol.AtaDiskMaxBytesFor(desc)
			diskCopy := *machine.Disk
			diskCopy.Size = probe.Size
			if !diskCopy.ValidFor(maxBytes) {
				return protocol.HardDiskRequestErrorFor(maxBytes)
			}
			opts.ATADisk = &StagedATADiskLaunch{
				Path:     store.DiskImagePath(diskCopy.SHA256),
				Size:     diskCopy.Size,
				SHA256:   diskCopy.SHA256,
				Geometry: diskCopy.Geometry,
			}
		}

		if len(machine.Floppies) > 0 {
			if !protocol.DeclaresPcFloppy(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare PC floppy drives", Phase: "request"}
			}
			disks := protocol.DeclaredFloppyDisks(desc)
			seenWritable := make(map[string]struct{})
			floppies := make([]StagedFloppyLaunch, 0, len(machine.Floppies))
			for _, f := range machine.Floppies {
				probe, err := store.ProbeDiskImage(lctx, f.SHA256)
				if err != nil {
					return apiErrorFromStore(err, "")
				}
				if !probe.Staged {
					return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "floppy image is not staged on the kit", Phase: "admission"}
				}
				if !protocol.PcFloppyDriveReads(f.Unit, probe.Size, disks) {
					return protocol.PcFloppySizeError(f.Unit, probe.Size, disks)
				}
				if !f.WriteProtected {
					if _, dup := seenWritable[f.SHA256]; dup {
						return &protocol.APIError{Code: protocol.CodeIncompatibleData, Message: "same floppy cannot be writable in both drives", Phase: "request"}
					}
					seenWritable[f.SHA256] = struct{}{}
				}
				raw, err := store.ReadStagedDiskImage(lctx, f.SHA256, protocol.PcFloppyMaxBytes)
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "floppy image is not staged on the kit", Phase: "admission"}
					}
					if errors.Is(err, packagestore.ErrDigestMismatch) {
						return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedFloppyCorruptMessage, Phase: "admission"}
					}
					return apiErrorFromStore(err, "")
				}
				floppies = append(floppies, StagedFloppyLaunch{
					Unit:           f.Unit,
					Data:           raw,
					BaseMediaID:    f.SHA256,
					WriteProtected: f.WriteProtected,
				})
			}
			opts.Floppies = floppies
		}

		if machine.CD != nil {
			if !protocol.DeclaresAtapiCd(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare ATAPI CD-ROM", Phase: "request"}
			}
			probe, err := store.ProbeDiskImage(lctx, machine.CD.SHA256)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			if !probe.Staged {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "CD image is not staged on the kit", Phase: "admission"}
			}
			if !protocol.AdmitAtapiCdSize(probe.Size) {
				_ = store.RemoveStagedDiskImage(lctx, machine.CD.SHA256)
				return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedCdCorruptMessage, Phase: "admission"}
			}
			verifiedSize, err := store.VerifyStagedDiskImage(lctx, machine.CD.SHA256)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "CD image is not staged on the kit", Phase: "admission"}
				}
				if errors.Is(err, packagestore.ErrDigestMismatch) {
					return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedCdCorruptMessage, Phase: "admission"}
				}
				return apiErrorFromStore(err, "")
			}
			opts.CD = &StagedCDLaunch{
				Path:   store.DiskImagePath(machine.CD.SHA256),
				Size:   verifiedSize,
				SHA256: machine.CD.SHA256,
			}
		}

		if machine.MidiEnabled != nil || machine.SoundFont != nil {
			if !protocol.DeclaresPc386Machine(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare a pc386 machine", Phase: "request"}
			}
			if machine.MidiEnabled != nil && !*machine.MidiEnabled {
				opts.Midi = &StagedMidiLaunch{Enabled: false}
			} else if machine.SoundFont == nil {
				opts.Midi = &StagedMidiLaunch{Enabled: true}
			} else {
				var sf *mpu401.SoundFont
				_, err := store.LoadStagedSoundFont(lctx, machine.SoundFont.SHA256, func(r io.Reader, size int64) error {
					var parseErr error
					sf, parseErr = mpu401.LoadFromReader(r, size, mpu401.DefaultMaxSynthSampleBytes)
					return parseErr
				})
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont is not staged on the kit", Phase: "admission"}
					}
					if errors.Is(err, packagestore.ErrDigestMismatch) {
						return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedSoundFontCorruptMessage, Phase: "admission"}
					}
					return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "load SoundFont: " + err.Error(), Phase: "admission"}
				}
				opts.Midi = &StagedMidiLaunch{Enabled: true, SoundFont: sf}
			}
		}

		if machine.Serial != nil {
			normSerial, serialErr := machine.Serial.Normalized()
			if serialErr != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: serialErr.Error(), Phase: "request"}
			}
			if normSerial.Mode != "off" {
				if !protocol.DeclaresPc386Serial(desc) {
					return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare COM1 serial bridge", Phase: "request"}
				}
				if t.service.state.currentPC386SerialTransport() == nil {
					return &protocol.APIError{Code: protocol.CodeUnavailable, Message: "host network is unavailable for pc386 serial bridge", Phase: "admission"}
				}
				opts.Serial = &normSerial
			}
		}

		if machine.Net != nil {
			normNet, netErr := machine.Net.Normalized()
			if netErr != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: netErr.Error(), Phase: "request"}
			}
			if normNet.Mode != "off" {
				if !protocol.DeclaresPc386Net(desc) {
					return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare paravirt Ethernet", Phase: "request"}
				}
				if t.service.state.currentPC386NetHost() == nil {
					return &protocol.APIError{Code: protocol.CodeUnavailable, Message: "host network is unavailable for pc386 Ethernet", Phase: "admission"}
				}
				opts.Net = &normNet
			}
		}

		if machine.Model3Image != "" {
			if !protocol.DeclaresModel3(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare Sega Model 3 loader", Phase: "request"}
			}
			probe, err := store.ProbeDiskImage(lctx, machine.Model3Image)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			if !probe.Staged {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 image is not staged on the kit", Phase: "admission"}
			}
			if !protocol.AdmitModel3Size(probe.Size) {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 image size is invalid", Phase: "admission"}
			}
			verifiedSize, err := store.VerifyStagedDiskImage(lctx, machine.Model3Image)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 image is not staged on the kit", Phase: "admission"}
				}
				if errors.Is(err, packagestore.ErrDigestMismatch) {
					return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged Model 3 image was corrupt and removed", Phase: "admission"}
				}
				return apiErrorFromStore(err, "")
			}
			ra, _, closer, err := store.OpenStagedDiskImage(lctx, machine.Model3Image)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			hdrBuf := make([]byte, model3.HeaderSize)
			_, readErr := ra.ReadAt(hdrBuf, 0)
			_ = closer.Close()
			if readErr != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "read Model 3 header: " + readErr.Error(), Phase: "admission"}
			}
			hdr, parseErr := model3.ParseHeader(hdrBuf)
			if parseErr != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: parseErr.Error(), Phase: "admission"}
			}
			if int64(model3.HeaderSize)+hdr.PayloadSize() != verifiedSize {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 image payload length does not match header", Phase: "admission"}
			}
			if err := model3loader.ValidateHeader(hdr); err != nil {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: err.Error(), Phase: "admission"}
			}
			opts.Model3 = &StagedModel3Launch{
				Path:   store.DiskImagePath(machine.Model3Image),
				Size:   verifiedSize,
				SHA256: machine.Model3Image,
				Header: hdr,
			}
		} else if protocol.DeclaresModel3(desc) {
			return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 launch requires a staged FESM3R1 image", Phase: "admission"}
		}

		if machine.NDSCard != nil {
			if !protocol.DeclaresNDS(desc) {
				return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "core package does not declare Nintendo DS loader", Phase: "request"}
			}
			card := machine.NDSCard
			if !card.Valid() {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "invalid Nintendo DS card binding", Phase: "request"}
			}
			probe, err := store.ProbeDiskImage(lctx, card.SHA256)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			if !probe.Staged {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "DS card image is not staged on the kit", Phase: "admission"}
			}
			if !protocol.AdmitNDSCardSize(probe.Size) {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "DS card image size is invalid", Phase: "admission"}
			}
			verifiedSize, err := store.VerifyStagedDiskImage(lctx, card.SHA256)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "DS card image is not staged on the kit", Phase: "admission"}
				}
				if errors.Is(err, packagestore.ErrDigestMismatch) {
					return &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged DS card image was corrupt and removed", Phase: "admission"}
				}
				return apiErrorFromStore(err, "")
			}
			ra, _, closer, err := store.OpenStagedDiskImage(lctx, card.SHA256)
			if err != nil {
				return apiErrorFromStore(err, "")
			}
			hdrBuf := make([]byte, cg.FesDe25NdsLoaderCardMinBytes)
			_, readErr := ra.ReadAt(hdrBuf, 0)
			_ = closer.Close()
			if readErr != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "read DS header: " + readErr.Error(), Phase: "admission"}
			}
			if err := ndsloader.ValidateHeader(hdrBuf, verifiedSize); err != nil {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "admission"}
			}
			launch := &StagedNDSLaunch{
				CardPath:   store.DiskImagePath(card.SHA256),
				CardSHA256: card.SHA256,
				CardSize:   verifiedSize,
				SaveBytes:  card.SaveBytes,
			}
			if card.System != (protocol.NDSSystem{}) {
				loadSys := func(sha string, want int64, label string) ([]byte, *protocol.APIError) {
					data, sysErr := store.ReadStagedDiskImage(lctx, sha, want)
					if sysErr != nil {
						if errors.Is(sysErr, fs.ErrNotExist) {
							return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: label + " is not staged on the kit", Phase: "admission"}
						}
						if errors.Is(sysErr, packagestore.ErrDigestMismatch) {
							return nil, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged " + label + " was corrupt and removed", Phase: "admission"}
						}
						return nil, apiErrorFromStore(sysErr, "")
					}
					if int64(len(data)) != want {
						return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: label + " size is invalid", Phase: "admission"}
					}
					return data, nil
				}
				var apiErr *protocol.APIError
				if launch.BIOS7, apiErr = loadSys(card.System.BIOS7, protocol.NDSBIOS7Bytes, "DS ARM7 BIOS"); apiErr != nil {
					return apiErr
				}
				if launch.BIOS9, apiErr = loadSys(card.System.BIOS9, protocol.NDSBIOS9Bytes, "DS ARM9 BIOS"); apiErr != nil {
					return apiErr
				}
				if launch.Firmware, apiErr = loadSys(card.System.Firmware, protocol.NDSFirmwareBytes, "DS firmware"); apiErr != nil {
					return apiErr
				}
			}
			opts.NDS = launch
		} else if protocol.DeclaresNDS(desc) {
			return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "DS launch requires a staged card image", Phase: "admission"}
		}
		return nil
	})
}

func (t controllableProgramTarget) InsertLibraryMedia(ctx context.Context, size int64, r io.Reader, b protocol.LibraryMediaBinding) (protocol.Status, *protocol.APIError) {
	if !b.Valid() || !b.AdmitsSize(size) {
		return t.Status(), protocol.MediaUnitRequestError()
	}
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !b.MediaUnitBinding.Matches(st) {
		return st, protocol.MediaUnitIdentityError()
	}
	if !b.MediaUnitBinding.AcceptsSize(st, size) {
		return st, protocol.MediaUnitRequestError()
	}
	unit, _ := protocol.MediaUnit(st.CorePackage, b.Unit)
	if unit.Interface.ID == cg.FesComputerInterfaceMediaPcFloppyID {
		if disks := protocol.LiveFloppyDisks(st.CorePackage, unit); !protocol.PcFloppyDriveReads(b.Unit, size, disks) {
			return st, protocol.PcFloppySizeError(b.Unit, size, disks)
		}
	}
	data, err := readExactMedia(ctx, size, r)
	if err != nil {
		return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.SwapLibraryMedia(ctx, t.backend.session, b, data)
	}); err != nil {
		if errors.Is(err, packagestore.ErrCorruptData) || errors.Is(err, packagestore.ErrIncompatibleData) || errors.Is(err, packagestore.ErrStaleRevision) {
			return t.Status(), apiErrorFromStore(err, "")
		}
		if errors.Is(err, block.ErrReadOnly) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) SaveMedia(ctx context.Context, b protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	if !b.Valid() {
		return t.Status(), protocol.MediaUnitRequestError()
	}
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	before := t.Status()
	if !b.MatchesForSave(before) {
		return before, protocol.MediaUnitIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		_, _, sErr := t.service.SaveMedia(ctx, t.backend.session, b.Unit)
		return sErr
	}); err != nil {
		if errors.Is(err, ErrProgramSession) {
			return t.Status(), protocol.MediaUnitIdentityError()
		}
		if errors.Is(err, packagestore.ErrCorruptData) || errors.Is(err, packagestore.ErrIncompatibleData) || errors.Is(err, packagestore.ErrStaleRevision) {
			return t.Status(), apiErrorFromStore(err, "")
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeSaveFailed, Message: err.Error(), Phase: "save"}
	}
	after := t.Status()
	if !b.MatchesSaveResult(before, after) {
		return after, &protocol.APIError{Code: protocol.CodeSaveFailed, Message: "saved media result did not advance persistent state", Phase: "save"}
	}
	return after, nil
}

func (t controllableProgramTarget) CaptureZX81Tape(ctx context.Context, packageID string, generation uint64) ([]byte, *protocol.APIError) {
	if protocol.ValidateDigest(packageID) != nil || generation == 0 {
		return nil, protocol.MediaUnitRequestError()
	}
	if t.backend == nil || t.service == nil {
		return nil, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return nil, apiBusyOrLockError(err)
	}
	defer t.backend.operation.Unlock()

	st := t.Status()
	binding := protocol.MediaUnitBinding{PackageID: packageID, Generation: generation, Unit: protocol.Zx81TapeUnit}
	if !binding.Matches(st) {
		return nil, protocol.MediaUnitIdentityError()
	}
	var data []byte
	if err := t.backend.withInputPaused(ctx, func() error {
		var cErr error
		data, cErr = t.service.CaptureZX81Tape(ctx, t.backend.session)
		return cErr
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return nil, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "ZX81 tape capture is unsupported", Phase: "request"}
		}
		if errors.Is(err, ErrProgramSession) {
			return nil, protocol.MediaUnitIdentityError()
		}
		return nil, &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "input"}
	}
	if len(data) != 0 && !protocol.AdmitZx81TapeSize(int64(len(data))) {
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "ZX81 tape capture is the wrong size", Phase: "input"}
	}
	return data, nil
}

func (t controllableProgramTarget) AcknowledgeZX81Tape(ctx context.Context, packageID string, generation uint64) (protocol.Status, *protocol.APIError) {
	if protocol.ValidateDigest(packageID) != nil || generation == 0 {
		return t.Status(), protocol.MediaUnitRequestError()
	}
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	binding := protocol.MediaUnitBinding{PackageID: packageID, Generation: generation, Unit: protocol.Zx81TapeUnit}
	if !binding.Matches(st) {
		return st, protocol.MediaUnitIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.AcknowledgeZX81Tape(ctx, t.backend.session)
	}); err != nil {
		if errors.Is(err, errZX81NoPendingAck) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeSaveFailed, Message: err.Error(), Phase: "save"}
		}
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "ZX81 tape save is unsupported", Phase: "request"}
		}
		if errors.Is(err, ErrProgramSession) {
			return t.Status(), protocol.MediaUnitIdentityError()
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeSaveFailed, Message: err.Error(), Phase: "save"}
	}
	return t.Status(), nil
}
