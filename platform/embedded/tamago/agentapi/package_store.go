// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/ota"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// DefaultPackageStoreRoot is the default FAT32 directory used to store
	// uploaded .fcore archives and durable per-core selections.
	DefaultPackageStoreRoot = "FES/COREPKGS"
	// DefaultMaxPackages caps the number of installed core packages on FAT32
	// targets when FATPackageStoreConfig.MaxPackages is zero.
	DefaultMaxPackages = 64
	// DefaultMaxArchiveBytes matches fat.Volume's 64 MiB per-file limit.
	DefaultMaxArchiveBytes int64 = 64 << 20
	// DefaultMinFreeHeadroomBytes preserves FAT32 free space after package writes.
	DefaultMinFreeHeadroomBytes int64 = 64 << 10

	maxAllowedPackages     = 256
	selectionsFilename     = "SELECTIONS.JSON"
	maxSelectionsFileBytes = 64 << 10
	archiveExtension       = ".fcore"
)

// PackageFS is the durable FAT32 filesystem interface required by
// FATPackageStore. Both *fat.Volume and *storagepolicy.Volume satisfy it.
type PackageFS interface {
	ota.FileSystem
	ReadDir(name string) ([]fs.DirEntry, error)
}

// FATPackageStoreConfig configures a durable FAT32 targethttp.PackageStore.
type FATPackageStoreConfig struct {
	Root                 string
	MaxPackages          int
	MaxArchiveBytes      int64
	MinFreeHeadroomBytes int64
}

// PackageStoreDiagnosticsSnapshot summarizes installed packages and selections
// for GET /v1/diagnostics.
type PackageStoreDiagnosticsSnapshot struct {
	Packages    int    `json:"packages"`
	Selections  int    `json:"selections"`
	StoredBytes uint64 `json:"stored_bytes"`
}

type packageStoreStatsProvider interface {
	Stats() PackageStoreDiagnosticsSnapshot
}

type installedPackageRecord struct {
	inspection corepackage.Inspection
	size       uint64
	filePath   string
}

type selectionFile struct {
	Version    int                         `json:"version"`
	Selections []protocol.KitCoreSelection `json:"selections"`
}

// FATPackageStore persists validated .fcore archives and per-core CAS
// selections on a FAT32 PackageFS volume and implements targethttp.PackageStore.
type FATPackageStore struct {
	fsys            PackageFS
	root            string
	maxPackages     int
	maxArchiveBytes int64
	minFreeHeadroom int64

	mu         sync.Mutex
	packages   map[string]installedPackageRecord
	selections map[string]string
}

// OpenFATPackageStore loads existing validated core packages and selections
// from cfg.Root (default FES/COREPKGS) without modifying storage on open.
func OpenFATPackageStore(ctx context.Context, fsys PackageFS, cfg FATPackageStoreConfig) (*FATPackageStore, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fsys == nil {
		return nil, fmt.Errorf("%w: package store filesystem is required", ErrInvalidConfig)
	}

	root := cfg.Root
	if root == "" {
		root = DefaultPackageStoreRoot
	}
	if !fs.ValidPath(root) || root == "." || strings.TrimSpace(root) != root {
		return nil, fmt.Errorf("%w: invalid package store root %q", ErrInvalidConfig, cfg.Root)
	}

	maxPackages := cfg.MaxPackages
	if maxPackages == 0 {
		maxPackages = DefaultMaxPackages
	}
	if maxPackages < 1 || maxPackages > maxAllowedPackages {
		return nil, fmt.Errorf("%w: MaxPackages %d outside [1, %d]", ErrInvalidConfig, maxPackages, maxAllowedPackages)
	}

	maxArchiveBytes := cfg.MaxArchiveBytes
	if maxArchiveBytes == 0 {
		maxArchiveBytes = DefaultMaxArchiveBytes
	}
	maxSupported := min(DefaultMaxArchiveBytes, int64(corepackage.MaxArchiveSize))
	if maxArchiveBytes < 1 || maxArchiveBytes > maxSupported {
		return nil, fmt.Errorf("%w: MaxArchiveBytes %d outside [1, %d]", ErrInvalidConfig, maxArchiveBytes, maxSupported)
	}

	minFree := cfg.MinFreeHeadroomBytes
	if minFree == 0 {
		minFree = DefaultMinFreeHeadroomBytes
	}
	if minFree < 0 {
		return nil, fmt.Errorf("%w: negative MinFreeHeadroomBytes %d", ErrInvalidConfig, minFree)
	}

	s := &FATPackageStore{
		fsys:            fsys,
		root:            root,
		maxPackages:     maxPackages,
		maxArchiveBytes: maxArchiveBytes,
		minFreeHeadroom: minFree,
		packages:        make(map[string]installedPackageRecord),
		selections:      make(map[string]string),
	}

	if err := s.loadLocked(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *FATPackageStore) loadLocked(ctx context.Context) error {
	entries, err := s.fsys.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("agentapi: read package store directory %q: %w", s.root, err)
	}

	var hasSelections bool
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		if strings.EqualFold(name, selectionsFilename) {
			hasSelections = true
			continue
		}
		if !strings.EqualFold(path.Ext(name), archiveExtension) {
			continue
		}
		if len(s.packages) >= s.maxPackages {
			return fmt.Errorf("agentapi: package count exceeds max %d", s.maxPackages)
		}
		stem := name[:len(name)-len(archiveExtension)]
		if !isPackageID(stem) {
			return fmt.Errorf("agentapi: invalid package filename %q", name)
		}
		if _, dup := s.packages[stem]; dup {
			return fmt.Errorf("agentapi: duplicate package %q", stem)
		}
		fullPath := s.root + "/" + name
		raw, err := readBoundedPackageFile(ctx, s.fsys, fullPath, 1, s.maxArchiveBytes)
		if err != nil {
			return fmt.Errorf("agentapi: read package %q: %w", fullPath, err)
		}
		arch, err := corepackage.RetainArchive(ctx, int64(len(raw)), bytes.NewReader(raw))
		if err != nil {
			return fmt.Errorf("agentapi: validate package %q: %w", fullPath, err)
		}
		insp := arch.Inspection()
		if insp.PackageID != stem {
			return fmt.Errorf("agentapi: package %q has mismatched identity %s", fullPath, insp.PackageID)
		}
		s.packages[stem] = installedPackageRecord{
			inspection: insp.Clone(),
			size:       uint64(len(raw)),
			filePath:   fullPath,
		}
	}

	if !hasSelections {
		return nil
	}
	selPath := s.selectionsPath()
	rawSel, err := readBoundedPackageFile(ctx, s.fsys, selPath, 1, maxSelectionsFileBytes)
	if err != nil {
		return fmt.Errorf("agentapi: read selections %q: %w", selPath, err)
	}
	var sf selectionFile
	if err := decodeStrictSingleJSON(rawSel, &sf); err != nil {
		return fmt.Errorf("agentapi: invalid selections %q: %w", selPath, err)
	}
	if sf.Version != 1 {
		return fmt.Errorf("agentapi: unsupported selections version %d", sf.Version)
	}
	for _, sel := range sf.Selections {
		if !isCoreID(sel.CoreID) || !isPackageID(sel.PackageID) {
			return fmt.Errorf("agentapi: invalid stored selection (%q -> %q)", sel.CoreID, sel.PackageID)
		}
		if _, dup := s.selections[sel.CoreID]; dup {
			return fmt.Errorf("agentapi: duplicate stored selection for core %q", sel.CoreID)
		}
		rec, ok := s.packages[sel.PackageID]
		if !ok {
			return fmt.Errorf("agentapi: stored selection for %q references missing package %s", sel.CoreID, sel.PackageID)
		}
		if rec.inspection.Descriptor.Core.ID != sel.CoreID {
			return fmt.Errorf("agentapi: stored selection package %s belongs to %q, not %q",
				sel.PackageID, rec.inspection.Descriptor.Core.ID, sel.CoreID)
		}
		s.selections[sel.CoreID] = sel.PackageID
	}
	return nil
}

// List returns all installed core package inspections sorted by package ID.
func (s *FATPackageStore) List(ctx context.Context) ([]corepackage.Inspection, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := make([]string, 0, len(s.packages))
	for id := range s.packages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]corepackage.Inspection, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.packages[id].inspection.Clone())
	}
	return out, nil
}

// Read returns the inspection metadata for an installed package ID.
func (s *FATPackageStore) Read(ctx context.Context, packageID string) (corepackage.Inspection, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return corepackage.Inspection{}, err
	}
	if !isPackageID(packageID) {
		return corepackage.Inspection{}, corepackage.ErrInvalidPackageID
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.packages[packageID]
	if !ok {
		return corepackage.Inspection{}, corepackage.ErrPackageNotFound
	}
	return rec.inspection.Clone(), nil
}

// ReadArchive loads and re-verifies the raw .fcore archive bytes for an
// installed package ID from backing FAT32 storage.
func (s *FATPackageStore) ReadArchive(ctx context.Context, packageID string) (corepackage.Inspection, []byte, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return corepackage.Inspection{}, nil, err
	}
	if !isPackageID(packageID) {
		return corepackage.Inspection{}, nil, corepackage.ErrInvalidPackageID
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.packages[packageID]
	if !ok {
		return corepackage.Inspection{}, nil, corepackage.ErrPackageNotFound
	}
	raw, err := readBoundedPackageFile(ctx, s.fsys, rec.filePath, 1, s.maxArchiveBytes)
	if err != nil {
		return corepackage.Inspection{}, nil, err
	}
	arch, err := corepackage.RetainArchive(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		return corepackage.Inspection{}, nil, fmt.Errorf("%w: %v", corepackage.ErrInvalidPackage, err)
	}
	insp := arch.Inspection()
	if insp.PackageID != packageID {
		return corepackage.Inspection{}, nil, &protocol.APIError{
			Code:    protocol.CodeCorruptData,
			Message: "stored package digest mismatch",
		}
	}
	return insp, raw, nil
}

// Selections returns the durable per-core selections sorted by core ID.
func (s *FATPackageStore) Selections(ctx context.Context) ([]protocol.KitCoreSelection, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedSelectionsLocked(), nil
}

// Install validates a canonical .fcore archive stream and durably stores it in
// the FAT32 store, returning created=true on first install and created=false on
// an identical repeat upload.
func (s *FATPackageStore) Install(ctx context.Context, size int64, r io.Reader) (corepackage.Inspection, bool, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return corepackage.Inspection{}, false, err
	}
	if r == nil {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: missing package archive reader", corepackage.ErrInvalidPackage)
	}
	if size < 1 || size > s.maxArchiveBytes {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: archive size %d outside [1, %d]", corepackage.ErrInvalidPackage, size, s.maxArchiveBytes)
	}

	raw, err := readExactStream(ctx, r, size)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return corepackage.Inspection{}, false, err
		}
		return corepackage.Inspection{}, false, fmt.Errorf("%w: %v", corepackage.ErrInvalidPackage, err)
	}

	arch, err := corepackage.RetainArchive(ctx, size, bytes.NewReader(raw))
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return corepackage.Inspection{}, false, err
		}
		return corepackage.Inspection{}, false, fmt.Errorf("%w: %v", corepackage.ErrInvalidPackage, err)
	}
	insp := arch.Inspection()
	pkgID := insp.PackageID
	if !isPackageID(pkgID) {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: derived package ID %q is invalid", corepackage.ErrInvalidPackage, pkgID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return corepackage.Inspection{}, false, err
	}
	if existingRec, exists := s.packages[pkgID]; exists {
		existing, err := readBoundedPackageFile(ctx, s.fsys, existingRec.filePath, 1, s.maxArchiveBytes)
		if err != nil {
			return corepackage.Inspection{}, false, err
		}
		if !bytes.Equal(existing, raw) {
			return corepackage.Inspection{}, false, &protocol.APIError{
				Code:    protocol.CodeCorruptData,
				Message: "existing installed package content differs",
			}
		}
		return insp.Clone(), false, nil
	}

	if len(s.packages) >= s.maxPackages {
		return corepackage.Inspection{}, false, &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: fmt.Sprintf("package store limit reached (%d packages)", s.maxPackages),
		}
	}

	if sp, ok := s.fsys.(ota.StatFSProvider); ok {
		stats, err := sp.StatFS(ctx)
		if err != nil {
			return corepackage.Inspection{}, false, err
		}
		needed := uint64(len(raw)) + uint64(s.minFreeHeadroom)
		if stats.FreeBytes < needed {
			return corepackage.Inspection{}, false, &protocol.APIError{
				Code:    protocol.CodeCacheFull,
				Message: "insufficient FAT32 free space for package upload",
			}
		}
	}

	if err := s.fsys.MkdirAll(ctx, s.root); err != nil {
		return corepackage.Inspection{}, false, mapStorageWriteError(err)
	}
	pkgPath := s.root + "/" + pkgID + archiveExtension
	if err := s.fsys.CreateFile(ctx, pkgPath, raw); err != nil {
		if errors.Is(err, fs.ErrExist) {
			existing, readErr := readBoundedPackageFile(ctx, s.fsys, pkgPath, 1, s.maxArchiveBytes)
			if readErr == nil && bytes.Equal(existing, raw) {
				s.packages[pkgID] = installedPackageRecord{
					inspection: insp.Clone(),
					size:       uint64(len(raw)),
					filePath:   pkgPath,
				}
				return insp.Clone(), false, nil
			}
			return corepackage.Inspection{}, false, &protocol.APIError{
				Code:    protocol.CodeCorruptData,
				Message: "existing package file content differs",
			}
		}
		return corepackage.Inspection{}, false, mapStorageWriteError(err)
	}
	if fl, ok := s.fsys.(ota.Flusher); ok {
		if err := fl.Flush(); err != nil {
			return corepackage.Inspection{}, false, mapStorageWriteError(err)
		}
	}

	s.packages[pkgID] = installedPackageRecord{
		inspection: insp.Clone(),
		size:       uint64(len(raw)),
		filePath:   pkgPath,
	}
	return insp.Clone(), true, nil
}

func (s *FATPackageStore) persistSelectionsLocked(ctx context.Context, nextSelections map[string]string) *protocol.APIError {
	coreIDs := make([]string, 0, len(nextSelections))
	for k := range nextSelections {
		coreIDs = append(coreIDs, k)
	}
	sort.Strings(coreIDs)
	ordered := make([]protocol.KitCoreSelection, 0, len(coreIDs))
	for _, cid := range coreIDs {
		ordered = append(ordered, protocol.KitCoreSelection{
			CoreID:    cid,
			PackageID: nextSelections[cid],
		})
	}
	encoded, err := json.Marshal(selectionFile{Version: 1, Selections: ordered})
	if err != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	if len(encoded) > maxSelectionsFileBytes {
		return &protocol.APIError{Code: protocol.CodeCacheFull, Message: "core selection catalog exceeds size limit"}
	}
	if err := s.fsys.MkdirAll(ctx, s.root); err != nil {
		return apiErrorForWrite(err)
	}
	if err := s.fsys.ReplaceFile(ctx, s.selectionsPath(), encoded); err != nil {
		return apiErrorForWrite(err)
	}
	if fl, ok := s.fsys.(ota.Flusher); ok {
		if err := fl.Flush(); err != nil {
			return apiErrorForWrite(err)
		}
	}
	return nil
}

// Select atomically updates the selected package for coreID using CAS semantics
// matching the host kitpackages store and persists SELECTIONS.JSON to FAT32.
func (s *FATPackageStore) Select(ctx context.Context, coreID string, req protocol.KitCoreSelectionRequest) *protocol.APIError {
	if err := ctxErrOrNil(ctx); err != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	if !isCoreID(coreID) || !isPackageID(req.PackageID) || (req.ExpectedPackageID != "" && !isPackageID(req.ExpectedPackageID)) {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "selection requires valid core and package identities"}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	rec, ok := s.packages[req.PackageID]
	if !ok {
		return &protocol.APIError{Code: protocol.CodeCorePackageNotFound, Message: "core package is not installed"}
	}
	if rec.inspection.Descriptor.Core.ID != coreID {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "selected package belongs to another core"}
	}

	current := s.selections[coreID]
	if current == req.PackageID {
		return nil
	}
	if current != req.ExpectedPackageID {
		return &protocol.APIError{
			Code:    protocol.CodeCoreSelectionConflict,
			Message: "core selection changed; refresh before selecting",
		}
	}

	nextSelections := make(map[string]string, len(s.selections)+1)
	for k, v := range s.selections {
		nextSelections[k] = v
	}
	nextSelections[coreID] = req.PackageID

	if apiErr := s.persistSelectionsLocked(ctx, nextSelections); apiErr != nil {
		return apiErr
	}
	s.selections[coreID] = req.PackageID
	return nil
}

// Deselect removes the durable package selection for coreID using CAS on
// expectedID without deleting retained package bytes.
func (s *FATPackageStore) Deselect(ctx context.Context, coreID, expectedID string) (bool, *protocol.APIError) {
	if err := ctxErrOrNil(ctx); err != nil {
		return false, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	if !isCoreID(coreID) || (expectedID != "" && !isPackageID(expectedID)) {
		return false, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "deselection requires valid core and expected package identities"}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return false, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	current, exists := s.selections[coreID]
	if !exists {
		if expectedID == "" {
			return false, nil
		}
		return false, &protocol.APIError{
			Code:    protocol.CodeCoreSelectionConflict,
			Message: "core selection changed; refresh before selecting",
		}
	}
	if current != expectedID {
		return false, &protocol.APIError{
			Code:    protocol.CodeCoreSelectionConflict,
			Message: "core selection changed; refresh before selecting",
		}
	}

	nextSelections := make(map[string]string, len(s.selections))
	for k, v := range s.selections {
		if k != coreID {
			nextSelections[k] = v
		}
	}
	if apiErr := s.persistSelectionsLocked(ctx, nextSelections); apiErr != nil {
		return false, apiErr
	}
	delete(s.selections, coreID)
	return true, nil
}

// Remove deletes an unselected, unprotected durable core package from FAT32.
func (s *FATPackageStore) Remove(ctx context.Context, packageID string, protectedIDs map[string]struct{}) *protocol.APIError {
	if err := ctxErrOrNil(ctx); err != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	if !isPackageID(packageID) {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core package removal requires a valid package identity"}
	}
	if _, protected := protectedIDs[packageID]; protected {
		return &protocol.APIError{Code: protocol.CodeCorePackageInUse, Message: "core package is currently in use"}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	for _, selID := range s.selections {
		if selID == packageID {
			return &protocol.APIError{Code: protocol.CodeCorePackageSelected, Message: "core package is currently selected"}
		}
	}
	rec, ok := s.packages[packageID]
	if !ok {
		return &protocol.APIError{Code: protocol.CodeCorePackageNotFound, Message: "core package is not installed"}
	}
	if err := s.fsys.RemoveFile(ctx, rec.filePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return apiErrorForWrite(err)
	}
	if fl, ok := s.fsys.(ota.Flusher); ok {
		if err := fl.Flush(); err != nil {
			return apiErrorForWrite(err)
		}
	}
	delete(s.packages, packageID)
	return nil
}

// PruneUnselected deletes every installed durable package that is neither
// selected nor in protectedIDs and returns the sorted removed package IDs.
func (s *FATPackageStore) PruneUnselected(ctx context.Context, protectedIDs map[string]struct{}) ([]string, *protocol.APIError) {
	if err := ctxErrOrNil(ctx); err != nil {
		return nil, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: err.Error()}
	}
	selected := make(map[string]struct{}, len(s.selections))
	for _, selID := range s.selections {
		selected[selID] = struct{}{}
	}
	candidates := make([]string, 0, len(s.packages))
	for id := range s.packages {
		if _, isSelected := selected[id]; isSelected {
			continue
		}
		if _, isProtected := protectedIDs[id]; isProtected {
			continue
		}
		candidates = append(candidates, id)
	}
	sort.Strings(candidates)

	pruned := make([]string, 0, len(candidates))
	for _, id := range candidates {
		rec := s.packages[id]
		if err := s.fsys.RemoveFile(ctx, rec.filePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if len(pruned) > 0 {
				if fl, ok := s.fsys.(ota.Flusher); ok {
					_ = fl.Flush()
				}
			}
			return pruned, apiErrorForWrite(err)
		}
		delete(s.packages, id)
		pruned = append(pruned, id)
	}
	if len(pruned) > 0 {
		if fl, ok := s.fsys.(ota.Flusher); ok {
			if err := fl.Flush(); err != nil {
				return pruned, apiErrorForWrite(err)
			}
		}
	}
	return pruned, nil
}

// Stats returns package, selection, and stored byte counts for diagnostics.
func (s *FATPackageStore) Stats() PackageStoreDiagnosticsSnapshot {
	if s == nil {
		return PackageStoreDiagnosticsSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var total uint64
	for _, rec := range s.packages {
		total += rec.size
	}
	return PackageStoreDiagnosticsSnapshot{
		Packages:    len(s.packages),
		Selections:  len(s.selections),
		StoredBytes: total,
	}
}

func (s *FATPackageStore) selectionsPath() string {
	return s.root + "/" + selectionsFilename
}

func (s *FATPackageStore) sortedSelectionsLocked() []protocol.KitCoreSelection {
	coreIDs := make([]string, 0, len(s.selections))
	for k := range s.selections {
		coreIDs = append(coreIDs, k)
	}
	sort.Strings(coreIDs)
	out := make([]protocol.KitCoreSelection, 0, len(coreIDs))
	for _, cid := range coreIDs {
		out = append(out, protocol.KitCoreSelection{
			CoreID:    cid,
			PackageID: s.selections[cid],
		})
	}
	return out
}

func ctxErrOrNil(ctx context.Context) error {
	if ctx == nil {
		return errors.New("agentapi: nil context")
	}
	return ctx.Err()
}

func isPackageID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isCoreID(s string) bool {
	if len(s) < 1 || len(s) > 96 {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func readBoundedPackageFile(ctx context.Context, fsys fs.FS, name string, minSize, maxSize int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("file %q is not a regular file", name)
	}
	size := info.Size()
	if size < minSize || size > maxSize {
		return nil, fmt.Errorf("file %q size %d outside [%d, %d]", name, size, minSize, maxSize)
	}

	buf := make([]byte, int(size)+1)
	off, stalled := 0, 0
	for off < len(buf) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(off+(64<<10), len(buf))
		n, readErr := f.Read(buf[off:end])
		if n < 0 || n > end-off {
			return nil, errors.New("invalid reader byte count")
		}
		off += n
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, readErr
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if int64(off) != size {
		return nil, fmt.Errorf("file %q size changed during read (%d != %d)", name, off, size)
	}
	return buf[:off], nil
}

func readExactStream(ctx context.Context, r io.Reader, size int64) ([]byte, error) {
	buf := make([]byte, int(size)+1)
	off, stalled := 0, 0
	for off < len(buf) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(off+(64<<10), len(buf))
		n, err := r.Read(buf[off:end])
		if n < 0 || n > end-off {
			return nil, errors.New("invalid reader byte count")
		}
		off += n
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if int64(off) != size {
		return nil, fmt.Errorf("upload length %d does not match declared Content-Length %d", off, size)
	}
	return buf[:off], nil
}

func decodeStrictSingleJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func mapStorageWriteError(err error) error {
	if errors.Is(err, fat.ErrNoSpace) || errors.Is(err, fat.ErrCapacity) {
		return &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: err.Error(),
		}
	}
	return err
}

func apiErrorForWrite(err error) *protocol.APIError {
	if errors.Is(err, fat.ErrNoSpace) || errors.Is(err, fat.ErrCapacity) {
		return &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: err.Error(),
		}
	}
	return &protocol.APIError{
		Code:    protocol.CodeCorePackageStoreUnavailable,
		Message: err.Error(),
	}
}
