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
// own package, and the model setting that selects it.
type familyModel struct {
	coreID string
	model  uint16
	// stockMemory: the old DE25 core had the machine's own memory, and the
	// family core has that as a setting.
	stockMemory bool
}

// familyModels lists the cores that came as single-machine packages. A package
// never names the cores it replaces, so titles are known by core id here.
var familyModels = map[string]familyModel{
	"fes.zx81":           {coreID: "fes.zx81", model: 0, stockMemory: true},
	"fes.zx80":           {coreID: "fes.zx81", model: zx80Model, stockMemory: true},
	"fes.ts1000":         {coreID: "fes.zx81", model: 2, stockMemory: true},
	"fes.ts1500":         {coreID: "fes.zx81", model: 3, stockMemory: true},
	"fes.spectrum":       {coreID: "fes.spectrum", model: 0},
	"fes.spectrum128":    {coreID: "fes.spectrum", model: spectrum128Model},
	"fes.spectrum-plus3": {coreID: "fes.spectrum", model: spectrumPlus3Model},
	"fes.pentagon":       {coreID: "fes.spectrum", model: pentagonModel},
	"fes.c64":            {coreID: "fes.c64", model: 0},
	"fes.c64-ntsc":       {coreID: "fes.c64", model: 1},
	"fes.c64-early-ntsc": {coreID: "fes.c64", model: 2},
	"fes.c64-pal-n":      {coreID: "fes.c64", model: 3},
	"fes.c64c":           {coreID: "fes.c64", model: 4},
	"fes.c64c-ntsc":      {coreID: "fes.c64", model: 5},
}

// familyModelFor reports the model that keeps a title on the single-machine
// package current the same machine on package next.
func familyModelFor(current, next corepackage.Descriptor) (familyModel, bool) {
	family, ok := familyModels[current.Core.ID]
	return family, ok && !protocol.DeclaresMachineModel(current) && next.Core.ID == family.coreID && protocol.DeclaresMachineModel(next)
}

// prepareFamilyTitle moves a title to its family core and picks the model its
// media needs. A kit keeps its own models, so this runs once placement has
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
	return s.pickModelForMedia(ctx, moved)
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

// modelForMedia returns how a title's files change its model: the result maps
// the current model to one that can load them. It is nil when any model can. A
// disk comes last, since only one model has its drive.
func (s *Service) modelForMedia(ctx context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor) func(uint16) uint16 {
	only := func(model uint16) func(uint16) uint16 { return func(uint16) uint16 { return model } }
	if protocol.DeclaresZx81Tape(descriptor) {
		tape, _ := entry.Slot(protocol.Zx81TapeUnit)
		switch {
		case protocol.AdmitZx80TapeMediaName(tape.Name):
			return only(zx80Model)
		case protocol.AdmitTapeMediaName(tape.Name):
			return func(current uint16) uint16 {
				if current == zx80Model {
					return 0
				}
				return current
			}
		}
		return nil
	}
	if !protocol.DeclaresSpectrumTape(descriptor) {
		return nil
	}
	if disk, ok := entry.Slot(protocol.SpectrumDiskUnit); ok {
		if model, ok := spectrumDiskModel(disk.Name); ok {
			return only(model)
		}
	}
	if tape, ok := entry.Slot(0); ok && spectrumsnapshots.Admit(tape.Name) {
		switch s.snapshotMachine(ctx, entry, 0) {
		case spectrumsnapshots.Machine128K:
			return func(current uint16) uint16 { return max(current, spectrum128Model) }
		case spectrumsnapshots.MachinePlus3:
			return only(spectrumPlus3Model)
		}
	}
	return nil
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

// pickModelForMedia switches a family title to a machine that can load its
// files. It runs when a file is chosen and again at launch, since the kit may
// be away for the first.
func (s *Service) pickModelForMedia(ctx context.Context, entry catalog.CoreEntry) error {
	if _, ok := familyModels[entry.CoreID]; !ok {
		return nil
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil || !protocol.DeclaresMachineModel(inspection.Descriptor) {
		return nil
	}
	needed := s.modelForMedia(ctx, entry, inspection.Descriptor)
	if needed == nil {
		return nil
	}
	saved, err := s.CoreSettings(ctx, entry.GameID)
	if err != nil {
		return err
	}
	if saved.MachineModel == nil || needed(saved.MachineModel.Model) == saved.MachineModel.Model {
		return nil
	}
	settings := *saved.MachineModel
	settings.Model = needed(settings.Model)
	_, err = s.SetCoreSettings(ctx, entry.GameID, protocol.CoreSettingsUpdate{
		ExpectedPackageID: entry.PackageID, ExpectedRevision: saved.Revision, MachineModel: &settings,
	})
	return err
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

// launchModelROM refuses a launch of a model with no ROM in image: the one its
// disk needs, or the one saved on the kit. Caller holds lifecycle admission.
func (s *Service) launchModelROM(ctx context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor, image []byte) error {
	if err := mediaModelROM(entry, descriptor, image); err != nil {
		return err
	}
	if !protocol.DeclaresMachineModel(descriptor) || descriptor.ROM == nil || !blankModelROM(descriptor.ROM, image) {
		return nil
	}
	saved, err := s.inspectInstalledCoreData(ctx, entry.PackageID, entry.GameID, nil)
	if err != nil || saved.MachineModel == nil {
		return err
	}
	return modelROMPresent(descriptor.ROM, image, saved.MachineModel.Model)
}

// blankModelROM reports whether any model's part of a family image has no ROM,
// so a launch with every ROM need not ask the kit for its model.
func blankModelROM(requirement *corepackage.ROM, image []byte) bool {
	for model := uint16(0); ; model++ {
		if _, ok := protocol.ModelROMPart(requirement.ID, requirement.SourceSize, model); !ok {
			return false
		}
		if modelROMPresent(requirement, image, model) != nil {
			return true
		}
	}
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
