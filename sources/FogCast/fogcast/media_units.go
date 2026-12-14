package fogcast

import (
	"bytes"
	"context"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"

	"github.com/fes-system/fes/sources/software/protocol"
)

// mediaUnitClient carries fes.computer removable media to the bound target.
// The target stages the bytes and makes one runtime insert_media or
// eject_media call; the machine keeps running throughout.
type savedMediaUnitClient interface {
	InsertMediaWithSave(context.Context, int64, io.Reader, protocol.MediaUnitBinding) (protocol.Status, error)
	EjectMediaWithSave(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

type mediaUnitClient interface {
	InsertMedia(context.Context, int64, io.Reader, protocol.MediaUnitBinding) (protocol.Status, error)
	EjectMedia(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

// prepareMediaUnitClient rejects a pending package recovery and checks the
// bound target before media delivery. Caller holds lifecycle admission.
func (s *Service) prepareMediaUnitClient(ctx context.Context, b protocol.MediaUnitBinding) error {
	s.executionMu.Lock()
	blocked := s.plays[b.Target].packageRejection != nil
	s.executionMu.Unlock()
	if blocked {
		return protocol.MediaUnitIdentityError()
	}
	ctx = WithSessionTarget(ctx, b.Target)
	if s.protocolAdmissionEnabled() {
		if _, err := s.refreshTargetAdmission(ctx); err != nil {
			return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	return s.incompatibleSessionTargetError(ctx)
}

func (s *Service) mediaUnitTargetLocked(b protocol.MediaUnitBinding) (serviceClient, mediaUnitClient, error) {
	target := b.Target
	if target != b.Target || targetByName(s.targets, target).TargetID != b.TargetID {
		return nil, nil, protocol.MediaUnitIdentityError()
	}
	client := s.targetClients[target]
	ok := client != nil
	if !ok {
		return nil, nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	loader, ok := client.(mediaUnitClient)
	if !ok {
		return nil, nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return client, loader, nil
}

// insertMediaUnitLocked delivers one exact image into a declared unit of the
// active fes.computer generation. Size limits come from the unit the runtime
// reports. A lost reply is never replayed. Caller holds lifecycle admission.
func (s *Service) insertMediaUnitLocked(ctx context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding) (protocol.Status, error) {
	return s.insertBoundMediaUnitLocked(ctx, size, body, b, nil)
}
func (s *Service) insertBoundMediaUnitLocked(ctx context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding, library *protocol.LibraryMediaBinding, owners ...context.Context) (protocol.Status, error) {
	return s.insertBoundMediaUnitWithInterface(ctx, size, body, b, library, nil, owners...)
}

// A named image must match the active unit's format, not merely its size:
// a 360 KiB ST image and an XT floppy have the same byte count.
func (s *Service) insertBoundMediaUnitWithInterface(ctx context.Context, size int64, body io.Reader, b protocol.MediaUnitBinding, library *protocol.LibraryMediaBinding, expected *protocol.RuntimeContract, owners ...context.Context) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || body == nil {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareMediaUnitClient(ctx, b); err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, loader, err := s.mediaUnitTargetLocked(b)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(canonicalRemoteError(err, protocol.CodeMiSTerUnavailable))
	}
	if !b.Matches(prior) {
		return prior, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	if !b.AcceptsSize(prior, size) {
		return prior, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	unit, _ := protocol.MediaUnit(prior.CorePackage, b.Unit)
	if expected != nil && unit.Interface != *expected {
		return prior, mediaUnchanged(protocol.DiskMediaRequestError())
	}
	if unit.Interface == protocol.AtariStFloppyInterface() && size != protocol.AtariStFloppyBytes {
		data, err := io.ReadAll(io.LimitReader(body, size+1))
		if err != nil || int64(len(data)) != size || !corepackage.ValidAtariStBase(data, protocol.AtariStFloppyGeometryCapable(prior.CorePackage)) {
			return prior, mediaUnchanged(protocol.DiskMediaRequestError())
		}
		body = bytes.NewReader(data)
	}
	if protocol.MediaDataBound(prior.CorePackage) {
		owner := ctx
		if len(owners) > 0 {
			owner = owners[0]
		}
		operation, cancel := serviceTimeout(owner, 450*time.Second)
		defer cancel()
		ctx = operation
	}
	var status protocol.Status
	if library != nil {
		durable, ok := client.(mediaDataClient)
		if !ok {
			return prior, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
		}
		status, err = durable.InsertLibraryMedia(ctx, size, body, *library)
	} else {
		if bound, ok := client.(savedMediaUnitClient); ok && protocol.MediaDataBound(prior.CorePackage) {
			status, err = bound.InsertMediaWithSave(ctx, size, body, b)
		} else {
			status, err = loader.InsertMedia(ctx, size, body, b)
		}
	}
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if unit, ok := protocol.MediaUnit(status.CorePackage, b.Unit); !b.Matches(status) || !ok || unit.State != protocol.MediaUnitReady {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return status, nil
}

// retainMediaUnitSessionIdentity restores the host library association the
// target status cannot carry.
func (s *Service) retainMediaUnitSessionIdentity(status protocol.Status, b protocol.MediaUnitBinding) protocol.Status {
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	if play := s.plays[b.Target]; play.packageID == b.PackageID && play.packageGeneration == b.Generation && play.gameID != "" {
		status.GameID = stringPtr(play.gameID)
		status.System = systemPtr(play.system)
	}
	return status
}

// diskUnitBinding binds a supported disk image to its declared media unit.
func diskUnitBinding(name string, b protocol.DevelopmentMediaBinding) protocol.MediaUnitBinding {
	unit := protocol.Apple2FloppyUnit
	if protocol.AdmitC64DiskName(name) {
		unit = protocol.C64DiskUnit
	} else if protocol.AdmitAtariStFloppyName(name) {
		unit = protocol.AtariStFloppyUnit
	} else if protocol.AdmitPcxtFloppyName(name) {
		unit = protocol.PcxtFloppyUnit
	}
	return protocol.MediaUnitBinding{PackageID: b.PackageID, Generation: b.Generation, Unit: unit, Target: b.Target, TargetID: b.TargetID}
}

func diskImageBytes(name string) (int64, bool) {
	switch {
	case protocol.AdmitDiskMediaName(name):
		return protocol.Apple2FloppyBytes, true
	case protocol.AdmitC64DiskName(name):
		return protocol.C64DiskBytes, true
	case protocol.AdmitAtariStFloppyName(name):
		return protocol.AtariStFloppyBytes, true
	case protocol.AdmitPcxtFloppyName(name):
		return protocol.PcxtFloppyBytes, true
	default:
		return 0, false
	}
}

func diskImageInterface(name string) (protocol.RuntimeContract, bool) {
	switch {
	case protocol.AdmitDiskMediaName(name):
		return protocol.Apple2FloppyInterface(), true
	case protocol.AdmitC64DiskName(name):
		return protocol.C64DiskInterface(), true
	case protocol.AdmitAtariStFloppyName(name):
		return protocol.AtariStFloppyInterface(), true
	case protocol.AdmitPcxtFloppyName(name):
		return protocol.PcxtFloppyInterface(), true
	default:
		return protocol.RuntimeContract{}, false
	}
}

func cassetteUnitBinding(b protocol.DevelopmentMediaBinding) protocol.MediaUnitBinding {
	return protocol.MediaUnitBinding{PackageID: b.PackageID, Generation: b.Generation, Unit: protocol.SpectrumTapeUnit, Target: b.Target, TargetID: b.TargetID}
}

func spectrumDiskUnitBinding(b protocol.DevelopmentMediaBinding) protocol.MediaUnitBinding {
	return protocol.MediaUnitBinding{PackageID: b.PackageID, Generation: b.Generation, Unit: protocol.SpectrumDiskUnit, Target: b.Target, TargetID: b.TargetID}
}

func zx81TapeUnitBinding(b protocol.DevelopmentMediaBinding) protocol.MediaUnitBinding {
	return protocol.MediaUnitBinding{PackageID: b.PackageID, Generation: b.Generation, Unit: protocol.Zx81TapeUnit, Target: b.Target, TargetID: b.TargetID}
}

// replaceLiveDisk inserts a household disk image into the running machine.
func (s *Service) replaceLiveDisk(parent context.Context, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	size, named := diskImageBytes(name)
	want, known := diskImageInterface(name)
	if !b.Valid() || b.Target == "" || protocol.ValidateDigest(mediaID) != nil || !named || !known {
		return protocol.Status{}, protocol.DiskMediaRequestError()
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 150*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if info.Size != size && !(protocol.AdmitAtariStFloppyName(name) && protocol.AdmitAtariStFloppySize(info.Size)) {
		return protocol.Status{}, protocol.DiskMediaRequestError()
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	defer reader.Close()
	if opened != info {
		return protocol.Status{}, canonicalError(protocol.CodeInternal, nil)
	}
	unit := diskUnitBinding(name, b)
	status, err := s.insertBoundMediaUnitWithInterface(ctx, info.Size, reader, unit, nil, &want, parent)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, unit), nil
}

// zx81TapeUnitActive reports an active fes.media.zx81-tape unit. Other .p
// sessions stay on the legacy blob mailbox.
func (s *Service) zx81TapeUnitActive(ctx context.Context, b protocol.DevelopmentMediaBinding) (bool, error) {
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(ctx, b); err != nil {
		return false, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return false, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return false, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	unit, ok := protocol.MediaUnit(prior.CorePackage, protocol.Zx81TapeUnit)
	return ok && unit.Interface == protocol.Zx81TapeInterface(), nil
}

// replaceLiveZx81TapeLocked inserts a .p image into the running ZX81 unit.
// Caller holds lifecycle admission.
func (s *Service) replaceLiveZx81TapeLocked(ctx context.Context, mediaID string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if !protocol.AdmitZx81TapeSize(info.Size) {
		return protocol.Status{}, protocol.LiveMediaRequestError()
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	defer reader.Close()
	if opened != info {
		return protocol.Status{}, canonicalError(protocol.CodeInternal, nil)
	}
	unit := zx81TapeUnitBinding(b)
	status, err := s.insertMediaUnitLocked(ctx, info.Size, reader, unit)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, unit), nil
}

// replaceLiveSpectrumDisk inserts a .trd or .scl image into the running
// machine's TR-DOS drive, or a .dsk into its +3 drive, converted to the
// unit's raw track image without the boot flag, so the running software sees
// a changed disk.
func (s *Service) replaceLiveSpectrumDisk(parent context.Context, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || protocol.ValidateDigest(mediaID) != nil || !protocol.AdmitSpectrumDiskName(name) {
		return protocol.Status{}, protocol.SpectrumDiskRequestError()
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 150*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if !protocol.AdmitSpectrumDiskSize(info.Size) {
		return protocol.Status{}, protocol.SpectrumDiskRequestError()
	}
	inspection, err := s.installedCoreInspection(ctx, b.PackageID)
	if err != nil {
		return protocol.Status{}, err
	}
	system, ok := protocol.SpectrumDiskSystem(inspection.Descriptor)
	if !ok || !system.Admit(name) {
		return protocol.Status{}, protocol.SpectrumDiskRequestError()
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if opened != info {
		reader.Close()
		return protocol.Status{}, canonicalError(protocol.CodeInternal, nil)
	}
	image, err := spectrumDiskImage(reader, info.Size, system, false)
	if err != nil {
		return protocol.Status{}, err
	}
	unit := spectrumDiskUnitBinding(b)
	status, err := s.insertMediaUnitLocked(ctx, int64(len(image)), bytes.NewReader(image), unit)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, unit), nil
}

// replaceLiveCassette inserts a Spectrum tape image into the running
// Spectrum, converted to the unit's PZX stream, or a snapshot the package
// runs, converted to its restore stream.
func (s *Service) replaceLiveCassette(parent context.Context, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || protocol.ValidateDigest(mediaID) != nil || name != "" && !protocol.AdmitSpectrumCassetteName(name) {
		return protocol.Status{}, protocol.CassetteMediaRequestError()
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 150*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if !protocol.AdmitSpectrumTapeSize(info.Size) {
		return protocol.Status{}, protocol.CassetteMediaRequestError()
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mapCoreMediaError(err)
	}
	if opened != info {
		reader.Close()
		return protocol.Status{}, canonicalError(protocol.CodeInternal, nil)
	}
	inspection, err := s.installedCoreInspection(ctx, b.PackageID)
	if err != nil {
		reader.Close()
		return protocol.Status{}, err
	}
	stream, err := spectrumCassetteStream(inspection.Descriptor, name, reader, info.Size)
	if err != nil {
		return protocol.Status{}, err
	}
	unit := cassetteUnitBinding(b)
	status, err := s.insertMediaUnitLocked(ctx, int64(len(stream)), bytes.NewReader(stream), unit)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, unit), nil
}
