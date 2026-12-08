// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"slices"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

func TestPersistenceWordsRestoreCaptureAndCMOSClock(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityPersistenceWords | g.FesComputerCapabilityPc386Machine
	f := fixture(want)

	store := make([]uint16, g.FesComputerPc386MachineWordCount)
	info := [4]uint16{Pc386MachineLayout.WordCount, Pc386MachineLayout.Tag, Pc386MachineLayout.Major, Pc386MachineLayout.Minor}
	frozen := false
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
		case g.FesComputerOpcodeDataInfo:
			f.gpi |= uint32(info[idx])
		case g.FesComputerOpcodeDataControl:
			frozen = uint32(arg) == g.FesComputerDataFreeze
		case g.FesComputerOpcodeDataWrite:
			store[idx] = arg
		case g.FesComputerOpcodeDataRead:
			f.gpi |= uint32(store[idx])
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	defaults := Pc386MachineDefaults()
	// Set valid BCD CMOS clock: 2026-12-08 14:30:45 (register B = 0x02: 24h BCD).
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x0b/2] |= 0x02 << 8
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x00/2] |= 0x45
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x02/2] |= 0x30
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x04/2] |= 0x14
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x07/2] |= 0x08 << 8
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x08/2] |= 0x12
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x09/2] |= 0x26 << 8
	defaults[int(g.FesComputerPc386CmosStartIndex)+0x32/2] |= 0x20

	clk, ok := Pc386RecordClock(defaults)
	if !ok || clk != time.Date(2026, 12, 8, 14, 30, 45, 0, time.UTC) {
		t.Fatalf("Pc386RecordClock mismatch: %v ok=%t", clk, ok)
	}
	if err := c.RestoreData(context.Background(), Pc386MachineLayout, defaults); err != nil {
		t.Fatal(err)
	}
	if err := c.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := c.CaptureData(context.Background(), Pc386MachineLayout)
	if err != nil || !frozen || !slices.Equal(got, defaults) {
		t.Fatalf("CaptureData mismatch: frozen=%t err=%v", frozen, err)
	}
	if err := c.ResumeData(context.Background()); err != nil || frozen {
		t.Fatalf("ResumeData failed: frozen=%t err=%v", frozen, err)
	}
	if !ValidPcxtMachine(PcxtMachineDefaults()) {
		t.Fatal("PcxtMachineDefaults invalid")
	}
}
