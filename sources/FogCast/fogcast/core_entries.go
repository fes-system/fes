package fogcast

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *Service) CoreEntries(ctx context.Context) ([]catalog.CoreEntry, error) {
	store, ok := s.catalog.(coreEntryCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	result, err := store.CoreEntries(ctx)
	return result, mapCoreEntryError(err)
}

// CoreEntriesByIDs resolves the returned page without enumerating the catalog.
func (s *Service) CoreEntriesByIDs(ctx context.Context, ids []string) ([]catalog.CoreEntry, error) {
	for _, id := range ids {
		if protocol.ValidateGameID(id) != nil {
			return nil, canonicalError(protocol.CodeBadRequest, nil)
		}
	}
	store, ok := s.catalog.(interface {
		CoreEntriesByIDs(context.Context, []string) ([]catalog.CoreEntry, error)
	})
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	entries, err := store.CoreEntriesByIDs(ctx, ids)
	if err != nil {
		return nil, mapCoreEntryError(err)
	}
	return entries, nil
}

func (s *Service) CoreEntry(ctx context.Context, id string) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(id) != nil {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(coreEntryCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	result, err := store.CoreEntry(ctx, id)
	return result, mapCoreEntryError(err)
}

type removableCoreEntryCatalog interface {
	RemoveCoreEntry(context.Context, string) error
	KitHostPlaySource(context.Context, string) (string, bool, error)
	RetainedCoreEntry(context.Context, string) (bool, error)
	CoreEntry(context.Context, string) (catalog.CoreEntry, error)
}

// checkRemovalTargets observes configured kits even when the host has just
// restarted and has not yet reconstructed its local play records. The caller
// holds lifecycle admission, so this host cannot launch during the check.
func (s *Service) checkRemovalTargets(parent context.Context, gameID string) error {
	var targets []serviceClient
	s.targetMu.Lock()
	for _, cfg := range s.targets {
		if !cfg.Enabled {
			continue
		}
		client, ok := s.targetClientLocked(cfg.Name)
		if !ok {
			s.targetMu.Unlock()
			return canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
		targets = append(targets, client)
	}
	s.targetMu.Unlock()
	timeout := s.requestTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	for _, target := range targets {
		status, err := target.Status(ctx)
		if err != nil {
			return canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
		if validRecoveredDevelopmentStatus(status) && status.CorePackage == nil {
			continue
		}
		if status.State == protocol.StateActive && status.Recovery == "" && status.LastError == nil &&
			status.GameID != nil && protocol.ValidateGameID(*status.GameID) == nil && *status.GameID != gameID {
			continue
		}
		return canonicalError(protocol.CodeBusy, nil)
	}
	return nil
}

func (s *Service) localCoreEntryID(ctx context.Context, title, coreID, packageID string) (string, error) {
	if store, ok := s.catalog.(interface {
		ResolveCoreEntryID(context.Context, string, string, string) (string, error)
	}); ok {
		return store.ResolveCoreEntryID(ctx, title, coreID, packageID)
	}
	return catalog.CoreEntryID(title, coreID, packageID)
}

// RemoveCoreEntry removes a library title, retaining saved media and core data.
// A retry also completes user-state cleanup if the earlier cleanup failed.
func (s *Service) RemoveCoreEntry(ctx context.Context, gameID string) error {
	if protocol.ValidateGameID(gameID) != nil {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(removableCoreEntryCatalog)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if s.users == nil {
		return canonicalError(protocol.CodeInternal, nil)
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return err
	}
	defer release()
	return s.removeCoreEntryLocked(ctx, store, gameID)
}

// Caller holds lifecycle admission.
func (s *Service) removeCoreEntryLocked(ctx context.Context, store removableCoreEntryCatalog, gameID string) error {
	if _, err := store.CoreEntry(ctx, gameID); err != nil {
		if !errors.Is(err, catalog.ErrCoreEntryNotFound) {
			return mapCoreEntryError(err)
		}
		retained, err := store.RetainedCoreEntry(ctx, gameID)
		if err != nil {
			return mapCoreEntryError(err)
		}
		if !retained {
			return mapCoreEntryError(catalog.ErrCoreEntryNotFound)
		}
	}
	s.executionMu.Lock()
	busy := s.activeGameID == gameID
	for _, play := range s.plays {
		if play.gameID == gameID {
			busy = true
			break
		}
	}
	s.executionMu.Unlock()
	if busy {
		return canonicalError(protocol.CodeBusy, nil)
	}
	if err := s.checkRemovalTargets(ctx, gameID); err != nil {
		return err
	}
	_, generated, err := store.KitHostPlaySource(ctx, gameID)
	if err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	if generated {
		// Its removal leaves nothing to retry from, so the user state goes first.
		if err := s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
			return m.RemoveGameReferences(ctx, gameID)
		}); err != nil {
			return canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		return mapCoreEntryError(store.RemoveCoreEntry(ctx, gameID))
	}
	err = s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		if err := store.RemoveCoreEntry(ctx, gameID); err != nil {
			return mapCoreEntryError(err)
		}
		if err := m.RemoveGameReferences(ctx, gameID); err != nil {
			return canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		return nil
	})
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			return err
		}
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return nil
}

// cleanupRetainedEntry clears an interrupted removal before the same stable
// identity is made visible again.
func (s *Service) cleanupRetainedEntry(ctx context.Context, gameID string) error {
	store, ok := s.catalog.(interface {
		RetainedCoreEntry(context.Context, string) (bool, error)
	})
	if !ok {
		return nil
	}
	if s.users == nil {
		retained, err := store.RetainedCoreEntry(ctx, gameID)
		if err != nil {
			return mapCoreEntryError(err)
		}
		if retained {
			return canonicalError(protocol.CodeInternal, nil)
		}
		return nil
	}
	if err := s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		retained, err := store.RetainedCoreEntry(ctx, gameID)
		if err != nil {
			return err
		}
		if retained {
			return m.RemoveGameReferences(ctx, gameID)
		}
		return nil
	}); err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return nil
}

func (s *Service) CreateCoreEntry(parent context.Context, title, id string) (catalog.CoreEntry, error) {
	return s.writeCoreEntry(parent, "", title, "", id, nil, "", false, nil)
}

func (s *Service) CreateCoreMediaEntry(parent context.Context, title, id string, media []catalog.SlotMedia) (catalog.CoreEntry, error) {
	return s.writeCoreEntry(parent, "", title, "", id, media, "", false, nil)
}

func (s *Service) CreateCoreEntryWithFirmware(parent context.Context, title, id string, media []catalog.SlotMedia, firmwareRequired bool) (catalog.CoreEntry, error) {
	return s.writeCoreEntry(parent, "", title, "", id, media, "", firmwareRequired, nil)
}

func (s *Service) CreateCoreCartridgeEntry(parent context.Context, title, id, mediaID string, firmwareRequired bool) (catalog.CoreEntry, error) {
	return s.writeCoreEntry(parent, "", title, "", id, nil, mediaID, firmwareRequired, nil)
}

func (s *Service) SelectCoreEntry(parent context.Context, gameID, expected, id string) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	if !packageIDPattern.MatchString(expected) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	return s.writeCoreEntry(parent, gameID, "", expected, id, nil, "", false, nil)
}

func (s *Service) writeCoreEntry(parent context.Context, gameID, title, expected, id string, media []catalog.SlotMedia, cartridgeMediaID string, firmwareRequired bool, kit *catalog.KitHostEntryIdentity) (catalog.CoreEntry, error) {
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	defer release()
	inputs := coreEntryInputs{slots: media, cartridgeID: cartridgeMediaID}
	return s.writeCoreEntryLocked(ctx, gameID, title, expected, id, inputs, firmwareRequired, kit)
}

type coreEntryInputs struct {
	slots       []catalog.SlotMedia
	cartridgeID string
	newDisk     []byte // fresh shelf image, imported only after the kit accepts the package
}

// DS launches bind a raw library game, its digest and backup size at launch.
// A saved core entry cannot represent that selection.
func validateSavedCore(d corepackage.Descriptor) error {
	if protocol.DeclaresNDS(d) {
		return directCDPackageError("select a DS card and its backup capacity")
	}
	return nil
}

// Caller holds lifecycle admission.
func (s *Service) writeCoreEntryLocked(ctx context.Context, gameID, title, expected, id string, inputs coreEntryInputs, firmwareRequired bool, kit *catalog.KitHostEntryIdentity) (catalog.CoreEntry, error) {
	media, cartridgeMediaID := inputs.slots, inputs.cartridgeID
	store, ok := s.catalog.(coreEntryCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	var current *CoreCompatibility
	var selected catalog.CoreEntry
	if gameID != "" {
		entry, err := store.CoreEntry(ctx, gameID)
		if err != nil {
			return catalog.CoreEntry{}, mapCoreEntryError(err)
		}
		selected = entry
		if entry.PackageID != expected {
			return catalog.CoreEntry{}, mapCoreEntryError(catalog.ErrCoreEntryConflict)
		}
		media = entry.Media
		old, err := s.inspectInstalledCore(ctx, entry.PackageID)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		current = &old
	}
	check, err := s.inspectInstalledCore(ctx, id)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	if !check.Compatible {
		return catalog.CoreEntry{}, check.CompatibilityError
	}
	if err := validateSavedCore(check.Descriptor); err != nil {
		return catalog.CoreEntry{}, err
	}
	// Format-4 requires all named sources even when the caller omits the flag.
	if check.Descriptor.Format == 4 {
		firmwareRequired = true
	}
	if firmwareRequired && check.Descriptor.Format == 3 && check.Descriptor.ROM != nil && check.Descriptor.ROM.Role == "cartridge" {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	var cartridge *corepackage.ROM
	if gameID == "" && kit == nil && cartridgeMediaID != "" {
		if len(media) > 0 || protocol.ValidateDigest(cartridgeMediaID) != nil || !linkedCartridge(check.Descriptor) {
			return catalog.CoreEntry{}, romAdmissionError()
		}
		if err := validateROMMediaContract(check.Descriptor); err != nil {
			return catalog.CoreEntry{}, err
		}
		if check.Descriptor.Format == 3 {
			cartridge = check.Descriptor.ROM
		} else {
			rom := check.Descriptor.ROMs[1]
			cartridge = &corepackage.ROM{ID: rom.ID, Role: rom.Role, SourceSize: rom.SourceSize}
		}
		mediaStore, ok := s.catalog.(coreMediaCatalog)
		if !ok {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
		}
		stored, reader, err := mediaStore.OpenCoreMedia(ctx, cartridgeMediaID)
		if err != nil {
			return catalog.CoreEntry{}, romSelectionError(err)
		}
		if err := reader.Close(); err != nil {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		if stored.MediaID != cartridgeMediaID || stored.Size != cartridge.SourceSize {
			return catalog.CoreEntry{}, romAdmissionError()
		}
	} else if err := s.validateCoreEntrySlots(ctx, check.Descriptor, media); err != nil {
		return catalog.CoreEntry{}, err
	}
	if current != nil && current.PersistenceLayout != nil && !reflect.DeepEqual(current.PersistenceLayout, check.PersistenceLayout) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeIncompatibleData, nil)
	}
	// A pc386 record is per library game: a new entry has none to read yet,
	// and its launch reads the layout from the kit.
	if !protocol.DeclaresPerGameMachine(check.Descriptor) || gameID != "" {
		data, err := s.inspectInstalledCoreData(ctx, id, gameID, nil)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		if !reflect.DeepEqual(data.Layout, check.PersistenceLayout) {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
	}
	var entry catalog.CoreEntry
	if gameID == "" {
		if kit == nil {
			newID, err := s.localCoreEntryID(ctx, title, check.Descriptor.Core.ID, id)
			if err != nil {
				return catalog.CoreEntry{}, mapCoreEntryError(err)
			}
			if err := s.cleanupRetainedEntry(ctx, newID); err != nil {
				return catalog.CoreEntry{}, err
			}
		}
		if image := inputs.newDisk; image != nil {
			stored, _, err := s.ImportCoreMedia(ctx, int64(len(image)), bytes.NewReader(image))
			if err != nil {
				return catalog.CoreEntry{}, err
			}
			media = shelfSlots(stored.MediaID)
			if err := s.validateCoreEntrySlots(ctx, check.Descriptor, media); err != nil {
				return catalog.CoreEntry{}, err
			}
		}
		if kit != nil {
			kitStore, ok := s.catalog.(interface {
				CreateKitHostEntry(context.Context, string, string, string, []catalog.SlotMedia, catalog.KitHostEntryIdentity) (catalog.CoreEntry, error)
			})
			if !ok {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
			}
			if kit.ROMID != "" && (check.Descriptor.ROM == nil || check.Descriptor.ROM.ID != kit.ROMID || check.Descriptor.ROM.Role != "cartridge" || check.Descriptor.ROM.SourceSize != kit.ROMSourceSize) {
				return catalog.CoreEntry{}, romAdmissionError()
			}
			entry, err = kitStore.CreateKitHostEntry(ctx, title, check.Descriptor.Core.ID, id, media, *kit)
		} else if cartridge != nil {
			romStore, ok := s.catalog.(interface {
				CreateCoreROMEntry(context.Context, string, string, string, string, int64, string, bool) (catalog.CoreEntry, error)
			})
			if !ok {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
			}
			entry, err = romStore.CreateCoreROMEntry(ctx, title, check.Descriptor.Core.ID, id, cartridge.ID, cartridge.SourceSize, cartridgeMediaID, firmwareRequired)
			if err != nil {
				return catalog.CoreEntry{}, romSelectionError(err)
			}
		} else if firmwareRequired {
			if mediaStore, ok := s.catalog.(coreFirmwareCatalog); ok {
				entry, err = mediaStore.CreateFirmwareRequiredEntry(ctx, title, check.Descriptor.Core.ID, id, media)
			} else {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
			}
		} else if len(media) == 0 {
			entry, err = store.CreateCoreEntry(ctx, title, check.Descriptor.Core.ID, id)
		} else if mediaStore, ok := s.catalog.(coreMediaCatalog); ok {
			entry, err = mediaStore.CreateCoreMediaEntry(ctx, title, check.Descriptor.Core.ID, id, media)
		} else {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
		}
	} else {
		if family, ok := familyModelFor(current.Descriptor, check.Descriptor); ok {
			return s.moveCoreEntryLocked(ctx, selected, family, *current, check)
		}
		entry, err = store.SelectCoreEntry(ctx, gameID, check.Descriptor.Core.ID, expected, id)
	}
	return entry, mapCoreEntryError(err)
}

func mapCoreEntryError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, catalog.ErrCoreEntryNotFound):
		return canonicalError(protocol.CodeROMNotFound, nil)
	case errors.Is(err, catalog.ErrCoreEntryConflict):
		return &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "core entry selection changed; refresh and retry"}
	case errors.Is(err, catalog.ErrInvalidCoreEntry), errors.Is(err, catalog.ErrCoreEntryCoreMismatch):
		return canonicalError(protocol.CodeBadRequest, nil)
	default:
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
}
