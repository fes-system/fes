package fogcast

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
)

type stubTwoROMCatalog struct {
	serviceCatalog
	entry catalog.CoreEntry
	roms  map[string]catalog.CoreEntryROM
}

func (s *stubTwoROMCatalog) CreateCoreEntry(context.Context, string, string, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}
func (s *stubTwoROMCatalog) SelectCoreEntry(context.Context, string, string, string, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}
func (s *stubTwoROMCatalog) CoreEntry(_ context.Context, id string) (catalog.CoreEntry, error) {
	if id != s.entry.GameID {
		return catalog.CoreEntry{}, catalog.ErrCoreEntryNotFound
	}
	return s.entry, nil
}
func (s *stubTwoROMCatalog) CoreEntries(context.Context) ([]catalog.CoreEntry, error) {
	return []catalog.CoreEntry{s.entry}, nil
}
func (s *stubTwoROMCatalog) CoreEntryROM(_ context.Context, _ string, romID string) (catalog.CoreEntryROM, error) {
	return s.roms[romID], nil
}
func (s *stubTwoROMCatalog) SelectCoreEntryROM(context.Context, string, string, string, int64, string, string) (catalog.CoreEntryROM, error) {
	return catalog.CoreEntryROM{}, nil
}

type stubInspectPackageStore struct {
	corePackageStore
	insp corepackage.Inspection
}

func (s *stubInspectPackageStore) Inspect(context.Context, string) (corepackage.Inspection, error) {
	return s.insp, nil
}

func TestCaptureTwoROMSourcesSelectsByDescriptorNotCoreID(t *testing.T) {
	pkgID := strings.Repeat("a", 64)
	biosID := strings.Repeat("b", 64)
	cartID := strings.Repeat("c", 64)
	svc := &Service{
		catalog: &stubTwoROMCatalog{
			entry: catalog.CoreEntry{GameID: "game-1", CoreID: "org.two-rom", PackageID: pkgID},
			roms: map[string]catalog.CoreEntryROM{
				"bios": {MediaID: biosID},
				"cart": {MediaID: cartID},
			},
		},
		corePackages: &stubInspectPackageStore{
			insp: corepackage.Inspection{
				PackageID: pkgID,
				Descriptor: corepackage.Descriptor{
					Format: 4,
					Core:   corepackage.Core{ID: "org.two-rom"},
					ROMs: []corepackage.ROMRequirement{
						{ID: "bios", Role: "firmware"},
						{ID: "cart", Role: "cartridge"},
					},
				},
			},
		},
	}
	got, err := svc.captureTwoROMSources("game-1")
	if err != nil {
		t.Fatalf("captureTwoROMSources returned unexpected error: %v", err)
	}
	if got == nil || got.packageID != pkgID || got.biosID != biosID || got.cartID != cartID {
		t.Fatalf("captureTwoROMSources = %+v", got)
	}
	// Format-2 package with any core ID returns nil without error.
	svc.corePackages = &stubInspectPackageStore{
		insp: corepackage.Inspection{
			PackageID:  pkgID,
			Descriptor: corepackage.Descriptor{Format: 2, Core: corepackage.Core{ID: "org.two-rom"}},
		},
	}
	got, err = svc.captureTwoROMSources("game-1")
	if err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for format-2 package, got (%+v, %v)", got, err)
	}
}
