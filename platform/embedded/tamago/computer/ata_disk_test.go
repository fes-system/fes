// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"slices"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

func TestAtaDiskCommitDirtyAndPcFloppy(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityMediaAtaDisk | g.FesComputerCapabilityMediaPcFloppy | g.FesComputerCapabilityMediaAtapiCd
	f := fixture(want)

	state := uint16(g.FesComputerMediaStateEmpty)
	verifyPolls := 0
	var commitWords [8]uint16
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
		case g.FesComputerOpcodeDiskCommit:
			commitWords[idx%8] = arg
		case g.FesComputerOpcodeDiskControl:
			if uint32(arg) == g.FesComputerDiskControlCommit {
				state = uint16(g.FesComputerDiskStateVerifying)
				verifyPolls = 0
			}
		case g.FesComputerOpcodeDiskInfo:
			field := uint32(idx) % g.FesComputerDiskInfoStride
			switch field {
			case g.FesComputerDiskInfoMinLoField:
				f.gpi |= g.FesComputerAtaDiskMinBytes & 0xffff
			case g.FesComputerDiskInfoMinHiField:
				f.gpi |= (g.FesComputerAtaDiskMinBytes >> 16) & 0xffff
			case g.FesComputerDiskInfoMaxLoField:
				f.gpi |= g.FesComputerAtaDiskMaxBytes & 0xffff
			case g.FesComputerDiskInfoMaxHiField:
				f.gpi |= (g.FesComputerAtaDiskMaxBytes >> 16) & 0xffff
			case g.FesComputerDiskInfoChunkSectorsField:
				f.gpi |= g.FesComputerAtaDiskChunkSectors
			case g.FesComputerDiskInfoStateField:
				if uint32(state) == g.FesComputerDiskStateVerifying {
					verifyPolls++
					if verifyPolls >= 2 {
						state = uint16(g.FesComputerMediaStateReady)
					}
				}
				f.gpi |= uint32(state)
			case g.FesComputerDiskInfoFlagsField:
				f.gpi |= g.FesComputerDiskFlagDirtyMask
			}
		case g.FesComputerOpcodeDiskDirty:
			if idx == 0 {
				f.gpi |= 0x5 // chunks 0 and 2
			} else if idx == 3 {
				f.gpi |= 0x2 // chunk 3*16 + 1 = 49
			}
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CommitAtaDisk(context.Background(), 2048, 2, 16, 63, 0x12345678, 1, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("CommitAtaDisk failed: %v", err)
	}
	if commitWords != [8]uint16{2048, 0, 2, 16, 63, 0x5678, 0x1234, 1} {
		t.Fatalf("unexpected ATA commit words: %+v", commitWords)
	}
	chunks, err := c.ReadAtaDirty(context.Background())
	if err != nil || !slices.Equal(chunks, []uint32{0, 2, 49}) {
		t.Fatalf("ReadAtaDirty got %v err=%v", chunks, err)
	}
	if err := c.CommitFloppy(context.Background(), uint8(g.FesComputerPcFloppyUnitA), 2880, 80, 2, 18, 0xabcdef01, true, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("CommitFloppy failed: %v", err)
	}
	if commitWords[7] != uint16(g.FesComputerDiskCommitWriteProtectMask) {
		t.Fatalf("floppy write-protect flag missing: %+v", commitWords)
	}
	if err := c.AtapiCdControl(context.Background(), uint16(g.FesComputerDiskControlPrepare)); err != nil {
		t.Fatalf("AtapiCdControl(Prepare) failed: %v", err)
	}
	info, err := c.ReadAtapiCdInfo(context.Background())
	if err != nil || info.ChunkSectors != uint16(g.FesComputerAtaDiskChunkSectors) {
		t.Fatalf("ReadAtapiCdInfo got %+v err=%v", info, err)
	}
}
