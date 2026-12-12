// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import "sync/atomic"

const (
	txRingSize = 4096
	txRingMask = txRingSize - 1
)

// TXRing is a fixed 4 KiB line-atomic SPSC byte ring buffer safe for
// lock-free nosplit console serialization alongside IRQ-driven UART TX drains.
type TXRing struct {
	buf  [txRingSize]byte
	head atomic.Uint32
	tail atomic.Uint32
}

//go:nosplit
func (r *TXRing) emptyNoSplit() bool {
	return r.head.Load() == r.tail.Load()
}

//go:nosplit
func (r *TXRing) popNoSplit() (byte, bool) {
	tail := r.tail.Load()
	if r.head.Load() == tail {
		return 0, false
	}
	b := r.buf[tail&txRingMask]
	r.tail.Store(tail + 1)
	return b, true
}

// Len returns a bounded snapshot of the number of bytes queued in the ring.
func (r *TXRing) Len() int {
	if r == nil {
		return 0
	}
	for {
		tail1 := r.tail.Load()
		head := r.head.Load()
		tail2 := r.tail.Load()
		if tail1 == tail2 {
			diff := int32(head - tail1)
			if diff < 0 {
				return 0
			}
			if diff > txRingSize {
				return txRingSize
			}
			return int(diff)
		}
	}
}

// Free returns the remaining free capacity of the ring in bytes.
func (r *TXRing) Free() int {
	if r == nil {
		return 0
	}
	return txRingSize - r.Len()
}

// WriteAtomic enqueues the entire slice p or returns false without modifying
// the ring so queued telemetry lines never split mid-line.
func (r *TXRing) WriteAtomic(p []byte) bool {
	if r == nil || len(p) == 0 || len(p) > txRingSize {
		return false
	}
	head := r.head.Load()
	if len(p) > txRingSize-int(head-r.tail.Load()) {
		return false
	}
	firstIdx := int(head & txRingMask)
	first := min(len(p), txRingSize-firstIdx)
	copy(r.buf[firstIdx:firstIdx+first], p[:first])
	if first < len(p) {
		copy(r.buf[:len(p)-first], p[first:])
	}
	r.head.Store(head + uint32(len(p)))
	return true
}

// Peek returns the oldest queued byte without removing it.
//
//go:nosplit
func (r *TXRing) Peek() (byte, bool) {
	if r == nil {
		return 0, false
	}
	tail := r.tail.Load()
	if r.head.Load() == tail {
		return 0, false
	}
	return r.buf[tail&txRingMask], true
}

// Pop removes and returns the oldest queued byte.
func (r *TXRing) Pop() (byte, bool) {
	if r == nil {
		return 0, false
	}
	return r.popNoSplit()
}

// Consume removes up to n queued bytes starting from the oldest byte.
//
//go:nosplit
func (r *TXRing) Consume(n int) {
	if r == nil || n <= 0 {
		return
	}
	tail := r.tail.Load()
	unread := int(r.head.Load() - tail)
	if n > unread {
		n = unread
	}
	r.tail.Store(tail + uint32(n))
}

// Reset discards all queued bytes in the ring.
func (r *TXRing) Reset() {
	if r == nil {
		return
	}
	r.head.Store(0)
	r.tail.Store(0)
}
