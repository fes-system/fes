package fogcast

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

type scannedGameRemover interface {
	RemoveScannedGame(context.Context, string, catalog.Root) error
}

// RemoveScannedGame deletes a scanned game's file (and a cue or gdi sheet's
// companions) from its library folder, then its row and its favourites,
// collections and play state. Only a kit host deletes files: there the
// library folders are the kit's own card. A desktop host's folders belong to
// the person's computer or share, and it refuses.
func (s *Service) RemoveScannedGame(parent context.Context, gameID string) error {
	if protocol.ValidateGameID(gameID) != nil {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(scannedGameRemover)
	if !ok || !s.kitHost || s.users == nil {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return err
	}
	defer release()
	game, err := s.Game(ctx, gameID)
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeROMNotFound {
		return s.clearRemovedScannedGame(ctx, gameID)
	}
	if err != nil {
		return err
	}
	if game.Kind != catalog.SourceKindRaw && game.Kind != catalog.SourceKindZIP {
		return canonicalError(protocol.CodeROMNotFound, nil)
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok {
		return canonicalError(protocol.CodeROMNotFound, nil)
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
	err = s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		if err := store.RemoveScannedGame(ctx, gameID, root); err != nil {
			return mapScannedGameError(err)
		}
		if err := m.RemoveGameReferences(ctx, gameID); err != nil {
			return canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		return nil
	})
	if err != nil && !errors.As(err, &apiErr) {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	if err == nil {
		s.libraryChanged()
	}
	return err
}

// clearRemovedScannedGame finishes a removal whose file and catalog row went
// but whose user-state commit failed: a retry finds no game, so it clears the
// favourites, collections and play state still held for the id. A title kept
// for an interrupted core-entry removal belongs to that path and is left.
func (s *Service) clearRemovedScannedGame(ctx context.Context, gameID string) error {
	if store, ok := s.catalog.(removableCoreEntryCatalog); ok {
		retained, err := store.RetainedCoreEntry(ctx, gameID)
		if err != nil {
			return mapCoreEntryError(err)
		}
		if retained {
			return canonicalError(protocol.CodeROMNotFound, nil)
		}
	}
	err := s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		return m.RemoveGameReferences(ctx, gameID)
	})
	if err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	s.libraryChanged()
	return nil
}

func mapScannedGameError(err error) error {
	switch {
	case errors.Is(err, catalog.ErrScannedGameNotFound):
		return canonicalError(protocol.CodeROMNotFound, nil)
	case errors.Is(err, catalog.ErrScannedGameChanged):
		return canonicalError(protocol.CodeStaleRevision, nil)
	case errors.Is(err, catalog.ErrScannedGameShared):
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return canonicalError(protocol.CodeInternal, safeContextError(err))
}
