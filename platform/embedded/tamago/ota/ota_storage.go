// SPDX-License-Identifier: GPL-3.0-or-later

package ota

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
)

func (m *Manager) nowUnixLocked() int64 {
	if m.cfg.Now == nil {
		return 0
	}
	return m.cfg.Now().UTC().Unix()
}

func (m *Manager) validateRequestLocked(ctx context.Context, target Slot, req StageRequest, checkRollback bool) (SlotManifest, [32]byte, error) {
	var zero [32]byte
	version := strings.TrimSpace(req.Version)
	if version == "" {
		return SlotManifest{}, zero, fmt.Errorf("%w: image version required", ErrCorruptState)
	}
	if m.cfg.Board != "" && req.Target != m.cfg.Board {
		return SlotManifest{}, zero, fmt.Errorf("%w: got %q, want %q", ErrTargetMismatch, req.Target, m.cfg.Board)
	}
	if len(req.Payload) == 0 || len(req.Payload) > m.cfg.MaxImageBytes {
		return SlotManifest{}, zero, fmt.Errorf("%w: payload size %d outside [1, %d]", ErrCorruptState, len(req.Payload), m.cfg.MaxImageBytes)
	}
	sum := sha256.Sum256(req.Payload)
	sumHex := fmt.Sprintf("%x", sum)
	if req.ExpectedSHA256 != "" && strings.ToLower(req.ExpectedSHA256) != sumHex {
		return SlotManifest{}, zero, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, req.ExpectedSHA256, sumHex)
	}
	if checkRollback && m.cfg.EnforceRollbackProtection {
		if activeRec := m.state.Record(m.state.ActiveSlot); activeRec != nil && req.RollbackEpoch < activeRec.RollbackEpoch {
			return SlotManifest{}, zero, fmt.Errorf("%w: candidate epoch %d < active %d", ErrRollbackRejected, req.RollbackEpoch, activeRec.RollbackEpoch)
		}
	}
	if sp, ok := m.fs.(StatFSProvider); ok {
		stats, err := sp.StatFS(ctx)
		if err != nil {
			return SlotManifest{}, zero, err
		}
		need := uint64(len(req.Payload)) + minFreeHeadroomBytes
		if stats.FreeBytes < need {
			return SlotManifest{}, zero, fmt.Errorf("%w: have %d free bytes, need %d", ErrInsufficientSpace, stats.FreeBytes, need)
		}
	}
	manifest := SlotManifest{
		Format:        FormatVersion,
		Slot:          target,
		Version:       version,
		Target:        req.Target,
		Size:          len(req.Payload),
		SHA256:        sumHex,
		RollbackEpoch: req.RollbackEpoch,
		StagedAtUnix:  m.nowUnixLocked(),
	}
	if m.cfg.VerifySignature != nil {
		if err := m.cfg.VerifySignature(manifest, sum, req.Signature); err != nil {
			return SlotManifest{}, zero, fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
		}
	}
	return manifest, sum, nil
}

func (m *Manager) ensureDirsLocked(ctx context.Context) error {
	for _, dir := range []string{m.cfg.RootDir, SlotA.Dir(m.cfg.RootDir), SlotB.Dir(m.cfg.RootDir)} {
		if err := m.fs.MkdirAll(ctx, dir); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) writeAndVerifySlotLocked(ctx context.Context, slot Slot, payload []byte, manifest SlotManifest) error {
	imgPath := slot.ImagePath(m.cfg.RootDir)
	if err := m.fs.ReplaceFile(ctx, imgPath, payload); err != nil {
		return err
	}
	readback, err := readBoundedFile(ctx, m.fs, imgPath, len(payload))
	if err != nil {
		return err
	}
	if len(readback) != len(payload) || fmt.Sprintf("%x", sha256.Sum256(readback)) != manifest.SHA256 {
		return fmt.Errorf("%w: slot %s readback verification failed", ErrDigestMismatch, slot)
	}
	metaBytes, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	return m.fs.ReplaceFile(ctx, slot.ManifestPath(m.cfg.RootDir), metaBytes)
}

func (m *Manager) verifySlotLocked(ctx context.Context, slot Slot) (SlotManifest, error) {
	if err := ctx.Err(); err != nil {
		return SlotManifest{}, err
	}
	if !slot.Valid() {
		return SlotManifest{}, fmt.Errorf("%w: invalid slot %q", ErrSlotUnavailable, slot)
	}
	rec := m.state.Record(slot)
	if rec == nil {
		return SlotManifest{}, fmt.Errorf("%w: slot %s is empty", ErrSlotUnavailable, slot)
	}
	rawMeta, err := readBoundedFile(ctx, m.fs, slot.ManifestPath(m.cfg.RootDir), maxManifestBytes)
	if err != nil {
		return SlotManifest{}, fmt.Errorf("%w: slot %s manifest: %v", ErrCorruptState, slot, err)
	}
	var manifest SlotManifest
	if err := decodeStrictJSON(rawMeta, maxManifestBytes, &manifest); err != nil {
		return SlotManifest{}, err
	}
	if err := manifest.Validate(m.cfg.MaxImageBytes); err != nil {
		return SlotManifest{}, err
	}
	if manifest.Slot != slot {
		return SlotManifest{}, fmt.Errorf("%w: slot manifest claims %s in slot %s", ErrCorruptState, manifest.Slot, slot)
	}
	if !rec.matchesManifest(manifest) {
		return SlotManifest{}, fmt.Errorf("%w: slot %s manifest diverges from STATE.JSN", ErrCorruptState, slot)
	}
	if m.cfg.Board != "" && manifest.Target != m.cfg.Board {
		return SlotManifest{}, fmt.Errorf("%w: slot %s target %q != %q", ErrTargetMismatch, slot, manifest.Target, m.cfg.Board)
	}
	payload, err := readBoundedFile(ctx, m.fs, slot.ImagePath(m.cfg.RootDir), manifest.Size)
	if err != nil {
		return SlotManifest{}, fmt.Errorf("%w: slot %s image: %v", ErrCorruptState, slot, err)
	}
	if len(payload) != manifest.Size {
		return SlotManifest{}, fmt.Errorf("%w: slot %s image size %d != %d", ErrDigestMismatch, slot, len(payload), manifest.Size)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(payload)); got != manifest.SHA256 {
		return SlotManifest{}, fmt.Errorf("%w: slot %s image SHA-256 mismatch", ErrDigestMismatch, slot)
	}
	return manifest, nil
}

func (m *Manager) rollbackPendingLocked(ctx context.Context, reason string) error {
	cand := m.state.PendingSlot
	next := m.state.Clone()
	if rec := next.Record(cand); rec != nil {
		rec.Healthy = false
		next.setRecord(cand, rec)
	}
	next.Generation++
	next.Phase = PhaseIdle
	next.PendingSlot = ""
	next.TriesRemaining = 0
	next.LastEvent = fmt.Sprintf("rolled back candidate slot %s to active slot %s", cand, next.ActiveSlot)
	next.LastError = reason
	return m.persistStateLocked(ctx, next)
}

func isStorageWriteDeferred(err error) bool {
	return errors.Is(err, fat.ErrCorrupt) || errors.Is(err, block.ErrReadOnly)
}

func (m *Manager) persistStateLocked(ctx context.Context, next State) error {
	if err := next.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if len(raw) > maxStateBytes {
		return fmt.Errorf("%w: encoded state size %d exceeds limit", ErrCorruptState, len(raw))
	}
	if err := m.fs.ReplaceFile(ctx, statePath(m.cfg.RootDir), raw); err != nil {
		return err
	}
	if fl, ok := m.fs.(Flusher); ok {
		if err := fl.Flush(); err != nil {
			return err
		}
	}
	m.state = next
	return nil
}
