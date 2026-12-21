package fogcast

import (
	"context"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cdMediaCatalog interface {
	ImportCdMediaStream(context.Context, int64, io.Reader) (catalog.CoreMedia, bool, error)
}

const cdImportRate = 128 << 10

// CdImportBudget scales upload budget linearly at ~128 KiB/s with a 1-minute floor.
func CdImportBudget(size int64) time.Duration {
	return time.Minute + time.Duration(size/cdImportRate)*time.Second
}

// ImportCdMedia stores a raw ATAPI CD-ROM image (2048 bytes to 900 MiB) in the catalog.
func (s *Service) ImportCdMedia(parent context.Context, size int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	store, ok := s.catalog.(cdMediaCatalog)
	if !ok {
		return catalog.CoreMedia{}, false, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if !protocol.AdmitAtapiCdSize(size) {
		return catalog.CoreMedia{}, false, protocol.CdImageRequestError()
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, CdImportBudget(size)))
	defer cancel()
	value, created, err := store.ImportCdMediaStream(ctx, size, body)
	return value, created, mapCoreMediaError(err)
}

// cdSource is a pc386 launch CD staged on the kit by digest.
type cdSource struct {
	cd     protocol.StagedCD
	reader io.ReadCloser
}

func (c *cdSource) Close() error {
	if c == nil || c.reader == nil {
		return nil
	}
	err := c.reader.Close()
	c.reader = nil
	if err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return nil
}

func (s *Service) readLaunchCD(ctx context.Context, slot catalog.SlotMedia) (*cdSource, error) {
	if slot.Role != protocol.CDRole || slot.Unit != protocol.AtapiCdUnit || protocol.ValidateDigest(slot.MediaID) != nil {
		return nil, canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	media, reader, err := store.OpenCoreMedia(ctx, slot.MediaID)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if media.MediaID != slot.MediaID {
		return nil, joinClose(canonicalError(protocol.CodeInternal, nil), reader)
	}
	if !protocol.AdmitAtapiCdSize(media.Size) {
		return nil, joinClose(protocol.CdImageRequestError(), reader)
	}
	return &cdSource{cd: protocol.StagedCD{SHA256: media.MediaID, Size: media.Size}, reader: reader}, nil
}

func stageLaunchCD(ctx context.Context, client machineCoreClient, source *cdSource) error {
	return stageDiskImage(ctx, client, source.cd.SHA256, source.cd.Size, source.reader)
}

func launchCDInserted(status protocol.Status, machine protocol.LibraryMachineBinding) bool {
	if machine.CD == nil {
		return true
	}
	unit, ok := protocol.MediaUnit(status.CorePackage, protocol.AtapiCdUnit)
	return ok && unit.Interface == protocol.AtapiCdInterface() && unit.State == protocol.MediaUnitReady &&
		unit.Persistence == nil
}

func launchCDMissingError() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Phase: "recovery",
		Message: "the kit started the machine without its launch CD; update the kit software"}
}

// InsertPcCd mounts a catalog CD-ROM image in pc386 unit 3 while execution runs.
func (s *Service) InsertPcCd(parent context.Context, b protocol.MediaUnitBinding, gameID, mediaID string) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || b.Unit != protocol.AtapiCdUnit ||
		!protocol.ValidMediaGameID(gameID) || protocol.ValidateDigest(mediaID) != nil {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 600*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	defer release()
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	if entry.PackageID != b.PackageID {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
	}
	info, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(mapCoreMediaError(err))
	}
	defer reader.Close()
	if !protocol.AdmitAtapiCdSize(info.Size) {
		return protocol.Status{}, mediaUnchanged(protocol.CdImageRequestError())
	}
	want := protocol.AtapiCdInterface()
	status, err := s.insertBoundMediaUnitWithInterface(ctx, info.Size, reader, b, nil, &want)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, b), nil
}

// EjectPcCd ejects the disc in pc386 unit 3 if not locked by the guest OS.
func (s *Service) EjectPcCd(parent context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || b.Unit != protocol.AtapiCdUnit {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	ctx, cancel := serviceTimeout(parent, 150*time.Second)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	defer release()
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareMediaUnitClient(ctx, b); err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, units, err := s.mediaUnitTargetLocked(b)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(canonicalRemoteError(err, protocol.CodeMiSTerUnavailable))
	}
	if observed, ok := protocol.MediaUnit(prior.CorePackage, b.Unit); !ok || !b.Matches(prior) || observed.Interface != protocol.AtapiCdInterface() {
		return prior, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	status, err := units.EjectMedia(ctx, b)
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if state, ok := protocol.MediaUnit(status.CorePackage, b.Unit); !b.Matches(status) || !ok || state.State != protocol.MediaUnitEmpty {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainMediaUnitSessionIdentity(status, b), nil
}
