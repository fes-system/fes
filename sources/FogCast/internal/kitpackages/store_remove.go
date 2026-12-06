package kitpackages

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
)

// Deselect removes the writable package selection for coreID using CAS on
// expectedID without deleting retained package bytes. It returns true when
// a selection was removed and false when none existed and expectedID == "".
func (s *Store) Deselect(ctx context.Context, coreID, expectedID string) (bool, error) {
	if ctx == nil {
		return false, errors.New("kit packages: missing deselect context")
	}
	if !coreIDRE.MatchString(coreID) {
		return false, errors.New("kit packages: invalid core ID")
	}
	if expectedID != "" && !packageIDRE.MatchString(expectedID) {
		return false, ErrInvalidPackageID
	}
	r, unlock, err := s.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := s.validateHostView(ctx, r); err != nil {
		return false, err
	}
	selections, err := s.selections(ctx, r)
	if err != nil {
		return false, err
	}
	index := -1
	current := ""
	for i, sel := range selections {
		if sel.CoreID == coreID {
			index = i
			current = sel.PackageID
			break
		}
	}
	if index < 0 {
		if expectedID == "" {
			return false, nil
		}
		return false, ErrSelectionConflict
	}
	if current != expectedID {
		return false, ErrSelectionConflict
	}
	remaining := make([]Selection, 0, len(selections)-1)
	remaining = append(remaining, selections[:index]...)
	remaining = append(remaining, selections[index+1:]...)
	sort.Slice(remaining, func(i, j int) bool { return remaining[i].CoreID < remaining[j].CoreID })
	data, err := json.Marshal(selectionFile{Version: 1, Selections: remaining})
	if err != nil {
		return false, err
	}
	if err := atomicSelections(ctx, r, data); err != nil {
		return false, err
	}
	return true, nil
}

// Remove deletes an unselected, unprotected durable core package in crash-safe
// order: stage the unpacked member directory under a temporary name, delete the
// canonical archive, then delete the staged directory.
func (s *Store) Remove(ctx context.Context, packageID string, protectedIDs map[string]struct{}) error {
	if ctx == nil {
		return errors.New("kit packages: missing remove context")
	}
	if !packageIDRE.MatchString(packageID) {
		return ErrInvalidPackageID
	}
	if _, protected := protectedIDs[packageID]; protected {
		return ErrPackageInUse
	}
	r, unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.validateHostView(ctx, r); err != nil {
		return err
	}
	if err := s.validateRoot(r); err != nil {
		return err
	}
	selections, err := s.selections(ctx, r)
	if err != nil {
		return err
	}
	for _, sel := range selections {
		if sel.PackageID == packageID {
			return ErrPackageSelected
		}
	}
	ids, err := installedIDs(r)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, packageID) {
		return ErrPackageNotFound
	}
	return s.removeUnlocked(ctx, r, packageID)
}

// PruneUnselected removes every installed durable package that is neither
// currently selected nor listed in protectedIDs, returning the sorted list of
// removed package IDs.
func (s *Store) PruneUnselected(ctx context.Context, protectedIDs map[string]struct{}) ([]string, error) {
	if ctx == nil {
		return nil, errors.New("kit packages: missing prune context")
	}
	r, unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := s.validateHostView(ctx, r); err != nil {
		return nil, err
	}
	if err := s.validateRoot(r); err != nil {
		return nil, err
	}
	selections, err := s.selections(ctx, r)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]struct{}, len(selections))
	for _, sel := range selections {
		selected[sel.PackageID] = struct{}{}
	}
	ids, err := installedIDs(r)
	if err != nil {
		return nil, err
	}
	pruned := make([]string, 0)
	for _, id := range ids {
		if _, isSelected := selected[id]; isSelected {
			continue
		}
		if _, isProtected := protectedIDs[id]; isProtected {
			continue
		}
		if err := s.removeUnlocked(ctx, r, id); err != nil {
			return pruned, err
		}
		pruned = append(pruned, id)
	}
	sort.Strings(pruned)
	return pruned, nil
}

func (s *Store) removeUnlocked(ctx context.Context, r *os.Root, packageID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	// Rename to <package_id>-<32-hex> which matches stageRE, so cleanTemporaries
	// reclaims it cleanly if a crash interrupts after archive removal.
	stagedRel := filepath.Join("packages", packageID+"-"+hex.EncodeToString(random[:]))
	pkgRel := filepath.Join("packages", packageID)
	if err := r.Rename(pkgRel, stagedRel); err != nil {
		return fmt.Errorf("kit packages: stage package removal: %w", err)
	}
	if err := syncDirectoryContext(ctx, r, "packages"); err != nil {
		return err
	}
	if err := s.archives.Remove(ctx, packageID); err != nil {
		return err
	}
	if err := r.Chmod(stagedRel, 0o700); err != nil {
		return fmt.Errorf("kit packages: unseal staged removal: %w", err)
	}
	if err := r.RemoveAll(stagedRel); err != nil {
		return fmt.Errorf("kit packages: delete staged removal: %w", err)
	}
	if err := syncDirectoryContext(ctx, r, "packages"); err != nil {
		return err
	}
	s.verifyMu.Lock()
	delete(s.verified, packageID)
	s.verifyMu.Unlock()
	return nil
}
