// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import "sync/atomic"

const (
	// ConsoleLogRingSize is the fixed capacity of the in-memory console log ring buffer.
	ConsoleLogRingSize = 65536
	consoleLogRingMask = ConsoleLogRingSize - 1
)

// LogSnapshot captures a contiguous byte window read from a LogRing.
type LogSnapshot struct {
	StartOffset uint64 `json:"start_offset"`
	NextOffset  uint64 `json:"next_offset"`
	TotalBytes  uint64 `json:"total_bytes"`
	Dropped     uint64 `json:"dropped"`
	Truncated   bool   `json:"truncated"`
	Data        []byte `json:"-"`
}

// LogRing is a fixed 64 KiB overwriting circular byte buffer safe to append from
// nosplit console hooks (runtime/goos.Printk) and read concurrently over HTTP.
type LogRing struct {
	lock    atomic.Uint32
	buf     [ConsoleLogRingSize]byte
	total   uint64
	dropped atomic.Uint64
}

var consoleLog LogRing

// ConsoleLog returns the process-wide console log ring buffer.
func ConsoleLog() *LogRing { return &consoleLog }

//go:nosplit
func (r *LogRing) lockAcquire() bool {
	for i := 0; i < 100000; i++ {
		if r.lock.CompareAndSwap(0, 1) {
			return true
		}
	}
	return false
}

//go:nosplit
func (r *LogRing) lockRelease() {
	r.lock.Store(0)
}

// AppendByte records one console byte into the ring buffer without heap
// allocations or splittable stack calls.
//
//go:nosplit
func (r *LogRing) AppendByte(b byte) {
	if r == nil {
		return
	}
	if !r.lockAcquire() {
		r.dropped.Add(1)
		return
	}
	r.buf[r.total&consoleLogRingMask] = b
	r.total++
	r.lockRelease()
}

// Append records p into the ring buffer, retaining the trailing window if p
// exceeds ConsoleLogRingSize.
func (r *LogRing) Append(p []byte) {
	if r == nil || len(p) == 0 {
		return
	}
	if !r.lockAcquire() {
		r.dropped.Add(uint64(len(p)))
		return
	}
	src := p
	startOffset := r.total
	if len(src) >= ConsoleLogRingSize {
		skip := len(src) - ConsoleLogRingSize
		src = src[skip:]
		startOffset += uint64(skip)
	}
	idx := int(startOffset & consoleLogRingMask)
	first := min(len(src), ConsoleLogRingSize-idx)
	copy(r.buf[idx:idx+first], src[:first])
	if first < len(src) {
		copy(r.buf[:len(src)-first], src[first:])
	}
	r.total += uint64(len(p))
	r.lockRelease()
}

// Snapshot returns buffered bytes starting at since (clamped to the retained
// window) up to maxBytes (unlimited if maxBytes <= 0).
func (r *LogRing) Snapshot(since uint64, maxBytes int) LogSnapshot {
	if r == nil {
		return LogSnapshot{}
	}
	if !r.lockAcquire() {
		return LogSnapshot{
			StartOffset: since,
			NextOffset:  since,
			Dropped:     r.dropped.Load(),
		}
	}
	total := r.total
	dropped := r.dropped.Load()
	var ringStart uint64
	if total > ConsoleLogRingSize {
		ringStart = total - ConsoleLogRingSize
	}
	truncated := since < ringStart
	start := since
	if start < ringStart {
		start = ringStart
	}
	if start > total {
		start = total
	}
	avail := int(total - start)
	if maxBytes > 0 && avail > maxBytes {
		avail = maxBytes
	}
	data := r.copyRangeLocked(start, avail)
	r.lockRelease()
	return LogSnapshot{
		StartOffset: start,
		NextOffset:  start + uint64(avail),
		TotalBytes:  total,
		Dropped:     dropped,
		Truncated:   truncated,
		Data:        data,
	}
}

// Tail returns up to the trailing tailBytes currently buffered (or the full
// retained window when tailBytes <= 0).
func (r *LogRing) Tail(tailBytes int) LogSnapshot {
	if r == nil {
		return LogSnapshot{}
	}
	if !r.lockAcquire() {
		return LogSnapshot{Dropped: r.dropped.Load()}
	}
	total := r.total
	dropped := r.dropped.Load()
	var ringStart uint64
	if total > ConsoleLogRingSize {
		ringStart = total - ConsoleLogRingSize
	}
	n := int(total - ringStart)
	if tailBytes > 0 && tailBytes < n {
		n = tailBytes
	}
	start := total - uint64(n)
	data := r.copyRangeLocked(start, n)
	r.lockRelease()
	return LogSnapshot{
		StartOffset: start,
		NextOffset:  total,
		TotalBytes:  total,
		Dropped:     dropped,
		Truncated:   false,
		Data:        data,
	}
}

func (r *LogRing) copyRangeLocked(start uint64, n int) []byte {
	if n <= 0 {
		return nil
	}
	data := make([]byte, n)
	idx := int(start & consoleLogRingMask)
	first := min(n, ConsoleLogRingSize-idx)
	copy(data[:first], r.buf[idx:idx+first])
	if first < n {
		copy(data[first:], r.buf[:n-first])
	}
	return data
}

// Stats returns cumulative written bytes, currently retained bytes, capacity,
// and dropped bytes due to lock contention.
func (r *LogRing) Stats() (totalBytes uint64, bufferedBytes, capacityBytes int, dropped uint64) {
	if r == nil {
		return 0, 0, 0, 0
	}
	if !r.lockAcquire() {
		return 0, 0, ConsoleLogRingSize, r.dropped.Load()
	}
	totalBytes = r.total
	r.lockRelease()
	if totalBytes >= ConsoleLogRingSize {
		bufferedBytes = ConsoleLogRingSize
	} else {
		bufferedBytes = int(totalBytes)
	}
	return totalBytes, bufferedBytes, ConsoleLogRingSize, r.dropped.Load()
}

// Reset clears the ring state and counters.
func (r *LogRing) Reset() {
	if r == nil {
		return
	}
	if !r.lockAcquire() {
		return
	}
	r.total = 0
	r.dropped.Store(0)
	r.lockRelease()
}
