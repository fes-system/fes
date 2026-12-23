// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"testing"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

func TestOutputEDIDIsReadOnlyWhereOffered(t *testing.T) {
	var o OutputRefresh
	if _, err := o.EDID(); !errors.Is(err, ErrEDIDUnavailable) {
		t.Fatalf("nothing open: %v", err)
	}
	io := newFakeSessionScanoutIO([4]uint32{1, 2, 3, 4})
	io.mode = cg.FesDe25ScanoutModeSupported
	s := openRefreshSession(t, io, &o)
	if _, err := o.EDID(); !errors.Is(err, ErrEDIDUnavailable) || io.edidAccesses != 0 {
		t.Fatalf("a scanout without the registers: err=%v accesses=%d", err, io.edidAccesses)
	}
	io.mode |= cg.FesDe25ScanoutEdidSupported
	if _, err := o.EDID(); !errors.Is(err, ErrEDIDUnavailable) {
		t.Fatalf("still reading: %v", err)
	}
	for _, none := range []uint32{cg.FesDe25ScanoutEdidResultNone, cg.FesDe25ScanoutEdidResultNoAcknowledge} {
		io.edidStatus = 0x100 | none
		if raw, err := o.EDID(); raw != nil || err != nil {
			t.Fatalf("display without EDID: %d bytes, %v", len(raw), err)
		}
	}
	io.edidStatus = cg.FesDe25ScanoutEdidValid | 0x100 | cg.FesDe25ScanoutEdidResultComplete
	raw, err := o.EDID()
	if err != nil || len(raw) != 256 {
		t.Fatalf("complete: %d bytes, %v", len(raw), err)
	}
	for i, b := range raw {
		if b != byte(i) {
			t.Fatalf("byte %d = %d", i, b)
		}
	}
	// Setting the rate still works beside the EDID bit.
	if err := o.Set(50); err != nil || o.Hz() != 50 {
		t.Fatalf("50 Hz: %v, %d", err, o.Hz())
	}
	io.edidReplaceAt = 128
	if _, err := o.EDID(); !errors.Is(err, ErrEDIDUnavailable) {
		t.Fatalf("display changed during the read: %v", err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	accesses := io.edidAccesses
	if _, err := o.EDID(); !errors.Is(err, ErrEDIDUnavailable) || io.edidAccesses != accesses {
		t.Fatalf("stopped session read: %v", err)
	}
}
