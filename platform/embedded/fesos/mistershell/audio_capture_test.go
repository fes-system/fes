// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
)

func TestDriverReadAudioCapturePCM(t *testing.T) {
	clk := newFakeClock()
	limits := computer.Limits{Timeout: 500 * time.Millisecond, MaxPolls: 64, Now: clk.Now, Yield: clk.Yield}
	io := newFakeShellIO("NES;;F,NES,Load;", true)
	io.audioCapMagic = g.FesMisterShellAudioCapMagic
	io.audioCapFIFO = []uint32{0x0064ff38, 0x7fff8000}

	batched := &batchedShellIO{fakeShellIO: io}
	drv, err := Open(context.Background(), batched, limits, 10)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	dst := make([]int16, 8)

	// Not running yet -> Unavailable.
	if n, st := drv.ReadAudioCapturePCM(dst, false); st != prshell.AudioCaptureUnavailable || n != 0 {
		t.Fatalf("stopped read got n=%d st=%v, want 0/unavailable", n, st)
	}

	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Wrong magic -> Unavailable without clearing.
	io.audioCapMagic = 0x1234
	if n, st := drv.ReadAudioCapturePCM(dst, true); st != prshell.AudioCaptureUnavailable || n != 0 || io.audioCapClears != 0 {
		t.Fatalf("bad magic got n=%d st=%v clears=%d, want 0/unavailable/0", n, st, io.audioCapClears)
	}
	io.audioCapMagic = g.FesMisterShellAudioCapMagic

	// Minor < 10 -> Unavailable.
	oldMinor := drv.minor
	drv.minor = 9
	if n, st := drv.ReadAudioCapturePCM(dst, false); st != prshell.AudioCaptureUnavailable || n != 0 {
		t.Fatalf("minor=9 got n=%d st=%v, want 0/unavailable", n, st)
	}
	drv.minor = oldMinor

	// Stereo {L, R} unpack over batch port.
	beforeBatch := batched.batchCalls
	n, st := drv.ReadAudioCapturePCM(dst, false)
	if st != prshell.AudioCaptureOK || n != 2 || batched.batchCalls != beforeBatch+1 {
		t.Fatalf("normal read got n=%d st=%v batches=%d, want 2/ok/1", n, st, batched.batchCalls-beforeBatch)
	}
	if dst[0] != 100 || dst[1] != -200 || dst[2] != 32767 || dst[3] != -32768 {
		t.Fatalf("unexpected stereo unpack: %v", dst[:4])
	}

	// clearFirst drains existing FIFO and re-reads CSR.
	io.audioCapFIFO = []uint32{0x01020304}
	io.audioCapClears = 0
	n, st = drv.ReadAudioCapturePCM(dst, true)
	if st != prshell.AudioCaptureOK || n != 0 || io.audioCapClears != 1 {
		t.Fatalf("clearFirst got n=%d st=%v clears=%d, want 0/ok/1", n, st, io.audioCapClears)
	}

	// Overflow bit reports OK on partial drain and preserves the original pre-loss
	// boundary even if post-loss samples arrive before the final drain.
	io.audioCapFIFO = []uint32{0x00010002, 0x00030004, 0x00050006}
	io.audioCapOverflow = true
	io.audioCapClears = 0
	small := make([]int16, 4) // 2 frames
	n, st = drv.ReadAudioCapturePCM(small, false)
	if st != prshell.AudioCaptureOK || n != 2 || io.audioCapClears != 0 {
		t.Fatalf("partial overflow got n=%d st=%v clears=%d, want 2/ok/0", n, st, io.audioCapClears)
	}
	// Simulate a post-loss sample entering the FIFO after space freed up.
	io.mu.Lock()
	io.audioCapFIFO = append(io.audioCapFIFO, 0x00070008)
	io.mu.Unlock()
	n, st = drv.ReadAudioCapturePCM(dst, false)
	if st != prshell.AudioCaptureOverflowed || n != 1 || io.audioCapClears != 1 {
		t.Fatalf("full overflow got n=%d st=%v clears=%d, want 1/overflowed/1", n, st, io.audioCapClears)
	}
	if dst[0] != 5 || dst[1] != 6 {
		t.Fatalf("unexpected overflow tail (post-loss leaked?): %v", dst[:2])
	}

	// Lock contention reports AudioCaptureBusy without touching MMIO.
	beforeBatch = batched.batchCalls
	drv.mu.Lock()
	n, st = drv.ReadAudioCapturePCM(dst, false)
	drv.mu.Unlock()
	if st != prshell.AudioCaptureBusy || n != 0 || batched.batchCalls != beforeBatch {
		t.Fatalf("contended read got n=%d st=%v batchDelta=%d, want 0/busy/0", n, st, batched.batchCalls-beforeBatch)
	}

	// Quiesce stops audio capture cleanly.
	if err := drv.Quiesce(context.Background()); err != nil {
		t.Fatalf("Quiesce: %v", err)
	}
	if n, st := drv.ReadAudioCapturePCM(dst, false); st != prshell.AudioCaptureUnavailable || n != 0 {
		t.Fatalf("quiesced read got n=%d st=%v, want 0/unavailable", n, st)
	}
}
