// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"errors"
	"testing"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

func TestSessionDisplayLifecycle(t *testing.T) {
	want := wanted()
	want.Capabilities |= g.FesComputerCapabilityVideoSessionDisplay
	f := fixture(want)

	flags := sessionDisplayStateQuiesced
	var seqLo, seqHi, displayed uint16
	f.writeHook = func(word uint32) error {
		f.gpo = word
		f.gpi = g.FesComputerSignature
		if word&g.FesComputerRequestMask != 0 {
			f.gpi |= g.FesComputerAckMask
		}
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		switch op {
		case g.FesComputerOpcodeIdentity:
			f.gpi |= uint32(f.words[idx])
		case g.FesComputerOpcodeMenuInfo:
			words := [18]uint16{
				sessionDisplayMenuWidth, sessionDisplayMenuHeight, sessionDisplayMenuStride,
				uint16(sessionDisplayMenuFrameBytes & 0xffff), uint16(sessionDisplayMenuFrameBytes >> 16),
				uint16(sessionDisplayMenuSlotBytes & 0xffff), uint16(sessionDisplayMenuSlotBytes >> 16),
				sessionDisplayPixelFormatPremultRGBA, sessionDisplayMenuSlotCount, flags,
				displayed, 0, 0, 0,
				10, 20, 640, 480,
			}
			f.gpi |= uint32(words[idx])
		case g.FesComputerOpcodeMenuConfigure:
			flags |= sessionDisplayStateConfigured
		case g.FesComputerOpcodeMenuControl:
			if arg == sessionDisplayControlEnable {
				flags = (flags &^ sessionDisplayStateQuiesced) | sessionDisplayStateEnabled
			} else {
				flags = (flags &^ sessionDisplayStateEnabled) | sessionDisplayStateQuiesced
			}
		case g.FesComputerOpcodeMenuSubmit:
			switch uint32(idx) {
			case sessionDisplaySubmitSequenceLoIndex:
				seqLo = arg
			case sessionDisplaySubmitSequenceHiIndex:
				seqHi = arg
			case sessionDisplaySubmitCommitIndex:
				_ = seqHi
				displayed = seqLo
			}
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ConfigureSessionDisplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.EnableSessionDisplay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.SubmitSessionDisplay(context.Background(), 0, 42); err != nil {
		t.Fatal(err)
	}
	info, err := c.QuiesceSessionDisplay(context.Background())
	if err != nil || info.DisplayedSequence != 42 || info.PictureWidth != 640 {
		t.Fatalf("unexpected quiesced display info: %+v err=%v", info, err)
	}
}

func TestSessionDisplayCpuHdmiControls(t *testing.T) {
	want := wanted()
	want.Capabilities |= g.FesComputerCapabilityVideoSessionDisplay
	f := fixture(want)

	var seenCtrl [][2]uint16
	rejectCrop := false
	f.writeHook = func(word uint32) error {
		f.gpo = word
		f.gpi = g.FesComputerSignature
		if word&g.FesComputerRequestMask != 0 {
			f.gpi |= g.FesComputerAckMask
		}
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		switch op {
		case g.FesComputerOpcodeIdentity:
			f.gpi |= uint32(f.words[idx])
		case g.FesComputerOpcodeMenuControl:
			seenCtrl = append(seenCtrl, [2]uint16{uint16(idx), arg})
			if rejectCrop && idx == uint8(sessionDisplayControlCpuHdmiIndex) && arg == sessionDisplayControlCpuHdmiCrop960 {
				f.gpi |= g.FesComputerErrorMask | g.FesComputerErrorInvalidArgument
			}
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionDisplayPresenterSuppressed(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionDisplayScanoutCrop(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionDisplayScanoutCrop(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionDisplayPresenterSuppressed(context.Background(), false); err != nil {
		t.Fatal(err)
	}

	rejectCrop = true
	err = c.SetSessionDisplayScanoutCrop(context.Background(), true)
	if !errors.Is(err, ErrSessionDisplayCropUnsupported) || !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected ErrSessionDisplayCropUnsupported wrapping ErrProtocol, got %v", err)
	}
	// Session must remain active (unretired) and synchronized on subsequent calls.
	if err := c.SetSessionDisplayPresenterSuppressed(context.Background(), false); err != nil {
		t.Fatalf("post-rejection GP command failed: %v", err)
	}

	wantCtrl := [][2]uint16{
		{1, sessionDisplayControlCpuHdmiSuppress},
		{1, sessionDisplayControlCpuHdmiCrop960},
		{1, sessionDisplayControlCpuHdmiSuppress},
		{1, sessionDisplayControlCpuHdmiOff},
		{1, sessionDisplayControlCpuHdmiCrop960},
		{1, sessionDisplayControlCpuHdmiOff},
	}
	if len(seenCtrl) != len(wantCtrl) {
		t.Fatalf("seen controls = %v, want %v", seenCtrl, wantCtrl)
	}
	for i := range wantCtrl {
		if seenCtrl[i] != wantCtrl[i] {
			t.Fatalf("control[%d] = %v, want %v", i, seenCtrl[i], wantCtrl[i])
		}
	}
}

func TestSessionDisplayQuiesceWaitsPastSmallMaxPolls(t *testing.T) {
	want := wanted()
	want.Capabilities |= g.FesComputerCapabilityVideoSessionDisplay
	f := fixture(want)

	flags := sessionDisplayStateConfigured | sessionDisplayStateEnabled
	pendingQuiescePolls := 0
	var quiesceWord uint32
	f.writeHook = func(word uint32) error {
		f.gpo = word
		f.gpi = g.FesComputerSignature
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		if op == g.FesComputerOpcodeMenuControl && arg == sessionDisplayControlQuiesce {
			quiesceWord = word
			pendingQuiescePolls = 12
			f.status = g.FesDe25ComputerStatusReady | g.FesDe25ComputerStatusBusy
			return nil
		}
		f.status = g.FesDe25ComputerStatusReady
		if word&g.FesComputerRequestMask != 0 {
			f.gpi |= g.FesComputerAckMask
		}
		switch op {
		case g.FesComputerOpcodeIdentity:
			f.gpi |= uint32(f.words[idx])
		case g.FesComputerOpcodeMenuInfo:
			words := [18]uint16{
				sessionDisplayMenuWidth, sessionDisplayMenuHeight, sessionDisplayMenuStride,
				uint16(sessionDisplayMenuFrameBytes & 0xffff), uint16(sessionDisplayMenuFrameBytes >> 16),
				uint16(sessionDisplayMenuSlotBytes & 0xffff), uint16(sessionDisplayMenuSlotBytes >> 16),
				sessionDisplayPixelFormatPremultRGBA, sessionDisplayMenuSlotCount, flags,
				1, 0, 0, 0,
				10, 20, 640, 480,
			}
			f.gpi |= uint32(words[idx])
		}
		return nil
	}
	origRead := f.readHook
	f.readHook = func(offset uint32) (uint32, error, bool) {
		if offset == g.FesDe25ComputerStatusOffset && pendingQuiescePolls > 0 {
			pendingQuiescePolls--
			if pendingQuiescePolls == 0 {
				flags = sessionDisplayStateConfigured | sessionDisplayStateQuiesced
				f.status = g.FesDe25ComputerStatusReady
				f.gpi = g.FesComputerSignature
				if quiesceWord&g.FesComputerRequestMask != 0 {
					f.gpi |= g.FesComputerAckMask
				}
			}
		}
		if origRead != nil {
			return origRead(offset)
		}
		return 0, nil, false
	}

	c, err := Open(context.Background(), f, limits(), want) // MaxPolls == 4
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.QuiesceSessionDisplay(context.Background())
	if err != nil || !info.Quiesced || info.Enabled {
		t.Fatalf("QuiesceSessionDisplay with MaxPolls=4 failed: info=%+v err=%v", info, err)
	}
}
