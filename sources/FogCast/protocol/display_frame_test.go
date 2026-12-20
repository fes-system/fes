package protocol

import (
	"net/http"
	"testing"
)

func TestDisplayFrameOptionsValidation(t *testing.T) {
	opts := (DisplayFrameOptions{}).Normalize()
	if opts.Source != DisplayFrameSourceAuto || opts.Format != DisplayFrameFormatPNG || opts.Quality != 0 {
		t.Fatalf("unexpected defaults: %+v", opts)
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("expected valid default frame opts: %v", err)
	}
	jpeg := (DisplayFrameOptions{Source: "raw", Format: "jpeg"}).Normalize()
	if jpeg.Quality != DefaultFrameJPEGQuality {
		t.Fatalf("expected default jpeg quality %d, got %d", DefaultFrameJPEGQuality, jpeg.Quality)
	}
	if err := jpeg.Validate(); err != nil {
		t.Fatalf("expected valid jpeg opts: %v", err)
	}
	for _, bad := range []DisplayFrameOptions{
		{Source: "menu", Format: "png"},
		{Source: "raw", Format: "bmp"},
		{Source: "raw", Format: "png", Quality: 50},
		{Source: "raw", Format: "jpeg", Quality: 101},
		{Source: "raw", Format: "jpeg", Quality: -1},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
}

func TestDisplayStreamOptionsValidation(t *testing.T) {
	mjpeg := (DisplayStreamOptions{}).Normalize()
	if mjpeg.Format != DisplayStreamFormatMJPEG || mjpeg.FPS != DefaultStreamMJPEGFPS || mjpeg.Quality != DefaultStreamJPEGQuality {
		t.Fatalf("unexpected mjpeg defaults: %+v", mjpeg)
	}
	if err := mjpeg.Validate(); err != nil {
		t.Fatalf("expected valid mjpeg opts: %v", err)
	}
	raw := (DisplayStreamOptions{Source: "raw", Format: "raw"}).Normalize()
	if raw.FPS != DefaultStreamRawFPS || raw.Quality != 0 {
		t.Fatalf("unexpected raw defaults: %+v", raw)
	}
	if err := raw.Validate(); err != nil {
		t.Fatalf("expected valid raw opts: %v", err)
	}
	for _, bad := range []DisplayStreamOptions{
		{Source: "menu", Format: "mjpeg", FPS: 10, Quality: 75},
		{Source: "raw", Format: "raw", FPS: 0},
		{Source: "raw", Format: "raw", FPS: 31},
		{Source: "raw", Format: "raw", FPS: 10, Quality: 50},
		{Source: "raw", Format: "mjpeg", FPS: 10, Quality: 0},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
}

func TestDisplayFrameHeadersAndRawStreamHeader(t *testing.T) {
	in := DisplayFrameMetadata{
		Source:        DisplayFrameSourceRaw,
		CaptureFormat: "fvi1",
		PixelFormat:   DisplayFramePixelFormatRGB24,
		Width:         320,
		Height:        200,
		Stride:        960,
		Sequence:      77,
		CoreID:        "fes.pc386",
		PackageID:     "pkg1",
		Generation:    12,
	}
	h := make(http.Header)
	SetDisplayFrameHeaders(h, in)
	out := ParseDisplayFrameHeaders(h)
	if out != in {
		t.Fatalf("header roundtrip mismatch: got %+v want %+v", out, in)
	}

	hdrIn := RawStreamFrameHeader{
		Width:        320,
		Height:       200,
		PixelFormat:  DisplayFramePixelFormatRGB24,
		Source:       DisplayFrameSourceRaw,
		Sequence:     77,
		MonoNS:       123456789,
		PayloadBytes: 320 * 200 * 3,
	}
	raw, err := EncodeRawStreamFrameHeader(hdrIn)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	hdrOut, err := DecodeRawStreamFrameHeader(raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if hdrOut != hdrIn {
		t.Fatalf("raw stream header mismatch: got %+v want %+v", hdrOut, hdrIn)
	}
	raw[0] = 'X'
	if _, err := DecodeRawStreamFrameHeader(raw); err == nil {
		t.Fatal("expected magic mismatch error")
	}
}
