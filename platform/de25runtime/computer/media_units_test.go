// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

func TestAtariStGeometryAndBPB(t *testing.T) {
	geom, ok := InferAtariStGeometry(80 * 2 * 10 * 512)
	if !ok || geom != (AtariStGeometry{Tracks: 80, Heads: 2, Sectors: 10}) {
		t.Fatalf("unexpected geometry: %+v ok=%t", geom, ok)
	}
	if !AtariStSizeAdmitted(g.FesComputerAtariStFloppyBytes, false) {
		t.Fatal("legacy 720 KiB ST image rejected")
	}
	if AtariStSizeAdmitted(80*2*10*512, false) || !AtariStSizeAdmitted(80*2*10*512, true) {
		t.Fatal("geometry gating broken")
	}
	bpb := make([]byte, 32)
	binary.LittleEndian.PutUint16(bpb[11:13], 512)
	binary.LittleEndian.PutUint16(bpb[19:21], 1600)
	binary.LittleEndian.PutUint16(bpb[24:26], 10)
	binary.LittleEndian.PutUint16(bpb[26:28], 2)
	if !AtariStBaseBpbValid(bpb, 80*2*10*512) {
		t.Fatal("valid BPB rejected")
	}
	binary.LittleEndian.PutUint16(bpb[24:26], 9)
	if AtariStBaseBpbValid(bpb, 80*2*10*512) {
		t.Fatal("mismatched BPB accepted")
	}
}

// A scoped DE25 MAC costs about 8 ms of ownership checks per unbatched
// register access. A batch pays that cost once for the whole query.
type timedEjectIO struct {
	*spectrumMediaFaultIO
	now        time.Time
	batchCost  time.Duration
	batchWords int
	ejects     int
}

func (p *timedEjectIO) Read32(offset uint32) (uint32, error) {
	p.now = p.now.Add(8 * time.Millisecond)
	return p.spectrumMediaFaultIO.Read32(offset)
}

func (p *timedEjectIO) Write32(offset, word uint32) error {
	p.now = p.now.Add(8 * time.Millisecond)
	if word>>24&0x7f == g.FesComputerOpcodeMediaEject {
		p.ejects++
		p.mediaState = uint16(g.FesComputerMediaStateEmpty)
	}
	return p.spectrumMediaFaultIO.Write32(offset, word)
}

func (p *timedEjectIO) WithMediaInfoBatch(send func(IO) error) error {
	start := len(p.writes)
	err := send(p.spectrumMediaFaultIO)
	p.batchWords += len(p.writes) - start
	p.now = p.now.Add(p.batchCost)
	return err
}

func TestLiveEjectBatchesOnlyPreflightWithinOriginalDeadline(t *testing.T) {
	for _, cost := range []time.Duration{8 * time.Millisecond, time.Second} {
		t.Run(cost.String(), func(t *testing.T) {
			p := &timedEjectIO{
				spectrumMediaFaultIO: &spectrumMediaFaultIO{
					faultIO: fixture(wanted()), mediaState: uint16(g.FesComputerMediaStateReady),
				},
				batchCost: cost,
			}
			c := &Computer{io: p, limits: limits()}
			c.limits.Now = func() time.Time { return p.now }
			err := c.EjectMedia(context.Background(), 0)
			if p.batchWords != 6 {
				t.Fatalf("batched %d words, want six media info fields", p.batchWords)
			}
			if cost == time.Second {
				if !errors.Is(err, ErrLimit) || !c.retired || p.ejects != 0 {
					t.Fatalf("expired batch: err=%v retired=%t ejects=%d", err, c.retired, p.ejects)
				}
			} else if err != nil || p.ejects != 1 || len(p.writes) != 8 {
				t.Fatalf("eject: err=%v ejects=%d writes=%d", err, p.ejects, len(p.writes))
			}
		})
	}
}

func TestMultiUnitMediaInsertAndEject(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityMediaSpectrumTape |
		g.FesComputerCapabilityMediaSpectrumDisk |
		g.FesComputerCapabilityMediaAtariStFloppy |
		g.FesComputerCapabilityMediaAtariStFloppyGeometry |
		g.FesComputerCapabilityMediaPcxtFloppy
	f := fixture(want)

	type unitModel struct {
		min, max uint32
		state    uint16
		total    uint32
		crc      uint32
		buf      []byte
	}
	units := map[uint8]*unitModel{
		0: {min: g.FesComputerAtariStFloppyGeometryMinBytes, max: g.FesComputerAtariStFloppyGeometryMaxBytes, state: uint16(g.FesComputerMediaStateEmpty)},
		1: {min: g.FesComputerSpectrumDiskMinBytes, max: g.FesComputerSpectrumDiskMaxBytes, state: uint16(g.FesComputerMediaStateEmpty)},
	}
	var curUnit uint8
	var chunkOff, chunkLen uint32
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
		case g.FesComputerOpcodeMediaInfo:
			u := units[idx/uint8(g.FesComputerMediaInfoStride)]
			field := uint32(idx % uint8(g.FesComputerMediaInfoStride))
			switch field {
			case g.FesComputerMediaInfoMinLoField:
				f.gpi |= u.min & 0xffff
			case g.FesComputerMediaInfoMinHiField:
				f.gpi |= (u.min >> 16) & 0xffff
			case g.FesComputerMediaInfoMaxLoField:
				f.gpi |= u.max & 0xffff
			case g.FesComputerMediaInfoMaxHiField:
				f.gpi |= (u.max >> 16) & 0xffff
			case g.FesComputerMediaInfoChunkMaxField:
				f.gpi |= g.FesComputerMediaChunkMaxBytes
			case g.FesComputerMediaInfoStateField:
				f.gpi |= uint32(u.state)
			}
		case g.FesComputerOpcodeMediaBegin:
			curUnit = idx / uint8(g.FesComputerMediaHeaderStride)
			u := units[curUnit]
			u.state = uint16(g.FesComputerMediaStateLoading)
			switch uint32(idx % uint8(g.FesComputerMediaHeaderStride)) {
			case g.FesComputerMediaBeginTotalLoWord:
				u.total = uint32(arg)
			case g.FesComputerMediaBeginTotalHiWord:
				u.total |= uint32(arg) << 16
				u.buf = make([]byte, u.total)
			case g.FesComputerMediaBeginCRC32LoWord:
				u.crc = uint32(arg)
			case g.FesComputerMediaBeginCRC32HiWord:
				u.crc |= uint32(arg) << 16
			}
		case g.FesComputerOpcodeMediaChunk:
			curUnit = idx / uint8(g.FesComputerMediaHeaderStride)
			switch uint32(idx % uint8(g.FesComputerMediaHeaderStride)) {
			case g.FesComputerMediaChunkOffsetLoWord:
				chunkOff = uint32(arg)
			case g.FesComputerMediaChunkOffsetHiWord:
				chunkOff |= uint32(arg) << 16
			case g.FesComputerMediaChunkLengthWord:
				chunkLen = uint32(arg)
			}
		case g.FesComputerOpcodeMediaData:
			u := units[curUnit]
			pos := chunkOff + uint32(idx)*2
			if pos < chunkOff+chunkLen {
				u.buf[pos] = byte(arg)
			}
			if pos+1 < chunkOff+chunkLen {
				u.buf[pos+1] = byte(arg >> 8)
			}
		case g.FesComputerOpcodeMediaCommit:
			u := units[idx]
			if crc32.ChecksumIEEE(u.buf) == u.crc {
				u.state = uint16(g.FesComputerMediaStateReady)
			}
		case g.FesComputerOpcodeMediaEject:
			u := units[idx]
			u.state = uint16(g.FesComputerMediaStateEmpty)
			u.buf = nil
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	disk1 := bytes.Repeat([]byte{0x5a}, int(g.FesComputerSpectrumDiskMinBytes))
	if err := c.LoadSpectrumDisk(context.Background(), disk1, true, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("LoadSpectrumDisk failed: %v", err)
	}
	if !bytes.Equal(units[1].buf, disk1) {
		t.Fatal("unit 1 payload mismatch")
	}
	if err := c.EjectMedia(context.Background(), 1); err != nil {
		t.Fatalf("EjectMedia unit 1 failed: %v", err)
	}
	if units[1].state != uint16(g.FesComputerMediaStateEmpty) {
		t.Fatal("unit 1 not empty after eject")
	}
	yields := 0
	c.limits.Yield = func() { yields++ }
	stDisk := bytes.Repeat([]byte{0xa5}, int(g.FesComputerAtariStFloppyBytes))
	if err := c.LoadAtariStFloppy(context.Background(), stDisk, true, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("LoadAtariStFloppy failed: %v", err)
	}
	if yields == 0 {
		t.Fatal("immediate ACKs starved the scheduler throughout the ST disk upload")
	}
	if !bytes.Equal(units[0].buf, stDisk) {
		t.Fatal("unit 0 Atari ST payload mismatch")
	}
	// Raw tracks rejected without SetAtariStTracks(true), accepted once enabled
	// even though unit 0's reported maximum stays at FesComputerAtariStFloppyGeometryMaxBytes.
	rawTracks := make([]byte, AtariStTrackImageBytes)
	rawTracks[0] = 0x42
	rawTracks[len(rawTracks)-1] = 0x99
	if err := c.LoadAtariStFloppy(context.Background(), rawTracks, false, time.Now().Add(5*time.Second)); !errors.Is(err, ErrArgument) {
		t.Fatalf("expected ErrArgument for raw tracks without interface, got %v", err)
	}
	if _, err := AtariStFloppyTransferBudget(int(AtariStTrackImageBytes), time.Millisecond); err != nil {
		t.Fatalf("AtariStFloppyTransferBudget raw tracks failed: %v", err)
	}
	c.SetAtariStTracks(true)
	if err := c.LoadAtariStFloppy(context.Background(), rawTracks, false, time.Now().Add(5*time.Second)); err != nil {
		t.Fatalf("LoadAtariStFloppy raw tracks failed: %v", err)
	}
	if !bytes.Equal(units[0].buf, rawTracks) {
		t.Fatal("unit 0 raw tracks payload mismatch")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writes := 0
	c.limits.Yield = func() { writes = len(f.writes); cancel() }
	if err := c.LoadAtariStFloppy(ctx, stDisk, false, time.Time{}); !errors.Is(err, context.Canceled) || !c.retired || len(f.writes) != writes {
		t.Fatalf("interrupted upload: err=%v retired=%t writes=%d after yield", err, c.retired, len(f.writes)-writes)
	}
}
