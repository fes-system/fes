package fogcast

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/spectrumdisks"
	"github.com/fes-system/fes/sources/software/internal/spectrumsnapshots"
	"github.com/fes-system/fes/sources/software/protocol"
)

// familyModel is the family core that runs a machine which used to have its
// own core, and the model setting that selects it.
type familyModel struct {
	coreID string
	model  uint16
	// stockMemory: the old DE25 core had the machine's own memory, and the
	// family core has that as a setting.
	stockMemory bool
}

// familyModels lists the retired single-machine cores. A package never names
// the cores it replaces, so titles made with them are known by core id here.
var familyModels = map[string]familyModel{
	"fes.zx80":           {coreID: "fes.zx81", model: zx80Model, stockMemory: true},
	"fes.ts1000":         {coreID: "fes.zx81", model: 2, stockMemory: true},
	"fes.ts1500":         {coreID: "fes.zx81", model: 3, stockMemory: true},
	"fes.spectrum128":    {coreID: "fes.spectrum", model: spectrum128Model},
	"fes.spectrum-plus3": {coreID: "fes.spectrum", model: spectrumPlus3Model},
	"fes.pentagon":       {coreID: "fes.spectrum", model: pentagonModel},
	"fes.c64-ntsc":       {coreID: "fes.c64", model: 1},
	"fes.c64-early-ntsc": {coreID: "fes.c64", model: 2},
	"fes.c64-pal-n":      {coreID: "fes.c64", model: 3},
	"fes.c64c":           {coreID: "fes.c64", model: 4},
	"fes.c64c-ntsc":      {coreID: "fes.c64", model: 5},
}

// familyModelFor reports the model that keeps a title of an old core the same
// machine on package next.
func familyModelFor(coreID string, next corepackage.Descriptor) (familyModel, bool) {
	family, ok := familyModels[coreID]
	return family, ok && next.Core.ID == family.coreID && protocol.DeclaresMachineModel(next)
}

// moveToFamilyCore moves a title of a retired single-machine core to the
// installed family core before it starts. The old package still runs, so a
// title that cannot move now starts as it always did.
func (s *Service) moveToFamilyCore(ctx context.Context, entry catalog.CoreEntry) {
	if _, ok := familyModels[entry.CoreID]; !ok || s.corePackages == nil {
		return
	}
	current, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil {
		return
	}
	packages, err := s.corePackages.List(ctx)
	if err != nil {
		return
	}
	for _, next := range packages {
		if _, ok := familyModelFor(entry.CoreID, next.Descriptor); !ok || next.Descriptor.Target != current.Descriptor.Target {
			continue
		}
		if _, err := s.SelectCoreEntry(ctx, entry.GameID, entry.PackageID, next.PackageID); err != nil {
			log.Printf("title %s stays on %s: %v", entry.GameID, entry.CoreID, err)
		}
		return
	}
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
	if family.stockMemory && old.Descriptor.Target.Platform == "de25_nano" {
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
	if old.ROM.ID == next.ROM.ID && old.ROM.SourceSize == next.ROM.SourceSize {
		return &catalog.CoreEntryROM{ROMID: next.ROM.ID, MediaID: chosen.MediaID, SourceSize: next.ROM.SourceSize}, nil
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

// zx80Model is the ZX81-family model that loads .o files; the others load .p.
const zx80Model = 1

// The Spectrum models past the 48K (0). The +2A/+3 reads .dsk disks and the
// Pentagon .trd and .scl ones.
const (
	spectrum128Model   = 1
	spectrumPlus3Model = 2
	pentagonModel      = 3
)

// spectrumDiskModel returns the Spectrum model that reads a disk file.
func spectrumDiskModel(name string) (uint16, bool) {
	switch {
	case spectrumdisks.Plus3.Admit(name):
		return spectrumPlus3Model, true
	case spectrumdisks.TRDOS.Admit(name):
		return pentagonModel, true
	}
	return 0, false
}

// modelForMedia returns the model a family title needs for a file just chosen
// on unit, starting from its current one.
func (s *Service) modelForMedia(ctx context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor, unit uint8, name string, current uint16) uint16 {
	switch {
	case protocol.DeclaresZx81Tape(descriptor) && unit == protocol.Zx81TapeUnit:
		switch {
		case protocol.AdmitZx80TapeMediaName(name):
			return zx80Model
		case protocol.AdmitTapeMediaName(name) && current == zx80Model:
			return 0
		}
	case protocol.DeclaresSpectrumTape(descriptor) && unit == protocol.SpectrumDiskUnit:
		if model, ok := spectrumDiskModel(name); ok {
			return model
		}
	case protocol.DeclaresSpectrumTape(descriptor) && spectrumsnapshots.Admit(name):
		switch s.snapshotMachine(ctx, entry, unit) {
		case spectrumsnapshots.Machine128K:
			if current == 0 {
				return spectrum128Model
			}
		case spectrumsnapshots.MachinePlus3:
			return spectrumPlus3Model
		}
	}
	return current
}

// snapshotMachine returns the machine a title's snapshot was taken on. A file
// that is not a snapshot is refused at launch, so here it asks for no model.
func (s *Service) snapshotMachine(ctx context.Context, entry catalog.CoreEntry, unit uint8) spectrumsnapshots.Machine {
	slot, chosen := entry.Slot(unit)
	store, ok := s.catalog.(coreMediaCatalog)
	if !chosen || !ok {
		return spectrumsnapshots.Machine48K
	}
	_, reader, err := store.OpenCoreMedia(ctx, slot.MediaID)
	if err != nil {
		return spectrumsnapshots.Machine48K
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, protocol.SpectrumTapeImageMaxBytes))
	if err != nil {
		return spectrumsnapshots.Machine48K
	}
	snapshot, err := spectrumsnapshots.Read(data)
	if err != nil {
		return spectrumsnapshots.Machine48K
	}
	return snapshot.Machine
}

// pickModelForMedia switches a family title to a machine that can load the
// file just chosen for it. The file stays chosen when the kit cannot take the
// setting now.
func (s *Service) pickModelForMedia(ctx context.Context, entry catalog.CoreEntry, unit uint8, name string) {
	if unit != 0 && unit != protocol.SpectrumDiskUnit {
		return
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil || !protocol.DeclaresMachineModel(inspection.Descriptor) {
		return
	}
	saved, err := s.CoreSettings(ctx, entry.GameID)
	if err == nil {
		if saved.MachineModel == nil {
			return
		}
		settings := *saved.MachineModel
		settings.Model = s.modelForMedia(ctx, entry, inspection.Descriptor, unit, name, settings.Model)
		if settings.Model == saved.MachineModel.Model {
			return
		}
		_, err = s.SetCoreSettings(ctx, entry.GameID, protocol.CoreSettingsUpdate{
			ExpectedPackageID: entry.PackageID, ExpectedRevision: saved.Revision, MachineModel: &settings,
		})
	}
	if err != nil {
		log.Printf("title %s keeps its model for %s: %v", entry.GameID, name, err)
	}
}

// modelROMPresent refuses a model whose part of a family image holds no ROM.
func modelROMPresent(requirement *corepackage.ROM, image []byte, model uint16) error {
	if requirement == nil || int64(len(image)) != requirement.SourceSize {
		return nil
	}
	part, ok := protocol.ModelROMPart(requirement.ID, requirement.SourceSize, model)
	if !ok || len(bytes.Trim(image[part.Offset:part.Offset+part.Size], "\xff")) != 0 {
		return nil
	}
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request",
		Message: fmt.Sprintf("this model has no ROM yet; choose its %d-byte ROM file for the title first", part.Size)}
}

// chosenModelROM checks the ROM a title would launch with before it takes a
// model. A title with no ROM at all is refused at launch.
func (s *Service) chosenModelROM(ctx context.Context, entry catalog.CoreEntry, model uint16) error {
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil || inspection.Descriptor.ROM == nil || !protocol.FamilyROM(inspection.Descriptor.ROM.ID, inspection.Descriptor.ROM.SourceSize) {
		return nil
	}
	_, image, err := s.readCoreEntryROM(ctx, entry, inspection.Descriptor)
	if err != nil {
		return nil
	}
	return modelROMPresent(inspection.Descriptor.ROM, image, model)
}

// mediaModelROM refuses a launch whose disk needs a Spectrum with no ROM.
func mediaModelROM(entry catalog.CoreEntry, descriptor corepackage.Descriptor, image []byte) error {
	slot, ok := entry.Slot(protocol.SpectrumDiskUnit)
	if !ok || !protocol.DeclaresMachineModel(descriptor) || !protocol.DeclaresSpectrumTape(descriptor) {
		return nil
	}
	model, ok := spectrumDiskModel(slot.Name)
	if !ok {
		return nil
	}
	return modelROMPresent(descriptor.ROM, image, model)
}

// liveDiskModel refuses a disk for a drive the playing title's model does not
// have. Caller holds lifecycle admission.
func (s *Service) liveDiskModel(ctx context.Context, descriptor corepackage.Descriptor, unit protocol.MediaUnitBinding, name string) error {
	needed, ok := spectrumDiskModel(name)
	if !ok || !protocol.DeclaresMachineModel(descriptor) {
		return nil
	}
	s.executionMu.Lock()
	play := s.plays[unit.Target]
	s.executionMu.Unlock()
	if play.gameID == "" || play.packageID != unit.PackageID {
		return nil
	}
	saved, err := s.inspectInstalledCoreData(ctx, unit.PackageID, play.gameID, nil)
	if err != nil || saved.MachineModel == nil || saved.MachineModel.Model == needed {
		return nil
	}
	machine := "+2A/+3"
	if needed == pentagonModel {
		machine = "Pentagon"
	}
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request",
		Message: "this disk needs the " + machine + " model; choose it in Core settings and start the title again"}
}
