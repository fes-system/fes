// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/systems"
)

const (
	// SMBMountPrefix is the top-level virtual directory prefix on packagestore's
	// volume that exposes the active /smb0 SMB2/SMB3 share read-only.
	SMBMountPrefix = "smb0"
	// SMBPlacesConfigPath persists user-selected /smb0 games places on the boot FAT volume.
	SMBPlacesConfigPath = "FES/PLACES.JSON"
	// MaxSMBPlacesConfigBytes bounds FES/PLACES.JSON reads and writes.
	MaxSMBPlacesConfigBytes = 4096
	// MaxSMBPlaces bounds the number of saved /smb0 games places.
	MaxSMBPlaces = 16
)

type smbPlacesDoc struct {
	Places []string `json:"places"`
}

// EncodeSMBPlaces normalizes, deduplicates, sorts, and JSON-encodes /smb0 games places.
func EncodeSMBPlaces(places []string) ([]byte, error) {
	norm, err := normalizeSMBPlaces(places)
	if err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(smbPlacesDoc{Places: norm}, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxSMBPlacesConfigBytes {
		return nil, fmt.Errorf("%w: places config exceeds %d bytes", ErrInvalidShareRequest, MaxSMBPlacesConfigBytes)
	}
	return raw, nil
}

// DecodeSMBPlaces parses and validates FES/PLACES.JSON bytes.
func DecodeSMBPlaces(raw []byte) ([]string, error) {
	if len(raw) > MaxSMBPlacesConfigBytes {
		return nil, fmt.Errorf("%w: places config exceeds %d bytes", ErrInvalidShareRequest, MaxSMBPlacesConfigBytes)
	}
	var doc smbPlacesDoc
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: invalid places config: %v", ErrInvalidShareRequest, err)
	}
	return normalizeSMBPlaces(doc.Places)
}

func normalizeSMBPlaces(places []string) ([]string, error) {
	seen := make(map[string]bool, len(places))
	out := make([]string, 0, len(places))
	for _, raw := range places {
		clean, _, ok := cleanSMBPath(raw)
		if !ok {
			return nil, fmt.Errorf("%w: games place must be under /smb0 (%q)", ErrInvalidShareRequest, raw)
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) > MaxSMBPlaces {
		return nil, fmt.Errorf("%w: too many games places (max %d)", ErrInvalidShareRequest, MaxSMBPlaces)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

var smbSystemFolderAliases = func() map[string]int {
	aliases := make(map[string]int, len(fesData3SystemScans)*2)
	for idx, scan := range fesData3SystemScans {
		aliases[strings.ToLower(scan.system)] = idx
		for _, dir := range scan.dirs {
			if strings.HasPrefix(dir, FESData3GamesRoot+"/") {
				base := strings.ToLower(path.Base(dir))
				if _, exists := aliases[base]; !exists {
					aliases[base] = idx
				}
			}
		}
	}
	return aliases
}()

func isSMBUserGameEntry(e ProgramEntry) bool {
	for _, p := range []string{e.Request.Tape.Path, e.Request.Disk.Path} {
		if strings.HasPrefix(p, SMBMountPrefix+"/") {
			return true
		}
	}
	return false
}

// ReadSMBGamesLibrary scans user-selected /smb0 games places attached under
// SMBMountPrefix on store, appends launchable ProgramEntries backed by matching
// base cores in initial, and returns per-place GamesPlace summaries.
func ReadSMBGamesLibrary(
	ctx context.Context,
	store *packagestore.Store,
	initial []ProgramEntry,
	places []string,
) ([]ProgramEntry, []hostclient.GamesPlace, error) {
	if ctx == nil || store == nil {
		return nil, nil, ErrProgramSession
	}
	entries, seenID, err := cloneProgramEntries(initial)
	if err != nil {
		return nil, nil, err
	}
	normPlaces, err := normalizeSMBPlaces(places)
	if err != nil {
		return nil, nil, err
	}
	if len(normPlaces) == 0 {
		return entries, nil, ctx.Err()
	}

	baseBySystem := map[string]ProgramEntry{}
	for _, e := range entries {
		for _, sys := range baseSystemsForEntry(e) {
			if _, exists := baseBySystem[sys]; !exists {
				baseBySystem[sys] = e
			}
		}
	}

	seenMedia := make(map[string]bool)
	summaries := make([]hostclient.GamesPlace, 0, len(normPlaces))
	nowStr := time.Now().UTC().Format(time.RFC3339)

	for _, place := range normPlaces {
		_, rel, ok := cleanSMBPath(place)
		if !ok {
			continue
		}
		storeDir := SMBMountPrefix
		if rel != "" {
			storeDir = SMBMountPrefix + "/" + rel
		}
		placeSummary := hostclient.GamesPlace{
			Path:    place,
			State:   "ready",
			Systems: []hostclient.GamesPlaceSystem{},
			Left:    []hostclient.GamesPlaceLeft{},
			NoCore:  []hostclient.GamesPlaceNoCore{},
		}
		rootEntries, dirErr := store.ReadDataDir(ctx, storeDir)
		if dirErr != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, nil, errors.Join(dirErr, activeErr)
			}
			placeSummary.State = "offline"
			summaries = append(summaries, placeSummary)
			continue
		}
		placeSummary.ListedAt = nowStr

		type scanTarget struct {
			scanIdx int
			dir     string
			relPath string
		}
		var targets []scanTarget
		if rel != "" {
			if idx, match := smbSystemFolderAliases[strings.ToLower(path.Base(storeDir))]; match {
				targets = append(targets, scanTarget{scanIdx: idx, dir: storeDir, relPath: "."})
			}
		}
		sort.Slice(rootEntries, func(i, j int) bool { return rootEntries[i].Name() < rootEntries[j].Name() })
		for _, de := range rootEntries {
			if !de.IsDir() || systems.IsBIOSFolderName(de.Name()) || strings.HasPrefix(de.Name(), ".") {
				continue
			}
			if idx, match := smbSystemFolderAliases[strings.ToLower(de.Name())]; match {
				targets = append(targets, scanTarget{
					scanIdx: idx,
					dir:     storeDir + "/" + de.Name(),
					relPath: de.Name(),
				})
			}
		}

		for _, target := range targets {
			scan := fesData3SystemScans[target.scanIdx]
			base, hasCore := baseBySystem[scan.system]
			dirs := []string{target.dir}
			count := 0
			for n := 0; n < len(dirs); n++ {
				if len(entries) >= MaxProgramEntries {
					break
				}
				dir := dirs[n]
				dirEntries, rErr := store.ReadDataDir(ctx, dir)
				if rErr != nil {
					if _, activeErr := store.ActiveReceipt(); activeErr != nil {
						return nil, nil, errors.Join(rErr, activeErr)
					}
					continue
				}
				sort.Slice(dirEntries, func(i, j int) bool { return dirEntries[i].Name() < dirEntries[j].Name() })
				for _, de := range dirEntries {
					if len(entries) >= MaxProgramEntries {
						break
					}
					if de.IsDir() {
						if systems.IsBIOSFolderName(de.Name()) {
							continue
						}
						if scan.system == "dreamcast" && n == 0 && validateContentFilename(de.Name()) {
							dirs = append(dirs, dir+"/"+de.Name())
						}
						continue
					}
					rule, stem, matched := matchMediaRule(de.Name(), scan.rules)
					if !matched {
						continue
					}
					fullPath := dir + "/" + de.Name()
					if seenMedia[fullPath] {
						continue
					}
					if scan.system == "dreamcast" && n > 0 && (strings.EqualFold(stem, "disc") || strings.EqualFold(stem, "disk")) {
						stem = path.Base(dir)
					}
					info, statErr := store.StatDataFile(ctx, fullPath)
					if statErr != nil {
						if _, activeErr := store.ActiveReceipt(); activeErr != nil {
							return nil, nil, errors.Join(statErr, activeErr)
						}
						continue
					}
					sz := info.Size()
					if !info.Mode().IsRegular() || sz < 1 {
						continue
					}
					if rule.exact > 0 && sz != rule.exact {
						continue
					}
					if rule.minBytes > 0 && sz < rule.minBytes {
						continue
					}
					if rule.maxBytes > 0 && sz > rule.maxBytes {
						continue
					}
					if rule.align512 && sz%int64(cg.FesDe25AtaPagedSectorBytes) != 0 {
						continue
					}
					count++
					if !hasCore {
						continue
					}
					var digestHex string
					if rule.slot == fesMediaSlotAtaDisk && rule.format == packagestore.AtaDiskFormat {
						// Fast scan-only fingerprint including fullPath so distinct
						// same-sized SMB disk images with identical boot sectors get
						// distinct IDs. SMB ATA disks run with non-persistent RAM
						// overlays (no SD delta store), so this value is never keyed
						// to persistent ATA delta storage.
						prefix, prefErr := store.ReadDataPrefix(ctx, fullPath, 64<<10)
						if prefErr != nil {
							if _, activeErr := store.ActiveReceipt(); activeErr != nil {
								return nil, nil, errors.Join(prefErr, activeErr)
							}
							continue
						}
						h := sha256.New()
						_, _ = h.Write([]byte("fes-smb-ata-v1\x00" + fullPath + "\x00" + strconv.FormatInt(sz, 10) + "\x00"))
						_, _ = h.Write(prefix)
						digestHex = hex.EncodeToString(h.Sum(nil))
					} else {
						hashLimit := rule.maxBytes
						if hashLimit <= 0 {
							hashLimit = rule.exact
						}
						var hashedSize int64
						var hashErr error
						digestHex, hashedSize, hashErr = store.HashDataFile(ctx, fullPath, hashLimit)
						if hashErr != nil {
							if _, activeErr := store.ActiveReceipt(); activeErr != nil {
								return nil, nil, errors.Join(hashErr, activeErr)
							}
							continue
						}
						if hashedSize != sz {
							continue
						}
					}
					id, okID := sanitizeMediaSlug(scan.system, stem, digestHex, seenID)
					if !okID {
						continue
					}
					req := base.Request
					req.Sources = append([]packagestore.Source(nil), base.Request.Sources...)
					req.Parts = append([]packagestore.Part(nil), base.Request.Parts...)
					mediaReq := packagestore.TapeRequest{
						Path:   fullPath,
						Format: rule.format,
						SHA256: digestHex,
						Size:   sz,
					}
					if rule.slot == fesMediaSlotAtaDisk || rule.slot == fesMediaSlotC64Tape {
						req.Disk = mediaReq
					} else {
						req.Tape = mediaReq
					}
					entry := ProgramEntry{
						ID:      id,
						Title:   formatMediaTitle(stem),
						System:  scan.system,
						Request: req,
					}
					if !validProgramEntry(entry) {
						continue
					}
					seenMedia[fullPath] = true
					seenID[id] = true
					entries = append(entries, entry)
				}
			}
			if count > 0 {
				rootID := ""
				if hasCore {
					if target.relPath == "." {
						rootID = place
					} else {
						rootID = place + "/" + target.relPath
					}
				}
				placeSummary.Files += count
				placeSummary.Systems = append(placeSummary.Systems, hostclient.GamesPlaceSystem{
					System: scan.system,
					Path:   target.relPath,
					Files:  count,
					RootID: rootID,
				})
			}
		}
		summaries = append(summaries, placeSummary)
	}
	return entries, summaries, ctx.Err()
}
