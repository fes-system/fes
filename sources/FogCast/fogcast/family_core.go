package fogcast

import (
	"context"
	"log"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// familyModel is the family core that runs a machine which used to have its
// own package, and the model setting that selects it.
type familyModel struct {
	coreID string
	model  uint16
}

// familyModels lists the cores that came as single-machine packages. A package
// never names the cores it replaces, so titles are known by core id here.
var familyModels = map[string]familyModel{
	"fes.zx81":   {coreID: "fes.zx81", model: 0},
	"fes.zx80":   {coreID: "fes.zx81", model: zx80Model},
	"fes.ts1000": {coreID: "fes.zx81", model: 2},
	"fes.ts1500": {coreID: "fes.zx81", model: 3},
}

// familyModelFor reports the model that keeps a title on the single-machine
// package current the same machine on package next.
func familyModelFor(current, next corepackage.Descriptor) (familyModel, bool) {
	family, ok := familyModels[current.Core.ID]
	return family, ok && !protocol.DeclaresMachineModel(current) && next.Core.ID == family.coreID && protocol.DeclaresMachineModel(next)
}

// prepareFamilyTitle moves a title to its family core and picks the model its
// tape needs. A kit keeps its own models, so this runs once placement has
// settled which kit starts the title.
func (s *Service) prepareFamilyTitle(ctx context.Context, entry catalog.CoreEntry, snap *launchSnapshot) error {
	ctx = WithSessionTarget(ctx, snap.requested)
	if snap.remoteSelection != nil {
		// Preparing a remote title gave it its tape.
		entry = snap.remoteSelection.entry
	}
	moved := s.moveToFamilyCore(ctx, entry)
	if moved.PackageID != entry.PackageID {
		if err := s.refreshMovedSnapshot(ctx, snap); err != nil {
			return err
		}
	}
	return s.pickModelForTape(ctx, moved)
}

// refreshMovedSnapshot captures the composition again after this launch moved
// its own title, so the drift checks do not refuse it.
func (s *Service) refreshMovedSnapshot(ctx context.Context, snap *launchSnapshot) error {
	if snap.remoteSelection != nil {
		selection, err := s.captureRemoteSelection(ctx, snap.gameID)
		if err != nil {
			return err
		}
		snap.remoteSelection = &selection
	}
	s.meshMu.Lock()
	project := s.meshExecute.Entry
	s.meshMu.Unlock()
	if snap.entryOK && project != nil {
		snap.entry, snap.entryOK = project(snap.gameID)
	}
	return nil
}

// moveToFamilyCore moves a title of a single-machine package to the
// installed family core before it starts. A title that cannot move now
// keeps its old package. It returns the entry to start.
func (s *Service) moveToFamilyCore(ctx context.Context, entry catalog.CoreEntry) catalog.CoreEntry {
	if _, ok := familyModels[entry.CoreID]; !ok || s.corePackages == nil {
		return entry
	}
	current, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil || protocol.DeclaresMachineModel(current.Descriptor) {
		return entry
	}
	packages, err := s.corePackages.List(ctx)
	if err != nil {
		return entry
	}
	for _, next := range packages {
		if _, ok := familyModelFor(current.Descriptor, next.Descriptor); !ok || next.Descriptor.Target != current.Descriptor.Target {
			continue
		}
		moved, err := s.SelectCoreEntry(ctx, entry.GameID, entry.PackageID, next.PackageID)
		if err != nil {
			log.Printf("title %s stays on package %s: %v", entry.GameID, entry.PackageID, err)
			return entry
		}
		return moved
	}
	return entry
}

// moveCoreEntryLocked saves the model on the kit, then moves the title. The
// model goes first: a move that stops between the two leaves the title on its
// old package. Caller holds lifecycle admission.
func (s *Service) moveCoreEntryLocked(ctx context.Context, entry catalog.CoreEntry, family familyModel, old, next CoreCompatibility) (catalog.CoreEntry, error) {
	store, ok := s.catalog.(interface {
		MoveCoreEntry(context.Context, string, string, string, string, string, *catalog.CoreEntryROM) (catalog.CoreEntry, error)
	})
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	rom, err := s.movedEntryROM(ctx, entry, old.Descriptor, next.Descriptor)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	saved, err := s.inspectInstalledCoreData(ctx, next.PackageID, entry.GameID, nil)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	settings := protocol.MachineModelSettings{Model: family.model}
	if old.Descriptor.Target.Platform == "de25_nano" {
		// The DE25 cores had each machine's own memory, the DE10 ones 16 KiB.
		settings.Memory = 1
	}
	if _, err := s.inspectInstalledCoreData(ctx, next.PackageID, entry.GameID, &protocol.CoreSettingsUpdate{
		ExpectedPackageID: next.PackageID, ExpectedRevision: saved.Revision, MachineModel: &settings,
	}); err != nil {
		return catalog.CoreEntry{}, err
	}
	moved, err := store.MoveCoreEntry(ctx, entry.GameID, entry.CoreID, entry.PackageID, family.coreID, next.PackageID, rom)
	return moved, mapCoreEntryError(err)
}

// movedEntryROM puts the ROM a title had chosen into the family image. A title
// on the built-in ROM needs none: the family core has its own.
func (s *Service) movedEntryROM(ctx context.Context, entry catalog.CoreEntry, old, next corepackage.Descriptor) (*catalog.CoreEntryROM, error) {
	roms, ok := s.catalog.(coreROMCatalog)
	if !ok || old.ROM == nil || next.ROM == nil {
		return nil, nil
	}
	chosen, err := roms.CoreEntryROM(ctx, entry.GameID, old.ROM.ID)
	if err != nil {
		return nil, romSelectionError(err)
	}
	if chosen.MediaID == "" {
		return nil, nil
	}
	if _, ok := protocol.MachineROMPartFor(next.ROM.ID, next.ROM.SourceSize, chosen.SourceSize); !ok {
		return nil, romAdmissionError()
	}
	entry.CoreID = next.Core.ID
	image, err := s.machineROMImage(ctx, entry, next.ROM, chosen.MediaID)
	if err != nil {
		return nil, err
	}
	return &catalog.CoreEntryROM{ROMID: next.ROM.ID, MediaID: image, SourceSize: next.ROM.SourceSize}, nil
}

// zx80Model is the family model that loads .o files; the others load .p.
const zx80Model = 1

// pickModelForTape switches a family title to a machine that can load its
// tape: a .o file needs the ZX80, a .p file any other model. It runs when the
// tape is chosen and again at launch, since the kit may be away for the first.
func (s *Service) pickModelForTape(ctx context.Context, entry catalog.CoreEntry) error {
	tape, ok := entry.Slot(protocol.Zx81TapeUnit)
	zx80 := protocol.AdmitZx80TapeMediaName(tape.Name)
	if !ok || !zx80 && !protocol.AdmitTapeMediaName(tape.Name) {
		return nil
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil || !protocol.DeclaresMachineModel(inspection.Descriptor) || !protocol.DeclaresZx81Tape(inspection.Descriptor) {
		return nil
	}
	saved, err := s.CoreSettings(ctx, entry.GameID)
	if err != nil {
		return err
	}
	if saved.MachineModel == nil || (saved.MachineModel.Model == zx80Model) == zx80 {
		return nil
	}
	settings := *saved.MachineModel
	settings.Model = 0
	if zx80 {
		settings.Model = zx80Model
	}
	_, err = s.SetCoreSettings(ctx, entry.GameID, protocol.CoreSettingsUpdate{
		ExpectedPackageID: entry.PackageID, ExpectedRevision: saved.Revision, MachineModel: &settings,
	})
	return err
}
