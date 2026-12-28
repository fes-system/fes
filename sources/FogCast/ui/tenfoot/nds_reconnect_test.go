// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func presentNDSCapture(a *App) bool {
	synctest.Wait()
	s := Snapshot{GPUParked: true, Screen: a.screen, Preview: a.previewSnapshotLocked()}
	a.ndsPresented(s, gpuTexture{src: s.Preview.Image})
	return a.ndsPenReadyLocked(a.nds, time.Now())
}

func TestNDSStalledFrameAcrossReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sequence atomic.Uint32
		a := ndsInputFixture(t, &sequence)
		defer a.cancel()
		a.startPreviewLocked()
		if !presentNDSCapture(a) {
			t.Fatal("first frame zero did not arm input")
		}
		time.Sleep(ndsFrameAge + 100*time.Millisecond)
		if presentNDSCapture(a) {
			t.Fatal("repeated sequence must expire")
		}
		a.hostUnreachable = true
		a.syncPreviewLocked()
		synctest.Wait()
		a.hostUnreachable = false
		a.syncPreviewLocked()
		if presentNDSCapture(a) {
			t.Fatal("unchanged capture rearmed input after reconnect")
		}
		sequence.Add(1)
		time.Sleep(200 * time.Millisecond)
		if !presentNDSCapture(a) {
			t.Fatal("new capture with identical pixels did not rearm input")
		}
	})
}

func TestNDSOlderCaptureCannotRestoreInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sequence atomic.Uint32
		sequence.Store(87)
		a := ndsInputFixture(t, &sequence)
		defer a.cancel()
		a.startPreviewLocked()
		if !presentNDSCapture(a) {
			t.Fatal("first frame did not arm input")
		}
		// Two complete but old slots may alternate during a stall.
		for i := 0; i < 6; i++ {
			sequence.Store(86 + uint32(i%2))
			time.Sleep(200 * time.Millisecond)
			synctest.Wait()
		}
		if presentNDSCapture(a) || a.previewImage != nil {
			t.Fatal("cycling through old slots kept stale input or pixels active")
		}
		a.hostUnreachable = true
		a.syncPreviewLocked()
		synctest.Wait()
		sequence.Store(85)
		a.hostUnreachable = false
		a.syncPreviewLocked()
		if presentNDSCapture(a) || a.previewImage != nil {
			t.Fatal("older capture rearmed input after reconnect")
		}
		sequence.Store(88)
		time.Sleep(200 * time.Millisecond)
		if !presentNDSCapture(a) {
			t.Fatal("new capture did not restore input")
		}
	})
}

func TestNDSCaptureOrder(t *testing.T) {
	for _, tt := range []struct {
		prev, next uint32
		newer      bool
	}{
		{0, 0, false}, {0, 0xffffffff, true}, {1, 0, false},
		{0xffffffff, 1, true}, {1, 0xffffffff, false},
		{1, 0x80000000, true}, {1, 0x80000001, false},
		{0x80000001, 1, true}, {0x80000000, 1, false},
	} {
		c := ndsCapture{sequence: tt.next}
		prev := ndsCapture{sequence: tt.prev}
		if c.newerThan(prev) != tt.newer {
			t.Errorf("sequence %#x after %#x, want newer=%t", tt.next, tt.prev, tt.newer)
		}
	}
	prev := ndsCapture{target: "first", sequence: 50}
	c := ndsCapture{target: "second", sequence: 1}
	if !c.newerThan(prev) {
		t.Error("new target inherited the old capture")
	}
	c.target = prev.target
	c.runtime.Generation++
	if !c.newerThan(prev) {
		t.Error("new generation inherited the old capture")
	}
}
