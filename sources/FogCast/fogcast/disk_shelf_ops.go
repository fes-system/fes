package fogcast

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

type shelfDisk struct {
	family shelfFamily
	entry  catalog.CoreEntry
	made   bool
	kit    shelfKit
	status protocol.Status
	record protocol.MediaRecord
}

// Caller holds lifecycle admission. A disk in the drive is refused: its
// saved record is older than what the running computer holds.
func (s *Service) shelfDiskLocked(ctx context.Context, family shelfFamily, gameID string) (shelfDisk, error) {
	marks, ok := s.catalog.(shelfDiskCatalog)
	if !ok {
		return shelfDisk{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil {
		return shelfDisk{}, err
	}
	entry = s.shelfEntry(family.drive, entry)
	id := family.identity(entry)
	if !family.holds(entry) || !id.Valid() {
		return shelfDisk{}, errShelfDisk
	}
	made, err := marks.ShelfDisks(ctx, family.coreID)
	if err != nil {
		return shelfDisk{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	kit, err := s.shelfKit(ctx)
	if err != nil {
		return shelfDisk{}, err
	}
	status, err := kit.client.Status(ctx)
	if err != nil {
		return shelfDisk{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if s.hostPlaysGame(gameID) || statusHoldsDisk(status, gameID) {
		return shelfDisk{}, errShelfInDrive
	}
	record, err := kit.records.InspectMediaRecord(ctx, id)
	if err != nil {
		return shelfDisk{}, canonicalCoreDataError(err)
	}
	_, isMade := made[gameID]
	return shelfDisk{family: family, entry: entry, made: isMade, kit: kit, status: status, record: record}, nil
}

func (d shelfDisk) view(size int64) ShelfDisk {
	kept, revision := shelfKept(d.record)
	slot, _ := d.entry.Slot(d.family.unit)
	return ShelfDisk{
		GameID: d.entry.GameID, Title: d.entry.Title, PackageID: d.entry.PackageID, MediaID: slot.MediaID,
		Size: size, Made: d.made, Kept: kept, KeptRevision: revision,
	}
}

// revisionMatches holds a caller to the saved record it was shown. An
// empty expectation means the kit had saved nothing.
func (d shelfDisk) revisionMatches(expected string) bool {
	if d.record.State == protocol.MediaRecordAbsent {
		return expected == ""
	}
	return expected == d.record.Revision
}

// Caller holds lifecycle admission. The copy is a new library disk whose
// imported image is the source as it stands: its saved changes when it has
// any, otherwise the image it was made from.
func (s *Service) copyShelfDiskLocked(ctx context.Context, source shelfDisk, title string) (ShelfDisk, error) {
	if err := s.shelfNameFree(ctx, source.family.coreID, title); err != nil {
		return ShelfDisk{}, err
	}
	slot, _ := source.entry.Slot(source.family.unit)
	mediaID := slot.MediaID
	switch {
	case source.record.State == protocol.MediaRecordCorrupt:
		return ShelfDisk{}, errShelfDamaged
	case source.record.State == protocol.MediaRecordPresent && source.record.Changed:
		image, err := source.kit.records.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{
			MediaRecordIdentity: source.family.identity(source.entry), ExpectedRevision: source.record.Revision,
		})
		if err != nil {
			return ShelfDisk{}, canonicalCoreDataError(err)
		}
		media, _, err := s.ImportCoreMedia(ctx, int64(len(image)), bytes.NewReader(image))
		if err != nil {
			return ShelfDisk{}, err
		}
		mediaID = media.MediaID
	}
	// A title removed from the library leaves its saved changes on the kit.
	// The same name and image would pick them up, so a copy starts by
	// clearing what an earlier disk of that name left behind.
	newID, err := s.localCoreEntryID(ctx, title, source.entry.CoreID, source.entry.PackageID)
	if err != nil {
		return ShelfDisk{}, mapCoreEntryError(err)
	}
	stale := protocol.MediaRecordIdentity{CoreID: source.entry.CoreID, GameID: newID, BaseMediaID: mediaID, Unit: source.family.unit}
	if !stale.Valid() {
		return ShelfDisk{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	left, err := source.kit.records.InspectMediaRecord(ctx, stale)
	if err != nil {
		return ShelfDisk{}, canonicalCoreDataError(err)
	}
	if left.State != protocol.MediaRecordAbsent {
		if _, err := source.kit.records.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: stale, ExpectedRevision: left.Revision}); err != nil {
			return ShelfDisk{}, canonicalCoreDataError(err)
		}
	}
	entry, err := s.addShelfDiskLocked(ctx, title, source.entry.PackageID, coreEntryInputs{slots: shelfSlots(mediaID)})
	if err != nil {
		return ShelfDisk{}, err
	}
	slot, _ = entry.Slot(source.family.unit)
	media, err := s.CoreMedia(ctx, slot.MediaID)
	if err != nil {
		return ShelfDisk{}, err
	}
	return ShelfDisk{
		GameID: entry.GameID, Title: entry.Title, PackageID: entry.PackageID, MediaID: slot.MediaID,
		Size: media.Size, Made: true, Kept: ShelfKeptNone,
	}, nil
}

// deletableShelfDisk asks, before anything changes, what deleting the disk
// will need: an entry the library can remove, and an idle kit when there is
// a saved record to discard.
func (s *Service) deletableShelfDisk(ctx context.Context, disk shelfDisk) error {
	if _, ok := s.catalog.(removableCoreEntryCatalog); !ok || s.users == nil {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if err := s.checkRemovalTargets(ctx, disk.entry.GameID); err != nil {
		return err
	}
	if disk.record.State != protocol.MediaRecordAbsent && disk.status.State != protocol.StateIdle {
		return errShelfKitRunning
	}
	return nil
}

// Caller holds lifecycle admission. The kit's saved changes go first: an
// entry removed while they remain would leave them where nothing reaches.
func (s *Service) deleteShelfDiskLocked(ctx context.Context, disk shelfDisk) (bool, error) {
	if err := s.deletableShelfDisk(ctx, disk); err != nil {
		return false, err
	}
	store := s.catalog.(removableCoreEntryCatalog)
	discarded := false
	if disk.record.State != protocol.MediaRecordAbsent {
		if _, err := disk.kit.records.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{
			MediaRecordIdentity: disk.family.identity(disk.entry), ExpectedRevision: disk.record.Revision,
		}); err != nil {
			return false, canonicalCoreDataError(err)
		}
		discarded = true
	}
	return discarded, s.removeCoreEntryLocked(ctx, store, disk.entry.GameID)
}

func (s *Service) withShelfDisk(parent context.Context, coreID, gameID string, act func(context.Context, shelfDisk) (ShelfDisk, error)) (ShelfDisk, error) {
	family, err := s.shelfFamilyFor(parent, coreID)
	if err != nil {
		return ShelfDisk{}, err
	}
	if protocol.ValidateGameID(gameID) != nil {
		return ShelfDisk{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return ShelfDisk{}, err
	}
	defer release()
	disk, err := s.shelfDiskLocked(ctx, family, gameID)
	if err != nil {
		return ShelfDisk{}, err
	}
	return act(ctx, disk)
}

// CopyShelfDisk makes a new shelf disk from another disk as it
// stands. The source is unchanged.
func (s *Service) CopyShelfDisk(parent context.Context, coreID, gameID, title string) (ShelfDisk, error) {
	return s.withShelfDisk(parent, coreID, gameID, func(ctx context.Context, disk shelfDisk) (ShelfDisk, error) {
		return s.copyShelfDiskLocked(ctx, disk, title)
	})
}

// RevertShelfDisk discards a disk's saved changes, so it is again
// the image it was imported or made as. expectedRevision is the
// KeptRevision the caller was shown.
func (s *Service) RevertShelfDisk(parent context.Context, coreID, gameID, expectedRevision string) (ShelfDisk, error) {
	return s.withShelfDisk(parent, coreID, gameID, func(ctx context.Context, disk shelfDisk) (ShelfDisk, error) {
		if disk.record.State == protocol.MediaRecordAbsent {
			return ShelfDisk{}, errShelfNoChanges
		}
		if !disk.revisionMatches(expectedRevision) {
			return ShelfDisk{}, errShelfChanged
		}
		if disk.status.State != protocol.StateIdle {
			return ShelfDisk{}, errShelfKitRunning
		}
		record, err := disk.kit.records.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{
			MediaRecordIdentity: disk.family.identity(disk.entry), ExpectedRevision: expectedRevision,
		})
		if err != nil {
			return ShelfDisk{}, canonicalCoreDataError(err)
		}
		disk.record = record
		slot, _ := disk.entry.Slot(disk.family.unit)
		media, err := s.CoreMedia(ctx, slot.MediaID)
		if err != nil {
			return ShelfDisk{}, err
		}
		return disk.view(media.Size), nil
	})
}

// RenameShelfDisk gives a disk made here a new name. A library
// title's identity follows its name, and the kit keeps saved changes under
// that identity, so the disk is copied under the new name and the old one
// deleted. If deletion fails before saved changes are cleared, the copy is
// taken back. If they were cleared first, the copy stays so nothing is lost.
func (s *Service) RenameShelfDisk(parent context.Context, coreID, gameID, expectedRevision, title string) (ShelfDisk, error) {
	return s.withShelfDisk(parent, coreID, gameID, func(ctx context.Context, disk shelfDisk) (ShelfDisk, error) {
		if !disk.made {
			return ShelfDisk{}, errShelfNotMade
		}
		if !disk.revisionMatches(expectedRevision) {
			return ShelfDisk{}, errShelfChanged
		}
		if strings.TrimSpace(title) == disk.entry.Title {
			slot, _ := disk.entry.Slot(disk.family.unit)
			media, err := s.CoreMedia(ctx, slot.MediaID)
			if err != nil {
				return ShelfDisk{}, err
			}
			return disk.view(media.Size), nil
		}
		// Nothing is copied unless the old disk can then be deleted.
		if err := s.deletableShelfDisk(ctx, disk); err != nil {
			return ShelfDisk{}, err
		}
		renamed, err := s.copyShelfDiskLocked(ctx, disk, title)
		if err != nil {
			return ShelfDisk{}, err
		}
		discarded, err := s.deleteShelfDiskLocked(ctx, disk)
		if err != nil {
			// If the saved image was cleared before the final removal check
			// failed, the copy now holds the only saved image. Keep it.
			if discarded && disk.record.Changed {
				return ShelfDisk{}, err
			}
			// Take the copy back, so a retry finds the name free again.
			dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if dropErr := s.dropNewShelfDiskLocked(dropCtx, renamed.GameID); dropErr != nil {
				return ShelfDisk{}, errors.Join(err, dropErr)
			}
			return ShelfDisk{}, err
		}
		return renamed, nil
	})
}

// DeleteShelfDisk removes a disk made here and its saved changes
// from the kit asked. A game's disk is not deleted here: revert it, or
// remove the game from the library.
func (s *Service) DeleteShelfDisk(parent context.Context, coreID, gameID, expectedRevision string) error {
	_, err := s.withShelfDisk(parent, coreID, gameID, func(ctx context.Context, disk shelfDisk) (ShelfDisk, error) {
		if !disk.made {
			return ShelfDisk{}, errShelfNotMade
		}
		if !disk.revisionMatches(expectedRevision) {
			return ShelfDisk{}, errShelfChanged
		}
		_, err := s.deleteShelfDiskLocked(ctx, disk)
		return ShelfDisk{}, err
	})
	return err
}
