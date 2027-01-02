// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"errors"
	"fmt"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

// ErrSessionDisplayCropUnsupported is returned when a core's GP mailbox
// rejects MENU_CONTROL(index=1, arg=7) with invalid-argument (code 3).
var ErrSessionDisplayCropUnsupported = errors.New("computer: session display scanout crop unsupported")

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
	sessionDisplayControlCpuHdmiIndex     uint32 = 1
	sessionDisplayControlCpuHdmiOff       uint16 = 0
	sessionDisplayControlCpuHdmiSuppress  uint16 = 3
	sessionDisplayControlCpuHdmiCrop960   uint16 = 7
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
	return c.readSessionDisplayInfoForced(ctx)
}

func (c *Computer) readSessionDisplayInfoForced(ctx context.Context) (info SessionDisplayInfo, err error) {
	o, err := c.begin(ctx, "session-display-info")
	if err != nil {
		return SessionDisplayInfo{}, err
	}
	defer func() { o.finish(err) }()
	err = o.withSessionDisplayBatch(func() error {
		var readErr error
		info, readErr = o.readSessionDisplayInfo()
		return readErr
	})
	return info, err
}

// ConfigureSessionDisplay configures the fixed 1280x720 session display plane.
func (c *Computer) ConfigureSessionDisplay(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	return c.configureSessionDisplayForced(ctx)
}

func (c *Computer) configureSessionDisplayForced(ctx context.Context) (err error) {
	o, err := c.begin(ctx, "session-display-configure")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.withSessionDisplayBatch(func() error {
		info, err := o.readSessionDisplayInfo()
		if err != nil {
			return err
		}
		if info.Enabled || !info.Quiesced || info.Faulted {
			return fmt.Errorf("%w: session display configure requires quiesced disabled state", ErrProtocol)
		}
		return o.mutate(g.FesComputerOpcodeMenuConfigure, 0, sessionDisplayMenuLayout)
	})
}

// EnableSessionDisplay enables the configured session display overlay.
func (c *Computer) EnableSessionDisplay(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	return c.enableSessionDisplayForced(ctx)
}

func (c *Computer) enableSessionDisplayForced(ctx context.Context) (err error) {
	o, err := c.begin(ctx, "session-display-enable")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.withSessionDisplayBatch(func() error {
		return o.mutate(g.FesComputerOpcodeMenuControl, 0, sessionDisplayControlEnable)
	})
}

// SubmitSessionDisplay submits slot (0 or 1) with non-zero sequence to the session display.
func (c *Computer) SubmitSessionDisplay(ctx context.Context, slot uint8, sequence uint32) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 ||
		uint16(slot) >= sessionDisplayMenuSlotCount || sequence == 0 {
		return ErrArgument
	}
	return c.submitSessionDisplayForced(ctx, slot, sequence)
}

func (c *Computer) submitSessionDisplayForced(ctx context.Context, slot uint8, sequence uint32) (err error) {
	if uint16(slot) >= sessionDisplayMenuSlotCount || sequence == 0 {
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
	return c.quiesceSessionDisplayForced(ctx)
}

func (c *Computer) quiesceSessionDisplayForced(ctx context.Context) (info SessionDisplayInfo, err error) {
	o, err := c.begin(ctx, "session-display-quiesce")
	if err != nil {
		return SessionDisplayInfo{}, err
	}
	defer func() { o.finish(err) }()
	err = o.withSessionDisplayBatch(func() error {
		maxPolls := c.limits.MaxPolls
		if maxPolls < 512 {
			maxPolls = 512
		}
		resp, qErr := o.exchangeWithPolls(g.FesComputerOpcodeMenuControl, 0, sessionDisplayControlQuiesce, maxPolls, true)
		if qErr != nil {
			return qErr
		}
		if resp != 0 {
			return ErrProtocol
		}
		info, qErr = o.readSessionDisplayInfo()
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

type gpRejectionError struct {
	opcode uint32
	code   uint16
}

func (e *gpRejectionError) Error() string {
	return fmt.Sprintf("%s: opcode %d rejected with code %d", ErrProtocol, e.opcode, e.code)
}

func (e *gpRejectionError) Unwrap() error {
	return ErrProtocol
}

// The DE25 ZX81 and PC XT boards use bit 1 for
// crop and echo the selected mode. Other boards use bit 2 and ACK zero.
// Select the encoding before issuing the command. Never probe or replay it.
func (o *operation) setCPUHDMIControl(arg uint16) error {
	if !o.c.identity.EchoScanoutMode {
		return o.mutate(g.FesComputerOpcodeMenuControl, sessionDisplayControlCpuHdmiIndex, arg)
	}
	switch arg {
	case sessionDisplayControlCpuHdmiSuppress:
		arg = 1
	case sessionDisplayControlCpuHdmiCrop960:
		arg = 3
	}
	reply, err := o.exchange(g.FesComputerOpcodeMenuControl, sessionDisplayControlCpuHdmiIndex, arg)
	if err == nil && reply != arg {
		return fmt.Errorf("%w: scanout mode %d echoed %d", ErrProtocol, arg, reply)
	}
	return err
}

// SetSessionDisplayPresenterSuppressed toggles FPGA presenter suppression for
// CPU-driven HDMI scanout via MENU_CONTROL(index=1).
func (c *Computer) SetSessionDisplayPresenterSuppressed(ctx context.Context, suppressed bool) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	return c.setSessionDisplayPresenterSuppressedForced(ctx, suppressed)
}

func (c *Computer) setSessionDisplayPresenterSuppressedForced(ctx context.Context, suppressed bool) (err error) {
	o, err := c.begin(ctx, "session-display-presenter-suppressed")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	arg := sessionDisplayControlCpuHdmiOff
	if suppressed {
		arg = sessionDisplayControlCpuHdmiSuppress
	}
	return o.withSessionDisplayBatch(func() error {
		return o.setCPUHDMIControl(arg)
	})
}

// SetSessionDisplayScanoutCrop requests 960x720 packed scanout cropping via
// MENU_CONTROL(index=1). If the active core rejects crop_960 with
// invalid-argument (code 3), ErrSessionDisplayCropUnsupported is returned without
// retiring the session so the caller can fall back cleanly to 1280-wide frames.
func (c *Computer) SetSessionDisplayScanoutCrop(ctx context.Context, crop960 bool) error {
	if c.identity.Capabilities&g.FesComputerCapabilityVideoSessionDisplay == 0 {
		return ErrArgument
	}
	return c.setSessionDisplayScanoutCropForced(ctx, crop960)
}

func (c *Computer) setSessionDisplayScanoutCropForced(ctx context.Context, crop960 bool) error {
	o, err := c.begin(ctx, "session-display-scanout-crop")
	if err != nil {
		return err
	}
	arg := sessionDisplayControlCpuHdmiSuppress
	if crop960 {
		arg = sessionDisplayControlCpuHdmiCrop960
	}
	var cropErr error
	unsupported := false
	err = o.withSessionDisplayBatch(func() error {
		cropErr = o.setCPUHDMIControl(arg)
		if crop960 {
			var rej *gpRejectionError
			if errors.As(cropErr, &rej) && rej.code == uint16(g.FesComputerErrorInvalidArgument) {
				unsupported = true
				return nil
			}
		}
		return cropErr
	})
	if unsupported && err == nil {
		o.finish(nil)
		return fmt.Errorf("%w: %w", ErrSessionDisplayCropUnsupported, cropErr)
	}
	o.finish(err)
	return err
}

// SessionDisplayPlane is the mailbox control needed before starting scanout.
type SessionDisplayPlane interface {
	ReadSessionDisplayInfo(context.Context) (SessionDisplayInfo, error)
	ConfigureSessionDisplay(context.Context) error
	EnableSessionDisplay(context.Context) error
}

// EnableDisplayPlane prepares the core's plane before CPU-HDMI takes over.
// True means this caller enabled the plane and must quiesce it after scanout.
func EnableDisplayPlane(ctx context.Context, plane SessionDisplayPlane) (bool, error) {
	info, err := plane.ReadSessionDisplayInfo(ctx)
	if err != nil {
		return false, err
	}
	if info.Faulted {
		return false, errors.New("session display faulted")
	}
	if !info.Configured {
		if err := plane.ConfigureSessionDisplay(ctx); err != nil {
			return false, err
		}
	}
	if info.Enabled && !info.Quiesced {
		return false, nil
	}
	if err := plane.EnableSessionDisplay(ctx); err != nil {
		return false, err
	}
	return true, nil
}
