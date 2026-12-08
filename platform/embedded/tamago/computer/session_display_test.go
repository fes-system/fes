// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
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
