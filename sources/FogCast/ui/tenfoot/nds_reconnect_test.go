// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestNDSStalledFrameAcrossReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sequence atomic.Uint32
		a := ndsInputFixture(t, &sequence)
		defer a.cancel()
		a.startPreviewLocked()
		presented := func() bool {
			synctest.Wait()
			s := Snapshot{GPUParked: true, Screen: a.screen, Preview: a.previewSnapshotLocked()}
			a.ndsPresented(s, gpuTexture{src: s.Preview.Image})
			return a.ndsPenReadyLocked(a.nds, time.Now())
		}
		if !presented() {
			t.Fatal("first frame zero did not arm input")
		}
		time.Sleep(ndsFrameAge + 100*time.Millisecond)
		if presented() {
			t.Fatal("repeated sequence must expire")
		}
		a.hostUnreachable = true
		a.syncPreviewLocked()
		synctest.Wait()
		a.hostUnreachable = false
		a.syncPreviewLocked()
		if presented() {
			t.Fatal("unchanged capture rearmed input after reconnect")
		}
		sequence.Add(1)
		time.Sleep(200 * time.Millisecond)
		if !presented() {
			t.Fatal("new capture with identical pixels did not rearm input")
		}
	})
}
