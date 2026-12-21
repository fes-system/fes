package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type hardwareExpansionFamily struct {
	label, description string
	inProgress         bool
}

// zx81FamilyID is the catalog family_id of the machines built from the ZX81
// shell. The setup family picker lists the installed members from their
// saved catalog entries.
const zx81FamilyID = "zx81"

var hardwareExpansionFamilies = []hardwareExpansionFamily{
	{"16K RAM", "Memory expansion for the Sinclair ZX81 rear connector. Select a compatible RAM archive.", false},
	{"Zon X", "Zon X sound expansion. Implementation is in progress.", true},
	{"QS Character Board", "Quicksilva programmable character expansion. Implementation is in progress.", true},
}

func (a *App) openHardwarePickerLocked(action rooms.Action) {
	if a.client == nil || a.session.State == "active" || a.stopPhase == "stopping" || a.retryStopLock || a.launch.Phase == "launching" {
		a.status = "Stop the machine before choosing its next setup."
		return
	}
	if protocol.ValidateGameID(action.GameID) != nil || protocol.ValidateDigest(action.PackageID) != nil {
		a.status = "Refresh the machine setup."
		return
	}
	a.resetCoreLibraryLocked()
	s := &a.coreLibrary
	s.HardwareGameID = action.GameID
	s.HardwarePackageID = action.PackageID
	s.HardwareCoreID = action.CoreID
	s.ExpectedMediaID = action.ExpectedMediaID
	s.Ref = nil
	s.Setup = nil
	s.PickID = ""
	s.Tapes = nil
	s.Index = 0
	s.Online = true
	if action.Kind == rooms.ActionHardwareImportExpansion {
		s.HardwareMode = "expansions"
		s.Status = "Choose an expansion type, then import its archive. Fitting is a separate action."
		return
	}
	// The hardware room lists only machines whose package declares the ZX81
	// cassette unit. The host offers starter tapes only to a package that
	// takes ZX81 .p programs, whatever its core id.
	s.HardwareMode = "tapes"
	s.Status = "Loading cassettes…"
	var tapes []hostclient.HardwareTape
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		var err error
		tapes, err = a.client.ZX81TapesForGame(ctx, action.GameID)
		return err
	}, func() {
		s.Tapes = tapes
		s.Status = "Choose a cassette for the next start. After starting, type LOAD \"\", then RUN."
		if len(tapes) > 0 {
			s.Status += " Each starter tape shows its recommended RAM."
		}
	})
}

func (a *App) hardwarePickerRowsLocked() []FirmwarePickerRow {
	s := &a.coreLibrary
	rows := []FirmwarePickerRow{}
	if s.HardwareMode == "expansions" {
		for i, f := range hardwareExpansionFamilies {
			label := f.label
			if f.inProgress {
				label += " · In progress"
			}
			rows = append(rows, FirmwarePickerRow{Name: label, Kind: "family:" + strconv.Itoa(i), Selectable: true})
		}
		return rows
	}
	importLabel := "Import a .p cassette…"
	if s.HardwareCoreID == "fes.zx80" {
		importLabel = "Import a .o cassette…"
	}
	rows = append(rows, FirmwarePickerRow{Name: "No cassette · start BASIC", Kind: "empty-tape", Selectable: true}, FirmwarePickerRow{Name: importLabel, Kind: "import-tape", Selectable: true})
	for _, t := range s.Tapes {
		rows = append(rows, FirmwarePickerRow{Name: fmt.Sprintf("%s · %dK RAM · %s", t.Name, t.RAMKB, t.License), Kind: "tape:" + t.ID, Selectable: true})
	}
	return rows
}

func (a *App) handleHardwarePickerLocked(row FirmwarePickerRow) {
	s := &a.coreLibrary
	if strings.HasPrefix(row.Kind, "family:") {
		index, err := strconv.Atoi(strings.TrimPrefix(row.Kind, "family:"))
		if err != nil || index < 0 || index >= len(hardwareExpansionFamilies) {
			return
		}
		s.ExpansionFamily = index
		s.PickID = "expansion"
		s.Status = hardwareExpansionFamilies[index].description + " Archive must match this exact installed core."
	} else if row.Kind == "import-tape" {
		s.PickID = "tape"
		if s.HardwareCoreID == "fes.zx80" {
			s.Status = "Choose a .o / .O file of 1–16384 bytes on this launcher."
		} else {
			s.Status = "Choose a .p / .P file of 1–16384 bytes on this launcher."
		}
	} else if row.Kind == "empty-tape" {
		a.selectHardwareTapeLocked(nil)
		return
	} else if strings.HasPrefix(row.Kind, "tape:") {
		for _, t := range s.Tapes {
			if row.Kind == "tape:"+t.ID {
				a.selectHardwareTapeLocked(&t)
				return
			}
		}
		return
	} else {
		return
	}
	s.Files = a.storagePickerRootsLocked("media")
	a.refreshStorageRootsLocked()
	s.Path = ""
	s.Index = 0
}

func (a *App) selectHardwareTapeLocked(tape *hostclient.HardwareTape) {
	s := &a.coreLibrary
	game, pkg, expected := s.HardwareGameID, s.HardwarePackageID, s.ExpectedMediaID
	var selected hostclient.CoreEntry
	name, controls := "No cassette", "Start opens BASIC."
	if tape != nil {
		name, controls = tape.Name, tape.Controls
	}
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		role, id := "", ""
		if tape != nil {
			var err error
			role, err = a.zx81HardwareTapeRole(ctx, pkg)
			if err != nil {
				return err
			}
			if tape.MediaID != "" {
				if protocol.ValidateDigest(tape.MediaID) != nil {
					return fmt.Errorf("invalid saved cassette")
				}
				id = tape.MediaID
			} else {
				media, err := a.client.ImportZX81Tape(ctx, *tape)
				if err != nil {
					return err
				}
				id = media.MediaID
			}
		}
		var err error
		selected, err = a.client.SelectCoreEntryMedia(ctx, game, pkg, protocol.Zx81TapeUnit, expected, role, id)
		return err
	}, func() {
		slot, _ := selected.Slot(protocol.Zx81TapeUnit)
		s.ExpectedMediaID = slot.MediaID
		s.Status = name + " saved for next start. " + controls
		if a.room != nil {
			a.room.Resume()
		}
	})
}

func (a *App) importHardwareFileLocked(path string) {
	s := &a.coreLibrary
	mode, game, pkg, expected, coreID := s.HardwareMode, s.HardwareGameID, s.HardwarePackageID, s.ExpectedMediaID, s.HardwareCoreID
	family := hardwareExpansionFamilies[s.ExpansionFamily]
	manager := a.driveManagerLocked()
	var selected hostclient.CoreEntry
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		maxBytes := storage.MaxFileBytes
		if mode == "expansions" {
			maxBytes = int64(expansion.MaxArchiveBytes)
		}
		f, size, name, err := openPickerFile(ctx, manager, a.client, path, maxBytes)
		if err != nil {
			return err
		}
		defer f.Close()
		if mode == "expansions" {
			asset, err := a.client.ImportCoreExpansion(ctx, size, f)
			if err != nil {
				return err
			}
			if asset.PackageID != pkg || asset.Slot != 0 {
				return fmt.Errorf("archive imported, but it does not fit this exact Sinclair ZX81 setup")
			}
			return a.client.DescribeCoreExpansion(ctx, asset.ExpansionID, family.label, family.description, family.inProgress)
		}
		if err := admitHardwareCassette(coreID, name, size); err != nil {
			return err
		}
		media, err := a.client.ImportCoreMedia(ctx, size, f)
		if err != nil {
			return err
		}
		role, err := a.zx81HardwareTapeRole(ctx, pkg)
		if err != nil {
			return err
		}
		selected, err = a.client.SelectCoreEntryMedia(ctx, game, pkg, protocol.Zx81TapeUnit, expected, role, media.MediaID)
		if err != nil {
			return err
		}
		// The name is display text for the cassette row. A host that predates
		// it refuses the call, and the row keeps its digest label.
		_, _ = a.client.SetCoreEntryMediaName(ctx, game, pkg, protocol.Zx81TapeUnit, media.MediaID, name)
		return nil
	}, func() {
		s.PickID = ""
		s.Files = nil
		s.Path = ""
		s.Index = 0
		if mode == "expansions" {
			s.Status = "Expansion imported. Back returns to the shelf; choose Fit & save setup to fit it."
		} else {
			slot, _ := selected.Slot(protocol.Zx81TapeUnit)
			s.ExpectedMediaID = slot.MediaID
			s.Status = "Cassette saved for next start. After starting, type LOAD \"\", then RUN."
		}
		if a.room != nil {
			a.room.Resume()
		}
	})
}

// admitHardwareCassette checks a picked cassette file. The ZX80's .o format is
// a named exception keyed by core id (docs/core-packages.md).
func admitHardwareCassette(coreID, name string, size int64) error {
	if coreID == "fes.zx80" {
		if protocol.AdmitZx80TapeMediaName(name) && protocol.AdmitTapeMediaSize(size) {
			return nil
		}
		return fmt.Errorf("choose a .o / .O cassette of 1–16384 bytes")
	}
	if protocol.AdmitTapeMediaName(name) && protocol.AdmitTapeMediaSize(size) {
		return nil
	}
	return fmt.Errorf("choose a .p / .P cassette of 1–16384 bytes")
}

func (a *App) zx81HardwareTapeRole(ctx context.Context, pkg string) (string, error) {
	caps, err := a.client.PackageMediaCapabilities(ctx, pkg)
	if err != nil {
		return "", err
	}
	role, ok := protocol.ZX81FamilyTapeSelectionRole(caps.Media)
	if !ok {
		return "", fmt.Errorf("this Sinclair ZX81-family package has no supported cassette")
	}
	return role, nil
}

func (a *App) openInstalledCoreSetupLocked(coreID string) {
	if a.client == nil {
		a.status = "Host API is unavailable."
		return
	}
	a.resetCoreLibraryLocked()
	a.coreLibrary.InstalledSetup = true
	a.coreLibrary.FilterCoreID = coreID
	a.coreLibrary.SetupFamilyPicker = coreID == ""
	a.coreLibrary.Online = true
	a.coreLibrary.Status = "Preparing system setup…"
	if coreID != "" {
		a.refreshInstalledCoreSetupLocked()
	}
}

func (a *App) refreshInstalledCoreSetupLocked() {
	s := &a.coreLibrary
	coreID := s.FilterCoreID
	if coreID == "" {
		return
	}
	label := a.coreInfo.Name(coreID, "")
	s.Online = false
	s.Ref = nil
	s.Setup = nil
	s.Index = 0
	s.Status = "Finding installed " + label + " packages…"
	var cores []hostclient.AvailableCore
	skipped := 0
	standing := "installed"
	if e, ok, err := a.coreInfo.Get(coreID); err == nil && ok && e.Core.Standing != "" {
		standing = string(e.Core.Standing)
	}
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		library, err := a.client.CoreLibrary(ctx)
		if err != nil {
			return err
		}
		for _, p := range library.Packages {
			if p.CoreID != coreID {
				continue
			}
			setup, err := a.client.InstalledCoreSetup(ctx, p.PackageID)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var requestErr *url.Error
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &requestErr) {
					return err
				}
				skipped++
				continue
			}
			packageLabel := a.coreInfo.Name(coreID, p.Name)
			if packageLabel == "" {
				packageLabel = coreID
			}
			cores = append(cores, hostclient.AvailableCore{CoreReference: setup.CoreReference, Label: packageLabel + " " + p.Version + " · " + p.PackageID[:8], Standing: standing, ArtifactState: "installed"})
		}
		return nil
	}, func() {
		s.Cores = cores
		s.Online = true
		s.Status = "Choose an installed " + label + ". Adding a setup does not start it."
		if len(cores) == 0 {
			s.Status = "No " + label + " package is installed. Browse published systems to install one."
			if skipped > 0 {
				s.Status = "No usable installed " + label + " package could be checked."
			}
		}
		if skipped > 0 {
			packages := "packages"
			if skipped == 1 {
				packages = "package"
			}
			s.Status += fmt.Sprintf(" Skipped %d %s that could not be checked. Refresh systems to retry.", skipped, packages)
		}
	})
}
