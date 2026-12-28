// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"bytes"
	"context"
	"testing"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

func TestCaptureWritableMediaAndMarkSaved(t *testing.T) {
	checkFloppySnapshot(t, g.FesComputerCapabilityMediaPcxtFloppyWrite, g.FesComputerPcxtFloppyBytes,
		g.FesComputerPcxtFloppyLayoutTag, g.FesComputerPcxtFloppyLayoutMajor, g.FesComputerPcxtFloppyLayoutMinor)
}

func TestC64CaptureAll683SectorsIncludingShortChunk(t *testing.T) {
	checkFloppySnapshot(t, g.FesComputerCapabilityMediaC64Disk|g.FesComputerCapabilityMediaC64DiskWrite|g.FesComputerCapabilityMediaC64Tape,
		g.FesComputerC64DiskBytes, g.FesComputerC64DiskLayoutTag, g.FesComputerC64DiskLayoutMajor, g.FesComputerC64DiskLayoutMinor)
}

type droppedSnapshotBatch struct{ IO }

func (droppedSnapshotBatch) WithC64SnapshotBatch(func(IO) error) error { return nil }

func checkFloppySnapshot(t *testing.T, capability, size, layoutTag, major, minor uint32) {
	t.Helper()
	want := wanted()
	want.Minor = 1
	want.Capabilities |= capability
	f := fixture(want)

	diskData := bytes.Repeat([]byte{0x3c, 0x7e}, int(size)/2)
	flags := uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotDirtyMask)
	var chunkOff uint32
	savedAck := false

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
		case g.FesComputerOpcodeMediaSnapshotControl:
			switch uint32(arg) {
			case g.FesComputerMediaSnapshotFreeze:
				flags |= uint16(g.FesComputerMediaSnapshotFrozenMask)
			case g.FesComputerMediaSnapshotResume:
				flags &^= uint16(g.FesComputerMediaSnapshotFrozenMask)
			case g.FesComputerMediaSnapshotSaved:
				flags &^= uint16(g.FesComputerMediaSnapshotDirtyMask | g.FesComputerMediaSnapshotFrozenMask)
				savedAck = true
			}
		case g.FesComputerOpcodeMediaSnapshotInfo:
			switch uint32(idx) {
			case g.FesComputerMediaSnapshotFlagsField:
				f.gpi |= uint32(flags)
			case g.FesComputerMediaSnapshotLayoutTagField:
				f.gpi |= layoutTag
			case g.FesComputerMediaSnapshotLayoutMajorField:
				f.gpi |= major
			case g.FesComputerMediaSnapshotLayoutMinorField:
				f.gpi |= minor
			case g.FesComputerMediaSnapshotSizeLoField:
				f.gpi |= size & 0xffff
			case g.FesComputerMediaSnapshotSizeHiField:
				f.gpi |= (size >> 16) & 0xffff
			case g.FesComputerMediaSnapshotChunkMaxField:
				f.gpi |= g.FesComputerMediaChunkMaxBytes
			case g.FesComputerMediaSnapshotEpochField:
				f.gpi |= 7
			}
		case g.FesComputerOpcodeMediaSnapshotChunk:
			switch uint32(idx) {
			case g.FesComputerMediaChunkOffsetLoWord:
				chunkOff = uint32(arg)
			case g.FesComputerMediaChunkOffsetHiWord:
				chunkOff |= uint32(arg) << 16
			}
		case g.FesComputerOpcodeMediaSnapshotData:
			pos := chunkOff + uint32(idx)*2
			w := uint16(diskData[pos]) | uint16(diskData[pos+1])<<8
			f.gpi |= uint32(w)
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	got, dirty, err := c.CaptureWritableMedia(context.Background(), 0)
	if err != nil || !dirty {
		t.Fatalf("CaptureWritableMedia failed: dirty=%t err=%v", dirty, err)
	}
	if !bytes.Equal(got, diskData) {
		t.Fatal("captured floppy bytes differ")
	}
	if err := c.MarkMediaSaved(context.Background(), 0); err != nil || !savedAck {
		t.Fatalf("MarkMediaSaved failed: ack=%t err=%v", savedAck, err)
	}
	if capability&g.FesComputerCapabilityMediaC64DiskWrite != 0 {
		flags |= uint16(g.FesComputerMediaSnapshotDirtyMask)
		savedAck = false
		c.io = droppedSnapshotBatch{f}
		if data, dirty, err := c.CaptureWritableMedia(context.Background(), 0); err != ErrProtocol || data != nil || dirty || savedAck || !c.retired {
			t.Fatalf("skipped batch returned data=%d dirty=%v ack=%v retired=%v err=%v", len(data), dirty, savedAck, c.retired, err)
		}
	}
}

func TestCaptureWritableMediaFrozenKeepsCleanUnitFrozen(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityMediaPcxtFloppyWrite
	f := fixture(want)

	flags := uint16(g.FesComputerMediaSnapshotReadyMask)
	resumes := 0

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
		case g.FesComputerOpcodeMediaSnapshotControl:
			switch uint32(arg) {
			case g.FesComputerMediaSnapshotFreeze:
				flags |= uint16(g.FesComputerMediaSnapshotFrozenMask)
			case g.FesComputerMediaSnapshotResume:
				flags &^= uint16(g.FesComputerMediaSnapshotFrozenMask)
				resumes++
			}
		case g.FesComputerOpcodeMediaSnapshotInfo:
			switch uint32(idx) {
			case g.FesComputerMediaSnapshotFlagsField:
				f.gpi |= uint32(flags)
			case g.FesComputerMediaSnapshotLayoutTagField:
				f.gpi |= g.FesComputerPcxtFloppyLayoutTag
			case g.FesComputerMediaSnapshotLayoutMajorField:
				f.gpi |= g.FesComputerPcxtFloppyLayoutMajor
			case g.FesComputerMediaSnapshotLayoutMinorField:
				f.gpi |= g.FesComputerPcxtFloppyLayoutMinor
			case g.FesComputerMediaSnapshotSizeLoField:
				f.gpi |= g.FesComputerPcxtFloppyBytes & 0xffff
			case g.FesComputerMediaSnapshotSizeHiField:
				f.gpi |= (g.FesComputerPcxtFloppyBytes >> 16) & 0xffff
			case g.FesComputerMediaSnapshotChunkMaxField:
				f.gpi |= g.FesComputerMediaChunkMaxBytes
			case g.FesComputerMediaSnapshotEpochField:
				f.gpi |= 1
			}
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	got, dirty, frozen, err := c.CaptureWritableMediaFrozen(context.Background(), 0)
	if err != nil || dirty || !frozen || got != nil {
		t.Fatalf("CaptureWritableMediaFrozen clean = (%v, dirty=%t, frozen=%t, err=%v)", got != nil, dirty, frozen, err)
	}
	if resumes != 0 || flags&uint16(g.FesComputerMediaSnapshotFrozenMask) == 0 {
		t.Fatalf("expected clean frozen capture not to resume: resumes=%d flags=%#x", resumes, flags)
	}
}
