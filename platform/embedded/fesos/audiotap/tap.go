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
	// PCM1WindowOffset is the HPS window byte offset of the pc386/pcp5 PCM1 ring.
	PCM1WindowOffset uint64 = 0x01005000
	// PCM1ViewBytes covers the 64-slot ring plus its 4 KiB head page.
	PCM1ViewBytes uint64 = pcm1HeadOffset + 4096

	pcm1Slots      uint32 = 64
	pcm1SlotBytes  uint32 = 1024
	pcm1Samples    uint32 = 256
	pcm1HeadOffset uint64 = uint64(pcm1Slots * pcm1SlotBytes)
	pcm1Magic      uint32 = 0x314d4350 // "PCM1"

	ringChunks     = 50
	chunkFrames    = 960 // 20 ms at 48 kHz
	liveHoldNS     = uint64(80 * time.Millisecond)
	fifoFlushNS    = uint64(20 * time.Millisecond)
	silenceCadence = 20 * time.Millisecond
)

// PCM1Source exposes the HPS-window slice backing the PCM1 ring along with a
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

// Tap captures 48 kHz stereo s16le audio chunks into a bounded 50-chunk ring
// without stalling callers. Priority is:
//  1. Active pc386/pcp5 PCM1 ring in the HPS window ("pcm1")
//  2. DE25 PR-shell 0x4143 generic audio capture FIFO ("fpga_fifo")
//  3. Timed 20 ms silence fallback ("silence")
type Tap struct {
	cfg Config

	mu        sync.Mutex
	ring      [ringChunks]protocol.CapturedAudio
	nextSeq   uint32
	newestSeq uint32
	notify    chan struct{}
	running   bool
	stopCh    chan struct{}
	doneCh    chan struct{}

	// pcm1Mu guarantees ClearPCM1Source does not return while Run reads the slice.
	pcm1Mu   sync.Mutex
	pcm1     PCM1Source
	pcm1Last uint32

	fifoAttached     bool
	fifoAccum        []int16
	fifoAccumStartNS uint64
	lastLiveNS       uint64
}

// New constructs an idle Tap. Call Start (or EnsureStarted) to begin capturing.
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

	t.mu.Lock()
	t.fifoAttached = false
	t.fifoAccum = nil
	t.fifoAccumStartNS = 0
	t.lastLiveNS = 0
	t.mu.Unlock()
}

// SetPCM1Source attaches a PCM1 ring source backed by an active HPS window.
func (t *Tap) SetPCM1Source(src PCM1Source) {
	if t == nil {
		return
	}
	t.pcm1Mu.Lock()
	t.pcm1 = src
	t.pcm1Last = 0
	t.pcm1Mu.Unlock()
}

// ClearPCM1Source synchronously detaches any attached PCM1 source so the
// underlying HPS window can be safely quiesced and released immediately after.
func (t *Tap) ClearPCM1Source() {
	if t == nil {
		return
	}
	t.pcm1Mu.Lock()
	t.pcm1 = nil
	t.pcm1Last = 0
	t.pcm1Mu.Unlock()
}

// CaptureAudio returns the next chunk after afterSeq (or the newest chunk when
// afterSeq == 0), waiting up to 100 ms for a new chunk.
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
		newest := t.newestSeq
		running := t.running
		waitCh := t.notify
		if newest != 0 && (afterSeq == 0 || newest != afterSeq) {
			chunk := t.selectChunkLocked(afterSeq, newest)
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
			newest = t.newestSeq
			if newest != 0 && (afterSeq == 0 || newest != afterSeq) {
				chunk := t.selectChunkLocked(afterSeq, newest)
				t.mu.Unlock()
				return chunk, nil
			}
			t.mu.Unlock()
			if newest == 0 {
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

func (t *Tap) selectChunkLocked(afterSeq, newest uint32) protocol.CapturedAudio {
	want := newest
	if afterSeq != 0 {
		want = afterSeq + 1
		if newest > afterSeq+ringChunks {
			want = newest - ringChunks + 1
			if want == 0 {
				want = 1
			}
		}
		if want > newest {
			want = newest
		}
	}
	slot := t.ring[want%ringChunks]
	if slot.Meta.Sequence != want {
		return t.ring[newest%ringChunks]
	}
	return slot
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
	seq := t.nextSeq
	t.nextSeq++
	if t.nextSeq == 0 {
		t.nextSeq = 1
	}
	t.ring[seq%ringChunks] = protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:       source,
			SampleRate:   protocol.AudioSampleRate,
			Channels:     protocol.AudioChannels,
			SampleFormat: protocol.AudioSampleFormat,
			Frames:       frames,
			ByteCount:    uint32(len(pcm)),
			Sequence:     seq,
			MonotonicNS:  monoNS,
			CoreID:       coreID,
			PackageID:    pkgID,
			Generation:   gen,
		},
		Data: pcm,
	}
	t.newestSeq = seq
	close(t.notify)
	t.notify = make(chan struct{})
	t.mu.Unlock()
}

func (t *Tap) readPCM1() (frames uint32, pcm []byte, monoNS uint64, ok bool) {
	t.pcm1Mu.Lock()
	defer t.pcm1Mu.Unlock()
	if t.pcm1 == nil {
		return 0, nil, 0, false
	}
	buf := t.pcm1.Slice()
	if uint64(len(buf)) < PCM1ViewBytes {
		return 0, nil, 0, false
	}
	head := buf[pcm1HeadOffset:]
	newest := binary.LittleEndian.Uint32(head[0:4])
	if newest == 0 || binary.LittleEndian.Uint32(head[4:8]) != pcm1Magic {
		return 0, nil, 0, false
	}
	if t.pcm1Last == newest {
		return 0, nil, 0, false
	}
	seq := newest
	if t.pcm1Last != 0 {
		if t.pcm1Last == 0xffffffff {
			seq = 1
		} else {
			seq = t.pcm1Last + 1
		}
		var dist uint32
		if newest >= t.pcm1Last {
			dist = newest - t.pcm1Last
		} else {
			dist = (0xffffffff - t.pcm1Last) + newest
		}
		if dist > pcm1Slots {
			t.pcm1Last = newest
			seq = newest
		}
	}
	slotOff := uint64(((seq - 1) % pcm1Slots) * pcm1SlotBytes)
	slot := buf[slotOff : slotOff+uint64(pcm1SlotBytes)]
	if binary.LittleEndian.Uint32(slot[0:4]) != seq {
		return 0, nil, 0, false
	}
	t.pcm1.Barrier()
	if binary.LittleEndian.Uint32(slot[4:8]) != pcm1Magic ||
		binary.LittleEndian.Uint32(slot[20:24]) != protocol.AudioSampleRate {
		return 0, nil, 0, false
	}
	wantCRC := binary.LittleEndian.Uint32(slot[24:28])
	mono := make([]byte, pcm1Samples*2)
	copy(mono, slot[64:64+pcm1Samples*2])
	t.pcm1.Barrier()
	if binary.LittleEndian.Uint32(slot[0:4]) != seq || crc32.ChecksumIEEE(mono) != wantCRC {
		return 0, nil, 0, false
	}
	stereo := make([]byte, pcm1Samples*protocol.AudioBytesPerFrame)
	for i := uint32(0); i < pcm1Samples; i++ {
		lo, hi := mono[i*2], mono[i*2+1]
		dst := i * 4
		stereo[dst+0] = lo
		stereo[dst+1] = hi
		stereo[dst+2] = lo
		stereo[dst+3] = hi
	}
	t.pcm1Last = seq
	now := monoclock.NowNS()
	t.lastLiveNS = now
	return pcm1Samples, stereo, now, true
}

func (t *Tap) readCaptureFIFO(scratch []int16) (frames uint32, pcm []byte, monoNS uint64, ok bool) {
	if t.cfg.FIFOReader == nil {
		return 0, nil, 0, false
	}
	clearFirst := !t.fifoAttached
	got, status := t.cfg.FIFOReader(scratch, clearFirst)
	if status == prshell.AudioCaptureBusy {
		return 0, nil, 0, false
	}
	if status != prshell.AudioCaptureOK {
		t.fifoAttached = false
		t.fifoAccum = t.fifoAccum[:0]
		t.fifoAccumStartNS = 0
		return 0, nil, 0, false
	}
	t.fifoAttached = true
	now := monoclock.NowNS()
	if got > 0 {
		t.lastLiveNS = now
		if len(t.fifoAccum) == 0 {
			t.fifoAccumStartNS = now
		}
		t.fifoAccum = append(t.fifoAccum, scratch[:got*protocol.AudioChannels]...)
	} else if len(t.fifoAccum) > 0 {
		t.lastLiveNS = now
	}
	accumFrames := len(t.fifoAccum) / protocol.AudioChannels
	flushPartial := accumFrames > 0 && t.fifoAccumStartNS != 0 && now-t.fifoAccumStartNS >= fifoFlushNS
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
	scratch := make([]int16, chunkFrames*protocol.AudioChannels)
	nextSilence := time.Now()
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		if frames, pcm, ts, ok := t.readPCM1(); ok {
			t.fifoAccum = t.fifoAccum[:0]
			t.fifoAccumStartNS = 0
			t.publish("pcm1", frames, pcm, ts)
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
