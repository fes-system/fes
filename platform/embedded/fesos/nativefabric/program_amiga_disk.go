// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

const maxAmigaDiskSetMembers = 16

type amigaDiskMember struct {
	index int
	name  string
	path  string
	sha   string
}

type amigaInsertedDisk struct {
	name           string
	gameID         string
	baseMediaID    string
	writeProtected bool
	generation     uint64
}

func (b *ProgramBackend) amigaDiskPath(entry ProgramEntry) string {
	mediaPath := entry.Request.Disk.Path
	if mediaPath == "" {
		mediaPath = entry.Request.Tape.Path
	}
	if mediaPath == "" || !strings.EqualFold(path.Ext(mediaPath), ".adf") {
		return ""
	}
	return mediaPath
}

func (b *ProgramBackend) lookupAmigaDiskSet(ctx context.Context, entry ProgramEntry) ([]amigaDiskMember, error) {
	mediaPath := b.amigaDiskPath(entry)
	if mediaPath == "" {
		return nil, nil
	}
	if b.service == nil || b.service.state == nil || b.service.state.store == nil {
		return nil, nil
	}
	baseName := path.Base(mediaPath)
	key, _, _, ok := protocol.DiskSetPosition(baseName)
	if !ok {
		return nil, nil
	}
	dir := path.Dir(mediaPath)
	type candidate struct {
		index int
		name  string
		path  string
		size  int64
	}
	var cands []candidate
	seenIdx := map[int]bool{}
	err := b.service.RunWithStorage(ctx, func(rCtx context.Context) error {
		entries, err := b.service.state.store.ReadDataDir(rCtx, dir)
		if err != nil {
			return err
		}
		for _, de := range entries {
			if de.IsDir() || strings.HasPrefix(de.Name(), ".") || !strings.EqualFold(path.Ext(de.Name()), ".adf") {
				continue
			}
			k, idx, _, match := protocol.DiskSetPosition(de.Name())
			if !match || k != key {
				continue
			}
			if seenIdx[idx] {
				return errors.New("duplicate disk index in Amiga ADF set")
			}
			info, statErr := de.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() != protocol.AdfBytes {
				continue
			}
			seenIdx[idx] = true
			cands = append(cands, candidate{
				index: idx,
				name:  de.Name(),
				path:  path.Join(dir, de.Name()),
				size:  info.Size(),
			})
		}
		return nil
	})
	if err != nil || len(cands) < 2 || len(cands) > maxAmigaDiskSetMembers {
		return nil, err
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].index < cands[j].index })

	members := make([]amigaDiskMember, 0, len(cands))
	for _, c := range cands {
		sum, err := b.amigaDiskSHA256(ctx, c.path, c.size)
		if err != nil {
			return nil, err
		}
		members = append(members, amigaDiskMember{index: c.index, name: c.name, path: c.path, sha: sum})
	}
	return members, nil
}

func (b *ProgramBackend) amigaDiskSHA256(ctx context.Context, mediaPath string, size int64) (string, error) {
	cacheKey := fmt.Sprintf("%s|%d", mediaPath, size)
	b.viewMu.RLock()
	if cached, ok := b.amigaDiskSHACache[cacheKey]; ok {
		b.viewMu.RUnlock()
		return cached, nil
	}
	b.viewMu.RUnlock()

	var sumHex string
	err := b.service.RunWithStorage(ctx, func(rCtx context.Context) error {
		data, readErr := b.service.state.store.ReadDataFile(rCtx, mediaPath, size)
		if readErr != nil {
			return readErr
		}
		if int64(len(data)) != size {
			return fmt.Errorf("short read for %s", mediaPath)
		}
		sum := sha256.Sum256(data)
		sumHex = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		return "", err
	}
	b.viewMu.Lock()
	if b.amigaDiskSHACache == nil {
		b.amigaDiskSHACache = make(map[string]string)
	}
	b.amigaDiskSHACache[cacheKey] = sumHex
	b.viewMu.Unlock()
	return sumHex, nil
}

func (b *ProgramBackend) describeAmigaDisk(v ProgramServiceStatus, pkg *hostclient.SessionCorePackage, wire map[string]any) {
	if pkg == nil || len(pkg.MediaUnits) == 0 || v.State != ProgramRunning {
		return
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	if len(b.amigaDisks) == 0 {
		return
	}
	var names map[uint8]string
	for i := range pkg.MediaUnits {
		unit := pkg.MediaUnits[i].Unit
		ins, ok := b.amigaDisks[unit]
		if !ok || ins.generation != v.Generation {
			continue
		}
		if ins.writeProtected {
			pkg.MediaUnits[i].Persistence = nil
		} else if ins.gameID != "" && ins.baseMediaID != "" {
			pkg.MediaUnits[i].Persistence = &protocol.MediaDataStatus{
				Mode:        "persistent",
				GameID:      ins.gameID,
				BaseMediaID: ins.baseMediaID,
				Revision:    "absent",
			}
		}
		if ins.name != "" {
			if names == nil {
				names = make(map[uint8]string)
			}
			names[unit] = ins.name
		}
	}
	if len(names) > 0 {
		wire["media_names"] = names
	}
}

func (b *ProgramBackend) amigaDiskRequest(r *http.Request) (*http.Response, bool, error) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/library/core-entries/") {
		gameID := strings.TrimPrefix(r.URL.Path, "/api/v1/library/core-entries/")
		if gameID == "" || strings.Contains(gameID, "/") || protocol.ValidateGameID(gameID) != nil {
			return nil, false, nil
		}
		b.viewMu.RLock()
		var entry ProgramEntry
		found := false
		for _, e := range b.entries {
			if e.ID == gameID {
				entry = e
				found = true
				break
			}
		}
		b.viewMu.RUnlock()
		if !found || b.amigaDiskPath(entry) == "" {
			return nil, false, nil
		}
		members, err := b.lookupAmigaDiskSet(r.Context(), entry)
		if err != nil || len(members) < 2 {
			return nil, false, nil
		}
		more := make([]hostclient.SetMedia, 0, len(members)-1)
		for _, m := range members[1:] {
			more = append(more, hostclient.SetMedia{MediaID: m.sha, MediaName: m.name})
		}
		coreID := programEntryCoreID(entry)
		slot0 := hostclient.SlotMedia{
			Unit:    protocol.PcFloppyUnitA,
			Role:    protocol.FloppyRole,
			MediaID: members[0].sha,
			Name:    members[0].name,
			More:    more,
		}
		slot1 := slot0
		slot1.Unit = protocol.PcFloppyUnitB
		resp, respErr := programResponse(r, http.StatusOK, hostclient.CoreEntry{
			GameID: entry.ID,
			Title:  entry.Title,
			CoreID: coreID,
			Media:  []hostclient.SlotMedia{slot0, slot1},
		})
		return resp, true, respErr
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/disk/insert" {
		resp, respErr := b.handleInsertAmigaDisk(r)
		return resp, true, respErr
	}
	return nil, false, nil
}

func (b *ProgramBackend) handleInsertAmigaDisk(r *http.Request) (*http.Response, error) {
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.operation.Unlock()
	binding, ok := protocol.MediaUnitHeaders(r.Header)
	play := b.play
	session := r.Header.Values(protocol.HostSessionIDHeader)
	if !ok || len(session) != 1 || session[0] != play.ID ||
		binding.PackageID != play.PackageID || binding.Generation != play.Generation ||
		binding.Target != play.Target || binding.TargetID != play.TargetID ||
		(binding.Unit != protocol.PcFloppyUnitA && binding.Unit != protocol.PcFloppyUnitB) {
		return programError(r, http.StatusConflict, string(protocol.CodeBusy), "the selected floppy session has changed")
	}
	if r.Body == nil {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "missing disk insert request")
	}
	var req struct {
		GameID         string `json:"game_id"`
		BaseMediaID    string `json:"base_media_id"`
		WriteProtected bool   `json:"write_protected,omitempty"`
		Name           string `json:"media_name,omitempty"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "invalid disk insert request")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "trailing data in disk insert request")
	}
	if req.Name != "" && !protocol.AdmitLiveMediaName(req.Name) {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "invalid media name")
	}
	if protocol.ValidateDigest(req.BaseMediaID) != nil || protocol.ValidateGameID(req.GameID) != nil {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "invalid game_id or base_media_id")
	}

	b.viewMu.RLock()
	var entry ProgramEntry
	found := false
	for _, e := range b.entries {
		if e.ID == req.GameID {
			entry = e
			found = true
			break
		}
	}
	b.viewMu.RUnlock()
	if !found || b.amigaDiskPath(entry) == "" {
		return programError(r, http.StatusNotFound, "GAME_NOT_FOUND", "Amiga disk game not found")
	}
	members, err := b.lookupAmigaDiskSet(r.Context(), entry)
	if err != nil {
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	var chosen amigaDiskMember
	matched := false
	for _, m := range members {
		if m.sha == req.BaseMediaID {
			chosen = m
			matched = true
			break
		}
	}
	if !matched {
		return programError(r, http.StatusBadRequest, string(protocol.CodeBadRequest), "disk is outside the game's ADF set")
	}
	var raw []byte
	if err := b.service.RunWithStorage(r.Context(), func(rCtx context.Context) error {
		data, readErr := b.service.state.store.ReadDataFile(rCtx, chosen.path, protocol.AdfBytes)
		if readErr != nil {
			return readErr
		}
		if int64(len(data)) != protocol.AdfBytes {
			return fmt.Errorf("short read for %s", chosen.name)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != chosen.sha {
			return errors.New("ADF digest changed before insert")
		}
		raw = data
		return nil
	}); err != nil {
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	if err := b.withInputPaused(r.Context(), func() error {
		return b.service.SwapPCFloppy(r.Context(), b.session, binding.Unit, raw, req.WriteProtected)
	}); err != nil {
		return programError(r, http.StatusConflict, "MEDIA_SWAP_FAILED", err.Error())
	}
	displayName := req.Name
	if displayName == "" {
		displayName = chosen.name
	}
	b.viewMu.Lock()
	if b.amigaDisks == nil {
		b.amigaDisks = make(map[uint8]amigaInsertedDisk)
	}
	b.amigaDisks[binding.Unit] = amigaInsertedDisk{
		name:           displayName,
		gameID:         req.GameID,
		baseMediaID:    req.BaseMediaID,
		writeProtected: req.WriteProtected,
		generation:     play.Generation,
	}
	b.viewMu.Unlock()
	b.publish()
	return programResponse(r, http.StatusOK, b.snapshot())
}
