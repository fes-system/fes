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
	unit, _ := protocol.MediaUnit(prior.CorePackage, b.Unit)
	if unit.Interface == protocol.PcFloppyInterface() {
		// Which formats a floppy drive reads is the running machine's.
		if err := validatePcFloppyUnitSize(b.Unit, size, protocol.LiveFloppyDisks(prior.CorePackage, unit)); err != nil {
			return prior, mediaUnchanged(err)
		}
	}
	if !b.AcceptsSize(prior, size) {
		return prior, mediaUnchanged(protocol.MediaUnitRequestError())
	}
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

// replaceComputerUnitLocked dispatches a live media insert strictly by the
// runtime's observed interface for observed.Unit. The file extension only
// selects the admitted image format or converter within that interface.
// Caller holds lifecycle admission.
func (s *Service) replaceComputerUnitLocked(ctx, owner context.Context, prior protocol.Status, observed protocol.MediaUnitStatus, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	unit := protocol.MediaUnitBinding{
		PackageID: b.PackageID, Generation: b.Generation, Unit: observed.Unit,
		Target: b.Target, TargetID: b.TargetID,
	}
	if !unit.Matches(prior) {
		return prior, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	var (
		want      protocol.RuntimeContract
		expected  *protocol.RuntimeContract
		admitName func(string) bool
		admitSize func(int64) bool
		reqErr    func() *protocol.APIError
		convert   func(corepackage.Descriptor, io.ReadCloser, int64) (int64, io.Reader, error)
	)
	switch observed.Interface {
	case protocol.Apple2FloppyInterface():
		want = protocol.Apple2FloppyInterface()
		expected = &want
		admitName = protocol.AdmitDiskMediaName
		admitSize = func(sz int64) bool { return sz == protocol.Apple2FloppyBytes }
		reqErr = protocol.DiskMediaRequestError
	case protocol.C64TapeInterface():
		want = protocol.C64TapeInterface()
		expected = &want
		admitName = func(n string) bool { return n == "" || protocol.AdmitC64TapeName(n) }
		admitSize = protocol.AdmitC64TapeSize
		reqErr = protocol.C64TapeRequestError
		convert = func(_ corepackage.Descriptor, reader io.ReadCloser, sz int64) (int64, io.Reader, error) {
			tap, err := readC64Tape(reader, sz)
			return int64(len(tap)), bytes.NewReader(tap), err
		}
	case protocol.C64DiskInterface():
		want = protocol.C64DiskInterface()
		expected = &want
		admitName = protocol.AdmitC64DiskName
		admitSize = func(sz int64) bool { return sz == protocol.C64DiskBytes }
		reqErr = protocol.DiskMediaRequestError
	case protocol.AtariStFloppyInterface():
		want = protocol.AtariStFloppyInterface()
		expected = &want
		admitName = protocol.AdmitAtariStFloppyName
		admitSize = protocol.AdmitAtariStFloppySize
		reqErr = protocol.DiskMediaRequestError
	case protocol.PcxtFloppyInterface():
		want = protocol.PcxtFloppyInterface()
		expected = &want
		admitName = protocol.AdmitPcxtFloppyName
		admitSize = func(sz int64) bool { return sz == protocol.PcxtFloppyBytes }
		reqErr = protocol.DiskMediaRequestError
	case protocol.Zx81TapeInterface():
		want = protocol.Zx81TapeInterface()
		expected = &want
		admitName = protocol.AdmitZx81FamilyTapeName
		admitSize = protocol.AdmitZx81TapeSize
		reqErr = protocol.LiveMediaRequestError
	case protocol.SpectrumTapeInterface():
		want = protocol.SpectrumTapeInterface()
		expected = &want
		admitName = func(n string) bool { return n == "" || protocol.AdmitSpectrumCassetteName(n) }
		admitSize = protocol.AdmitSpectrumTapeSize
		reqErr = protocol.CassetteMediaRequestError
		convert = func(desc corepackage.Descriptor, reader io.ReadCloser, sz int64) (int64, io.Reader, error) {
			stream, err := spectrumCassetteStream(desc, name, reader, sz)
			if err != nil {
				return 0, nil, err
			}
			return int64(len(stream)), bytes.NewReader(stream), nil
		}
	case protocol.SpectrumDiskInterface():
		want = protocol.SpectrumDiskInterface()
		expected = &want
		admitName = protocol.AdmitSpectrumDiskName
		admitSize = protocol.AdmitSpectrumDiskSize
		reqErr = protocol.SpectrumDiskRequestError
		convert = func(desc corepackage.Descriptor, reader io.ReadCloser, sz int64) (int64, io.Reader, error) {
			if err := s.liveDiskModel(ctx, desc, unit, name); err != nil {
				_ = reader.Close()
				return 0, nil, err
			}
			image, err := spectrumDiskImage(reader, sz, protocol.SpectrumDiskSystems(desc), false)
			if err != nil {
				return 0, nil, err
			}
			return int64(len(image)), bytes.NewReader(image), nil
		}
	default:
		return prior, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	if !admitName(name) {
		return prior, mediaUnchanged(reqErr())
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return prior, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return prior, mediaUnchanged(mapCoreMediaError(err))
	}
	if !admitSize(info.Size) {
		return prior, mediaUnchanged(reqErr())
	}
	var desc corepackage.Descriptor
	if convert != nil {
		inspection, err := s.installedCoreInspection(ctx, b.PackageID)
		if err != nil {
			return prior, mediaUnchanged(err)
		}
		desc = inspection.Descriptor
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return prior, mediaUnchanged(mapCoreMediaError(err))
	}
	if opened != info {
		_ = reader.Close()
		return prior, mediaUnchanged(canonicalError(protocol.CodeInternal, nil))
	}
	payloadSize := info.Size
	var payload io.Reader = reader
	if convert != nil {
		payloadSize, payload, err = convert(desc, reader, info.Size)
		if err != nil {
			return prior, mediaUnchanged(err)
		}
	} else {
		defer reader.Close()
	}
	status, err := s.insertBoundMediaUnitWithInterface(ctx, payloadSize, payload, unit, nil, expected, owner)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, unit), nil
}
