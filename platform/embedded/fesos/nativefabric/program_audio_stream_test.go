// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type testPCM1Mem struct {
	buf []byte
}

func (m *testPCM1Mem) Slice() []byte { return m.buf }
func (m *testPCM1Mem) Barrier()      {}

func TestProgramAudioStreamSilenceAndDetach(t *testing.T) {
	svc := &ProgramService{state: &programService{}}
	defer svc.state.stopAudioTap()

	c1, apiErr := svc.CaptureAudio(context.Background(), 0)
	if apiErr != nil {
		t.Fatalf("CaptureAudio silence failed: %+v", apiErr)
	}
	if c1.Meta.Source != "silence" || c1.Meta.SampleRate != protocol.AudioSampleRate || c1.Meta.MonotonicNS == 0 {
		t.Fatalf("unexpected initial chunk: %+v", c1.Meta)
	}

	// Verify PCM1 source attached to programService is picked up and cleared safely.
	buf := make([]byte, audiotap.PCM1ViewBytes)
	slot := buf[0:1024]
	mono := make([]byte, 256*2)
	for i := 0; i < 256; i++ {
		binary.LittleEndian.PutUint16(mono[i*2:], uint16(321))
	}
	binary.LittleEndian.PutUint32(slot[0:4], 1)
	binary.LittleEndian.PutUint32(slot[4:8], 0x314d4350)
	binary.LittleEndian.PutUint32(slot[20:24], protocol.AudioSampleRate)
	binary.LittleEndian.PutUint32(slot[24:28], crc32.ChecksumIEEE(mono))
	copy(slot[64:], mono)
	binary.LittleEndian.PutUint32(buf[64*1024:64*1024+4], 1)
	binary.LittleEndian.PutUint32(buf[64*1024+4:64*1024+8], 0x314d4350)

	src := &testPCM1Mem{buf: buf}
	svc.state.audioMu.Lock()
	svc.state.audioPCM1 = src
	tap := svc.state.audioTap
	svc.state.audioMu.Unlock()
	tap.SetPCM1Source(src)

	deadline := time.Now().Add(time.Second)
	after := c1.Meta.Sequence
	sawPCM1 := false
	for time.Now().Before(deadline) && !sawPCM1 {
		c, err := svc.CaptureAudio(context.Background(), after)
		if err != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "pcm1" {
			sawPCM1 = true
		}
	}
	if !sawPCM1 {
		t.Fatal("expected pcm1 chunk from attached source")
	}

	svc.state.clearAudioPCM1()
	svc.state.audioMu.Lock()
	cleared := svc.state.audioPCM1 == nil
	svc.state.audioMu.Unlock()
	if !cleared {
		t.Fatal("expected audioPCM1 cleared synchronously")
	}
}

func TestProgramAudioStreamMisterShellFIFOAndPCM2Priority(t *testing.T) {
	port := newFakeMisterShellPort("NES;;F,NES,Load;", true)
	port.audioCapMagic = cg.FesMisterShellAudioCapMagic
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	limits := computer.Limits{
		Timeout: 500 * time.Millisecond,
		MaxPolls: 64,
		Now: func() time.Time {
			now = now.Add(time.Millisecond)
			return now
		},
		Yield: func() {},
	}
	drv, err := mistershell.Open(context.Background(), port, limits, 10)
	if err != nil {
		t.Fatalf("mistershell.Open: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("drv.Start: %v", err)
	}

	svc := &ProgramService{state: &programService{
		// Simulate Nano builds that register a PR-shell session at startup and
		// leave the pointer non-nil after PR-shell shutdown.
		prShellSession: &prshell.Session{},
		prShellActive:  false,
		prShellRunning: false,
	}}
	defer svc.state.stopAudioTap()
	svc.state.setMisterShellAudio(drv)

	// Start the tap and wait until initial clearFirst attach finishes.
	first, apiErr := svc.CaptureAudio(context.Background(), 0)
	if apiErr != nil {
		t.Fatalf("initial CaptureAudio: %+v", apiErr)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		port.mu.Lock()
		clears := port.audioCapClears
		port.mu.Unlock()
		if clears > 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Queue stereo samples (distinct L and R) into MiSTer shell 0x4143 FIFO.
	samples := make([]uint32, 960)
	for i := range samples {
		samples[i] = (uint32(uint16(1234)) << 16) | uint32(uint16(-2345&0xffff))
	}
	port.mu.Lock()
	port.audioCapFIFO = samples
	port.mu.Unlock()

	after := first.Meta.Sequence
	var fifoChunk protocol.CapturedAudio
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c, err := svc.CaptureAudio(context.Background(), after)
		if err != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "fpga_fifo" {
			fifoChunk = c
			break
		}
	}
	if fifoChunk.Meta.Source != "fpga_fifo" || len(fifoChunk.Data) < 4 {
		t.Fatalf("expected fpga_fifo chunk from MiSTer shell 1.10+, got %+v", fifoChunk.Meta)
	}
	gotL := int16(binary.LittleEndian.Uint16(fifoChunk.Data[0:2]))
	gotR := int16(binary.LittleEndian.Uint16(fifoChunk.Data[2:4]))
	if gotL != 1234 || gotR != -2345 {
		t.Fatalf("unexpected MiSTer shell stereo sample: L=%d R=%d", gotL, gotR)
	}

	// Active PCM2 ring in HPS window takes priority over MiSTer shell FIFO.
	buf := make([]byte, audiotap.PCM1ViewBytes)
	slot := buf[0:1024]
	payload := make([]byte, 128*4)
	for i := 0; i < 128; i++ {
		binary.LittleEndian.PutUint16(payload[i*4:], uint16(555))
		binary.LittleEndian.PutUint16(payload[i*4+2:], uint16(-666&0xffff))
	}
	binary.LittleEndian.PutUint32(slot[0:4], 1)
	binary.LittleEndian.PutUint32(slot[4:8], 0x324d4350) // PCM2
	binary.LittleEndian.PutUint32(slot[20:24], protocol.AudioSampleRate)
	binary.LittleEndian.PutUint32(slot[24:28], crc32.ChecksumIEEE(payload))
	binary.LittleEndian.PutUint32(slot[28:32], protocol.AudioChannels)
	copy(slot[64:], payload)
	binary.LittleEndian.PutUint32(buf[64*1024:64*1024+4], 1)
	binary.LittleEndian.PutUint32(buf[64*1024+4:64*1024+8], 0x324d4350)

	src := &testPCM1Mem{buf: buf}
	svc.state.audioMu.Lock()
	svc.state.audioPCM1 = src
	tap := svc.state.audioTap
	svc.state.audioMu.Unlock()
	tap.SetPCM1Source(src)

	var pcm2Chunk protocol.CapturedAudio
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c, err := svc.CaptureAudio(context.Background(), after)
		if err != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "pcm2" {
			pcm2Chunk = c
			break
		}
	}
	if pcm2Chunk.Meta.Source != "pcm2" || pcm2Chunk.Meta.Frames != 128 {
		t.Fatalf("expected pcm2 priority chunk, got %+v", pcm2Chunk.Meta)
	}
	pL := int16(binary.LittleEndian.Uint16(pcm2Chunk.Data[0:2]))
	pR := int16(binary.LittleEndian.Uint16(pcm2Chunk.Data[2:4]))
	if pL != 555 || pR != -666 {
		t.Fatalf("unexpected pcm2 stereo sample: L=%d R=%d", pL, pR)
	}

	// Clearing both sources returns cleanly to silence.
	svc.state.clearAudioPCM1()
	svc.state.clearMisterShellAudio()
	sawSilence := false
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !sawSilence {
		c, err := svc.CaptureAudio(context.Background(), after)
		if err != nil {
			continue
		}
		after = c.Meta.Sequence
		if c.Meta.Source == "silence" {
			sawSilence = true
		}
	}
	if !sawSilence {
		t.Fatal("expected silence fallback after detaching PCM2 and MiSTer shell FIFO")
	}
}
