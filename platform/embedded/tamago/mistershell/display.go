// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/computer"
	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

const (
	menuWidth                uint16 = 1280
	menuHeight               uint16 = 720
	menuStride               uint16 = 5120
	menuFrameBytes           uint32 = 1280 * 720 * 4
	menuSlotBytes            uint32 = 4 << 20
	menuSlotCount            uint16 = 2
	menuLayout               uint16 = 1
	pixelFormatXRGB8888      uint16 = 1
	pixelFormatPremultRGBA   uint16 = 2
	pictureLeftIndex         uint8  = 14
	stateConfigured          uint16 = 1
	stateEnabled             uint16 = 2
	statePending             uint16 = 4
	stateQuiesced            uint16 = 8
	stateFaulted             uint16 = 16
	controlEnable            uint16 = 1
	controlQuiesce           uint16 = 0
	controlCpuHdmiIndex      uint8  = 1
	controlCpuHdmiOff        uint16 = 0
	controlCpuHdmiSuppress   uint16 = 3
	controlCpuHdmiCrop960    uint16 = 7
	submitSequenceLoIndex    uint8  = 0
	submitSequenceHiIndex    uint8  = 1
	submitCommitIndex        uint8  = 2
)

type displayRejectionError struct {
	opcode uint8
	code   uint16
}

func (e *displayRejectionError) Error() string {
	return fmt.Sprintf("%s: display opcode %d rejected with code %d", ErrProtocol, e.opcode, e.code)
}

func (e *displayRejectionError) Unwrap() error {
	return ErrProtocol
}

// Display drives the fes.mister-shell DISPLAY/REPLY mailbox using the shared
// fes.video.session-display opcodes.
type Display struct {
	mu       sync.Mutex
	io       IO
	limits   computer.Limits
	poisoned bool
}

// Poisoned reports whether a prior display mailbox write or reply became ambiguous.
func (d *Display) Poisoned() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.poisoned
}

// Recover waits for an in-flight display reply to settle and clears Poisoned if
// the same fes.mister-shell hardware block is still present.
func (d *Display) Recover(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.poisoned {
		return nil
	}
	deadline := d.opDeadline(ctx)
	last := d.limits.Now()
	for {
		id, err := d.io.Read32(g.FesMisterShellIdOffset)
		if err != nil {
			return err
		}
		if id != g.FesMisterShellIdentity {
			return fmt.Errorf("%w: FPGA image is no longer fes.mister-shell (%#x)", ErrIdentity, id)
		}
		reply, err := d.readReply(d.io)
		if err != nil {
			return err
		}
		if reply&g.FesMisterShellReplyBusy == 0 {
			d.poisoned = false
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		now := d.limits.Now()
		if now.Before(last) || !now.Before(deadline) {
			return fmt.Errorf("%w: display recover timed out", computer.ErrLimit)
		}
		last = now
		d.limits.Yield()
	}
}

// ReadSessionDisplayInfo reads the fes.video.session-display plane state.
func (d *Display) ReadSessionDisplayInfo(ctx context.Context) (computer.SessionDisplayInfo, error) {
	if d == nil || ctx == nil {
		return computer.SessionDisplayInfo{}, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var info computer.SessionDisplayInfo
	err := withBatch(d.io, func(io IO) error {
		var rErr error
		info, rErr = d.readInfoLocked(ctx, io)
		return rErr
	})
	return info, err
}

// ConfigureSessionDisplay configures the fixed 1280x720 session display plane.
func (d *Display) ConfigureSessionDisplay(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return withBatch(d.io, func(io IO) error {
		info, err := d.readInfoLocked(ctx, io)
		if err != nil {
			return err
		}
		if info.Enabled || !info.Quiesced || info.Faulted {
			return fmt.Errorf("%w: session display configure requires quiesced disabled state", ErrProtocol)
		}
		_, err = d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuConfigure), 0, menuLayout)
		return err
	})
}

// EnableSessionDisplay enables the configured session display overlay.
func (d *Display) EnableSessionDisplay(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return withBatch(d.io, func(io IO) error {
		_, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuControl), 0, controlEnable)
		return err
	})
}

// SubmitSessionDisplay commits a scanout frame in slot (0 or 1) with non-zero sequence.
func (d *Display) SubmitSessionDisplay(ctx context.Context, slot uint8, sequence uint32) error {
	if d == nil || ctx == nil || uint16(slot) >= menuSlotCount || sequence == 0 {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return withBatch(d.io, func(io IO) error {
		if _, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuSubmit), submitSequenceLoIndex, uint16(sequence)); err != nil {
			return err
		}
		if _, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuSubmit), submitSequenceHiIndex, uint16(sequence>>16)); err != nil {
			return err
		}
		_, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuSubmit), submitCommitIndex, uint16(slot))
		return err
	})
}

// QuiesceSessionDisplay disables the session display overlay and verifies drained quiescence.
func (d *Display) QuiesceSessionDisplay(ctx context.Context) (computer.SessionDisplayInfo, error) {
	if d == nil || ctx == nil {
		return computer.SessionDisplayInfo{}, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var info computer.SessionDisplayInfo
	err := withBatch(d.io, func(io IO) error {
		resp, qErr := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuControl), 0, controlQuiesce)
		if qErr != nil {
			return qErr
		}
		if resp != 0 {
			return fmt.Errorf("%w: nonzero quiesce response %#x", ErrProtocol, resp)
		}
		info, qErr = d.readInfoLocked(ctx, io)
		if qErr != nil {
			return qErr
		}
		if info.Enabled || info.Pending || !info.Quiesced || info.Faulted {
			return fmt.Errorf("%w: session display did not reach quiesced state", ErrProtocol)
		}
		return nil
	})
	return info, err
}

// SetSessionDisplayPresenterSuppressed toggles FPGA presenter suppression for
// CPU-driven HDMI scanout via MENU_CONTROL(index=1, arg=3|0).
func (d *Display) SetSessionDisplayPresenterSuppressed(ctx context.Context, suppressed bool) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	arg := controlCpuHdmiOff
	if suppressed {
		arg = controlCpuHdmiSuppress
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return withBatch(d.io, func(io IO) error {
		_, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuControl), controlCpuHdmiIndex, arg)
		return err
	})
}

// SetSessionDisplayScanoutCrop requests 960x720 packed scanout cropping via
// MENU_CONTROL(index=1, arg=7|3), mapping invalid-argument rejections to
// computer.ErrSessionDisplayCropUnsupported so callers can fall back to 1280px.
func (d *Display) SetSessionDisplayScanoutCrop(ctx context.Context, crop960 bool) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	arg := controlCpuHdmiSuppress
	if crop960 {
		arg = controlCpuHdmiCrop960
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	err := withBatch(d.io, func(io IO) error {
		_, exErr := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuControl), controlCpuHdmiIndex, arg)
		return exErr
	})
	if crop960 {
		var rej *displayRejectionError
		if errors.As(err, &rej) && rej.code == uint16(g.FesComputerErrorInvalidArgument) {
			return fmt.Errorf("%w: %w", computer.ErrSessionDisplayCropUnsupported, err)
		}
	}
	return err
}

func (d *Display) readInfoLocked(ctx context.Context, io IO) (computer.SessionDisplayInfo, error) {
	var words [14]uint16
	for i := uint8(0); i < uint8(len(words)); i++ {
		v, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuInfo), i, 0)
		if err != nil {
			return computer.SessionDisplayInfo{}, err
		}
		words[i] = v
	}
	info := computer.SessionDisplayInfo{
		Width:       words[0],
		Height:      words[1],
		Stride:      words[2],
		FrameBytes:  uint32(words[3]) | uint32(words[4])<<16,
		SlotBytes:   uint32(words[5]) | uint32(words[6])<<16,
		PixelFormat: words[7],
	}
	if info.Width != menuWidth || info.Height != menuHeight ||
		info.Stride != menuStride || info.FrameBytes != menuFrameBytes ||
		info.SlotBytes != menuSlotBytes ||
		(info.PixelFormat != pixelFormatXRGB8888 && info.PixelFormat != pixelFormatPremultRGBA) ||
		words[8] != menuSlotCount || words[9]&^uint16(31) != 0 {
		return computer.SessionDisplayInfo{}, fmt.Errorf("%w: session display layout mismatch", ErrProtocol)
	}
	if info.PixelFormat == pixelFormatPremultRGBA {
		var pic [4]uint16
		for i := uint8(0); i < 4; i++ {
			v, err := d.exchangeLocked(ctx, io, uint8(g.FesComputerOpcodeMenuInfo), pictureLeftIndex+i, 0)
			if err != nil {
				return computer.SessionDisplayInfo{}, err
			}
			pic[i] = v
		}
		if pic[2] == 0 || pic[3] == 0 || uint32(pic[0])+uint32(pic[2]) > uint32(info.Width) ||
			uint32(pic[1])+uint32(pic[3]) > uint32(info.Height) {
			return computer.SessionDisplayInfo{}, fmt.Errorf("%w: session display picture out of bounds", ErrProtocol)
		}
		info.PictureLeft, info.PictureTop, info.PictureWidth, info.PictureHeight = pic[0], pic[1], pic[2], pic[3]
	}
	info.Configured = words[9]&stateConfigured != 0
	info.Enabled = words[9]&stateEnabled != 0
	info.Pending = words[9]&statePending != 0
	info.Quiesced = words[9]&stateQuiesced != 0
	info.Faulted = words[9]&stateFaulted != 0
	info.DisplayedSequence = uint32(words[10]) | uint32(words[11])<<16
	info.Underflows = uint32(words[12]) | uint32(words[13])<<16
	return info, nil
}

func (d *Display) readReply(io IO) (uint32, error) {
	reply, err := io.Read32(g.FesMisterShellReplyOffset)
	if err != nil {
		return 0, err
	}
	known := g.FesMisterShellReplyBusy | g.FesMisterShellReplyToggle | g.FesMisterShellReplyError | g.FesMisterShellReplyDataMask
	if reply&^known != 0 {
		return 0, fmt.Errorf("%w: display reply has unknown bits (%#x)", ErrProtocol, reply)
	}
	return reply, nil
}

func (d *Display) opDeadline(ctx context.Context) time.Time {
	timeout := d.limits.Timeout
	if ctxDeadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(ctxDeadline); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	return d.limits.Now().Add(timeout)
}

func (d *Display) exchangeLocked(ctx context.Context, io IO, opcode, index uint8, arg uint16) (uint16, error) {
	if d.poisoned {
		return 0, fmt.Errorf("%w: display exchange is poisoned", ErrProtocol)
	}
	if opcode > 0x7f {
		return 0, fmt.Errorf("%w: invalid display opcode %#x", computer.ErrArgument, opcode)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	deadline := d.opDeadline(ctx)
	reply, err := d.readReply(io)
	if err != nil {
		return 0, err
	}
	if reply&g.FesMisterShellReplyBusy != 0 {
		return 0, fmt.Errorf("%w: display channel is busy", ErrProtocol)
	}
	if !d.limits.Now().Before(deadline) {
		return 0, fmt.Errorf("%w: display exchange expired before write", computer.ErrLimit)
	}
	prevToggle := reply & g.FesMisterShellReplyToggle
	cmd := (uint32(opcode) << 24) | (uint32(index) << 16) | uint32(arg)
	if err := io.Write32(g.FesMisterShellDisplayOffset, cmd); err != nil {
		d.poisoned = true
		return 0, err
	}
	last := d.limits.Now()
	for {
		reply, err = d.readReply(io)
		if err != nil {
			d.poisoned = true
			return 0, err
		}
		if reply&g.FesMisterShellReplyBusy == 0 && (reply&g.FesMisterShellReplyToggle) != prevToggle {
			break
		}
		if err := ctx.Err(); err != nil {
			d.poisoned = true
			return 0, err
		}
		now := d.limits.Now()
		if now.Before(last) || !now.Before(deadline) {
			d.poisoned = true
			return 0, fmt.Errorf("%w: display exchange timed out", computer.ErrLimit)
		}
		last = now
		d.limits.Yield()
	}
	if reply&g.FesMisterShellReplyError != 0 {
		return 0, &displayRejectionError{opcode: opcode, code: uint16(reply & g.FesMisterShellReplyDataMask)}
	}
	return uint16(reply & g.FesMisterShellReplyDataMask), nil
}
