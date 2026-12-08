// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"fmt"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

const (
	sessionDisplayMenuWidth               uint16 = 1280
	sessionDisplayMenuHeight              uint16 = 720
	sessionDisplayMenuStride              uint16 = 5120
	sessionDisplayMenuFrameBytes          uint32 = 1280 * 720 * 4
	sessionDisplayMenuSlotBytes           uint32 = 4 << 20
	sessionDisplayMenuSlotCount           uint16 = 2
	sessionDisplayMenuLayout              uint16 = 1
	sessionDisplayPixelFormatXRGB8888     uint16 = 1
	sessionDisplayPixelFormatPremultRGBA  uint16 = 2
	sessionDisplayPictureLeftIndex        uint32 = 14
	sessionDisplayStateConfigured         uint16 = 1
	sessionDisplayStateEnabled            uint16 = 2
	sessionDisplayStatePending            uint16 = 4
	sessionDisplayStateQuiesced           uint16 = 8
	sessionDisplayStateFaulted            uint16 = 16
	sessionDisplayControlEnable           uint16 = 1
	sessionDisplayControlQuiesce          uint16 = 0
	sessionDisplaySubmitSequenceLoIndex   uint32 = 0
	sessionDisplaySubmitSequenceHiIndex   uint32 = 1
	sessionDisplaySubmitCommitIndex       uint32 = 2
)

// SessionDisplayInfo mirrors libmister-runtime MenuDisplayInfo over fes.video.session-display.
type SessionDisplayInfo struct {
	Width             uint16
	Height            uint16
	Stride            uint16
	FrameBytes        uint32
	SlotBytes         uint32
	PixelFormat       uint16
	PictureLeft       uint16
	PictureTop        uint16
	PictureWidth      uint16
	PictureHeight     uint16
	Configured        bool
	Enabled           bool
	Pending           bool
	Quiesced          bool
	Faulted           bool
	DisplayedSequence uint32
	Underflows        uint32
}

func (o *operation) readSessionDisplayInfo() (SessionDisplayInfo, error) {
	var words [14]uint16
	for i := uint32(0); i < uint32(len(words)); i++ {
		v, err := o.exchange(g.FesComputerOpcodeMenuInfo, i, 0)
		if err != nil {
			return SessionDisplayInfo{}, err
		}
		words[i] = v
	}
	info := SessionDisplayInfo{
		Width:      words[0],
		Height:     words[1],
		Stride:     words[2],
		FrameBytes: uint32(words[3]) | uint32(words[4])<<16,
		SlotBytes:  uint32(words[5]) | uint32(words[6])<<16,
		PixelFormat: words[7],
	}
	if info.Width != sessionDisplayMenuWidth || info.Height != sessionDisplayMenuHeight ||
		info.Stride != sessionDisplayMenuStride || info.FrameBytes != sessionDisplayMenuFrameBytes ||
		info.SlotBytes != sessionDisplayMenuSlotBytes ||
		(info.PixelFormat != sessionDisplayPixelFormatXRGB8888 && info.PixelFormat != sessionDisplayPixelFormatPremultRGBA) ||
		words[8] != sessionDisplayMenuSlotCount || words[9]&^uint16(31) != 0 {
		return SessionDisplayInfo{}, fmt.Errorf("%w: session display layout mismatch", ErrProtocol)
	}
	if info.PixelFormat == sessionDisplayPixelFormatPremultRGBA {
		var pic [4]uint16
		for i := uint32(0); i < 4; i++ {
			v, err := o.exchange(g.FesComputerOpcodeMenuInfo, sessionDisplayPictureLeftIndex+i, 0)
			if err != nil {
				return SessionDisplayInfo{}, err
			}
			pic[i] = v
		}
		if pic[2] == 0 || pic[3] == 0 || uint32(pic[0])+uint32(pic[2]) > uint32(info.Width) ||
			uint32(pic[1])+uint32(pic[3]) > uint32(info.Height) {
			return SessionDisplayInfo{}, fmt.Errorf("%w: session display picture out of bounds", ErrProtocol)
		}
		info.PictureLeft, info.PictureTop, info.PictureWidth, info.PictureHeight = pic[0], pic[1], pic[2], pic[3]
	}
	info.Configured = words[9]&sessionDisplayStateConfigured != 0
	info.Enabled = words[9]&sessionDisplayStateEnabled != 0
	info.Pending = words[9]&sessionDisplayStatePending != 0
	info.Quiesced = words[9]&sessionDisplayStateQuiesced != 0
	info.Faulted = words[9]&sessionDisplayStateFaulted != 0
	info.DisplayedSequence = uint32(words[10]) | uint32(words[11])<<16
	info.Underflows = uint32(words[12]) | uint32(words[13])<<16
	return info, nil
}

// ReadSessionDisplayInfo reads the fes.video.session-display state.
func (c *Computer) ReadSessionDisplayInfo(ctx context.Context) (info SessionDisplayInfo, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return SessionDisplayInfo{}, ErrArgument
	}
	o, err := c.begin(ctx, "session-display-info")
	if err != nil {
		return SessionDisplayInfo{}, err
	}
	defer func() { o.finish(err) }()
	return o.readSessionDisplayInfo()
}

// ConfigureSessionDisplay configures the fixed 1280x720 session display plane.
func (c *Computer) ConfigureSessionDisplay(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "session-display-configure")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	info, err := o.readSessionDisplayInfo()
	if err != nil {
		return err
	}
	if info.Enabled || !info.Quiesced || info.Faulted {
		return fmt.Errorf("%w: session display configure requires quiesced disabled state", ErrProtocol)
	}
	return o.mutate(g.FesComputerOpcodeMenuConfigure, 0, sessionDisplayMenuLayout)
}

// EnableSessionDisplay enables the configured session display overlay.
func (c *Computer) EnableSessionDisplay(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "session-display-enable")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeMenuControl, 0, sessionDisplayControlEnable)
}

// SubmitSessionDisplay submits slot (0 or 1) with non-zero sequence to the session display.
func (c *Computer) SubmitSessionDisplay(ctx context.Context, slot uint8, sequence uint32) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 ||
		uint16(slot) >= sessionDisplayMenuSlotCount || sequence == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "session-display-submit")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	if err := o.mutate(g.FesComputerOpcodeMenuSubmit, sessionDisplaySubmitSequenceLoIndex, uint16(sequence)); err != nil {
		return err
	}
	if err := o.mutate(g.FesComputerOpcodeMenuSubmit, sessionDisplaySubmitSequenceHiIndex, uint16(sequence>>16)); err != nil {
		return err
	}
	return o.mutate(g.FesComputerOpcodeMenuSubmit, sessionDisplaySubmitCommitIndex, uint16(slot))
}

// QuiesceSessionDisplay disables the session display overlay and verifies drained quiescence.
func (c *Computer) QuiesceSessionDisplay(ctx context.Context) (info SessionDisplayInfo, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return SessionDisplayInfo{}, ErrArgument
	}
	o, err := c.begin(ctx, "session-display-quiesce")
	if err != nil {
		return SessionDisplayInfo{}, err
	}
	defer func() { o.finish(err) }()
	if err := o.mutate(g.FesComputerOpcodeMenuControl, 0, sessionDisplayControlQuiesce); err != nil {
		return SessionDisplayInfo{}, err
	}
	info, err = o.readSessionDisplayInfo()
	if err != nil {
		return SessionDisplayInfo{}, err
	}
	if info.Enabled || info.Pending || !info.Quiesced || info.Faulted {
		return SessionDisplayInfo{}, fmt.Errorf("%w: session display did not reach quiesced state", ErrProtocol)
	}
	return info, nil
}
