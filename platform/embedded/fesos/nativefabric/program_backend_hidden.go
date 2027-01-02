// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/hiddengames"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// HiddenGamesConfigPath persists player hide/unhide choices per core ID on the boot FAT volume.
	HiddenGamesConfigPath = "FES/HIDDEN.JSON"
	// MaxHiddenGamesConfigBytes bounds FES/HIDDEN.JSON reads and writes.
	MaxHiddenGamesConfigBytes = 8192
	maxHiddenCRCBytes         = 32 << 20
)

type hiddenGamesDoc struct {
	Version int                        `json:"version"`
	Hidden  map[string]map[string]bool `json:"hidden"`
}

func cloneHiddenGamesMap(src map[string]map[string]bool) map[string]map[string]bool {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]map[string]bool, len(src))
	for coreID, games := range src {
		if len(games) == 0 {
			continue
		}
		inner := make(map[string]bool, len(games))
		for id, hidden := range games {
			inner[id] = hidden
		}
		out[coreID] = inner
	}
	return out
}

// EncodeHiddenGames validates and JSON-encodes player hide/unhide overrides deterministically.
func EncodeHiddenGames(hidden map[string]map[string]bool) ([]byte, error) {
	cleaned := cloneHiddenGamesMap(hidden)
	if cleaned == nil {
		cleaned = map[string]map[string]bool{}
	}
	raw, err := json.MarshalIndent(hiddenGamesDoc{Version: 1, Hidden: cleaned}, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxHiddenGamesConfigBytes {
		return nil, fmt.Errorf("hidden games config exceeds %d bytes", MaxHiddenGamesConfigBytes)
	}
	return raw, nil
}

// DecodeHiddenGames parses and validates FES/HIDDEN.JSON bytes.
func DecodeHiddenGames(raw []byte) (map[string]map[string]bool, error) {
	if len(raw) > MaxHiddenGamesConfigBytes {
		return nil, fmt.Errorf("hidden games config exceeds %d bytes", MaxHiddenGamesConfigBytes)
	}
	var doc hiddenGamesDoc
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid hidden games config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data in hidden games config")
	}
	if doc.Version != 1 {
		return nil, fmt.Errorf("unsupported hidden games config version %d", doc.Version)
	}
	out := make(map[string]map[string]bool, len(doc.Hidden))
	for coreID, games := range doc.Hidden {
		if strings.TrimSpace(coreID) == "" || len(games) == 0 {
			continue
		}
		inner := make(map[string]bool, len(games))
		for id, hidden := range games {
			if protocol.ValidateGameID(id) != nil {
				return nil, fmt.Errorf("invalid game ID %q in hidden games config", id)
			}
			inner[id] = hidden
		}
		out[coreID] = inner
	}
	return out, nil
}

// SetHiddenGamesStore loads initial per-core player hide/unhide choices and an
// optional persistence callback invoked on PUT /api/v1/library/hidden-games/{id}.
func (b *ProgramBackend) SetHiddenGamesStore(initial map[string]map[string]bool, save func(context.Context, []byte) error) {
	if b == nil {
		return
	}
	b.hiddenSaveMu.Lock()
	defer b.hiddenSaveMu.Unlock()

	b.viewMu.Lock()
	b.hiddenGames = cloneHiddenGamesMap(initial)
	b.hiddenGamesSave = save
	b.viewMu.Unlock()
}

func (b *ProgramBackend) hiddenChoicesLocked(coreID string) map[string]bool {
	if b.hiddenGames == nil || coreID == "" {
		return nil
	}
	src := b.hiddenGames[coreID]
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (b *ProgramBackend) handleHiddenGame(r *http.Request) (*http.Response, error) {
	rawID := strings.TrimPrefix(r.URL.Path, "/api/v1/library/hidden-games/")
	id, err := url.PathUnescape(rawID)
	if err != nil || id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
	}
	var body struct {
		CoreID string `json:"core_id"`
		Hidden *bool  `json:"hidden"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
		dec.DisallowUnknownFields()
		if decErr := dec.Decode(&body); decErr != nil {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid hidden-games request body")
		}
		if trailErr := dec.Decode(&struct{}{}); !errors.Is(trailErr, io.EOF) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "trailing data in hidden-games request body")
		}
	}
	body.CoreID = strings.TrimSpace(body.CoreID)
	if body.CoreID == "" || body.Hidden == nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "a game ID, core_id and hidden are required")
	}

	b.hiddenSaveMu.Lock()
	defer b.hiddenSaveMu.Unlock()

	b.viewMu.Lock()
	found := false
	for _, e := range b.entries {
		if e.ID == id {
			found = true
			break
		}
	}
	if !found {
		b.viewMu.Unlock()
		return programError(r, http.StatusNotFound, "GAME_NOT_FOUND", "game was not found")
	}
	if b.hiddenGames == nil {
		b.hiddenGames = make(map[string]map[string]bool)
	}
	prevCore := b.hiddenGames[body.CoreID]
	prevVal, hadPrev := prevCore[id]
	if prevCore == nil {
		prevCore = make(map[string]bool)
		b.hiddenGames[body.CoreID] = prevCore
	}
	prevCore[id] = *body.Hidden
	save := b.hiddenGamesSave
	var encoded []byte
	var encErr error
	if save != nil {
		encoded, encErr = EncodeHiddenGames(b.hiddenGames)
	}
	if encErr != nil {
		if hadPrev {
			prevCore[id] = prevVal
		} else {
			delete(prevCore, id)
		}
		b.viewMu.Unlock()
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", encErr.Error())
	}
	b.viewMu.Unlock()

	if save != nil {
		if saveErr := save(r.Context(), encoded); saveErr != nil {
			b.viewMu.Lock()
			if cur := b.hiddenGames[body.CoreID]; cur != nil {
				if hadPrev {
					cur[id] = prevVal
				} else {
					delete(cur, id)
				}
			}
			b.viewMu.Unlock()
			return programError(r, http.StatusInternalServerError, "INTERNAL", "could not save hidden games")
		}
	}
	return programResponse(r, http.StatusOK, map[string]any{
		"id":      id,
		"core_id": body.CoreID,
		"hidden":  *body.Hidden,
	})
}

func (b *ProgramBackend) hiddenReasonForEntry(ctx context.Context, hides hiddengames.CoreHides, e ProgramEntry) string {
	mediaPath := e.Request.Tape.Path
	mediaSize := e.Request.Tape.Size
	if mediaPath == "" {
		mediaPath = e.Request.Disk.Path
		mediaSize = e.Request.Disk.Size
	}
	cand := hiddengames.Candidate{
		ID:       e.ID,
		System:   e.System,
		FileName: path.Base(mediaPath),
		Size:     mediaSize,
	}
	// If it's a .zip file, inspect central directory entries without decompressing.
	if mediaPath != "" && strings.EqualFold(path.Ext(mediaPath), ".zip") && len(hides.Failures) > 0 && b.service != nil && b.service.state != nil && b.service.state.store != nil {
		if why := b.hiddenReasonInZip(ctx, hides, e, mediaPath, mediaSize); why != "" {
			return why
		}
	}
	if mediaPath != "" && mediaSize > 0 && mediaSize <= maxHiddenCRCBytes {
		cand.ResolveCRC32 = func() (uint32, bool) {
			return b.resolveFileCRC32(ctx, mediaPath, mediaSize)
		}
	}
	return hides.Why(cand)
}

func (b *ProgramBackend) resolveFileCRC32(ctx context.Context, mediaPath string, wantSize int64) (uint32, bool) {
	if b.service == nil || b.service.state == nil || b.service.state.store == nil || ctx == nil {
		return 0, false
	}
	cacheKey := fmt.Sprintf("%s|%d", mediaPath, wantSize)
	b.viewMu.RLock()
	if cached, ok := b.hiddenCRCCache[cacheKey]; ok {
		b.viewMu.RUnlock()
		return cached, true
	}
	b.viewMu.RUnlock()

	var crc uint32
	var ok bool
	err := b.service.RunWithStorage(ctx, func(rCtx context.Context) error {
		data, readErr := b.service.state.store.ReadDataFile(rCtx, mediaPath, wantSize)
		if readErr != nil || int64(len(data)) != wantSize {
			return readErr
		}
		crc = crc32.ChecksumIEEE(data)
		ok = true
		return nil
	})
	if err != nil || !ok {
		return 0, false
	}
	b.viewMu.Lock()
	if b.hiddenCRCCache == nil {
		b.hiddenCRCCache = make(map[string]uint32)
	}
	b.hiddenCRCCache[cacheKey] = crc
	b.viewMu.Unlock()
	return crc, true
}

func (b *ProgramBackend) hiddenReasonInZip(ctx context.Context, hides hiddengames.CoreHides, e ProgramEntry, mediaPath string, wantSize int64) string {
	if wantSize <= 0 || wantSize > maxHiddenCRCBytes {
		return ""
	}
	// Honor player override before reading zip bytes from storage.
	if hidden, chosen := hides.Chosen[e.ID]; chosen {
		if hidden {
			return "You hid this game here."
		}
		return ""
	}
	var raw []byte
	err := b.service.RunWithStorage(ctx, func(rCtx context.Context) error {
		data, readErr := b.service.state.store.ReadDataFile(rCtx, mediaPath, wantSize)
		if readErr != nil {
			return readErr
		}
		raw = data
		return nil
	})
	if err != nil || len(raw) == 0 {
		return ""
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return ""
	}
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		why := hides.Why(hiddengames.Candidate{
			ID:       e.ID,
			System:   e.System,
			FileName: path.Base(zf.Name),
			Size:     int64(zf.UncompressedSize64),
			CRC32:    zf.CRC32,
		})
		if why != "" {
			return why
		}
	}
	return ""
}
