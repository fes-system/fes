// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"slices"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

// TapGuestKey is the local Tenfoot keyboard's only path to a focused guest.
// Hold both input and lifecycle ownership through key-up. Neither a USB poll
// nor a persona switch can replace the neutral snapshot under this tap.
func (p *ProgramMultiInputPlatform) TapGuestKey(ctx context.Context, packageID string, generation uint64, usage, modifiers uint8) error {
	if ctx == nil || generation == 0 || protocol.ValidateDigest(packageID) != nil ||
		(usage < 4 || usage > 0x7f) && !(usage == 0 && modifiers != 0) {
		return ErrProgramSession
	}
	b := p.backend
	if err := b.lockOperation(ctx); err != nil {
		return err
	}
	defer b.operation.Unlock()
	if b.inputFault != nil || p.boundary != b.inputBoundary || !p.overlayFocused || p.returnRequested {
		return ErrProgramSession
	}
	s := b.service
	state, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer state.operation.Unlock()
	cps, pr, ok := s.activeCpuHdmiTarget(view, protocol.DevelopmentMediaBinding{PackageID: packageID, Generation: generation})
	if !ok || pr != p.prActive || !s.SessionDisplayFocused() ||
		!protocol.SessionDisplayCapable(cps) || !guestKeyboardCapable(cps) {
		return ErrProgramSession
	}

	var write func(context.Context, [9]uint16) error
	if pr {
		// A refused persona switch preserves input focus. The worker
		// must also have restarted before the player can see the keys.
		if _, running := state.activeCpuHdmiConfig(); !running {
			return ErrProgramSession
		}
		if p.prGen != generation || state.prShellSession == nil || state.prShellCaps&cg.FesComputerCapabilityKeyboardHid == 0 || p.prUseKeyEvents {
			return ErrProgramSession
		}
		write = state.prShellSession.Keyboard
	} else {
		k := p.keyboard.state
		if !state.session(view, p.session) || p.session != b.session || view.Held || state.computer.Computer() == nil ||
			state.capabilities&cg.FesComputerCapabilityKeyboardHid == 0 ||
			k == nil || k != b.keyboard || k.closed || k.useEvents || k.session != p.session || k.rows != ([9]uint16{}) {
			return ErrProgramSession
		}
		write = state.computer.Computer().Keyboard
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	// Once admitted, the driver's bounded transactions finish even if
	// Tenfoot closes. A failed transfer is uncertain and cannot be retried.
	if err := tapHIDRows(ctx, write, usage, modifiers); err != nil {
		b.inputFault = err
		if !pr {
			err = state.fail(err)
			b.publish()
		}
		return err
	}
	return ctx.Err()
}

func guestKeyboardCapable(cps *protocol.CorePackageStatus) bool {
	return cps != nil && protocol.ComputerABI(cps.ABI.ID, int64(cps.ABI.Major), int64(cps.ABI.Minor)) &&
		slices.Contains(cps.ActiveInterfaces, protocol.RuntimeInterface(protocol.KeyboardHIDInterface()))
}

func tapHIDRows(ctx context.Context, write func(context.Context, [9]uint16) error, usage, modifiers uint8) error {
	io := context.WithoutCancel(ctx)
	rows := bootReportToRows([8]byte{modifiers, 0, usage})
	// HID rows are written in ascending order. Establish the modifiers
	// before pressing a lower-row key so it cannot be read unshifted.
	if usage != 0 && modifiers != 0 {
		if err := write(io, [9]uint16{8: uint16(modifiers)}); err != nil {
			return err
		}
	}
	if err := write(io, rows); err != nil {
		return err
	}
	// Span at least two 50 Hz keyboard scans in normal play.
	select {
	case <-time.After(50 * time.Millisecond):
	case <-ctx.Done():
	}
	return write(io, [9]uint16{})
}
