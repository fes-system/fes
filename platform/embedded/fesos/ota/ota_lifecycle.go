// SPDX-License-Identifier: GPL-3.0-or-later

package ota

import (
	"context"
	"fmt"
	"strings"
)

// Stage writes and verifies a candidate update into the inactive slot without changing ActiveSlot.
func (m *Manager) Stage(ctx context.Context, req StageRequest) (SlotRecord, error) {
	if ctx == nil {
		return SlotRecord{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return SlotRecord{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Phase != PhaseIdle && m.state.Phase != PhaseStaging && m.state.Phase != PhaseStaged {
		return SlotRecord{}, fmt.Errorf("%w: cannot stage while phase is %s", ErrInvalidPhase, m.state.Phase)
	}
	target := m.state.ActiveSlot.Other()
	manifest, _, err := m.validateRequestLocked(ctx, target, req, true)
	if err != nil {
		return SlotRecord{}, err
	}
	if err := m.ensureDirsLocked(ctx); err != nil {
		return SlotRecord{}, err
	}

	// Step 1: Mark PhaseStaging before mutating candidate IMAGE.BIN so interrupted writes
	// recover cleanly back to PhaseIdle on next SelectBoot.
	staging := m.state.Clone()
	staging.Generation++
	staging.Phase = PhaseStaging
	staging.PendingSlot = target
	staging.TriesRemaining = 0
	staging.LastEvent = fmt.Sprintf("staging slot %s (%s)", target, manifest.Version)
	staging.LastError = ""
	if err := m.persistStateLocked(ctx, staging); err != nil {
		return SlotRecord{}, err
	}

	// Step 2-4: Write candidate payload via copy-on-write ReplaceFile, read back & verify SHA-256, then META.JSN.
	if err := m.writeAndVerifySlotLocked(ctx, target, req.Payload, manifest); err != nil {
		return SlotRecord{}, err
	}

	// Step 5: Promote state to PhaseStaged (candidate still inactive until Activate + trial ConfirmBoot).
	rec := SlotRecord{
		Version:       manifest.Version,
		Target:        manifest.Target,
		Size:          manifest.Size,
		SHA256:        manifest.SHA256,
		RollbackEpoch: manifest.RollbackEpoch,
		StagedAtUnix:  manifest.StagedAtUnix,
		Healthy:       false,
	}
	staged := m.state.Clone()
	staged.Generation++
	staged.Phase = PhaseStaged
	staged.PendingSlot = target
	staged.TriesRemaining = 0
	staged.setRecord(target, &rec)
	staged.LastEvent = fmt.Sprintf("staged slot %s (%s)", target, rec.Version)
	staged.LastError = ""
	if err := m.persistStateLocked(ctx, staged); err != nil {
		return SlotRecord{}, err
	}
	return rec, nil
}

// Activate re-verifies the staged candidate slot on disk and arms a trial boot budget.
func (m *Manager) Activate(ctx context.Context) (State, error) {
	if ctx == nil {
		return State{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Phase != PhaseStaged || m.state.PendingSlot != m.state.ActiveSlot.Other() {
		return State{}, fmt.Errorf("%w: Activate requires staged phase, got %s", ErrInvalidPhase, m.state.Phase)
	}
	if _, err := m.verifySlotLocked(ctx, m.state.PendingSlot); err != nil {
		return State{}, err
	}
	next := m.state.Clone()
	next.Generation++
	next.Phase = PhasePending
	next.TriesRemaining = m.cfg.MaxTries
	next.LastEvent = fmt.Sprintf("activated slot %s for %d trial boots", next.PendingSlot, next.TriesRemaining)
	next.LastError = ""
	if err := m.persistStateLocked(ctx, next); err != nil {
		return State{}, err
	}
	return m.state.Clone(), nil
}

// SelectBoot decides which slot to boot next, decrementing trial attempts or automatically
// rolling back to ActiveSlot when trial boots are exhausted or candidate verification fails.
func (m *Manager) SelectBoot(ctx context.Context) (BootDecision, error) {
	if ctx == nil {
		return BootDecision{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return BootDecision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	switch m.state.Phase {
	case PhaseIdle, PhaseStaged:
		return BootDecision{
			Slot:   m.state.ActiveSlot,
			Reason: "booting active slot",
		}, nil

	case PhaseStaging:
		next := m.state.Clone()
		interrupted := next.PendingSlot
		next.Generation++
		next.Phase = PhaseIdle
		next.PendingSlot = ""
		next.TriesRemaining = 0
		next.LastEvent = fmt.Sprintf("recovered interrupted staging on slot %s", interrupted)
		next.LastError = ""
		if err := m.persistStateLocked(ctx, next); err != nil {
			if isStorageWriteDeferred(err) {
				// A torn FAT mirror or read-only volume cannot mutate STATE.JSN yet,
				// but ActiveSlot remains intact and safely bootable.
				return BootDecision{
					Slot:                      m.state.ActiveSlot,
					RecoveredInterruptedStage: true,
					Reason:                    fmt.Sprintf("%s; booting active slot %s without FAT write (%v)", next.LastEvent, m.state.ActiveSlot, err),
				}, nil
			}
			return BootDecision{}, err
		}
		return BootDecision{
			Slot:                      m.state.ActiveSlot,
			RecoveredInterruptedStage: true,
			Reason:                    next.LastEvent,
		}, nil

	case PhasePending, PhaseTrial:
		cand := m.state.PendingSlot
		if m.state.TriesRemaining <= 0 {
			reason := fmt.Sprintf("trial boot attempts exhausted on slot %s", cand)
			if err := m.rollbackPendingLocked(ctx, reason); err != nil && !isStorageWriteDeferred(err) {
				return BootDecision{}, err
			}
			return BootDecision{
				Slot:       m.state.ActiveSlot,
				RolledBack: true,
				Reason:     reason,
			}, nil
		}
		manifest, err := m.verifySlotLocked(ctx, cand)
		if err != nil {
			reason := fmt.Sprintf("candidate slot %s verification failed: %v", cand, err)
			if rbErr := m.rollbackPendingLocked(ctx, reason); rbErr != nil && !isStorageWriteDeferred(rbErr) {
				return BootDecision{}, rbErr
			}
			return BootDecision{
				Slot:       m.state.ActiveSlot,
				RolledBack: true,
				Reason:     reason,
			}, nil
		}
		next := m.state.Clone()
		next.Generation++
		next.Phase = PhaseTrial
		next.TriesRemaining--
		next.LastEvent = fmt.Sprintf("trial boot slot %s (%d tries left)", cand, next.TriesRemaining)
		next.LastError = ""
		if err := m.persistStateLocked(ctx, next); err != nil {
			if isStorageWriteDeferred(err) {
				// Never boot an uncounted trial candidate when TriesRemaining cannot be decremented;
				// fall back safely to the confirmed ActiveSlot instead.
				return BootDecision{
					Slot:       m.state.ActiveSlot,
					RolledBack: true,
					Reason:     fmt.Sprintf("deferring trial slot %s without FAT write (%v)", cand, err),
				}, nil
			}
			return BootDecision{}, err
		}
		cp := manifest
		return BootDecision{
			Slot:           cand,
			IsTrial:        true,
			TriesRemaining: next.TriesRemaining,
			Reason:         next.LastEvent,
			Manifest:       &cp,
		}, nil

	default:
		return BootDecision{}, fmt.Errorf("%w: unexpected phase %s", ErrCorruptState, m.state.Phase)
	}
}

// ConfirmBoot promotes a successful trial boot into the confirmed active slot.
// Calling ConfirmBoot when already idle on bootedSlot is an idempotent no-op.
func (m *Manager) ConfirmBoot(ctx context.Context, bootedSlot Slot) (State, error) {
	if ctx == nil {
		return State{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	if !bootedSlot.Valid() {
		return State{}, fmt.Errorf("%w: invalid slot %q", ErrSlotUnavailable, bootedSlot)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.state.Phase == PhaseIdle && bootedSlot == m.state.ActiveSlot {
		return m.state.Clone(), nil
	}
	if m.state.Phase != PhaseTrial || bootedSlot != m.state.PendingSlot {
		return State{}, fmt.Errorf("%w: cannot confirm slot %s in phase %s (pending=%s)", ErrInvalidPhase, bootedSlot, m.state.Phase, m.state.PendingSlot)
	}
	next := m.state.Clone()
	rec := next.Record(bootedSlot)
	if rec == nil {
		return State{}, fmt.Errorf("%w: missing candidate record for slot %s", ErrCorruptState, bootedSlot)
	}
	rec.Healthy = true
	if now := m.nowUnixLocked(); now != 0 {
		rec.ConfirmedAtUnix = now
	}
	next.Generation++
	next.ActiveSlot = bootedSlot
	next.PendingSlot = ""
	next.Phase = PhaseIdle
	next.TriesRemaining = 0
	next.setRecord(bootedSlot, rec)
	next.LastEvent = fmt.Sprintf("confirmed slot %s (%s)", bootedSlot, rec.Version)
	next.LastError = ""
	if err := m.persistStateLocked(ctx, next); err != nil {
		return State{}, err
	}
	return m.state.Clone(), nil
}

// Rollback reverts an unconfirmed pending/trial update or switches back from Idle
// to the alternate slot when that slot holds a verified healthy image.
func (m *Manager) Rollback(ctx context.Context, reason string) (State, error) {
	if ctx == nil {
		return State{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "operator requested rollback"
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	switch m.state.Phase {
	case PhasePending, PhaseTrial:
		if err := m.rollbackPendingLocked(ctx, reason); err != nil {
			return State{}, err
		}
		return m.state.Clone(), nil

	case PhaseIdle:
		prev := m.state.ActiveSlot.Other()
		rec := m.state.Record(prev)
		if rec == nil || !rec.Healthy {
			return State{}, fmt.Errorf("%w: fallback slot %s is not healthy", ErrSlotUnavailable, prev)
		}
		if _, err := m.verifySlotLocked(ctx, prev); err != nil {
			return State{}, fmt.Errorf("%w: %v", ErrSlotUnavailable, err)
		}
		next := m.state.Clone()
		next.Generation++
		next.ActiveSlot = prev
		next.LastEvent = fmt.Sprintf("rolled back active slot to %s (%s): %s", prev, rec.Version, reason)
		next.LastError = ""
		if err := m.persistStateLocked(ctx, next); err != nil {
			return State{}, err
		}
		return m.state.Clone(), nil

	default:
		return State{}, fmt.Errorf("%w: Rollback invalid in phase %s", ErrInvalidPhase, m.state.Phase)
	}
}

// CancelPending aborts an inactive Staging, Staged, or Pending update back to Idle.
func (m *Manager) CancelPending(ctx context.Context) (State, error) {
	if ctx == nil {
		return State{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	switch m.state.Phase {
	case PhaseIdle:
		return m.state.Clone(), nil
	case PhaseStaging, PhaseStaged, PhasePending:
		cand := m.state.PendingSlot
		next := m.state.Clone()
		next.Generation++
		next.Phase = PhaseIdle
		next.PendingSlot = ""
		next.TriesRemaining = 0
		next.LastEvent = fmt.Sprintf("canceled pending update on slot %s", cand)
		next.LastError = ""
		if err := m.persistStateLocked(ctx, next); err != nil {
			return State{}, err
		}
		return m.state.Clone(), nil
	default:
		return State{}, fmt.Errorf("%w: cannot cancel update in phase %s", ErrInvalidPhase, m.state.Phase)
	}
}

// VerifySlot reads and verifies slot's META.JSN and IMAGE.BIN on disk against STATE.JSN.
func (m *Manager) VerifySlot(ctx context.Context, slot Slot) (SlotManifest, error) {
	if ctx == nil {
		return SlotManifest{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return SlotManifest{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.verifySlotLocked(ctx, slot)
}

// ResetToActive explicitly repairs or resets on-disk STATE.JSN back to an idle active slot.
func ResetToActive(ctx context.Context, filesystem FileSystem, cfg Config, active Slot) (*Manager, error) {
	if ctx == nil || filesystem == nil {
		return nil, fmt.Errorf("ota: context and filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !active.Valid() {
		return nil, fmt.Errorf("%w: invalid active slot %q", ErrSlotUnavailable, active)
	}
	norm, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	m := &Manager{
		fs:  filesystem,
		cfg: norm,
		state: State{
			Format:     FormatVersion,
			Generation: 1,
			ActiveSlot: active,
			Phase:      PhaseIdle,
			LastEvent:  fmt.Sprintf("operator reset state to slot %s", active),
		},
	}
	if err := m.ensureDirsLocked(ctx); err != nil {
		return nil, err
	}
	if err := m.persistStateLocked(ctx, m.state); err != nil {
		return nil, err
	}
	return m, nil
}
