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
