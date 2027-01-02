// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/displaymode"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

func openRefreshSessionWithSpan(t *testing.T, io *fakeSessionScanoutIO, o *OutputRefresh, span uint32) *SessionScanout {
	t.Helper()
	s, err := OpenSessionScanout(SessionScanoutConfig{
		IO: io, BuildID: io.buildID, GrantBase: 0x95000000, GrantSpan: span,
		Generation: 1, Now: time.Now, Yield: func() {}, Output: o,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func openRefreshSession(t *testing.T, io *fakeSessionScanoutIO, o *OutputRefresh) *SessionScanout {
	t.Helper()
	return openRefreshSessionWithSpan(t, io, o, cg.FesDe25ScanoutAllocationBytes)
}

func TestOutputRefreshFollowsEverySession(t *testing.T) {
	var o OutputRefresh
	if err := o.Set(50); err != nil || o.Hz() != 60 {
		t.Fatalf("set with nothing open: err=%v hz=%d", err, o.Hz())
	}
	first := newFakeSessionScanoutIO([4]uint32{1, 2, 3, 4})
	first.mode = cg.FesDe25ScanoutModeSupported
	s := openRefreshSession(t, first, &o)
	if first.mode&cg.FesDe25ScanoutModeRequested720p50 == 0 || o.Hz() != 50 || o.Mode() != displaymode.Mode720p50 {
		t.Fatalf("open did not apply 50 Hz: mode=%#x hz=%d out=%v", first.mode, o.Hz(), o.Mode())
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

func TestOutputRefresh1080pDualGrantAndFallback(t *testing.T) {
	var o OutputRefresh
	if err := o.SetMode(displaymode.Mode(99)); !errors.Is(err, ErrReaderArgument) {
		t.Fatalf("invalid mode err=%v, want ErrReaderArgument", err)
	}
	if err := o.SetMode(displaymode.Mode1080p50); err != nil {
		t.Fatalf("SetMode(1080p50) idle: %v", err)
	}
	if got := o.RequestedMode(); got != displaymode.Mode1080p50 {
		t.Fatalf("RequestedMode() = %v, want 1080p50", got)
	}

	// An 8 MiB grant on a 1080p-capable bitstream stays at 720p50 so 2-slot ping-pong remains safe.
	smallGrant := newFakeSessionScanoutIO([4]uint32{1, 2, 3, 4})
	smallGrant.mode = cg.FesDe25ScanoutModeSupported | cg.FesDe25ScanoutMode1080pSupported
	s8 := openRefreshSessionWithSpan(t, smallGrant, &o, cg.FesDe25ScanoutAllocationBytes)
	if o.Supports1080p() || o.Mode() != displaymode.Mode720p50 {
		t.Fatalf("8 MiB grant should fall back to 720p50: cap1080=%v mode=%v", o.Supports1080p(), o.Mode())
	}
	if err := o.SetMode(displaymode.Mode1080p60); !errors.Is(err, ErrResolutionUnsupported) {
		t.Fatalf("SetMode(1080p60) on 8 MiB grant err=%v, want ErrResolutionUnsupported", err)
	}
	if err := s8.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	// A 16 MiB grant on a 1080p-capable bitstream adopts the remembered 1080p60 preference.
	fullGrant := newFakeSessionScanoutIO([4]uint32{5, 6, 7, 8})
	fullGrant.mode = cg.FesDe25ScanoutModeSupported | cg.FesDe25ScanoutMode1080pSupported
	s16 := openRefreshSessionWithSpan(t, fullGrant, &o, cg.FesDe25ScanoutAllocationBytes1080p)
	if !o.Supports1080p() || o.Mode() != displaymode.Mode1080p60 {
		t.Fatalf("16 MiB grant did not adopt 1080p60: cap1080=%v mode=%v", o.Supports1080p(), o.Mode())
	}
	if _, err := s16.Publish(context.Background(), 1); err != nil {
		t.Fatalf("Publish slot 1 on 16 MiB grant: %v", err)
	}
	if _, err := s16.Publish(context.Background(), 0); err != nil {
		t.Fatalf("Publish slot 0 on 16 MiB grant: %v", err)
	}
	if err := o.SetMode(displaymode.Mode1080p50); err != nil || o.Mode() != displaymode.Mode1080p50 {
		t.Fatalf("SetMode(1080p50) live: err=%v mode=%v", err, o.Mode())
	}
	if err := o.SetMode(displaymode.Mode720p60); err != nil || o.Mode() != displaymode.Mode720p60 || o.RequestedMode() != displaymode.Mode720p60 {
		t.Fatalf("SetMode(720p60) live: err=%v mode=%v req=%v", err, o.Mode(), o.RequestedMode())
	}
	if err := o.Set(50); err != nil || o.Mode() != displaymode.Mode720p50 || o.RequestedMode() != displaymode.Mode720p50 {
		t.Fatalf("Set(50) live 720p: err=%v mode=%v req=%v", err, o.Mode(), o.RequestedMode())
	}
	if err := s16.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
