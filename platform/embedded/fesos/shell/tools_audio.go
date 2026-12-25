// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
)

// AudioTestSampleRate is the fixed PCM sample rate used for HDMI/PR-shell stereo tests.
const AudioTestSampleRate = 48000

const (
	audioTestPeak = 8000.0
	audioFadeMS   = 15
)

// AudioTestInfo describes the synthesized PCM stereo test buffer.
type AudioTestInfo struct {
	Mode       string
	Channels   string
	DurationMS int
	Frames     int
}

func appendToneSegment(dst []int16, durationMS int, freqHz float64, leftGain, rightGain float64) []int16 {
	frames := durationMS * AudioTestSampleRate / 1000
	if frames <= 0 {
		return dst
	}
	fade := audioFadeMS * AudioTestSampleRate / 1000
	if fade*2 > frames {
		fade = frames / 2
	}
	start := len(dst)
	dst = append(dst, make([]int16, frames*2)...)
	for i := 0; i < frames; i++ {
		if freqHz <= 0 {
			continue
		}
		env := 1.0
		if fade > 0 {
			if i < fade {
				env = 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(fade)))
			} else if rem := frames - 1 - i; rem < fade {
				env = 0.5 * (1.0 - math.Cos(math.Pi*float64(rem)/float64(fade)))
			}
		}
		s := math.Sin(2.0 * math.Pi * freqHz * float64(i) / float64(AudioTestSampleRate))
		dst[start+i*2] = int16(math.Round(audioTestPeak * leftGain * env * s))
		dst[start+i*2+1] = int16(math.Round(audioTestPeak * rightGain * env * s))
	}
	return dst
}

// SynthesizeStereoTestPCM generates interleaved 48 kHz signed-16 stereo PCM for
// "left", "right", "both", or "sweep" (default when mode is empty).
func SynthesizeStereoTestPCM(mode string) ([]int16, AudioTestInfo, error) {
	norm := strings.ToLower(strings.TrimSpace(mode))
	if norm == "" {
		norm = "sweep"
	}
	var pcm []int16
	var channels string
	switch norm {
	case "left":
		pcm = appendToneSegment(pcm, 350, 440.0, 1.0, 0.0)
		channels = "L=440Hz, R=silent"
	case "right":
		pcm = appendToneSegment(pcm, 350, 659.25, 0.0, 1.0)
		channels = "L=silent, R=659Hz"
	case "both":
		pcm = appendToneSegment(pcm, 350, 440.0, 1.0, 1.0)
		channels = "L+R=440Hz"
	case "sweep":
		pcm = appendToneSegment(pcm, 300, 440.0, 1.0, 0.0)
		pcm = appendToneSegment(pcm, 120, 0.0, 0.0, 0.0)
		pcm = appendToneSegment(pcm, 300, 659.25, 0.0, 1.0)
		pcm = appendToneSegment(pcm, 120, 0.0, 0.0, 0.0)
		pcm = appendToneSegment(pcm, 300, 523.25, 1.0, 1.0)
		channels = "L=440Hz, R=659Hz, Both=523Hz"
	default:
		return nil, AudioTestInfo{}, fmt.Errorf("unknown mode %q (expected left, right, both, or sweep)", mode)
	}
	frames := len(pcm) / 2
	info := AudioTestInfo{
		Mode:       norm,
		Channels:   channels,
		DurationMS: frames * 1000 / AudioTestSampleRate,
		Frames:     frames,
	}
	return pcm, info, nil
}

func (s *Session) cmdAudio(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	hw := s.cfg.Tools.Hardware
	if hw == nil || (hw.AudioStatus == nil && hw.AudioTest == nil) {
		fmt.Fprintln(stderr, "audio: audio control unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: audio [status|test [left|right|both|sweep]]")
			return 1
		}
		if hw.AudioStatus == nil {
			fmt.Fprintln(stderr, "audio: status unavailable")
			return 1
		}
		st, ok := hw.AudioStatus()
		if !ok {
			fmt.Fprintln(stdout, "audio: unavailable")
			return 0
		}
		if st.HDMIAvailable {
			fmt.Fprintf(stdout, "%-15s %t\n", "HDMI Audio48k:", st.HDMIAudio48k)
			fmt.Fprintf(stdout, "%-15s hpd=%t pll=%t\n", "HDMI Link:", st.HDMIHPD, st.HDMIPLLLocked)
		} else {
			fmt.Fprintf(stdout, "%-15s unavailable\n", "HDMI Audio48k:")
		}
		switch {
		case !st.PRSession:
			fmt.Fprintf(stdout, "%-15s inactive (no PR shell session)\n", "PR Menu FIFO:")
		case !st.PRScanout:
			fmt.Fprintf(stdout, "%-15s inactive (scanout off)\n", "PR Menu FIFO:")
		case !st.FIFOSupported:
			fmt.Fprintf(stdout, "%-15s unsupported (no 0x4d41 magic)\n", "PR Menu FIFO:")
		default:
			fmt.Fprintf(stdout, "%-15s ready (level=%d/%d full=%t empty=%t)\n",
				"PR Menu FIFO:", st.FIFOLevel, st.FIFODepth, st.FIFOFull, st.FIFOEmpty)
		}
		rate := st.SampleRateHz
		if rate <= 0 {
			rate = AudioTestSampleRate
		}
		fmt.Fprintf(stdout, "%-15s %d Hz S16LE stereo\n", "Format:", rate)
		fmt.Fprintf(stdout, "%-15s audio test [left|right|both|sweep]\n", "Test:")
		return 0
	case "test":
		if len(args) > 2 {
			fmt.Fprintln(stderr, "usage: audio test [left|right|both|sweep]")
			return 1
		}
		if hw.AudioTest == nil {
			fmt.Fprintln(stderr, "audio: test tone playback unavailable")
			return 1
		}
		mode := "sweep"
		if len(args) == 2 {
			mode = args[1]
		}
		pcm, info, err := SynthesizeStereoTestPCM(mode)
		if err != nil {
			fmt.Fprintf(stderr, "audio test: %v\n", err)
			return 1
		}
		if err := hw.AudioTest(ctx, pcm); err != nil {
			fmt.Fprintf(stderr, "audio test: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Played %s stereo test (%s, %d ms, %d Hz)\n",
			info.Mode, info.Channels, info.DurationMS, AudioTestSampleRate)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: audio [status|test [left|right|both|sweep]]")
		return 1
	}
}
