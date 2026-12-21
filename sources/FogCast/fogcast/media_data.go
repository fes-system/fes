package fogcast

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// mediaUnchanged marks a library-insert failure that returned before the
// target was asked to take the disk. The host keeps the confirmed filename.
func mediaUnchanged(err error) error {
	if err == nil {
		return nil
	}
	var api *protocol.APIError
	if errors.As(err, &api) && api != nil {
		if api.NoChange {
			return err
		}
		copy := *api
		copy.NoChange = true
		copy.Cause = err
		return &copy
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &protocol.APIError{
			Cause: err, Code: protocol.CodeBusy,
			Message: "another launch or stop transition is running", Phase: "admission", NoChange: true,
		}
	}
	return &protocol.APIError{
		Cause: err, Code: protocol.CodeInternal,
		Message: "FogCast operation failed internally", Phase: "admission", NoChange: true,
	}
}

type mediaDataClient interface {
	InsertLibraryMedia(context.Context, int64, io.Reader, protocol.LibraryMediaBinding) (protocol.Status, error)
	SaveMedia(context.Context, protocol.MediaUnitBinding) (protocol.Status, error)
}

// InsertLibraryDisk restores the runtime's durable disk for this explicit
// library identity; it never changes the catalog's imported base blob.
func (s *Service) InsertLibraryDisk(parent context.Context, b protocol.LibraryMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 450*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	defer release()
	entry, err := s.CoreEntry(ctx, b.GameID)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	// Unit 0 takes any disk of the title's set; each keeps its own saved
	// record. pc386's A: and B: take any floppy image in the library, so a
	// hard-disk entry can boot install floppies; its record is keyed by this
	// title's game and the floppy's own image, and the drive checks its size.
	// Units A: and B: exist only on a machine that declares fes.media.pc-floppy,
	// which the insert checks against the active package, whatever its core id.
	if protocol.PcFloppyUnit(b.Unit) {
		if entry.PackageID != b.PackageID {
			return protocol.Status{}, mediaUnchanged(protocol.MediaUnitIdentityError())
		}
	} else if slot, ok := entry.Slot(b.Unit); !ok || entry.PackageID != b.PackageID || slot.Role != protocol.DiskRole || (slot.MediaID != b.BaseMediaID && !slices.Contains(catalog.SetMediaIDs(slot.More), b.BaseMediaID)) {
		return protocol.Status{}, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
	}
	info, reader, err := store.OpenCoreMedia(ctx, b.BaseMediaID)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(mapCoreMediaError(err))
	}
	defer reader.Close()
	if protocol.PcFloppyUnit(b.Unit) && !b.AdmitsSize(info.Size) {
		return protocol.Status{}, mediaUnchanged(protocol.PcFloppySizeError(b.Unit, info.Size))
	}
	if !b.AdmitsSize(info.Size) {
		return protocol.Status{}, mediaUnchanged(protocol.DiskMediaRequestError())
	}
	status, err := s.insertBoundMediaUnitLocked(ctx, info.Size, reader, b.MediaUnitBinding, &b)
	if err != nil {
		return status, err
	}
	return s.retainMediaUnitSessionIdentity(status, b.MediaUnitBinding), nil
}
func (s *Service) SaveMedia(parent context.Context, b protocol.MediaUnitBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" {
		return protocol.Status{}, protocol.MediaUnitRequestError()
	}
	ctx, cancel := serviceTimeout(parent, 150*time.Second)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	if err = s.prepareMediaUnitClient(ctx, b); err != nil {
		return protocol.Status{}, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, _, err := s.mediaUnitTargetLocked(b)
	if err != nil {
		return protocol.Status{}, err
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return prior, preserveCorePackageError(err)
	}
	if !b.MatchesForSave(prior) {
		return prior, protocol.MediaUnitIdentityError()
	}
	unit, ok := protocol.MediaUnit(prior.CorePackage, b.Unit)
	if !ok || unit.Persistence == nil {
		return prior, protocol.MediaUnitRequestError()
	}
	saver, ok := client.(mediaDataClient)
	if !ok {
		return prior, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	status, err := saver.SaveMedia(ctx, b)
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if !b.MatchesSaveResult(prior, status) {
		return status, protocol.MediaUnitIdentityError()
	}
	return s.retainMediaUnitSessionIdentity(status, b), nil
}
