// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func maxAbsChannel(pcm []int16, startFrame, endFrame, ch int) int16 {
	var peak int16
	for i := startFrame; i < endFrame; i++ {
		v := pcm[i*2+ch]
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	return peak
}

func TestSynthesizeStereoTestPCM(t *testing.T) {
	// Left only.
	pcm, info, err := SynthesizeStereoTestPCM("left")
	if err != nil || info.Mode != "left" || info.DurationMS != 350 || len(pcm) != info.Frames*2 {
		t.Fatalf("left: info=%+v len=%d err=%v", info, len(pcm), err)
	}
	if maxAbsChannel(pcm, 0, info.Frames, 0) < 4000 {
		t.Fatal("expected active left channel")
	}
	if maxAbsChannel(pcm, 0, info.Frames, 1) != 0 {
		t.Fatal("expected strictly silent right channel for left test")
	}
	if pcm[0] != 0 || pcm[1] != 0 || pcm[(info.Frames-1)*2] != 0 || pcm[(info.Frames-1)*2+1] != 0 {
		t.Fatalf("expected tapered zero edges, got start=(%d,%d) end=(%d,%d)", pcm[0], pcm[1], pcm[(info.Frames-1)*2], pcm[(info.Frames-1)*2+1])
	}

	// Right only.
	pcm, info, err = SynthesizeStereoTestPCM("right")
	if err != nil || info.Mode != "right" || info.DurationMS != 350 {
		t.Fatalf("right: info=%+v err=%v", info, err)
	}
	if maxAbsChannel(pcm, 0, info.Frames, 0) != 0 {
		t.Fatal("expected strictly silent left channel for right test")
	}
	if maxAbsChannel(pcm, 0, info.Frames, 1) < 4000 {
		t.Fatal("expected active right channel")
	}

	// Both identical.
	pcm, info, err = SynthesizeStereoTestPCM("both")
	if err != nil || info.Mode != "both" || info.DurationMS != 350 {
		t.Fatalf("both: info=%+v err=%v", info, err)
	}
	for i := 0; i < info.Frames; i++ {
		if pcm[i*2] != pcm[i*2+1] {
			t.Fatalf("both frame %d mismatch: L=%d R=%d", i, pcm[i*2], pcm[i*2+1])
		}
	}
	if maxAbsChannel(pcm, 0, info.Frames, 0) < 4000 {
		t.Fatal("expected active both channels")
	}

	// Sweep (default when empty).
	pcm, info, err = SynthesizeStereoTestPCM("")
	if err != nil || info.Mode != "sweep" || info.DurationMS != 1140 {
		t.Fatalf("sweep: info=%+v err=%v", info, err)
	}
	f300 := 300 * AudioTestSampleRate / 1000
	f120 := 120 * AudioTestSampleRate / 1000
	// Seg 1: L only
	if maxAbsChannel(pcm, 0, f300, 0) < 4000 || maxAbsChannel(pcm, 0, f300, 1) != 0 {
		t.Fatal("sweep segment 1 should be left-only")
	}
	// Gap 1: silence
	if maxAbsChannel(pcm, f300, f300+f120, 0) != 0 || maxAbsChannel(pcm, f300, f300+f120, 1) != 0 {
		t.Fatal("sweep gap 1 should be silent")
	}
	// Seg 2: R only
	s2 := f300 + f120
	if maxAbsChannel(pcm, s2, s2+f300, 0) != 0 || maxAbsChannel(pcm, s2, s2+f300, 1) < 4000 {
		t.Fatal("sweep segment 2 should be right-only")
	}
	// Gap 2: silence
	g2 := s2 + f300
	if maxAbsChannel(pcm, g2, g2+f120, 0) != 0 || maxAbsChannel(pcm, g2, g2+f120, 1) != 0 {
		t.Fatal("sweep gap 2 should be silent")
	}
	// Seg 3: Both
	s3 := g2 + f120
	if maxAbsChannel(pcm, s3, s3+f300, 0) < 4000 || maxAbsChannel(pcm, s3, s3+f300, 1) < 4000 {
		t.Fatal("sweep segment 3 should drive both channels")
	}

	if _, _, err := SynthesizeStereoTestPCM("quad"); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}

func TestCmdAudio(t *testing.T) {
	ctx := context.Background()
	var gotPCM []int16
	var testErr error
	s := NewSession(Config{
		Tools: Tools{
			Hardware: &HardwareOps{
				AudioStatus: func() (AudioSummary, bool) {
					return AudioSummary{
						HDMIAvailable: true,
						HDMIAudio48k:  true,
						HDMIHPD:       true,
						HDMIPLLLocked: true,
						PRSession:     true,
						PRScanout:     true,
						FIFOSupported: true,
						FIFODepth:     2048,
						FIFOLevel:     0,
						FIFOEmpty:     true,
						SampleRateHz:  48000,
					}, true
				},
				AudioTest: func(_ context.Context, pcm []int16) error {
					gotPCM = append([]int16(nil), pcm...)
					return testErr
				},
			},
		},
	})
	run := func(cmd string) (int, string, string) {
		var o, e bytes.Buffer
		rc := s.Exec(ctx, cmd, nil, &o, &e)
		return rc, o.String(), e.String()
	}

	for _, cmd := range []string{"audio", "audio status"} {
		rc, o, e := run(cmd)
		if rc != 0 || !strings.Contains(o, "HDMI Audio48k:  true") || !strings.Contains(o, "PR Menu FIFO:   ready") || !strings.Contains(o, "48000 Hz") {
			t.Fatalf("%s rc=%d out=%q err=%q", cmd, rc, o, e)
		}
	}
	if rc, o, e := run("audio test"); rc != 0 || !strings.Contains(o, "Played sweep stereo test") || len(gotPCM) == 0 {
		t.Fatalf("audio test rc=%d out=%q err=%q len=%d", rc, o, e, len(gotPCM))
	}
	for _, m := range []string{"left", "right", "both", "sweep"} {
		rc, o, e := run("audio test " + m)
		if rc != 0 || !strings.Contains(o, "Played "+m+" stereo test") {
			t.Fatalf("audio test %s rc=%d out=%q err=%q", m, rc, o, e)
		}
	}
	for _, bad := range []string{"audio bad", "audio status extra", "audio test bogus", "audio test left extra"} {
		if rc, _, _ := run(bad); rc == 0 {
			t.Fatalf("expected non-zero exit for %q", bad)
		}
	}
	testErr = errors.New("FIFO stalled")
	if rc, _, e := run("audio test left"); rc == 0 || !strings.Contains(e, "FIFO stalled") {
		t.Fatalf("expected playback error, rc=%d err=%q", rc, e)
	}

	sNoAudio := NewSession(Config{})
	var o, e bytes.Buffer
	if rc := sNoAudio.Exec(ctx, "audio status", nil, &o, &e); rc == 0 || !strings.Contains(e.String(), "unavailable") {
		t.Fatalf("expected unavailable error, rc=%d err=%q", rc, e.String())
	}
}
