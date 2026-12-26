// SPDX-License-Identifier: GPL-3.0-or-later

package audiotap

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakePCM1Source struct {
	buf []byte
}

func (f *fakePCM1Source) Slice() []byte { return f.buf }
func (f *fakePCM1Source) Barrier()      {}

func writePCM1Slot(buf []byte, seq uint32, sample int16, corruptCRC bool) {
	slotOff := uint64(((seq - 1) % pcm1Slots) * pcm1SlotBytes)
	slot := buf[slotOff : slotOff+uint64(pcm1SlotBytes)]
	mono := make([]byte, pcm1Samples*2)
	for i := uint32(0); i < pcm1Samples; i++ {
		binary.LittleEndian.PutUint16(mono[i*2:], uint16(sample))
	}
	crc := crc32.ChecksumIEEE(mono)
	if corruptCRC {
		crc ^= 0xffffffff
	}
	binary.LittleEndian.PutUint32(slot[0:4], seq)
	binary.LittleEndian.PutUint32(slot[4:8], pcm1Magic)
	binary.LittleEndian.PutUint32(slot[20:24], protocol.AudioSampleRate)
	binary.LittleEndian.PutUint32(slot[24:28], crc)
	copy(slot[64:], mono)
	binary.LittleEndian.PutUint32(buf[pcm1HeadOffset:pcm1HeadOffset+4], seq)
	binary.LittleEndian.PutUint32(buf[pcm1HeadOffset+4:pcm1HeadOffset+8], pcm1Magic)
}

func TestTapSilenceAndPCM1Priority(t *testing.T) {
	tap := New(Config{
		CoreMetaFunc: func() (string, string, uint64) {
			return "fes.pc386", "pkg-1", 7
		},
	})
	defer tap.Stop()

	c1, apiErr := tap.CaptureAudio(context.Background(), 0)
	if apiErr != nil {
		t.Fatalf("silence capture failed: %+v", apiErr)
	}
	if c1.Meta.Source != "silence" || c1.Meta.Frames != chunkFrames || len(c1.Data) != chunkFrames*4 || c1.Meta.MonotonicNS == 0 {
		t.Fatalf("unexpected silence chunk: %+v len=%d", c1.Meta, len(c1.Data))
	}
	if c1.Meta.CoreID != "fes.pc386" || c1.Meta.PackageID != "pkg-1" || c1.Meta.Generation != 7 {
		t.Fatalf("missing core meta: %+v", c1.Meta)
	}

	// Corrupt CRC slot must be rejected.
	pcmBuf := make([]byte, PCM1ViewBytes)
	writePCM1Slot(pcmBuf, 1, 1234, true)
	tap.SetPCM1Source(&fakePCM1Source{buf: pcmBuf})
	c2, apiErr := tap.CaptureAudio(context.Background(), c1.Meta.Sequence)
	if apiErr != nil {
		t.Fatalf("post-corrupt capture failed: %+v", apiErr)
	}
	if c2.Meta.Source != "silence" {
		t.Fatalf("expected corrupt PCM1 slot to be ignored, got source=%q", c2.Meta.Source)
	}

	// Valid PCM1 slot upmixes mono to stereo (swap immutable buffer to avoid test race).
	pcmBuf2 := make([]byte, PCM1ViewBytes)
	writePCM1Slot(pcmBuf2, 2, -4321, false)
	tap.SetPCM1Source(&fakePCM1Source{buf: pcmBuf2})
	deadline := time.Now().Add(time.Second)
	after := c2.Meta.Sequence
	for time.Now().Before(deadline) {
		c, err := tap.CaptureAudio(context.Background(), after)
		if err != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "pcm1" {
			if c.Meta.Frames != pcm1Samples || len(c.Data) != int(pcm1Samples)*4 {
				t.Fatalf("unexpected pcm1 chunk size: frames=%d len=%d", c.Meta.Frames, len(c.Data))
			}
			l := int16(binary.LittleEndian.Uint16(c.Data[0:2]))
			r := int16(binary.LittleEndian.Uint16(c.Data[2:4]))
			if l != -4321 || r != -4321 {
				t.Fatalf("unexpected stereo upmix: L=%d R=%d", l, r)
			}
			tap.ClearPCM1Source()
			return
		}
	}
	t.Fatal("timed out waiting for pcm1 chunk")
}

func TestTapFIFOAccumBusyPreservationAndFallback(t *testing.T) {
	var present atomic.Bool
	present.Store(true)
	var clears atomic.Int32
	var calls atomic.Int32

	tap := New(Config{
		FIFOReader: func(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus) {
			if !present.Load() {
				return 0, prshell.AudioCaptureUnavailable
			}
			n := calls.Add(1) - 1
			if n == 1 || n == 2 {
				return 0, prshell.AudioCaptureBusy
			}
			if clearFirst {
				clears.Add(1)
			}
			if n == 0 || n == 3 {
				base := 0
				if n == 3 {
					base = 480
				}
				for i := 0; i < 480; i++ {
					idx := base + i
					dst[i*2] = int16(100 + idx)
					dst[i*2+1] = int16(-200 - idx)
				}
				return 480, prshell.AudioCaptureOK
			}
			return 0, prshell.AudioCaptureOK
		},
	})
	defer tap.Stop()

	deadline := time.Now().Add(time.Second)
	var after uint32
	var fifoChunk protocol.CapturedAudio
	for time.Now().Before(deadline) {
		c, apiErr := tap.CaptureAudio(context.Background(), after)
		if apiErr != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "fpga_fifo" {
			fifoChunk = c
			break
		}
	}
	if fifoChunk.Meta.Source != "fpga_fifo" || clears.Load() != 1 || fifoChunk.Meta.Frames != chunkFrames {
		t.Fatalf("unexpected fifo chunk: meta=%+v clears=%d", fifoChunk.Meta, clears.Load())
	}
	l0 := int16(binary.LittleEndian.Uint16(fifoChunk.Data[0:2]))
	r0 := int16(binary.LittleEndian.Uint16(fifoChunk.Data[2:4]))
	l480 := int16(binary.LittleEndian.Uint16(fifoChunk.Data[480*4 : 480*4+2]))
	r480 := int16(binary.LittleEndian.Uint16(fifoChunk.Data[480*4+2 : 480*4+4]))
	if l0 != 100 || r0 != -200 || l480 != 580 || r480 != -680 {
		t.Fatalf("samples lost across busy contention: f0=(%d,%d) f480=(%d,%d)", l0, r0, l480, r480)
	}

	present.Store(false)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c, apiErr := tap.CaptureAudio(context.Background(), after)
		if apiErr != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "silence" {
			return
		}
	}
	t.Fatal("timed out waiting for silence fallback after FIFO detach")
}

func writePCM2Slot(buf []byte, seq uint32, left, right int16, channels uint32, corruptCRC bool) {
	slotOff := uint64(((seq - 1) % pcm1Slots) * pcm1SlotBytes)
	slot := buf[slotOff : slotOff+uint64(pcm1SlotBytes)]
	payload := make([]byte, pcmPayloadBytes)
	for i := uint32(0); i < pcm2Frames; i++ {
		binary.LittleEndian.PutUint16(payload[i*4:], uint16(left))
		binary.LittleEndian.PutUint16(payload[i*4+2:], uint16(right))
	}
	crc := crc32.ChecksumIEEE(payload)
	if corruptCRC {
		crc ^= 0xffffffff
	}
	binary.LittleEndian.PutUint32(slot[0:4], seq)
	binary.LittleEndian.PutUint32(slot[4:8], pcm2Magic)
	binary.LittleEndian.PutUint32(slot[20:24], protocol.AudioSampleRate)
	binary.LittleEndian.PutUint32(slot[24:28], crc)
	binary.LittleEndian.PutUint32(slot[28:32], channels)
	copy(slot[64:], payload)
	binary.LittleEndian.PutUint32(buf[pcm1HeadOffset:pcm1HeadOffset+4], seq)
	binary.LittleEndian.PutUint32(buf[pcm1HeadOffset+4:pcm1HeadOffset+8], pcm2Magic)
}

func TestTapPCM2StereoValidationSkipScanAndMagicSwitch(t *testing.T) {
	tap := New(Config{})
	defer tap.Stop()

	// Reject bad CRC and bad channel count.
	badBuf := make([]byte, PCM1ViewBytes)
	writePCM2Slot(badBuf, 1, 100, -100, protocol.AudioChannels, true)
	tap.SetPCM1Source(&fakePCM1Source{buf: badBuf})
	if src, _, _, _, ok := tap.readPCM(); ok || src != "" {
		t.Fatalf("expected corrupt PCM2 CRC rejected, got src=%q ok=%v", src, ok)
	}
	badChBuf := make([]byte, PCM1ViewBytes)
	writePCM2Slot(badChBuf, 1, 100, -100, 1, false)
	tap.SetPCM1Source(&fakePCM1Source{buf: badChBuf})
	if src, _, _, _, ok := tap.readPCM(); ok || src != "" {
		t.Fatalf("expected non-stereo PCM2 rejected, got src=%q ok=%v", src, ok)
	}

	// Start with PCM1 seq=1, then switch to PCM2 seq=2 -> marks lost_samples gap.
	buf1 := make([]byte, PCM1ViewBytes)
	writePCM1Slot(buf1, 1, 111, false)
	tap.SetPCM1Source(&fakePCM1Source{buf: buf1})
	src, frames, pcm, ts, ok := tap.readPCM()
	if !ok || src != "pcm1" || frames != pcm1Samples || len(pcm) != int(pcm1Samples)*4 {
		t.Fatalf("expected initial pcm1, got src=%q frames=%d ok=%v", src, frames, ok)
	}
	tap.publish(src, frames, pcm, ts)
	tap.mu.Lock()
	c1 := tap.selectChunkLocked(0)
	tap.mu.Unlock()
	if c1.Meta.FirstSequence != 1 || c1.Meta.Sequence != 1 {
		t.Fatalf("unexpected c1: %+v", c1.Meta)
	}

	// Swap same source buffer contents (single-goroutine test; tap.Start was not called).
	buf2 := make([]byte, PCM1ViewBytes)
	writePCM2Slot(buf2, 2, 1234, -5678, protocol.AudioChannels, false)
	tap.pcm1Mu.Lock()
	tap.pcm1 = &fakePCM1Source{buf: buf2}
	tap.pcm1Mu.Unlock()
	src, frames, pcm, ts, ok = tap.readPCM()
	if !ok || src != "pcm2" || frames != pcm2Frames || len(pcm) != int(pcmPayloadBytes) {
		t.Fatalf("expected pcm2 after magic switch, got src=%q frames=%d len=%d ok=%v", src, frames, len(pcm), ok)
	}
	if gotL, gotR := int16(binary.LittleEndian.Uint16(pcm[0:2])), int16(binary.LittleEndian.Uint16(pcm[2:4])); gotL != 1234 || gotR != -5678 {
		t.Fatalf("unexpected pcm2 stereo pair: L=%d R=%d", gotL, gotR)
	}
	tap.publish(src, frames, pcm, ts)

	// Skip seq=3 (unwritten) and publish seq=4; forward-scan must not stall and must insert a gap.
	buf3 := make([]byte, PCM1ViewBytes)
	writePCM2Slot(buf3, 4, 2222, -3333, protocol.AudioChannels, false)
	tap.pcm1Mu.Lock()
	tap.pcm1 = &fakePCM1Source{buf: buf3}
	tap.pcm1Mu.Unlock()
	src, frames, pcm, ts, ok = tap.readPCM()
	if !ok || src != "pcm2" || frames != pcm2Frames {
		t.Fatalf("forward-scan failed on skipped seq: src=%q frames=%d ok=%v", src, frames, ok)
	}
	tap.publish(src, frames, pcm, ts)

	// Verify magic-switch gap (seq 1 -> 3) and skipped-seq gap (seq 3 -> 5).
	tap.mu.Lock()
	c2 := tap.selectChunkLocked(c1.Meta.Sequence)
	c3 := tap.selectChunkLocked(c2.Meta.Sequence)
	tap.mu.Unlock()
	if c2.Meta.Source != "pcm2" || c2.Meta.FirstSequence != 3 || c2.Meta.Sequence != 3 {
		t.Fatalf("expected gap before pcm2 magic switch (seq 3), got %+v", c2.Meta)
	}
	if c3.Meta.Source != "pcm2" || c3.Meta.FirstSequence != 5 || c3.Meta.Sequence != 5 {
		t.Fatalf("expected gap before skipped pcm2 seq (seq 5), got %+v", c3.Meta)
	}
}

func TestTapCoalescingAndFIFOOverflowGap(t *testing.T) {
	tap := New(Config{})
	// Publish two contiguous pcm2 blocks directly to test coalescing.
	b := make([]byte, pcmPayloadBytes)
	binary.LittleEndian.PutUint16(b[0:2], 10)
	binary.LittleEndian.PutUint16(b[2:4], 20)
	tap.publish("pcm2", pcm2Frames, b, 1000)
	tap.publish("pcm2", pcm2Frames, b, 2000)
	tap.mu.Lock()
	// Use a sentinel previous sequence to verify coalescing across seq 2..3.
	tap.ring[0].Meta.FirstSequence = 2
	tap.ring[0].Meta.Sequence = 2
	tap.ring[1].Meta.FirstSequence = 3
	tap.ring[1].Meta.Sequence = 3
	coalesced := tap.selectChunkLocked(1)
	tap.mu.Unlock()
	if coalesced.Meta.FirstSequence != 2 || coalesced.Meta.Sequence != 3 || coalesced.Meta.Frames != pcm2Frames*2 || coalesced.Meta.MonotonicNS != 1000 {
		t.Fatalf("unexpected coalesced chunk: %+v", coalesced.Meta)
	}

	// Overflow flushes buffered pre-loss frames first, then sets a gap before the next block.
	step := 0
	fifoTap := New(Config{
		FIFOReader: func(dst []int16, _ bool) (int, prshell.AudioCaptureStatus) {
			step++
			switch step {
			case 1:
				for i := 0; i < 64; i++ {
					dst[i*2] = int16(7)
					dst[i*2+1] = int16(-7)
				}
				return 64, prshell.AudioCaptureOverflowed
			case 2:
				for i := 0; i < chunkFrames; i++ {
					dst[i*2] = int16(9)
					dst[i*2+1] = int16(-9)
				}
				return chunkFrames, prshell.AudioCaptureOK
			default:
				return 0, prshell.AudioCaptureOK
			}
		},
	})
	scratch := make([]int16, chunkFrames*protocol.AudioChannels)
	frames, pcm, ts, ok := fifoTap.readCaptureFIFO(scratch)
	if !ok || frames != 64 {
		t.Fatalf("expected immediate flush of 64 pre-overflow frames, got frames=%d ok=%v", frames, ok)
	}
	fifoTap.publish("fpga_fifo", frames, pcm, ts)

	// Next poll consumes fifoGap (marking lostSamples) and immediately polls post-overflow audio.
	frames, pcm, ts, ok = fifoTap.readCaptureFIFO(scratch)
	if !ok || frames != chunkFrames {
		t.Fatalf("expected post-overflow full chunk, got frames=%d ok=%v", frames, ok)
	}
	fifoTap.publish("fpga_fifo", frames, pcm, ts)

	fifoTap.mu.Lock()
	if len(fifoTap.ring) != 2 || fifoTap.ring[0].Meta.Sequence != 1 || fifoTap.ring[1].Meta.FirstSequence != 3 {
		t.Fatalf("expected sequence gap 1 -> 3 after FIFO overflow, got ring=%+v", fifoTap.ring)
	}
	fifoTap.mu.Unlock()
}
