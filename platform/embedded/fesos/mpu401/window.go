// SPDX-License-Identifier: GPL-3.0-or-later

// Package mpu401 implements the PC386 MPU-401 General MIDI HPS DDR window
// transport, background worker service, and pure-Go SoundFont 2 synthesizer.
package mpu401

import (
	"errors"
	"fmt"
	"sync/atomic"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const (
	// RequiredRegionBytes is the size of the MPU-401 HPS DDR window at
	// FesPc386Mpu401WindowOffset (0x02500000..0x0257FFFF).
	RequiredRegionBytes = uint32(cg.FesPc386Mpu401WindowBytes)

	// FramesPerWord is the number of 48 kHz stereo int16 frames packed per
	// 64-bit PCM ring word.
	FramesPerWord = 2

	// DefaultMaxPcmFrames is the default per-tick PCM render cap (~10.7 ms).
	DefaultMaxPcmFrames = 512

	// DefaultTargetPcmFrames is the default queued PCM target (~21.3 ms).
	DefaultTargetPcmFrames = 1024

	maxPollTxPerStep = 256
)

var (
	// ErrInvalidRegion reports a nil, undersized, or unaligned HPS window slice.
	ErrInvalidRegion = errors.New("mpu401: invalid HPS window region")
	// ErrInvalidGen reports a zero generation counter.
	ErrInvalidGen = errors.New("mpu401: generation must be non-zero")
)

// TxEvent is one MIDI byte emitted by the PC386 guest through the MPU-401 TX ring.
type TxEvent struct {
	TimestampClocks uint64
	Byte            byte
}

// Stats captures transport counters and core status flags for the current generation.
type Stats struct {
	TxBytes         uint64
	RxBytes         uint64
	PcmFramesPushed uint64
	PcmUnderruns    uint32
	TxOverflow      bool
	PcmActive       bool
	UartMode        bool
}

// Sink consumes MIDI TX bytes from the guest and optionally renders 48 kHz
// interleaved stereo int16 PCM back into the FPGA mixer ring.
type Sink interface {
	Reset()
	OnMidiTx(ev TxEvent)
	HasAudio() bool
	RenderPcm(outLR []int16) int
}

// NullSink drains MIDI TX bytes with no audio output (pcm_enable=0).
type NullSink struct{}

func (NullSink) Reset()            {}
func (NullSink) OnMidiTx(TxEvent)  {}
func (NullSink) HasAudio() bool    { return false }
func (NullSink) RenderPcm([]int16) int { return 0 }

type regionMem struct {
	buf     []byte
	barrier func()
}

func newRegionMem(buf []byte, barrier func()) (regionMem, error) {
	if len(buf) < int(RequiredRegionBytes) {
		return regionMem{}, fmt.Errorf("%w: length %d < %d", ErrInvalidRegion, len(buf), RequiredRegionBytes)
	}
	if uintptr(unsafe.Pointer(&buf[0]))%8 != 0 {
		return regionMem{}, fmt.Errorf("%w: region base not 8-byte aligned", ErrInvalidRegion)
	}
	if barrier == nil {
		barrier = func() {}
	}
	return regionMem{buf: buf[:RequiredRegionBytes], barrier: barrier}, nil
}

func (r regionMem) load64(off uint32) uint64 {
	if off%8 != 0 || int(off)+8 > len(r.buf) {
		return 0
	}
	val := atomic.LoadUint64((*uint64)(unsafe.Pointer(&r.buf[off])))
	r.barrier()
	return val
}

func (r regionMem) store64(off uint32, val uint64) {
	if off%8 != 0 || int(off)+8 > len(r.buf) {
		return
	}
	r.barrier()
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&r.buf[off])), val)
	r.barrier()
}

func packHostCtl(gen uint16, pcmEnable, midiEnable bool) uint64 {
	v := uint64(cg.FesPc386Mpu401Magic) | (uint64(gen) << 32)
	if pcmEnable {
		v |= uint64(cg.FesPc386Mpu401HostCtlPcmEnableBit) << 48
	}
	if midiEnable {
		v |= uint64(cg.FesPc386Mpu401HostCtlMidiEnableBit) << 48
	}
	return v
}

func packGenCursor(gen uint16, cursor uint32) uint64 {
	return uint64(cursor) | (uint64(gen) << 32)
}

func packStereoWord(l0, r0, l1, r1 int16) uint64 {
	return uint64(uint16(l0)) |
		(uint64(uint16(r0)) << 16) |
		(uint64(uint16(l1)) << 32) |
		(uint64(uint16(r1)) << 48)
}

// WindowService implements the host side of the fes.fabric.pc386-mpu401
// shared-memory control page and rings.
type WindowService struct {
	gen       uint16
	active    bool
	pcmEnable bool

	txConsumed       uint32
	rxProduced       uint32
	pcmProducedWords uint32

	totalTxBytes   uint64
	totalRxBytes   uint64
	totalPcmFrames uint64

	cachedCoreRxConsumed  uint32
	cachedCorePcmConsumed uint32
	cachedPcmUnderruns    uint32
	cachedTxOverflow      bool
	cachedPcmActive       bool
	cachedUartMode        bool

	scratchTx  [maxPollTxPerStep]TxEvent
	scratchPcm []int16
}

// Init clears the control page, initializes host cursors for gen, and publishes HostCtl.
func (w *WindowService) Init(r regionMem, gen uint16, pcmEnable bool) error {
	if gen == 0 {
		return ErrInvalidGen
	}
	if len(r.buf) < int(RequiredRegionBytes) {
		return ErrInvalidRegion
	}
	w.gen = gen
	w.active = true
	w.pcmEnable = pcmEnable

	w.txConsumed = 0
	w.rxProduced = 0
	w.pcmProducedWords = 0
	w.totalTxBytes = 0
	w.totalRxBytes = 0
	w.totalPcmFrames = 0
	w.cachedCoreRxConsumed = 0
	w.cachedCorePcmConsumed = 0
	w.cachedPcmUnderruns = 0
	w.cachedTxOverflow = false
	w.cachedPcmActive = false
	w.cachedUartMode = false

	// Clear control page before publishing HostCtl so FPGA never sees stale cursors.
	clear(r.buf[cg.FesPc386Mpu401ControlOffset : cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401ControlBytes])
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostTxConsumedOffset, packGenCursor(gen, 0))
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostRxProducedOffset, packGenCursor(gen, 0))
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostPcmProducedOffset, packGenCursor(gen, 0))
	w.writeHostCtl(r)
	return nil
}

func (w *WindowService) writeHostCtl(r regionMem) {
	r.store64(
		cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostCtlOffset,
		packHostCtl(w.gen, w.pcmEnable, w.active),
	)
}

// Shutdown zeroes HostCtl and marks the service inactive.
func (w *WindowService) Shutdown(r regionMem) {
	if !w.active {
		return
	}
	w.active = false
	w.pcmEnable = false
	if len(r.buf) >= int(RequiredRegionBytes) {
		r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostCtlOffset, 0)
	}
}

// SetPcmEnabled toggles the pcm_enable bit in HostCtl while active.
func (w *WindowService) SetPcmEnabled(r regionMem, enabled bool) {
	if !w.active || w.pcmEnable == enabled {
		return
	}
	w.pcmEnable = enabled
	w.writeHostCtl(r)
}

// RefreshCoreStatus reads core-written cursors and status flags for the active generation.
func (w *WindowService) RefreshCoreStatus(r regionMem) {
	if !w.active {
		return
	}
	txp := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CoreTxProducedOffset)
	if uint16(txp>>32) == w.gen {
		w.cachedUartMode = ((txp >> 48) & uint64(cg.FesPc386Mpu401CoreTxProducedUartModeBit)) != 0
	}
	rxc := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CoreRxConsumedOffset)
	if uint16(rxc>>32) == w.gen {
		w.cachedCoreRxConsumed = uint32(rxc)
	}
	pcmc := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CorePcmConsumedOffset)
	if uint16(pcmc>>32) == w.gen {
		w.cachedCorePcmConsumed = uint32(pcmc)
	}
	stat := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CoreStatusOffset)
	if uint16(stat>>32) == w.gen {
		w.cachedPcmUnderruns = uint32(stat)
		w.cachedTxOverflow = ((stat >> 48) & uint64(cg.FesPc386Mpu401CoreStatusTxOverflowBit)) != 0
		w.cachedPcmActive = ((stat >> 48) & uint64(cg.FesPc386Mpu401CoreStatusPcmActiveBit)) != 0
	}
}

// PollMidiTx drains up to maxEvents MIDI TX entries into dst and advances HostTxConsumed.
func (w *WindowService) PollMidiTx(r regionMem, dst []TxEvent, maxEvents int) ([]TxEvent, int) {
	if !w.active || maxEvents <= 0 {
		return dst, 0
	}
	txp := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CoreTxProducedOffset)
	if uint16(txp>>32) != w.gen {
		return dst, 0
	}
	w.cachedUartMode = ((txp >> 48) & uint64(cg.FesPc386Mpu401CoreTxProducedUartModeBit)) != 0
	coreProd := uint32(txp)
	avail := coreProd - w.txConsumed
	if avail == 0 {
		return dst, 0
	}
	if avail > cg.FesPc386Mpu401TxRingSlots {
		avail = cg.FesPc386Mpu401TxRingSlots
	}
	take := int(avail)
	if take > maxEvents {
		take = maxEvents
	}
	for i := 0; i < take; i++ {
		slot := w.txConsumed % cg.FesPc386Mpu401TxRingSlots
		word := r.load64(cg.FesPc386Mpu401TxRingOffset + slot*8)
		dst = append(dst, TxEvent{
			TimestampClocks: word >> 8,
			Byte:            byte(word),
		})
		w.txConsumed++
	}
	w.totalTxBytes += uint64(take)
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostTxConsumedOffset, packGenCursor(w.gen, w.txConsumed))
	return dst, take
}

// PushMidiRx writes up to free RxRing capacity and advances HostRxProduced.
func (w *WindowService) PushMidiRx(r regionMem, data []byte) int {
	if !w.active || len(data) == 0 {
		return 0
	}
	rxc := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CoreRxConsumedOffset)
	if uint16(rxc>>32) == w.gen {
		w.cachedCoreRxConsumed = uint32(rxc)
	}
	used := w.rxProduced - w.cachedCoreRxConsumed
	if used >= cg.FesPc386Mpu401RxRingSlots {
		return 0
	}
	free := int(cg.FesPc386Mpu401RxRingSlots - used)
	put := len(data)
	if put > free {
		put = free
	}
	for i := 0; i < put; i++ {
		slot := w.rxProduced % cg.FesPc386Mpu401RxRingSlots
		r.store64(cg.FesPc386Mpu401RxRingOffset+slot*8, uint64(data[i]))
		w.rxProduced++
	}
	w.totalRxBytes += uint64(put)
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostRxProducedOffset, packGenCursor(w.gen, w.rxProduced))
	return put
}

// PcmUsedWords returns the number of unconsumed 64-bit words in the PCM ring.
func (w *WindowService) PcmUsedWords(r regionMem) uint32 {
	pcmc := r.load64(cg.FesPc386Mpu401ControlOffset + cg.FesPc386Mpu401CorePcmConsumedOffset)
	if uint16(pcmc>>32) == w.gen {
		w.cachedCorePcmConsumed = uint32(pcmc)
	}
	used := w.pcmProducedWords - w.cachedCorePcmConsumed
	if used >= cg.FesPc386Mpu401PcmRingWords {
		return cg.FesPc386Mpu401PcmRingWords
	}
	return used
}

// PcmFreeFrames returns the number of stereo frames that currently fit in the PCM ring.
func (w *WindowService) PcmFreeFrames(r regionMem) int {
	if !w.active {
		return 0
	}
	return int(cg.FesPc386Mpu401PcmRingWords-w.PcmUsedWords(r)) * FramesPerWord
}

// PushPcmFrames packs interleaved stereo int16 frames (2 frames/word) into PcmRing
// and advances HostPcmProduced.
func (w *WindowService) PushPcmFrames(r regionMem, lrFrames []int16) int {
	frameCount := len(lrFrames) / 2
	if !w.active || frameCount < FramesPerWord {
		return 0
	}
	freeFrames := w.PcmFreeFrames(r)
	if frameCount > freeFrames {
		frameCount = freeFrames
	}
	words := frameCount / FramesPerWord
	if words == 0 {
		return 0
	}
	for i := 0; i < words; i++ {
		base := i * 4
		packed := packStereoWord(lrFrames[base], lrFrames[base+1], lrFrames[base+2], lrFrames[base+3])
		slot := w.pcmProducedWords % cg.FesPc386Mpu401PcmRingWords
		r.store64(cg.FesPc386Mpu401PcmRingOffset+slot*8, packed)
		w.pcmProducedWords++
	}
	pushed := words * FramesPerWord
	w.totalPcmFrames += uint64(pushed)
	r.store64(cg.FesPc386Mpu401ControlOffset+cg.FesPc386Mpu401HostPcmProducedOffset, packGenCursor(w.gen, w.pcmProducedWords))
	return pushed
}

// Step drains guest MIDI TX events into sink, renders up to maxPcmFrames toward
// targetPcmFrames when audio is enabled, and refreshes core status counters.
func (w *WindowService) Step(r regionMem, sink Sink, maxPcmFrames, targetPcmFrames int) {
	if !w.active {
		return
	}
	_, n := w.PollMidiTx(r, w.scratchTx[:0], maxPollTxPerStep)
	if sink != nil {
		for i := 0; i < n; i++ {
			sink.OnMidiTx(w.scratchTx[i])
		}
		if w.pcmEnable && sink.HasAudio() && maxPcmFrames >= FramesPerWord {
			ringFrames := int(cg.FesPc386Mpu401PcmRingWords) * FramesPerWord
			usedWords := int(w.PcmUsedWords(r))
			queuedFrames := usedWords * FramesPerWord
			freeFrames := ringFrames - queuedFrames
			clampedTarget := targetPcmFrames
			if clampedTarget > ringFrames {
				clampedTarget = ringFrames
			}
			targetRoom := 0
			if queuedFrames < clampedTarget {
				targetRoom = clampedTarget - queuedFrames
			}
			want := freeFrames
			if targetRoom < want {
				want = targetRoom
			}
			if maxPcmFrames < want {
				want = maxPcmFrames
			}
			want = (want / FramesPerWord) * FramesPerWord
			if want >= FramesPerWord {
				need := want * 2
				if cap(w.scratchPcm) < need {
					w.scratchPcm = make([]int16, need)
				}
				buf := w.scratchPcm[:need]
				rendered := sink.RenderPcm(buf)
				if rendered > want {
					rendered = want
				}
				if rendered >= FramesPerWord {
					w.PushPcmFrames(r, buf[:rendered*2])
				}
			}
		}
	}
	w.RefreshCoreStatus(r)
}

// Stats returns the current transport counters and refreshed core status flags.
func (w *WindowService) Stats(r regionMem) Stats {
	w.RefreshCoreStatus(r)
	return Stats{
		TxBytes:         w.totalTxBytes,
		RxBytes:         w.totalRxBytes,
		PcmFramesPushed: w.totalPcmFrames,
		PcmUnderruns:    w.cachedPcmUnderruns,
		TxOverflow:      w.cachedTxOverflow,
		PcmActive:       w.cachedPcmActive,
		UartMode:        w.cachedUartMode,
	}
}
