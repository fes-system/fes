package fogcast

import (
	"context"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/spectrumsnapshots"
)

// LoadKey is one key of a computer's load command: a USB HID usage with the
// modifiers held during it, and a pause to leave before it.
type LoadKey struct {
	Usage, Modifiers uint8
	Pause            time.Duration
}

// LoadKeys is what starts the medium a title has in its drive, and how long
// the computer takes from reset to the prompt that reads it.
type LoadKeys struct {
	Boot time.Duration
	Keys []LoadKey
}

const (
	// bootTime is the wait from the launch to the prompt. Each ROM clears its
	// memory before it reads the keyboard, and a key pressed earlier is lost.
	// On a DE25 the slowest, a 48K Spectrum and a C64 with Commodore's ROM,
	// took keys after 2 s.
	bootTime = 3 * time.Second

	holdControl = 1 << 0 // SYMBOL SHIFT on a Spectrum
	holdShift   = 1 << 1

	usageJ       = 0x0d
	usageP       = 0x13
	usageR       = 0x15
	usageW       = 0x1a
	usageEnter   = 0x28
	usageRunStop = 0x29
)

var (
	// LOAD "" on a ZX81 and on a 48K Spectrum, whose J key types LOAD.
	zx81Load       = LoadKeys{bootTime, []LoadKey{{Usage: usageJ}, {Usage: usageP, Modifiers: holdShift}, {Usage: usageP, Modifiers: holdShift}, {Usage: usageEnter}}}
	spectrum48Load = LoadKeys{bootTime, []LoadKey{{Usage: usageJ}, {Usage: usageP, Modifiers: holdControl}, {Usage: usageP, Modifiers: holdControl}, {Usage: usageEnter}}}
	// The ZX80's LOAD is its W key and takes no name. Its tapes never start by
	// themselves, so RUN, the R key, follows once the copy is done.
	zx80Load = LoadKeys{bootTime, []LoadKey{{Usage: usageW}, {Usage: usageEnter}, {Usage: usageR, Pause: time.Second}, {Usage: usageEnter}}}
	// The first line of the 128K and +3 menus loads a tape.
	spectrumMenuLoad = LoadKeys{bootTime, []LoadKey{{Usage: usageEnter}}}
	// SHIFT+RUN/STOP ends the line with a LOAD and then types RUN. BASIC drops
	// the rest of a line once its first LOAD is done, so the load before the
	// colon is the one that counts. Commodore's ROM would read the tape from
	// the shortcut alone and the bundled ROM the disk.
	c64TapeLoad = LoadKeys{bootTime, c64Load(nil)}
	c64DiskLoad = LoadKeys{bootTime, c64Load([]LoadKey{
		{Usage: 0x1f, Modifiers: holdShift}, {Usage: 0x30}, {Usage: 0x1f, Modifiers: holdShift}, // "*"
		{Usage: 0x36}, {Usage: 0x25}, {Usage: 0x36}, {Usage: 0x1e}, // ,8,1
	})}
)

func c64Load(arguments []LoadKey) []LoadKey {
	keys := append([]LoadKey{{Usage: 0x0f}, {Usage: 0x12}, {Usage: 0x04}, {Usage: 0x07}}, arguments...)
	return append(keys, LoadKey{Usage: 0x34}, LoadKey{Usage: usageRunStop, Modifiers: holdShift})
}

// LoadKeys returns the keys that load the title's tape or disk. It is empty
// when nothing is in the drive, or when the computer starts it by itself, as
// it does a Spectrum snapshot or disk.
func (s *Service) LoadKeys(ctx context.Context, gameID string) (LoadKeys, error) {
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil || len(entry.Media) == 0 {
		return LoadKeys{}, err
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil {
		return LoadKeys{}, err
	}
	if !protocol.DeclaresSpectrumTape(inspection.Descriptor) {
		return loadKeysFor(entry, inspection.Descriptor, 0), nil
	}
	model := familyModels[entry.CoreID].model
	if protocol.DeclaresMachineModel(inspection.Descriptor) {
		saved, err := s.CoreSettings(ctx, gameID)
		if err != nil {
			return LoadKeys{}, err
		}
		if saved.MachineModel != nil {
			model = saved.MachineModel.Model
		}
	}
	return loadKeysFor(entry, inspection.Descriptor, model), nil
}

func loadKeysFor(entry catalog.CoreEntry, descriptor corepackage.Descriptor, model uint16) LoadKeys {
	switch {
	case protocol.DeclaresZx81Tape(descriptor):
		tape, ok := entry.Slot(protocol.Zx81TapeUnit)
		switch {
		case ok && protocol.AdmitZx80TapeMediaName(tape.Name):
			return zx80Load
		case ok && protocol.AdmitTapeMediaName(tape.Name):
			return zx81Load
		}
	case protocol.DeclaresSpectrumTape(descriptor):
		if _, disk := entry.Slot(protocol.SpectrumDiskUnit); disk {
			return LoadKeys{}
		}
		tape, ok := entry.Slot(protocol.SpectrumTapeUnit)
		switch {
		case !ok || tape.Name == "" || spectrumsnapshots.Admit(tape.Name):
		case model == 0:
			return spectrum48Load
		default:
			return spectrumMenuLoad
		}
	case protocol.DeclaresC64Disk(descriptor):
		if _, disk := entry.Slot(protocol.C64DiskUnit); disk {
			return c64DiskLoad
		}
		if _, tape := entry.Slot(protocol.C64TapeUnit); tape {
			return c64TapeLoad
		}
	}
	return LoadKeys{}
}
