// SPDX-License-Identifier: GPL-3.0-or-later

package audiotap

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/monoclock"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// PCM1WindowOffset is the HPS window byte offset of the shared PCM1/PCM2 ring.
	PCM1WindowOffset uint64 = 0x01005000
	// PCM1ViewBytes covers the 64-slot ring plus its 4 KiB head page.
	PCM1ViewBytes uint64 = pcm1HeadOffset + 4096

	pcm1Slots       uint32 = 64
	pcm1SlotBytes   uint32 = 1024
	pcm1Samples     uint32 = 256
	pcm2Frames      uint32 = 128
	pcmPayloadBytes uint32 = 512 // 256 mono s16le samples or 128 stereo s16le frames
	pcm1HeadOffset  uint64 = uint64(pcm1Slots * pcm1SlotBytes)
	pcm1Magic       uint32 = 0x314d4350 // "PCM1"
	pcm2Magic       uint32 = 0x324d4350 // "PCM2"

	ringMaxFrames     uint32 = 48000 // 1 second at 48 kHz
	chunkFrames              = 960   // 20 ms at 48 kHz
	fifoScratchFrames        = 2048  // full hardware FIFO snapshot per poll
	liveHoldNS               = uint64(80 * time.Millisecond)
	fifoFlushNS              = uint64(20 * time.Millisecond)
	silenceCadence           = 20 * time.Millisecond
)

// PCM1Source exposes the HPS-window slice backing the PCM1/PCM2 ring along with a
// memory barrier invoked between sequence/magic/CRC checks.
type PCM1Source interface {
	Slice() []byte
	Barrier()
}

// Config wires optional live audio sources into a Tap.
type Config struct {
	FIFOReader   func(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus)
	CoreMetaFunc func() (coreID, packageID string, generation uint64)
}

// Tap captures 48 kHz stereo s16le audio chunks into a frame-bounded (1 s) ring
// without stalling callers. Priority is:
//  1. Active HPS-window capture ring ("pcm2" stereo or legacy "pcm1" mono upmixed to stereo)
//  2. DE25 PR-shell or MiSTer shell 1.10+ 0x4143 stereo audio capture FIFO ("fpga_fifo")
//  3. Timed 20 ms silence fallback ("silence")
type Tap struct {
	cfg Config

	mu          sync.Mutex
	ring        []protocol.CapturedAudio
	ringFrames  uint32
	nextSeq     uint32
	lostSamples bool
	notify      chan struct{}
	running     bool
	stopCh      chan struct{}
	doneCh      chan struct{}

	// pcm1Mu guarantees ClearPCM1Source does not return while run reads the slice.
	// Lock ordering: pcm1Mu -> mu.
	pcm1Mu       sync.Mutex
	pcm1         PCM1Source
	pcm1Last     uint32
	pcmLastMagic uint32

	fifoAttached     bool
	fifoGap          bool
	fifoAccum        []int16
	fifoAccumStartNS uint64
	lastLiveNS       uint64
}

// New constructs an idle Tap. Call Start (or CaptureAudio) to begin capturing.
func New(cfg Config) *Tap {
	return &Tap{
		cfg:     cfg,
		nextSeq: 1,
		notify:  make(chan struct{}),
	}
}

// Start launches the background capture loop if it is not already running.
func (t *Tap) Start() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.running {
		t.mu.Unlock()
		return
	}
	t.running = true
	t.stopCh = make(chan struct{})
	t.doneCh = make(chan struct{})
	if t.notify == nil {
		t.notify = make(chan struct{})
	}
	if t.nextSeq == 0 {
		t.nextSeq = 1
	}
	clear(t.ring)
	t.ring = t.ring[:0]
	t.ringFrames = 0
	// Numbers continue across restarts, with a gap, so a reader's
	// after_seq from the previous run cannot match a new block.
	t.lostSamples = t.nextSeq != 1
	stopCh := t.stopCh
	doneCh := t.doneCh
	t.mu.Unlock()
	go t.run(stopCh, doneCh)
}

// Stop terminates the background capture loop and waits for it to exit.
func (t *Tap) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if !t.running {
		t.mu.Unlock()
		return
	}
	t.running = false
	stopCh := t.stopCh
	doneCh := t.doneCh
	close(stopCh)
	close(t.notify)
	t.notify = make(chan struct{})
	t.mu.Unlock()
	<-doneCh

	t.pcm1Mu.Lock()
	t.pcm1Last = 0
	t.pcmLastMagic = 0
	t.pcm1Mu.Unlock()

	t.mu.Lock()
	t.fifoAttached = false
	t.fifoGap = false
	t.fifoAccum = nil
	t.fifoAccumStartNS = 0
	t.lastLiveNS = 0
	t.mu.Unlock()
}

// SetPCM1Source attaches a PCM1/PCM2 ring source backed by an active HPS window.
func (t *Tap) SetPCM1Source(src PCM1Source) {
	if t == nil {
		return
	}
	t.pcm1Mu.Lock()
	t.pcm1 = src
	t.pcm1Last = 0
	t.pcmLastMagic = 0
	t.pcm1Mu.Unlock()
}

// ClearPCM1Source synchronously detaches any attached PCM1/PCM2 source so the
// underlying HPS window can be safely quiesced and released immediately after.
func (t *Tap) ClearPCM1Source() {
	if t == nil {
		return
	}
	t.pcm1Mu.Lock()
	t.pcm1 = nil
	t.pcm1Last = 0
	t.pcmLastMagic = 0
	t.pcm1Mu.Unlock()
}

func (t *Tap) markLostSamples() {
	t.mu.Lock()
	t.lostSamples = true
	t.mu.Unlock()
}

// CaptureAudio returns the next chunk after afterSeq (or the newest chunk when
// afterSeq == 0), coalescing contiguous same-source blocks and waiting up to
// 100 ms for a new chunk.
func (t *Tap) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	if t == nil {
		return protocol.CapturedAudio{}, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "audio capture is unavailable",
			Phase:   "capture",
		}
	}
	t.Start()
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()

	for {
		t.mu.Lock()
		running := t.running
		waitCh := t.notify
		if len(t.ring) > 0 && (afterSeq == 0 || t.ring[len(t.ring)-1].Meta.Sequence != afterSeq) {
			chunk := t.selectChunkLocked(afterSeq)
			t.mu.Unlock()
			if len(chunk.Data) == 0 || chunk.Meta.Frames == 0 {
				return protocol.CapturedAudio{}, &protocol.APIError{
					Code:    protocol.CodeUnavailable,
					Message: "audio tap chunk empty",
					Phase:   "capture",
				}
			}
			return chunk, nil
		}
		t.mu.Unlock()
		if !running {
			return protocol.CapturedAudio{}, &protocol.APIError{
				Code:    protocol.CodeUnavailable,
				Message: "audio tap stopped",
				Phase:   "capture",
			}
		}
		select {
		case <-waitCh:
		case <-timer.C:
			t.mu.Lock()
			if len(t.ring) > 0 && (afterSeq == 0 || t.ring[len(t.ring)-1].Meta.Sequence != afterSeq) {
				chunk := t.selectChunkLocked(afterSeq)
				t.mu.Unlock()
				return chunk, nil
			}
			empty := len(t.ring) == 0
			t.mu.Unlock()
			if empty {
				return protocol.CapturedAudio{}, &protocol.APIError{
					Code:    protocol.CodeUnavailable,
					Message: "audio tap produced no chunk",
					Phase:   "capture",
				}
			}
			return protocol.CapturedAudio{}, &protocol.APIError{
				Code:    protocol.CodeUnavailable,
				Message: "audio tap produced no new chunk",
				Phase:   "capture",
			}
		case <-ctx.Done():
			return protocol.CapturedAudio{}, &protocol.APIError{
				Code:    protocol.CodeUnavailable,
				Message: ctx.Err().Error(),
				Phase:   "capture",
			}
		}
	}
}

func (t *Tap) selectChunkLocked(afterSeq uint32) protocol.CapturedAudio {
	idx := len(t.ring) - 1
	if afterSeq != 0 {
		// Serial comparison survives sequence wrap. An after_seq the tap has
		// not reached is from before a restart: resume at the oldest entry.
		found := -1
		for i, entry := range t.ring {
			if int32(entry.Meta.Sequence-afterSeq) > 0 {
				found = i
				break
			}
		}
		if found < 0 {
			idx = 0
		} else {
			idx = found
		}
	}
	out := t.ring[idx]
	end := idx + 1
	totalBytes := len(out.Data)
	lastSeq := out.Meta.Sequence
	totalFrames := out.Meta.Frames
	for end < len(t.ring) {
		next := t.ring[end]
		if next.Meta.Sequence != lastSeq+1 || next.Meta.Source != out.Meta.Source {
			break
		}
		lastSeq = next.Meta.Sequence
		totalFrames += next.Meta.Frames
		totalBytes += len(next.Data)
		end++
	}
	if end > idx+1 {
		combined := make([]byte, 0, totalBytes)
		for i := idx; i < end; i++ {
			combined = append(combined, t.ring[i].Data...)
		}
		out.Data = combined
		out.Meta.Frames = totalFrames
		out.Meta.ByteCount = uint32(len(combined))
		out.Meta.Sequence = lastSeq
	}
	return out
}

func (t *Tap) publish(source string, frames uint32, pcm []byte, monoNS uint64) {
	if monoNS == 0 {
		monoNS = monoclock.NowNS()
	}
	var coreID, pkgID string
	var gen uint64
	if t.cfg.CoreMetaFunc != nil {
		coreID, pkgID, gen = t.cfg.CoreMetaFunc()
	}
	t.mu.Lock()
	if t.lostSamples {
		t.nextSeq++
		if t.nextSeq == 0 {
			t.nextSeq = 1
		}
		t.lostSamples = false
	}
	seq := t.nextSeq
	t.nextSeq++
	if t.nextSeq == 0 {
		t.nextSeq = 1
	}
	t.ring = append(t.ring, protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:        source,
			SampleRate:    protocol.AudioSampleRate,
			Channels:      protocol.AudioChannels,
			SampleFormat:  protocol.AudioSampleFormat,
			Frames:        frames,
			ByteCount:     uint32(len(pcm)),
			FirstSequence: seq,
			Sequence:      seq,
			MonotonicNS:   monoNS,
			CoreID:        coreID,
			PackageID:     pkgID,
			Generation:    gen,
		},
		Data: pcm,
	})
	t.ringFrames += frames
	drop := 0
	for drop < len(t.ring) && t.ringFrames > ringMaxFrames {
		t.ringFrames -= t.ring[drop].Meta.Frames
		t.ring[drop] = protocol.CapturedAudio{}
		drop++
	}
	if drop > 0 {
		rem := copy(t.ring, t.ring[drop:])
		clear(t.ring[rem:])
		t.ring = t.ring[:rem]
	}
	close(t.notify)
	t.notify = make(chan struct{})
	t.mu.Unlock()
}

func nextPCMSeq(s uint32) uint32 {
	if s == 0xffffffff {
		return 1
	}
	return s + 1
}

func (t *Tap) readPCM() (source string, frames uint32, pcm []byte, monoNS uint64, ok bool) {
	t.pcm1Mu.Lock()
	defer t.pcm1Mu.Unlock()
	if t.pcm1 == nil {
		return "", 0, nil, 0, false
	}
	buf := t.pcm1.Slice()
	if uint64(len(buf)) < PCM1ViewBytes {
		return "", 0, nil, 0, false
	}
	head := buf[pcm1HeadOffset:]
	newest := binary.LittleEndian.Uint32(head[0:4])
	magic := binary.LittleEndian.Uint32(head[4:8])
	if newest == 0 || (magic != pcm1Magic && magic != pcm2Magic) {
		return "", 0, nil, 0, false
	}
	if magic != t.pcmLastMagic {
		if t.pcmLastMagic != 0 {
			t.markLostSamples()
		}
		t.pcm1Last = 0
	}
	if t.pcm1Last == newest {
		return "", 0, nil, 0, false
	}
	expectedNext := newest
	candidate := newest
	steps := uint32(1)
	if t.pcm1Last != 0 {
		var dist uint32
		if newest >= t.pcm1Last {
			dist = newest - t.pcm1Last
		} else {
			dist = (0xffffffff - t.pcm1Last) + newest
		}
		if dist > pcm1Slots {
			t.markLostSamples()
		} else {
			expectedNext = nextPCMSeq(t.pcm1Last)
			candidate = expectedNext
			steps = dist
		}
	}
	for step := uint32(0); step < steps; step++ {
		slotOff := uint64(((candidate - 1) % pcm1Slots) * pcm1SlotBytes)
		slot := buf[slotOff : slotOff+uint64(pcm1SlotBytes)]
		if binary.LittleEndian.Uint32(slot[0:4]) != candidate {
			candidate = nextPCMSeq(candidate)
			continue
		}
		t.pcm1.Barrier()
		if binary.LittleEndian.Uint32(slot[4:8]) != magic ||
			binary.LittleEndian.Uint32(slot[20:24]) != protocol.AudioSampleRate {
			candidate = nextPCMSeq(candidate)
			continue
		}
		if magic == pcm2Magic && binary.LittleEndian.Uint32(slot[28:32]) != protocol.AudioChannels {
			candidate = nextPCMSeq(candidate)
			continue
		}
		wantCRC := binary.LittleEndian.Uint32(slot[24:28])
		payload := make([]byte, pcmPayloadBytes)
		copy(payload, slot[64:64+pcmPayloadBytes])
		t.pcm1.Barrier()
		if binary.LittleEndian.Uint32(slot[0:4]) != candidate || crc32.ChecksumIEEE(payload) != wantCRC {
			candidate = nextPCMSeq(candidate)
			continue
		}
		if candidate != expectedNext {
			t.markLostSamples()
		}
		t.pcm1Last = candidate
		t.pcmLastMagic = magic
		now := monoclock.NowNS()
		t.lastLiveNS = now
		if magic == pcm2Magic {
			return "pcm2", pcm2Frames, payload, now, true
		}
		stereo := make([]byte, pcm1Samples*protocol.AudioBytesPerFrame)
		for i := uint32(0); i < pcm1Samples; i++ {
			lo, hi := payload[i*2], payload[i*2+1]
			dst := i * 4
			stereo[dst+0] = lo
			stereo[dst+1] = hi
			stereo[dst+2] = lo
			stereo[dst+3] = hi
		}
		return "pcm1", pcm1Samples, stereo, now, true
	}
	return "", 0, nil, 0, false
}

func (t *Tap) readCaptureFIFO(scratch []int16) (frames uint32, pcm []byte, monoNS uint64, ok bool) {
	if t.cfg.FIFOReader == nil {
		return 0, nil, 0, false
	}
	if t.fifoGap && len(t.fifoAccum) == 0 {
		// Everything from before the loss is published, so the next block carries the gap.
		t.markLostSamples()
		t.fifoGap = false
	}
	now := monoclock.NowNS()
	if !t.fifoGap {
		clearFirst := !t.fifoAttached
		got, status := t.cfg.FIFOReader(scratch, clearFirst)
		if status == prshell.AudioCaptureBusy {
			return 0, nil, 0, false
		}
		if status != prshell.AudioCaptureOK && status != prshell.AudioCaptureOverflowed {
			// Reattaching clears the FIFO, so any samples before detach are lost.
			if t.fifoAttached {
				t.markLostSamples()
			}
			t.fifoAttached = false
			t.fifoAccum = t.fifoAccum[:0]
			t.fifoAccumStartNS = 0
			return 0, nil, 0, false
		}
		// Attaching empties the FIFO. Wait for its samples: a silence block first
		// would name the whole stream's source.
		if !t.fifoAttached {
			t.lastLiveNS = now
		}
		t.fifoAttached = true
		t.fifoGap = status == prshell.AudioCaptureOverflowed
		if got > 0 {
			t.lastLiveNS = now
			if len(t.fifoAccum) == 0 {
				t.fifoAccumStartNS = now
			}
			t.fifoAccum = append(t.fifoAccum, scratch[:got*protocol.AudioChannels]...)
		} else if len(t.fifoAccum) > 0 {
			t.lastLiveNS = now
		}
	}
	accumFrames := len(t.fifoAccum) / protocol.AudioChannels
	flushPartial := accumFrames > 0 && (t.fifoGap || (t.fifoAccumStartNS != 0 && now-t.fifoAccumStartNS >= fifoFlushNS))
	if accumFrames >= chunkFrames || flushPartial {
		takeFrames := accumFrames
		if takeFrames > chunkFrames {
			takeFrames = chunkFrames
		}
		takeSamples := takeFrames * protocol.AudioChannels
		out := make([]byte, takeSamples*2)
		for i := 0; i < takeSamples; i++ {
			binary.LittleEndian.PutUint16(out[i*2:], uint16(t.fifoAccum[i]))
		}
		rem := len(t.fifoAccum) - takeSamples
		copy(t.fifoAccum, t.fifoAccum[takeSamples:])
		t.fifoAccum = t.fifoAccum[:rem]
		if len(t.fifoAccum) == 0 {
			t.fifoAccumStartNS = 0
		} else {
			t.fifoAccumStartNS = now
		}
		return uint32(takeFrames), out, now, true
	}
	return 0, nil, 0, false
}

func (t *Tap) run(stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
	scratch := make([]int16, fifoScratchFrames*protocol.AudioChannels)
	nextSilence := time.Now()
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		if source, frames, pcm, ts, ok := t.readPCM(); ok {
			if len(t.fifoAccum) > 0 || t.fifoGap {
				t.markLostSamples()
			}
			t.fifoGap = false
			t.fifoAccum = t.fifoAccum[:0]
			t.fifoAccumStartNS = 0
			t.publish(source, frames, pcm, ts)
			continue
		}
		if frames, pcm, ts, ok := t.readCaptureFIFO(scratch); ok {
			t.publish("fpga_fifo", frames, pcm, ts)
			continue
		}
		now := monoclock.NowNS()
		if t.lastLiveNS != 0 && now-t.lastLiveNS < liveHoldNS {
			timer := time.NewTimer(2 * time.Millisecond)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		wait := time.Until(nextSilence)
		if wait > 0 {
			if wait > 5*time.Millisecond {
				wait = 5 * time.Millisecond
			}
			timer := time.NewTimer(wait)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		silence := make([]byte, chunkFrames*protocol.AudioBytesPerFrame)
		t.publish("silence", chunkFrames, silence, monoclock.NowNS())
		nextSilence = nextSilence.Add(silenceCadence)
		if nowTime := time.Now(); nextSilence.Before(nowTime) {
			nextSilence = nowTime.Add(silenceCadence)
		}
	}
}
