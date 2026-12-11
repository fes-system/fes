// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import "sync"

const (
	txRingSize = 4096
	txRingMask = txRingSize - 1
)

// TXRing is a fixed 4 KiB line-atomic byte ring buffer shared between async
// frame/console writers and interrupt-driven UART TX drains.
type TXRing struct {
	mu   sync.Mutex
	buf  [txRingSize]byte
	head uint32
	tail uint32
}

func (r *TXRing) lenLocked() int {
	return int(r.head - r.tail)
}

// Len returns the number of bytes currently queued in the ring.
func (r *TXRing) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	n := r.lenLocked()
	r.mu.Unlock()
	return n
}

// Free returns the remaining free capacity of the ring in bytes.
func (r *TXRing) Free() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	n := txRingSize - r.lenLocked()
	r.mu.Unlock()
	return n
}

// WriteAtomic enqueues the entire slice p or returns false without modifying
// the ring so queued telemetry lines never split mid-line.
func (r *TXRing) WriteAtomic(p []byte) bool {
	if r == nil || len(p) == 0 || len(p) > txRingSize {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) > txRingSize-r.lenLocked() {
		return false
	}
	firstIdx := int(r.head & txRingMask)
	first := min(len(p), txRingSize-firstIdx)
	copy(r.buf[firstIdx:firstIdx+first], p[:first])
	if first < len(p) {
		copy(r.buf[:len(p)-first], p[first:])
	}
	r.head += uint32(len(p))
	return true
}

// Peek returns the oldest queued byte without removing it.
func (r *TXRing) Peek() (byte, bool) {
	if r == nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.head == r.tail {
		return 0, false
	}
	return r.buf[r.tail&txRingMask], true
}

// Pop removes and returns the oldest queued byte.
func (r *TXRing) Pop() (byte, bool) {
	if r == nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.head == r.tail {
		return 0, false
	}
	b := r.buf[r.tail&txRingMask]
	r.tail++
	return b, true
}

// Consume removes up to n queued bytes starting from the oldest byte.
func (r *TXRing) Consume(n int) {
	if r == nil || n <= 0 {
		return
	}
	r.mu.Lock()
	unread := r.lenLocked()
	if n > unread {
		n = unread
	}
	r.tail += uint32(n)
	r.mu.Unlock()
}

// Reset discards all queued bytes in the ring.
func (r *TXRing) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.head = 0
	r.tail = 0
	r.mu.Unlock()
}
