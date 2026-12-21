// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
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
