package fogcast

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// SetupROM is a manifest requirement, not a claim of executor compatibility.
type SetupROM struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	SourceSize int64  `json:"source_size"`
	Binding    string `json:"binding"`
}
type CoreSetup struct {
	LibrarySourceID string                         `json:"library_source_id"`
	SourceID        string                         `json:"source_id"`
	CoreID          string                         `json:"core_id"`
	PackageID       string                         `json:"package_id"`
	Descriptor      corepackage.Descriptor         `json:"descriptor"`
	ROMs            []SetupROM                     `json:"roms"`
	Entries         []catalog.CoreEntry            `json:"entries"`
	Capabilities    protocol.CoreMediaCapabilities `json:"capabilities"`
}
type CoreSetupRequest struct {
	LibrarySourceID  string              `json:"library_source_id"`
	SourceID         string              `json:"source_id"`
	CoreID           string              `json:"core_id"`
	PackageID        string              `json:"package_id"`
	Title            string              `json:"title"`
	ROMs             map[string]string   `json:"roms,omitempty"`
	Media            []catalog.SlotMedia `json:"media,omitempty"`
	FirmwareRequired bool                `json:"firmware_required,omitempty"`
}

func sameSlotMediaSelection(a, b []catalog.SlotMedia) bool {
	if len(a) != len(b) {
		return false
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	cmp := func(x, y catalog.SlotMedia) int {
		if x.Unit < y.Unit {
			return -1
		}
		if x.Unit > y.Unit {
			return 1
		}
		return 0
	}
	slices.SortFunc(sa, cmp)
	slices.SortFunc(sb, cmp)
	for i := range sa {
		if sa[i].Unit != sb[i].Unit || sa[i].Role != sb[i].Role || sa[i].MediaID != sb[i].MediaID {
			return false
		}
	}
	return true
}

func (s *Service) CoreSetup(ctx context.Context, sourceID, coreID, packageID string) (CoreSetup, error) {
	c, err := s.availableCatalog()
	if err != nil {
		return CoreSetup{}, err
	}
	if sourceID != c.SourceID {
		return CoreSetup{}, canonicalError(protocol.CodeStaleRevision, nil)
	}
	found := false
	for _, e := range c.Entries {
		if e.CoreID == coreID && e.PackageID == packageID && packageID != "" {
			found = true
		}
	}
	if !found {
		return CoreSetup{}, canonicalError(protocol.CodeStaleRevision, nil)
	}
	p, err := s.installedCoreInspection(ctx, packageID)
	if err != nil {
		return CoreSetup{}, err
	}
	if p.Descriptor.Core.ID != coreID {
		return CoreSetup{}, canonicalError(protocol.CodeInvalidArchive, nil)
	}
	result := CoreSetup{LibrarySourceID: s.coreLibrarySourceID, SourceID: sourceID, CoreID: coreID, PackageID: packageID, Descriptor: p.Descriptor, ROMs: []SetupROM{}, Entries: []catalog.CoreEntry{}}
	if r := p.Descriptor.ROM; r != nil {
		result.ROMs = append(result.ROMs, SetupROM{r.ID, r.Role, r.SourceSize, "entry"})
	}
	for _, r := range p.Descriptor.ROMs {
		result.ROMs = append(result.ROMs, SetupROM{r.ID, r.Role, r.SourceSize, "entry"})
	}
	entries, err := s.CoreEntries(ctx)
	if err != nil {
		return CoreSetup{}, err
	}
	for _, e := range entries {
		if e.CoreID == coreID {
			result.Entries = append(result.Entries, e)
		}
	}
	result.Capabilities, err = s.CoreMediaCapabilities(ctx, packageID)
	if err != nil {
		return CoreSetup{}, err
	}
	return result, nil
}

// Creation and retries only change the local library. Launch owns compatibility
// checks. ROM saves are separate durable writes; a selected bundled default stays
// derived, and retry can finish an empty slot but cannot replace a saved choice.
func (s *Service) CreateCoreSetupEntry(parent context.Context, req CoreSetupRequest) (catalog.CoreEntry, error) {
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	defer release()
	if req.LibrarySourceID != s.coreLibrarySourceID || !validLibrarySourceID(req.LibrarySourceID) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeStaleRevision, nil)
	}
	setup, err := s.CoreSetup(ctx, req.SourceID, req.CoreID, req.PackageID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	if err := validateSavedCore(setup.Descriptor); err != nil {
		return catalog.CoreEntry{}, err
	}
	store, ok := s.catalog.(coreEntryCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if err = s.validateCoreEntrySlots(ctx, setup.Descriptor, req.Media); err != nil {
		return catalog.CoreEntry{}, err
	}
	known := map[string]SetupROM{}
	for _, r := range setup.ROMs {
		known[r.ID] = r
	}
	for id, mediaID := range req.ROMs {
		r, ok := known[id]
		if !ok || protocol.ValidateDigest(mediaID) != nil {
			return catalog.CoreEntry{}, romAdmissionError()
		}
		m, err := s.CoreMedia(ctx, mediaID)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		if !protocol.AdmitROMFileSize(r.ID, r.SourceSize, m.Size) {
			return catalog.CoreEntry{}, romAdmissionError()
		}
	}
	firmwareRequired := req.FirmwareRequired || len(setup.Descriptor.ROMs) > 0
	if req.FirmwareRequired && setup.Descriptor.Format != 4 {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	var entry catalog.CoreEntry
	for _, existing := range setup.Entries {
		if existing.Title == strings.TrimSpace(req.Title) {
			if existing.PackageID != req.PackageID || !sameSlotMediaSelection(existing.Media, req.Media) || existing.FirmwareRequired != firmwareRequired {
				return catalog.CoreEntry{}, setupTitleTaken(existing.Title)
			}
			entry = existing
			break
		}
	}
	if entry.GameID == "" {
		newID, err := s.localCoreEntryID(ctx, req.Title, req.CoreID, req.PackageID)
		if err != nil {
			return entry, mapCoreEntryError(err)
		}
		if err := s.cleanupRetainedEntry(ctx, newID); err != nil {
			return entry, err
		}
		if firmwareRequired {
			f, ok := s.catalog.(coreFirmwareCatalog)
			if !ok {
				return entry, canonicalError(protocol.CodeUnsupportedOperation, nil)
			}
			entry, err = f.CreateFirmwareRequiredEntry(ctx, req.Title, req.CoreID, req.PackageID, req.Media)
		} else if len(req.Media) > 0 {
			m, ok := s.catalog.(coreMediaCatalog)
			if !ok {
				return entry, canonicalError(protocol.CodeUnsupportedOperation, nil)
			}
			entry, err = m.CreateCoreMediaEntry(ctx, req.Title, req.CoreID, req.PackageID, req.Media)
		} else {
			entry, err = store.CreateCoreEntry(ctx, req.Title, req.CoreID, req.PackageID)
		}
		if err != nil {
			return entry, mapCoreEntryError(err)
		}
	}
	for _, r := range setup.ROMs {
		id := req.ROMs[r.ID]
		if id == "" || r.Binding != "entry" {
			continue
		}
		romStore, ok := s.catalog.(coreROMCatalog)
		if !ok {
			return entry, canonicalError(protocol.CodeUnsupportedOperation, nil)
		}
		current, err := romStore.CoreEntryROM(ctx, entry.GameID, r.ID)
		if err != nil {
			return entry, romSelectionError(err)
		}
		if requirement := romRequirement(setup.Descriptor, r.ID); requirement != nil {
			if id, err = s.machineROMImage(ctx, entry, requirement, id); err != nil {
				return entry, err
			}
		}
		if current.MediaID == id && current.PackageID == entry.PackageID && current.ROMID == r.ID {
			continue
		}
		if current.MediaID != "" {
			return entry, setupTitleTaken(entry.Title)
		}
		if requirement := setup.Descriptor.ROM; requirement != nil && requirement.ID == r.ID && requirement.SourceSize == r.SourceSize {
			if fw, ok := s.bundledFirmwareFor(entry.CoreID, requirement); ok && id == fw.MediaID {
				continue
			}
		}
		_, err = romStore.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, r.ID, r.SourceSize, "", id)
		if err != nil {
			return entry, romSelectionError(err)
		}
	}
	return entry, nil
}

func setupTitleTaken(title string) error {
	return &protocol.APIError{Code: protocol.CodeStaleRevision, Phase: "request", ForUser: true,
		Message: fmt.Sprintf("Your library already has %q with other settings. Choose another name.", title)}
}
