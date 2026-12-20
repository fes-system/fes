// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"io/fs"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// ProgramStartup is a RAM snapshot read before the menu contains storage.
// Neither catalogue records nor preferences grant hardware or write authority.
type ProgramStartup struct {
	Entries         []ProgramEntry
	Menu            packagestore.Request
	Preferences     *ProgramPreferences
	Staged          []*StagedProgram
	StagedError     error
	PreferencesMode string
	Agent           *agentapi.Provisioning
	// CoreRecords are the catalog entries the host staged beside the cores
	// (packagestore.CoreRecordsPath), for Tenfoot's names, families, release
	// scope and presentation. Nil when the card has none; an unreadable file
	// is reported in CoreRecordsError and leaves it nil.
	CoreRecords      []corecatalog.CoreRecord
	CoreRecordsError error
	Rooms            []rooms.Pack
	RoomsLabel       string
	Themes           []theme.InstalledTheme
	GameCovers       map[string]string
	Artwork          map[string]ProgramArtworkAsset
	ThumbCache       *ProgramThumbCache
}

// ReadProgramStartup uses only the current active store. writable and paired
// are compiled platform selections, never values read from an SD manifest.
// Persistent preferences require both: writes then happen only in the existing
// owned launch/return/install/shutdown checkpoints, never during menu scanout.
func ReadProgramStartup(ctx context.Context, store *packagestore.Store, writable, paired bool) (*ProgramStartup, error) {
	if ctx == nil || store == nil {
		return nil, ErrProgramSession
	}
	var entries []ProgramEntry
	var err error
	if writable {
		entries, err = ReadInstallerBootstrap(ctx, store)
	} else {
		var raw []byte
		raw, err = store.ReadStagingRecord(ctx, "FES/CORESEL.JSN")
		if err == nil {
			var choices []packagestore.Request
			choices, err = decodeProgramSelections(ctx, raw)
			if err == nil {
				raw, err = store.ReadStagingRecord(ctx, "FES/UI.JSON")
				if err == nil {
					entries, err = decodeProgramCatalog(raw, choices)
				}
			}
		}
		if err == nil {
			entries, err = ReadInstalledPrograms(ctx, store, entries)
		}
	}
	if err != nil {
		return nil, err
	}
	if fesEntries, fesErr := ReadFESData3CoreLibrary(ctx, store, entries); fesErr == nil {
		entries = fesEntries
	} else if _, activeErr := store.ActiveReceipt(); activeErr != nil {
		return nil, errors.Join(fesErr, activeErr)
	}
	if fatEntries, fatErr := ReadFATCorePackageLibrary(ctx, store, entries); fatErr == nil {
		entries = fatEntries
	} else if _, activeErr := store.ActiveReceipt(); activeErr != nil {
		return nil, errors.Join(fatErr, activeErr)
	}
	if gameEntries, gameErr := ReadFESData3GamesLibrary(ctx, store, entries); gameErr == nil {
		entries = gameEntries
	} else if _, activeErr := store.ActiveReceipt(); activeErr != nil {
		return nil, errors.Join(gameErr, activeErr)
	}
	startup := &ProgramStartup{Entries: entries, PreferencesMode: "ram"}
	if paired {
		raw, err := store.ReadStagingRecord(ctx, agentapi.ProvisioningPath)
		if err == nil {
			provision, err := agentapi.ParseProvisioning(raw)
			clear(raw)
			if err != nil {
				return nil, err
			}
			startup.Agent = &provision
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		// ReadStagingRecord may join a missing file with a lease failure.
		if _, err := store.ActiveReceipt(); err != nil {
			return nil, err
		}
		raw, err = store.ReadStagingRecord(ctx, "FES/MENUSEL.JSN")
		if err != nil {
			return nil, err
		}
		menus, err := decodeProgramSelections(ctx, raw)
		if err != nil {
			return nil, err
		}
		if len(menus) != 1 {
			return nil, errors.New("native menu requires exactly one startup selection")
		}
		startup.Menu = menus[0]
	}
	if raw, err := store.ReadCoreRecords(ctx); err == nil {
		startup.CoreRecords, startup.CoreRecordsError = corecatalog.DecodeCoreRecords(raw)
	} else {
		// An optional file cannot hide an ownership failure.
		if _, activeErr := store.ActiveReceipt(); activeErr != nil {
			return nil, errors.Join(err, activeErr)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			startup.CoreRecordsError = err
		}
	}
	startup.Preferences, err = LoadProgramPreferences(ctx, store, writable && paired)
	if err != nil {
		return nil, err
	}
	if writable && paired {
		startup.PreferencesMode = "sd-checkpoint"
	}
	if paired {
		if rPacks, rLabel, rErr := ReadStartupRooms(ctx, store); rErr != nil {
			return nil, rErr
		} else {
			startup.Rooms = rPacks
			startup.RoomsLabel = rLabel
		}
		if tList, tErr := ReadStartupThemes(ctx, store); tErr != nil {
			return nil, tErr
		} else {
			startup.Themes = tList
		}
		if covers, assets, aErr := ReadStartupArtwork(ctx, store, entries); aErr != nil {
			return nil, aErr
		} else {
			startup.GameCovers = covers
			startup.Artwork = assets
		}
		if tc, tcErr := LoadStartupThumbCache(ctx, store); tcErr != nil {
			return nil, tcErr
		} else {
			startup.ThumbCache = tc
		}
	}
	if writable {
		startup.Staged, err = ReadStagedPrograms(ctx, store, "FES/INSTALL.JSN")
		if err != nil {
			// An invalid optional install source cannot hide an ownership failure.
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, errors.Join(err, activeErr)
			}
			if !errors.Is(err, ErrStagedCatalogAbsent) {
				startup.StagedError = err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := store.ActiveReceipt(); err != nil {
		return nil, err
	}
	return startup, nil
}
