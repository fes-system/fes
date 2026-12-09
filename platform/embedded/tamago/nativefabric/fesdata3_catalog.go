// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// FESData3MountPrefix is the read-only mount point for Linux's ext4 FESDATA3 partition.
	FESData3MountPrefix = "fesdata3"
	// FESData3CoreLibrarySelections is Linux's durable core selection manifest on FESDATA3.
	FESData3CoreLibrarySelections = "fesdata3/core-library/selections.json"
)

type fesData3SelectionFile struct {
	Version    int `json:"version"`
	Selections []struct {
		CoreID    string `json:"core_id"`
		PackageID string `json:"package_id"`
	} `json:"selections"`
}

var de25CoreTitles = map[string]string{
	"fes.zx81":       "ZX81",
	"fes.c64":        "Commodore 64",
	"fes.zxspectrum": "ZX Spectrum",
	"fes.bbcmicro":   "BBC Micro",
	"fes.amstrad":    "Amstrad CPC",
	"fes.oric":       "Oric",
	"fes.msx1":       "MSX1",
	"fes.nes":        "NES",
	"fes.snes":       "SNES",
	"fes.megadrive":  "Mega Drive",
	"fes.atarist":    "Atari ST",
	"fes.pcxt":       "PC/XT",
	"fes.pc386":      "PC 386",
}

func coreDisplayTitle(coreID, id string) string {
	if title, ok := de25CoreTitles[coreID]; ok {
		return title
	}
	return id
}

// ReadFESData3CoreLibrary discovers Linux-selected DE25 standard core packages
// on an attached read-only FESDATA3 volume and merges any missing entries into
// initial without overriding explicit FAT32 entries.
func ReadFESData3CoreLibrary(ctx context.Context, store *packagestore.Store, initial []ProgramEntry) ([]ProgramEntry, error) {
	if ctx == nil || store == nil || len(initial) > packagestore.MaxInstallRecords {
		return nil, ErrProgramSession
	}
	entries := make([]ProgramEntry, 0, len(initial))
	seenID := map[string]bool{}
	seenPkg := map[string]bool{}
	for _, e := range initial {
		if !validProgramEntry(e) || seenID[e.ID] {
			return nil, ErrProgramSession
		}
		seenID[e.ID] = true
		seenPkg[e.Request.PackageID] = true
		e.Request.Sources = append([]packagestore.Source(nil), e.Request.Sources...)
		e.Request.Parts = append([]packagestore.Part(nil), e.Request.Parts...)
		entries = append(entries, e)
	}

	raw, err := store.ReadDataFile(ctx, FESData3CoreLibrarySelections, 64<<10)
	if err != nil {
		if _, activeErr := store.ActiveReceipt(); activeErr != nil {
			return nil, errors.Join(err, activeErr)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return entries, nil
		}
		return entries, err
	}

	var doc fesData3SelectionFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return entries, ErrProgramSession
	}
	if doc.Version != 1 {
		return entries, ErrProgramSession
	}

	for _, sel := range doc.Selections {
		if len(entries) >= packagestore.MaxInstallRecords {
			break
		}
		if !nonzeroDigest(sel.PackageID) || seenPkg[sel.PackageID] {
			continue
		}
		if _, ok := runtimeadmission.FindDE25StandardCore(sel.CoreID); !ok {
			continue
		}
		id := strings.TrimPrefix(sel.CoreID, "fes.")
		if seenID[id] || protocol.ValidateGameID(id) != nil {
			continue
		}
		archivePath := FESData3MountPrefix + "/core-library/archives/" + sel.PackageID + ".fcore"
		info, statErr := store.StatDataFile(ctx, archivePath)
		if statErr != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, errors.Join(statErr, activeErr)
			}
			continue
		}
		if info.IsDir() || info.Size() <= 0 {
			continue
		}
		entry := ProgramEntry{
			ID:    id,
			Title: coreDisplayTitle(sel.CoreID, id),
			Request: packagestore.Request{
				Path:      archivePath,
				PackageID: sel.PackageID,
			},
		}
		if !validProgramEntry(entry) {
			continue
		}
		seenID[id] = true
		seenPkg[sel.PackageID] = true
		entries = append(entries, entry)
	}
	return entries, ctx.Err()
}
