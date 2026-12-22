// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

func openRefreshSession(t *testing.T, io *fakeSessionScanoutIO, o *OutputRefresh) *SessionScanout {
	t.Helper()
	s, err := OpenSessionScanout(SessionScanoutConfig{
		IO: io, BuildID: io.buildID, GrantBase: 0x95000000, GrantSpan: cg.FesDe25ScanoutAllocationBytes,
		Generation: 1, Now: time.Now, Yield: func() {}, Output: o,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOutputRefreshFollowsEverySession(t *testing.T) {
	var o OutputRefresh
	if err := o.Set(50); err != nil || o.Hz() != 60 {
		t.Fatalf("set with nothing open: err=%v hz=%d", err, o.Hz())
	}
	first := newFakeSessionScanoutIO([4]uint32{1, 2, 3, 4})
	first.mode = cg.FesDe25ScanoutModeSupported
	s := openRefreshSession(t, first, &o)
	if first.mode&cg.FesDe25ScanoutModeRequested720p50 == 0 || o.Hz() != 50 {
		t.Fatalf("open did not apply 50 Hz: mode=%#x hz=%d", first.mode, o.Hz())
	}
	if _, err := s.Publish(context.Background(), s.BackSlot()); err != nil {
		t.Fatal(err)
	}
	if err := o.Set(60); err != nil || first.mode&cg.FesDe25ScanoutModeRequested720p50 != 0 || o.Hz() != 60 {
		t.Fatalf("live 60 Hz: err=%v mode=%#x hz=%d", err, first.mode, o.Hz())
	}
	if _, err := s.Publish(context.Background(), s.BackSlot()); err != nil {
		t.Fatalf("publish after a live change: %v", err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	writes := first.modeWrites
	if err := o.Set(50); err != nil || first.modeWrites != writes {
		t.Fatalf("stopped session written: err=%v", err)
	}
	if err := o.Set(70); !errors.Is(err, ErrReaderArgument) {
		t.Fatalf("70 Hz: %v", err)
	}
}

func TestOutputRefreshLeavesOldCoreAt60Hz(t *testing.T) {
	var o OutputRefresh
	if err := o.Set(50); err != nil {
		t.Fatal(err)
	}
	old := newFakeSessionScanoutIO([4]uint32{1, 2, 3, 4})
	s := openRefreshSession(t, old, &o)
	if err := o.Set(50); !errors.Is(err, ErrRefreshUnsupported) || o.Hz() != 60 {
		t.Fatalf("err=%v hz=%d", err, o.Hz())
	}
	if err := o.Set(60); err != nil {
		t.Fatal(err)
	}
	if old.modeWrites != 0 {
		t.Fatal("mode command sent to a scanout that faults on it")
	}
	if _, err := s.Publish(context.Background(), s.BackSlot()); err != nil {
		t.Fatal(err)
	}
}
