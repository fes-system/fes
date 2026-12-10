package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreExpansionCatalog interface {
	ImportCoreExpansion(context.Context, expansion.Asset) (catalog.CoreExpansion, error)
	CoreExpansions(context.Context) ([]catalog.CoreExpansion, error)
	ReadCoreExpansion(context.Context, string) (expansion.Asset, error)
	CoreEntryExpansion(context.Context, string) (catalog.CoreEntryExpansion, error)
	SelectCoreEntryExpansion(context.Context, string, string, string, string) (catalog.CoreEntryExpansion, error)
}

func expansionError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, catalog.ErrCoreExpansionNotFound) || errors.Is(err, catalog.ErrInvalidCoreExpansion) {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", Message: "selected expansion is unavailable or incompatible with the exact core package"}
	}
	return mapCoreEntryError(err)
}
func (s *Service) ImportCoreExpansion(ctx context.Context, size int64, body io.Reader) (catalog.CoreExpansion, error) {
	store, ok := s.catalog.(coreExpansionCatalog)
	if !ok {
		return catalog.CoreExpansion{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if size < 1 || size > expansion.MaxArchiveBytes {
		return catalog.CoreExpansion{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	data, err := io.ReadAll(io.LimitReader(body, size+1))
	if err != nil || int64(len(data)) != size {
		return catalog.CoreExpansion{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	asset, err := expansion.ReadAsset(bytes.NewReader(data))
	if err != nil {
		return catalog.CoreExpansion{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	if asset.Manifest.SlotIndex != 0 {
		return s.importSlotCard(ctx, asset)
	}
	inspection, base, err := s.readInstalledCore(ctx, asset.Manifest.ShellPackageID)
	if err != nil {
		return catalog.CoreExpansion{}, err
	}
	if err = validateExpansionSelection(inspection, base, asset); err != nil {
		return catalog.CoreExpansion{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	result, err := store.ImportCoreExpansion(ctx, asset)
	return result, expansionError(err)
}
func (s *Service) CoreExpansions(ctx context.Context) ([]catalog.CoreExpansion, error) {
	store, ok := s.catalog.(coreExpansionCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return store.CoreExpansions(ctx)
}
func (s *Service) CoreEntryExpansion(ctx context.Context, gameID string) (catalog.CoreEntryExpansion, error) {
	store, ok := s.catalog.(coreExpansionCatalog)
	if !ok {
		return catalog.CoreEntryExpansion{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return store.CoreEntryExpansion(ctx, gameID)
}
func (s *Service) SelectCoreEntryExpansion(ctx context.Context, gameID, packageID, expected, id string) (catalog.CoreEntryExpansion, error) {
	store, ok := s.catalog.(coreExpansionCatalog)
	if !ok {
		return catalog.CoreEntryExpansion{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntryExpansion{}, err
	}
	defer release()
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil {
		return catalog.CoreEntryExpansion{}, err
	}
	selected, err := store.CoreEntryExpansion(ctx, gameID)
	if err != nil {
		return catalog.CoreEntryExpansion{}, expansionError(err)
	}
	if entry.PackageID != packageID || selected.ExpansionID != expected {
		return catalog.CoreEntryExpansion{}, expansionError(catalog.ErrCoreEntryConflict)
	}
	if id != "" {
		asset, err := store.ReadCoreExpansion(ctx, id)
		if err != nil {
			return catalog.CoreEntryExpansion{}, expansionError(err)
		}
		inspection, base, err := s.readInstalledCore(ctx, packageID)
		if err != nil {
			return catalog.CoreEntryExpansion{}, err
		}
		if err = validateExpansionSelection(inspection, base, asset); err != nil {
			return catalog.CoreEntryExpansion{}, expansionError(catalog.ErrInvalidCoreExpansion)
		}
	}
	value, err := store.SelectCoreEntryExpansion(ctx, gameID, packageID, expected, id)
	return value, expansionError(err)
}
func (s *Service) composeCoreEntry(ctx context.Context, entry catalog.CoreEntry, base []byte) (*corepackage.CompositionBundle, error) {
	store, ok := s.catalog.(coreExpansionCatalog)
	if !ok {
		return nil, nil
	}
	selected, err := store.CoreEntryExpansion(ctx, entry.GameID)
	if err != nil {
		return nil, expansionError(err)
	}
	if selected.ExpansionID == "" {
		return nil, nil
	}
	asset, err := store.ReadCoreExpansion(ctx, selected.ExpansionID)
	if err != nil {
		return nil, expansionError(err)
	}
	bundle, err := corepackage.ComposeArchive(base, asset)
	if err != nil {
		return nil, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	return &bundle, nil
}

// composeSlotEntry links a ROM-less multi-socket shell with the title's
// selected cards. It returns nil when the shell has no multi-socket bus or no
// card is selected, which keeps the plain package load.
func (s *Service) composeSlotEntry(ctx context.Context, entry catalog.CoreEntry, inspection corepackage.Inspection, base []byte) (*corepackage.SlotCompositionBundle, error) {
	store, ok := s.catalog.(coreSlotExpansionCatalog)
	if !ok || corepackage.SlotSockets(inspection.Descriptor) == nil {
		return nil, nil
	}
	cards, _, err := s.readSlotCards(ctx, store, entry, inspection, base)
	if err != nil || len(cards) == 0 {
		return nil, err
	}
	bundle, err := corepackage.ComposeSlotArchive(ctx, base, cards)
	if err != nil {
		return nil, slotExpansionUnavailable()
	}
	return &bundle, nil
}

func validateExpansionSelection(inspection corepackage.Inspection, base []byte, asset expansion.Asset) error {
	if inspection.Descriptor.Format == 5 {
		declared := false
		for _, contract := range inspection.Descriptor.Interfaces {
			if contract.ID == expansion.Slot {
				declared = contract.Major == 2 && contract.Minor == 0 && !contract.Required
			}
		}
		if !declared {
			return errors.New("static partial requires the declared optional ZX81 bus 2.0")
		}
		_, err := corepackage.ComposeStaticArchive(base, &asset)
		return err
	}
	if inspection.Descriptor.ROM != nil {
		return corepackage.ValidateExpansionArchive(base, asset)
	}
	_, err := corepackage.ComposeArchive(base, asset)
	return err
}

// Empty selection still carries the sealed base and its default persona.
// Selected personas use the same saved next-launch selection as other rear
// expansions. No full-chip image or initialized-ROM wrapper is produced.
func (s *Service) staticCoreLaunchSource(ctx context.Context, entry catalog.CoreEntry, inspection corepackage.Inspection, base []byte) (coreLoadSource, error) {
	var selected *expansion.Asset
	if store, ok := s.catalog.(coreExpansionCatalog); ok {
		selection, err := store.CoreEntryExpansion(ctx, entry.GameID)
		if err != nil {
			return coreLoadSource{}, expansionError(err)
		}
		if selection.ExpansionID != "" {
			asset, err := store.ReadCoreExpansion(ctx, selection.ExpansionID)
			if err != nil {
				return coreLoadSource{}, expansionError(err)
			}
			if err := validateExpansionSelection(inspection, base, asset); err != nil {
				return coreLoadSource{}, expansionError(catalog.ErrInvalidCoreExpansion)
			}
			selected = &asset
		}
	}
	bundle, err := corepackage.ComposeStaticArchive(base, selected)
	if err != nil {
		return coreLoadSource{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	if bundle.Composition.PackageID != entry.PackageID {
		return coreLoadSource{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	var transport bytes.Buffer
	if err := bundle.Write(&transport); err != nil {
		return coreLoadSource{}, expansionError(catalog.ErrInvalidCoreExpansion)
	}
	return coreLoadSource{size: int64(transport.Len()), body: bytes.NewReader(transport.Bytes()), entry: &entry, staticComposition: &bundle.Composition}, nil
}
