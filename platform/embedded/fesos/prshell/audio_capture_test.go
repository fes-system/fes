// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import "testing"

type fakeAudioCapIO struct {
	csr    uint32
	queue  []uint32
	reads  []uint32
	writes []menuAudioWrite
	err    error
}

func (f *fakeAudioCapIO) Read32(off uint32) (uint32, error) {
	f.reads = append(f.reads, off)
	if f.err != nil {
		return 0, f.err
	}
	switch off {
	case bridgeComputerAudioCapCSROffset:
		return f.csr | uint32(len(f.queue)), nil
	case bridgeComputerAudioCapPopOffset:
		if len(f.queue) == 0 {
			return 0, nil
		}
		v := f.queue[0]
		f.queue = f.queue[1:]
		return v, nil
	default:
		return 0, nil
	}
}

func (f *fakeAudioCapIO) Write32(off, val uint32) error {
	f.writes = append(f.writes, menuAudioWrite{offset: off, value: val})
	if f.err != nil {
		return f.err
	}
	if off == bridgeComputerAudioCapCSROffset && val == bridgeAudioCapClearBit {
		f.queue = nil
	}
	return nil
}

type fakeBatchAudioCapIO struct {
	fakeAudioCapIO
	batches int
}

func (f *fakeBatchAudioCapIO) WithAudioCaptureBatch(send func(BridgeMMIO) error) error {
	f.batches++
	return send(&f.fakeAudioCapIO)
}

func TestBridgeGPAudioCaptureDrainClearAndLegacy(t *testing.T) {
	io := &fakeBatchAudioCapIO{
		fakeAudioCapIO: fakeAudioCapIO{
			csr: bridgeAudioCapMagic << bridgeAudioCapMagicShift,
			queue: []uint32{
				0x0064ff38, // L=100, R=-200
				0x7fff8000, // L=32767, R=-32768
			},
		},
	}
	gp := &BridgeGP{io: io}
	dst := make([]int16, 8)
	n, status := gp.ReadAudioCapturePCM(dst, false)
	if status != AudioCaptureOK || n != 2 || io.batches != 1 {
		t.Fatalf("got n=%d status=%v batches=%d, want 2/ok/1", n, status, io.batches)
	}
	if dst[0] != 100 || dst[1] != -200 || dst[2] != 32767 || dst[3] != -32768 {
		t.Fatalf("unexpected stereo unpack: %v", dst[:4])
	}

	// clearFirst clears queue and re-reads CSR.
	io.queue = []uint32{0x01020304}
	io.writes = nil
	n, status = gp.ReadAudioCapturePCM(dst, true)
	if status != AudioCaptureOK || n != 0 || len(io.writes) != 1 ||
		io.writes[0].offset != bridgeComputerAudioCapCSROffset || io.writes[0].value != bridgeAudioCapClearBit {
		t.Fatalf("clearFirst unexpected: n=%d status=%v writes=%+v", n, status, io.writes)
	}

	// Legacy 32-byte bridge aliases 0x28 -> 0x08 whose upper 16 bits are 0x0000.
	legacyIO := &fakeAudioCapIO{csr: 0x00000003}
	legacyGP := &BridgeGP{io: legacyIO}
	n, status = legacyGP.ReadAudioCapturePCM(dst, true)
	if status != AudioCaptureUnavailable || n != 0 || len(legacyIO.writes) != 0 || legacyGP.poisoned {
		t.Fatalf("legacy bridge unexpected: n=%d status=%v writes=%+v poisoned=%v", n, status, legacyIO.writes, legacyGP.poisoned)
	}

	// Lock contention reports AudioCaptureBusy without touching MMIO.
	gp.mu.Lock()
	n, status = gp.ReadAudioCapturePCM(dst, false)
	gp.mu.Unlock()
	if status != AudioCaptureBusy || n != 0 {
		t.Fatalf("contended read got n=%d status=%v, want 0/busy", n, status)
	}

	// Overflow bit with partial drain keeps AudioCaptureOK and does not clear yet.
	io.csr = (bridgeAudioCapMagic << bridgeAudioCapMagicShift) | bridgeAudioCapOverflowBit
	io.queue = []uint32{0x00010002, 0x00030004, 0x00050006}
	io.writes = nil
	smallDst := make([]int16, 4) // maxFrames = 2 < level = 3
	n, status = gp.ReadAudioCapturePCM(smallDst, false)
	if status != AudioCaptureOK || n != 2 || len(io.writes) != 0 {
		t.Fatalf("partial overflow drain got n=%d status=%v writes=%+v, want 2/ok/0", n, status, io.writes)
	}

	// Draining the remaining pre-loss frame with overflow bit set clears CSR and
	// reports AudioCaptureOverflowed even if a post-loss frame arrived in between.
	io.queue = append(io.queue, 0x00070008)
	n, status = gp.ReadAudioCapturePCM(dst, false)
	if status != AudioCaptureOverflowed || n != 1 || len(io.writes) != 1 ||
		io.writes[0].offset != bridgeComputerAudioCapCSROffset || io.writes[0].value != bridgeAudioCapClearBit {
		t.Fatalf("full overflow drain got n=%d status=%v writes=%+v, want 1/overflowed/1 clear", n, status, io.writes)
	}
	if dst[0] != 5 || dst[1] != 6 {
		t.Fatalf("unexpected overflow tail sample (post-loss leaked?): %v", dst[:2])
	}
}
