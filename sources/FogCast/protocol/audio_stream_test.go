package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestAudioStreamOptionsValidation(t *testing.T) {
	opts := (AudioStreamOptions{}).Normalize()
	if opts.Format != AudioStreamFormatPCM {
		t.Fatalf("unexpected default format: %+v", opts)
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("expected valid default audio opts: %v", err)
	}
	for _, format := range []string{AudioStreamFormatPCM, AudioStreamFormatRaw, AudioStreamFormatWAV, AudioStreamFormatFESA} {
		if err := (AudioStreamOptions{Format: format}).Validate(); err != nil {
			t.Fatalf("expected valid format %q: %v", format, err)
		}
	}
	if err := (AudioStreamOptions{Format: "mp3"}).Validate(); err == nil {
		t.Fatal("expected error for mp3 format")
	}
}

func TestRawAudioStreamHeaderRoundTrip(t *testing.T) {
	hdr, err := EncodeRawAudioStreamHeader(RawAudioStreamHeader{
		SampleRate:    AudioSampleRate,
		Channels:      AudioChannels,
		Sequence:      17,
		MonoNS:        123456789,
		PayloadBytes:  3840,
		FirstSequence: 14,
	})
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	if string(hdr[0:4]) != "FESA" || hdr[4] != 1 || hdr[5] != 1 || hdr[6] != 2 {
		t.Fatalf("unexpected header prefix: %x", hdr[:8])
	}
	got, err := DecodeRawAudioStreamHeader(hdr)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if got.SampleRate != AudioSampleRate || got.Channels != AudioChannels || got.Sequence != 17 ||
		got.MonoNS != 123456789 || got.PayloadBytes != 3840 || got.FirstSequence != 14 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}

func TestRawAudioStreamHeaderFollows(t *testing.T) {
	for _, tc := range []struct {
		name              string
		prev, first, last uint32
		want              bool
	}{
		{"next batch", 9, 10, 14, true},
		{"lost blocks", 9, 11, 14, false},
		{"repeated block", 9, 9, 14, false},
		{"one block, first not reported", 9, 0, 10, true},
		{"lost block, first not reported", 9, 0, 11, false},
		{"wrap skips zero", 0xffffffff, 1, 3, true},
	} {
		next := RawAudioStreamHeader{FirstSequence: tc.first, Sequence: tc.last}
		if got := next.Follows(RawAudioStreamHeader{Sequence: tc.prev}); got != tc.want {
			t.Errorf("%s: Follows = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWAVStreamHeader(t *testing.T) {
	hdr := EncodeWAVStreamHeader(AudioSampleRate, AudioChannels)
	if len(hdr) != 44 || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		t.Fatalf("unexpected wav header: %x", hdr)
	}
	if binary.LittleEndian.Uint16(hdr[22:24]) != 2 || binary.LittleEndian.Uint32(hdr[24:28]) != 48000 {
		t.Fatalf("unexpected wav format fields: %x", hdr[20:36])
	}
	if binary.LittleEndian.Uint16(hdr[34:36]) != 16 || !bytes.Equal(hdr[36:40], []byte("data")) {
		t.Fatalf("unexpected wav data chunk: %x", hdr[34:])
	}
}
