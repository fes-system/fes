// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

type fakeSessionScanoutIO struct {
	mu               sync.Mutex
	buildID          [4]uint32
	status           uint32
	staged           [7]uint32
	frozenStatus     uint32
	frozenGenLo      uint32
	frozenGenHi      uint32
	frozenAccSeq     uint32
	frozenDispSeq    uint32
	frozenSlots      uint32
	frozenErrors     uint32
	frozenUnderflows uint32
	snapshotSerial   uint32
	displayedSlot    uint32
	displayedSeq     uint32
	pendingTicks     int
	injectFaultOnSub bool
}

func newFakeSessionScanoutIO(buildID [4]uint32) *fakeSessionScanoutIO {
	return &fakeSessionScanoutIO{
		buildID: buildID,
		status:  cg.FesDe25ScanoutStatusDisplayReady | cg.FesDe25ScanoutStatusDrained,
	}
}

func (f *fakeSessionScanoutIO) Read32(offset uint32) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case cg.FesDe25ScanoutIdOffset:
		return cg.FesDe25ScanoutIdentity, nil
	case cg.FesDe25ScanoutVersionOffset:
		return cg.FesDe25ScanoutVersion, nil
	case cg.FesDe25ScanoutBuildId0Offset:
		return f.buildID[0], nil
	case cg.FesDe25ScanoutBuildId1Offset:
		return f.buildID[1], nil
	case cg.FesDe25ScanoutBuildId2Offset:
		return f.buildID[2], nil
	case cg.FesDe25ScanoutBuildId3Offset:
		return f.buildID[3], nil
	case cg.FesDe25ScanoutStatusOffset:
		if f.pendingTicks > 0 {
			f.pendingTicks--
			if f.pendingTicks == 0 {
				f.status &^= cg.FesDe25ScanoutStatusPending
				f.displayedSeq = f.staged[5]
				f.displayedSlot = f.staged[6] & 1
			}
		}
		return f.status, nil
	case cg.FesDe25ScanoutSnapshotSerialOffset:
		return f.snapshotSerial, nil
	case cg.FesDe25ScanoutSnapshotStatusOffset:
		return f.frozenStatus, nil
	case cg.FesDe25ScanoutSnapshotGenerationLoOffset:
		return f.frozenGenLo, nil
	case cg.FesDe25ScanoutSnapshotGenerationHiOffset:
		return f.frozenGenHi, nil
	case cg.FesDe25ScanoutSnapshotAcceptedSequenceOffset:
		return f.frozenAccSeq, nil
	case cg.FesDe25ScanoutSnapshotDisplayedSequenceOffset:
		return f.frozenDispSeq, nil
	case cg.FesDe25ScanoutSnapshotSlotsOffset:
		return f.frozenSlots, nil
	case cg.FesDe25ScanoutSnapshotErrorsOffset:
		return f.frozenErrors, nil
	case cg.FesDe25ScanoutSnapshotUnderflowsOffset:
		return f.frozenUnderflows, nil
	default:
		return 0, nil
	}
}

func (f *fakeSessionScanoutIO) Write32(offset, value uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case cg.FesDe25ScanoutGrantLoOffset:
		f.staged[0] = value
	case cg.FesDe25ScanoutGrantHiOffset:
		f.staged[1] = value
	case cg.FesDe25ScanoutGrantSpanOffset:
		f.staged[2] = value
	case cg.FesDe25ScanoutGenerationLoOffset:
		f.staged[3] = value
	case cg.FesDe25ScanoutGenerationHiOffset:
		f.staged[4] = value
	case cg.FesDe25ScanoutSequenceOffset:
		f.staged[5] = value
	case cg.FesDe25ScanoutSlotOffset:
		f.staged[6] = value
	case cg.FesDe25ScanoutCommandOffset:
		switch value {
		case cg.FesDe25ScanoutCommandSubmit:
			if f.injectFaultOnSub {
				f.status |= cg.FesDe25ScanoutStatusFault
				f.frozenErrors = cg.FesDe25ScanoutErrorCommand
				return nil
			}
			f.status &^= cg.FesDe25ScanoutStatusDrained
			f.status |= cg.FesDe25ScanoutStatusConfigured | cg.FesDe25ScanoutStatusRunning | cg.FesDe25ScanoutStatusPending
			f.pendingTicks = 1
		case cg.FesDe25ScanoutCommandSnapshot:
			if f.pendingTicks > 0 {
				f.pendingTicks--
				if f.pendingTicks == 0 {
					f.status &^= cg.FesDe25ScanoutStatusPending
					f.displayedSeq = f.staged[5]
					f.displayedSlot = f.staged[6] & 1
				}
			}
			f.snapshotSerial++
			f.frozenStatus = f.status
			f.frozenGenLo = f.staged[3]
			f.frozenGenHi = f.staged[4]
			f.frozenAccSeq = f.staged[5]
			f.frozenDispSeq = f.displayedSeq
			f.frozenSlots = (f.displayedSlot & 1) << cg.FesDe25ScanoutDisplayedSlotShift
		case cg.FesDe25ScanoutCommandStop:
			f.status &^= cg.FesDe25ScanoutStatusRunning | cg.FesDe25ScanoutStatusPending
			f.status |= cg.FesDe25ScanoutStatusDrained
		}
	}
	return nil
}

func TestSessionScanoutLifecycle(t *testing.T) {
	build := [4]uint32{0x11223344, 0x55667788, 0x99aabbcc, 0xddeeff00}
	io := newFakeSessionScanoutIO(build)
	now := time.Unix(100, 0)
	ordered := 0

	cfg := SessionScanoutConfig{
		IO:          io,
		BuildID:     build,
		GrantBase:   0x95000000,
		GrantSpan:   cg.FesDe25ScanoutAllocationBytes,
		Generation:  7,
		OrderStores: func() { ordered++ },
		Now: func() time.Time {
			now = now.Add(time.Millisecond)
			return now
		},
		Yield:    func() {},
		Timeout:  time.Second,
		MaxPolls: 32,
	}

	s, err := OpenSessionScanout(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s.BackSlot() != 1 {
		t.Fatalf("initial BackSlot() = %d, want 1", s.BackSlot())
	}

	info, err := s.Publish(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if info.DisplayedSequence != 1 || info.DisplayedSlot != 1 || !info.Configured || !info.Enabled {
		t.Fatalf("unexpected Publish(1) info: %+v", info)
	}
	if ordered != 1 || s.BackSlot() != 0 {
		t.Fatalf("ordered=%d BackSlot=%d, want 1 and 0", ordered, s.BackSlot())
	}

	// Submitting wrong slot must fail before command.
	if _, err := s.Publish(context.Background(), 1); !errors.Is(err, ErrReaderProtocol) {
		t.Fatalf("wrong slot err = %v, want ErrReaderProtocol", err)
	}

	info, err = s.Publish(context.Background(), 0)
	if err != nil || info.DisplayedSequence != 2 || info.DisplayedSlot != 0 {
		t.Fatalf("Publish(0) = %+v err=%v", info, err)
	}

	io.mu.Lock()
	io.frozenUnderflows = 3
	io.mu.Unlock()
	polled, err := s.Poll(context.Background())
	if err != nil || polled.Underflows != 3 || polled.DisplayedSequence != 2 {
		t.Fatalf("Poll() = %+v err=%v", polled, err)
	}

	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("idempotent Stop() failed: %v", err)
	}
	if _, err := s.Poll(context.Background()); !errors.Is(err, ErrReaderRetired) {
		t.Fatalf("Poll after Stop = %v, want ErrReaderRetired", err)
	}
}

func TestSessionScanoutIdentityAndFaults(t *testing.T) {
	build := [4]uint32{1, 2, 3, 4}
	io := newFakeSessionScanoutIO(build)
	baseCfg := SessionScanoutConfig{
		IO:         io,
		BuildID:    [4]uint32{9, 2, 3, 4},
		GrantBase:  0x95000000,
		GrantSpan:  cg.FesDe25ScanoutAllocationBytes,
		Generation: 1,
		Now:        time.Now,
		Yield:      func() {},
	}
	if _, err := OpenSessionScanout(baseCfg); !errors.Is(err, ErrReaderIdentity) {
		t.Fatalf("build mismatch err = %v, want ErrReaderIdentity", err)
	}

	baseCfg.BuildID = build
	io.injectFaultOnSub = true
	s, err := OpenSessionScanout(baseCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(context.Background(), 1); !errors.Is(err, ErrReaderProtocol) {
		t.Fatalf("injected fault err = %v, want ErrReaderProtocol", err)
	}
}
