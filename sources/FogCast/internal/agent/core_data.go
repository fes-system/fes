package agent

import (
	"context"
	"io"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

type libraryCoreRuntime interface {
	LoadLibraryCoreOwned(context.Context, context.Context, context.Context, int64, io.Reader, string) (misterruntime.CoreActivation, bool, *protocol.APIError)
}
type coreDataRuntime interface {
	InspectCoreData(context.Context, int64, io.Reader, string) (protocol.CoreDataInspection, *protocol.APIError)
	UpdateCoreSettings(context.Context, int64, io.Reader, protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError)
}

func (c *Coordinator) LoadLibraryCore(ctx context.Context, size int64, body io.Reader, id string) (protocol.Status, *protocol.APIError) {
	return c.loadCore(ctx, size, body, id)
}

type machineCoreRuntime interface {
	LoadLibraryMachineCoreOwned(context.Context, context.Context, context.Context, int64, io.Reader, string, protocol.LibraryMachineBinding) (misterruntime.CoreActivation, bool, *protocol.APIError)
	InspectGameCoreData(context.Context, int64, io.Reader, string, string) (protocol.CoreDataInspection, *protocol.APIError)
}
type diskImageRuntime interface {
	DiskImage(context.Context, string) (protocol.DiskImageStatus, *protocol.APIError)
	StageDiskImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}
type discImageRuntime interface {
	DiscImage(context.Context, string) (protocol.DiskImageStatus, *protocol.APIError)
	StageDiscImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}
type soundFontRuntime interface {
	SoundFont(context.Context, string) (protocol.SoundFontStatus, *protocol.APIError)
	StageSoundFont(context.Context, string, int64, io.Reader) (protocol.SoundFontStatus, *protocol.APIError)
}

// LoadLibraryMachineCore launches a pc386 library game with its staged disk.
func (c *Coordinator) LoadLibraryMachineCore(ctx context.Context, size int64, body io.Reader, id string, machine protocol.LibraryMachineBinding) (protocol.Status, *protocol.APIError) {
	if !protocol.ValidMediaGameID(machine.GameID) {
		return c.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library game is invalid", Phase: "request"}
	}
	return c.loadBoundCore(ctx, size, body, id, &machine)
}

// InspectGameCoreData reads a pc386 library game's machine record.
func (c *Coordinator) InspectGameCoreData(ctx context.Context, size int64, body io.Reader, id, gameID string) (protocol.CoreDataInspection, *protocol.APIError) {
	if !c.beginRead(ctx) {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.endRead()
	runtime, ok := c.runtime.(machineCoreRuntime)
	if !ok {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.InspectGameCoreData(ctx, size, body, id, gameID)
}

// DiskImage reports a staged hard-disk image without changing the kit.
func (c *Coordinator) DiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError) {
	runtime, ok := c.runtime.(diskImageRuntime)
	if !ok {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.DiskImage(ctx, sha)
}

// StageDiskImage writes a hard-disk image; it runs as a target transition so
// it never overlaps a launch reading the staged images.
func (c *Coordinator) StageDiskImage(ctx context.Context, sha string, size int64, body io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	if !c.beginContext(ctx) {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(diskImageRuntime)
	if !ok {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.StageDiskImage(ctx, sha, size, body)
}

// DiscImage reports a staged game disc by its source without changing the kit.
func (c *Coordinator) DiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, *protocol.APIError) {
	runtime, ok := c.runtime.(discImageRuntime)
	if !ok {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.DiscImage(ctx, source)
}

// StageDiscImage writes a game disc; like StageDiskImage it is a target
// transition.
func (c *Coordinator) StageDiscImage(ctx context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	if !c.beginContext(ctx) {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(discImageRuntime)
	if !ok {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.StageDiscImage(ctx, source, size, body)
}

// SoundFont reports a staged SoundFont without changing the kit.
func (c *Coordinator) SoundFont(ctx context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError) {
	runtime, ok := c.runtime.(soundFontRuntime)
	if !ok {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.SoundFont(ctx, sha)
}

// StageSoundFont writes a SoundFont; serialized as a target transition so it
// never overlaps a launch reading staged SoundFonts.
func (c *Coordinator) StageSoundFont(ctx context.Context, sha string, size int64, body io.Reader) (protocol.SoundFontStatus, *protocol.APIError) {
	if !c.beginContext(ctx) {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(soundFontRuntime)
	if !ok {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.StageSoundFont(ctx, sha, size, body)
}
func (c *Coordinator) InspectCoreData(ctx context.Context, size int64, body io.Reader, id string) (protocol.CoreDataInspection, *protocol.APIError) {
	return c.coreData(ctx, size, body, id, nil)
}
func (c *Coordinator) UpdateCoreSettings(ctx context.Context, size int64, body io.Reader, u protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError) {
	return c.coreData(ctx, size, body, u.ExpectedPackageID, &u)
}
func (c *Coordinator) coreData(ctx context.Context, size int64, body io.Reader, id string, u *protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError) {
	if u == nil {
		if !c.beginRead(ctx) {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
		}
		defer c.endRead()
	} else {
		if !c.beginContext(ctx) {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
		}
		defer c.end()
	}
	runtime, ok := c.runtime.(coreDataRuntime)
	if !ok {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	if u == nil {
		return runtime.InspectCoreData(ctx, size, body, id)
	}
	status := c.Status()
	if status.State == protocol.StateFailed || status.Recovery != "" {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "target recovery must finish before changing settings"}
	}
	return runtime.UpdateCoreSettings(ctx, size, body, *u)
}

type composedCoreRuntime interface {
	LoadComposedCoreOwned(context.Context, context.Context, context.Context, int64, io.Reader, string) (misterruntime.CoreActivation, bool, *protocol.APIError)
}

func (c *Coordinator) LoadComposedCore(ctx context.Context, size int64, body io.Reader, id string) (protocol.Status, *protocol.APIError) {
	return c.loadCore(ctx, size, body, id, true)
}

type mediaRecordRuntime interface {
	InspectMediaRecord(context.Context, protocol.MediaRecordIdentity) (protocol.MediaRecord, *protocol.APIError)
	DiscardMediaRecord(context.Context, protocol.MediaRecordDiscard) (protocol.MediaRecord, *protocol.APIError)
	ExportMediaRecord(context.Context, protocol.MediaRecordDiscard) ([]byte, *protocol.APIError)
}

// ExportMediaRecord returns one library disk's saved image without changing
// it. A running core's last saved image can be read.
func (c *Coordinator) ExportMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) ([]byte, *protocol.APIError) {
	if !c.beginRead(ctx) {
		return nil, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.endRead()
	runtime, ok := c.runtime.(mediaRecordRuntime)
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.ExportMediaRecord(ctx, d)
}

// InspectMediaRecord reports what is saved for one library disk without taking
// the launch/stop transition slot. Transitions wait briefly for an active read
// to finish so shelf polling never rejects a Stop or Launch with BUSY.
func (c *Coordinator) InspectMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, *protocol.APIError) {
	if !c.beginRead(ctx) {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.endRead()
	runtime, ok := c.runtime.(mediaRecordRuntime)
	if !ok {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	return runtime.InspectMediaRecord(ctx, id)
}

// DiscardMediaRecord removes one library disk's saved record. A transition
// keeps a launch from binding the record while it is removed.
func (c *Coordinator) DiscardMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, *protocol.APIError) {
	if !c.beginContext(ctx) {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	runtime, ok := c.runtime.(mediaRecordRuntime)
	if !ok {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	status := c.Status()
	if status.State == protocol.StateFailed || status.Recovery != "" {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "target recovery must finish before discarding saved media"}
	}
	return runtime.DiscardMediaRecord(ctx, d)
}
