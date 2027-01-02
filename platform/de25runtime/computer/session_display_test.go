// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"errors"
	"testing"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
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
	if enabled, err := EnableDisplayPlane(context.Background(), c); err != nil || !enabled {
		t.Fatalf("first enable = %v, %v", enabled, err)
	}
	if enabled, err := EnableDisplayPlane(context.Background(), c); err != nil || enabled {
		t.Fatalf("already active plane = %v, %v", enabled, err)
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

func TestSessionDisplayCpuHdmiAcknowledgements(t *testing.T) {
	for _, tc := range []struct {
		name    string
		echo    bool
		replies []uint16
		bad     bool
	}{
		{"ZX81 and PC XT exact echoes", true, []uint16{1, 3, 1, 0}, false},
		{"missing echo", true, []uint16{0}, true},
		{"stale crop echo", true, []uint16{1, 1}, true},
		{"standard rejects echo", false, []uint16{3}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := wanted()
			want.Capabilities |= g.FesComputerCapabilityVideoSessionDisplay
			want.EchoScanoutMode = tc.echo
			f := &batchedSessionDisplayFake{faultIO: fixture(want)}
			ctx := context.Background()
			c, err := Open(ctx, f, limits(), want)
			if err != nil {
				t.Fatal(err)
			}
			steps := []struct {
				set func(context.Context, bool) error
				on  bool
			}{
				{c.SetSessionDisplayPresenterSuppressed, true},
				{c.SetSessionDisplayScanoutCrop, true},
				{c.SetSessionDisplayScanoutCrop, false},
				{c.SetSessionDisplayPresenterSuppressed, false},
			}
			start := len(f.writes)
			for i, reply := range tc.replies {
				f.writeHook = func(word uint32) error {
					f.gpo = word
					f.gpi = g.FesComputerSignature | uint32(reply)
					if word&g.FesComputerRequestMask != 0 {
						f.gpi |= g.FesComputerAckMask
					}
					return nil
				}
				err := steps[i].set(ctx, steps[i].on)
				arg := [...]uint32{1, 3, 1, 0}[i]
				if !tc.echo {
					arg = 3
				}
				command := g.FesComputerOpcodeMenuControl<<24 | 1<<16 | arg
				if len(f.writes) != start+i+1 || f.gpo&^g.FesComputerRequestMask != command {
					t.Fatalf("step %d: writes %x, want MENU_CONTROL(1,%d)", i, f.writes[start:], arg)
				}
				if tc.bad && i == len(tc.replies)-1 {
					if !errors.Is(err, ErrProtocol) {
						t.Fatalf("bad acknowledgement %d: %v", reply, err)
					}
					if err := c.SetSessionDisplayPresenterSuppressed(ctx, false); !errors.Is(err, ErrRetired) || len(f.writes) != start+i+1 {
						t.Fatalf("control after bad acknowledgement: %v, writes %x", err, f.writes[start:])
					}
				} else if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
			}
		})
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

type batchedSessionDisplayFake struct {
	*faultIO
	batches int
}

func (b *batchedSessionDisplayFake) WithSessionDisplayBatch(send func(IO) error) error {
	b.batches++
	return send(b.faultIO)
}

func TestSessionDisplayUsesBatchIO(t *testing.T) {
	want := wanted()
	want.Capabilities |= g.FesComputerCapabilityVideoSessionDisplay
	base := fixture(want)
	flags := sessionDisplayStateQuiesced
	rejectCrop := false
	base.writeHook = func(word uint32) error {
		base.gpo = word
		base.gpi = g.FesComputerSignature
		if word&g.FesComputerRequestMask != 0 {
			base.gpi |= g.FesComputerAckMask
		}
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		switch op {
		case g.FesComputerOpcodeIdentity:
			base.gpi |= uint32(base.words[idx])
		case g.FesComputerOpcodeMenuInfo:
			words := [18]uint16{
				sessionDisplayMenuWidth, sessionDisplayMenuHeight, sessionDisplayMenuStride,
				uint16(sessionDisplayMenuFrameBytes & 0xffff), uint16(sessionDisplayMenuFrameBytes >> 16),
				uint16(sessionDisplayMenuSlotBytes & 0xffff), uint16(sessionDisplayMenuSlotBytes >> 16),
				sessionDisplayPixelFormatPremultRGBA, sessionDisplayMenuSlotCount, flags,
				1, 0, 0, 0, 10, 20, 640, 480,
			}
			base.gpi |= uint32(words[idx])
		case g.FesComputerOpcodeMenuConfigure:
			flags |= sessionDisplayStateConfigured
		case g.FesComputerOpcodeMenuControl:
			switch idx {
			case uint8(sessionDisplayControlCpuHdmiIndex):
				if rejectCrop && arg == sessionDisplayControlCpuHdmiCrop960 {
					base.gpi |= g.FesComputerErrorMask | g.FesComputerErrorInvalidArgument
				}
			default:
				if arg == sessionDisplayControlEnable {
					flags = (flags &^ sessionDisplayStateQuiesced) | sessionDisplayStateEnabled
				} else {
					flags = (flags &^ sessionDisplayStateEnabled) | sessionDisplayStateQuiesced
				}
			}
		}
		return nil
	}

	f := &batchedSessionDisplayFake{faultIO: base}
	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.ReadSessionDisplayInfo(ctx); err != nil {
		t.Fatalf("ReadSessionDisplayInfo: %v", err)
	}
	if err := c.ConfigureSessionDisplay(ctx); err != nil {
		t.Fatalf("ConfigureSessionDisplay: %v", err)
	}
	if err := c.EnableSessionDisplay(ctx); err != nil {
		t.Fatalf("EnableSessionDisplay: %v", err)
	}
	if err := c.SetSessionDisplayPresenterSuppressed(ctx, true); err != nil {
		t.Fatalf("SetSessionDisplayPresenterSuppressed: %v", err)
	}
	rejectCrop = true
	if err := c.SetSessionDisplayScanoutCrop(ctx, true); !errors.Is(err, ErrSessionDisplayCropUnsupported) {
		t.Fatalf("expected ErrSessionDisplayCropUnsupported, got %v", err)
	}
	if _, err := c.QuiesceSessionDisplay(ctx); err != nil {
		t.Fatalf("QuiesceSessionDisplay: %v", err)
	}
	if f.batches != 6 {
		t.Fatalf("session display batches = %d, want 6", f.batches)
	}
}
