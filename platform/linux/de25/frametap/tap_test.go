// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package frametap

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeSource struct {
	mu   sync.Mutex
	fn   func(ctx context.Context) (SourceSnapshot, error)
	hits atomic.Int32
}

func (f *fakeSource) Snapshot(ctx context.Context) (SourceSnapshot, error) {
	f.hits.Add(1)
	f.mu.Lock()
	fn := f.fn
	f.mu.Unlock()
	return fn(ctx)
}

func TestCaptureFrameBGRX8888WithPaddedStride(t *testing.T) {
	// 2x2 BGRX8888 with stride 12 (4 padding bytes per row).
	src := []byte{
		0x30, 0x20, 0x10, 0xFF, 0x60, 0x50, 0x40, 0xFF, 0xAA, 0xBB, 0xCC, 0xDD,
		0x90, 0x80, 0x70, 0xFF, 0xC0, 0xB0, 0xA0, 0xFF, 0x11, 0x22, 0x33, 0x44,
	}
	wantRGB := []byte{
		0x10, 0x20, 0x30, 0x40, 0x50, 0x60,
		0x70, 0x80, 0x90, 0xA0, 0xB0, 0xC0,
	}
	const fixedMono uint64 = 123456789
	tap := New(Config{
		Display: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
			return SourceSnapshot{Format: "bgrx8888", Width: 2, Height: 2, Stride: 12, Sequence: 9, Pixels: src}, nil
		}},
		MonotonicNS: func() uint64 { return fixedMono },
	})
	meta, rgb, errPayload := tap.CaptureFrame(context.Background(), "auto")
	if errPayload != nil {
		t.Fatalf("unexpected error: %+v", errPayload)
	}
	if meta.Source != "display" || meta.CaptureFormat != "bgrx8888" || meta.PixelFormat != "rgb24" ||
		meta.Width != 2 || meta.Height != 2 || meta.Stride != 6 || meta.ByteCount != len(wantRGB) ||
		meta.Sequence != 9 || meta.MonotonicNS != fixedMono {
		t.Fatalf("meta=%+v", meta)
	}
	if !bytes.Equal(rgb, wantRGB) {
		t.Fatalf("rgb=%x want %x", rgb, wantRGB)
	}

	// Default clock must sample CLOCK_MONOTONIC (not wall-clock UnixNano).
	var before, after unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &before); err != nil {
		t.Fatal(err)
	}
	monoTap := New(Config{
		Display: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
			return SourceSnapshot{Format: "rgb24", Width: 1, Height: 1, Stride: 3, Sequence: 1, Pixels: []byte{1, 2, 3}}, nil
		}},
	})
	meta, _, errPayload = monoTap.CaptureFrame(context.Background(), "display")
	if errPayload != nil {
		t.Fatalf("monoTap err: %+v", errPayload)
	}
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &after); err != nil {
		t.Fatal(err)
	}
	if meta.MonotonicNS < uint64(before.Nano()) || meta.MonotonicNS > uint64(after.Nano()) {
		t.Fatalf("MonotonicNS=%d outside CLOCK_MONOTONIC [%d, %d]", meta.MonotonicNS, before.Nano(), after.Nano())
	}
}

func TestCaptureFrameAutoPreferenceAndMissingSources(t *testing.T) {
	ctx := context.Background()
	raw := &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
		return SourceSnapshot{Format: "rgb24", Width: 1, Height: 1, Stride: 3, Sequence: 1, Pixels: []byte{1, 2, 3}}, nil
	}}
	disp := &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
		return SourceSnapshot{Format: "rgb24", Width: 1, Height: 1, Stride: 3, Sequence: 2, Pixels: []byte{4, 5, 6}}, nil
	}}

	empty := New(Config{})
	for _, src := range []string{"auto", "raw", "display"} {
		if _, _, errPayload := empty.CaptureFrame(ctx, src); errPayload == nil || errPayload.Code != "unsupported_target" {
			t.Fatalf("empty %q: got %+v, want unsupported_target", src, errPayload)
		}
	}
	if _, _, errPayload := empty.CaptureFrame(ctx, "bogus"); errPayload == nil || errPayload.Code != "invalid_request" {
		t.Fatalf("bogus: got %+v, want invalid_request", errPayload)
	}

	tap := New(Config{Raw: raw, Display: disp})
	meta, rgb, errPayload := tap.CaptureFrame(ctx, "auto")
	if errPayload != nil || meta.Source != "raw" || meta.Sequence != 1 || !bytes.Equal(rgb, []byte{1, 2, 3}) {
		t.Fatalf("auto with raw: meta=%+v rgb=%x err=%+v", meta, rgb, errPayload)
	}
	tap.SetRaw(nil)
	meta, rgb, errPayload = tap.CaptureFrame(ctx, "auto")
	if errPayload != nil || meta.Source != "display" || meta.Sequence != 2 || !bytes.Equal(rgb, []byte{4, 5, 6}) {
		t.Fatalf("auto fallback display: meta=%+v rgb=%x err=%+v", meta, rgb, errPayload)
	}
	if _, _, errPayload = tap.CaptureFrame(ctx, "raw"); errPayload == nil || errPayload.Code != "unsupported_target" {
		t.Fatalf("explicit raw when nil: got %+v", errPayload)
	}
}

func TestCaptureFrameTornRetryAndErrors(t *testing.T) {
	ctx := context.Background()
	var n atomic.Int32
	tap := New(Config{
		Raw: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
			if n.Add(1) == 1 {
				return SourceSnapshot{}, ErrTornFrame
			}
			return SourceSnapshot{Format: "rgb24", Width: 2, Height: 1, Stride: 8, Sequence: 7, Pixels: []byte{1, 2, 3, 4, 5, 6, 0xFF, 0xFF}}, nil
		}},
		RetryDelay: time.Millisecond,
		MaxRetries: 3,
	})
	meta, rgb, errPayload := tap.CaptureFrame(ctx, "raw")
	if errPayload != nil || meta.Sequence != 7 || !bytes.Equal(rgb, []byte{1, 2, 3, 4, 5, 6}) || n.Load() != 2 {
		t.Fatalf("retry success failed: meta=%+v rgb=%x hits=%d err=%+v", meta, rgb, n.Load(), errPayload)
	}

	// Exhausted torn retries -> io_failed.
	alwaysTorn := New(Config{
		Raw: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
			return SourceSnapshot{}, ErrTornFrame
		}},
		RetryDelay: time.Millisecond,
		MaxRetries: 2,
	})
	if _, _, errPayload := alwaysTorn.CaptureFrame(ctx, "raw"); errPayload == nil || errPayload.Code != "io_failed" {
		t.Fatalf("exhausted torn: got %+v, want io_failed", errPayload)
	}

	// Non-torn snapshot error -> io_failed immediately.
	badSrc := New(Config{
		Raw: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
			return SourceSnapshot{}, errors.New("mmap failed")
		}},
	})
	if _, _, errPayload := badSrc.CaptureFrame(ctx, "raw"); errPayload == nil || errPayload.Code != "io_failed" {
		t.Fatalf("snapshot error: got %+v, want io_failed", errPayload)
	}

	// Oversized / unsupported format / short buffer -> io_failed.
	for _, snap := range []SourceSnapshot{
		{Format: "rgb24", Width: 0, Height: 1, Stride: 3, Pixels: []byte{1, 2, 3}},
		{Format: "rgb24", Width: 2000, Height: 1200, Stride: 6000, Pixels: nil},
		{Format: "yuv422", Width: 1, Height: 1, Stride: 2, Pixels: []byte{1, 2}},
		{Format: "bgrx8888", Width: 2, Height: 1, Stride: 4, Pixels: make([]byte, 8)},
		{Format: "rgb24", Width: 2, Height: 1, Stride: 6, Pixels: make([]byte, 3)},
	} {
		s := snap
		bad := New(Config{Raw: &fakeSource{fn: func(context.Context) (SourceSnapshot, error) { return s, nil }}})
		if _, _, errPayload := bad.CaptureFrame(ctx, "raw"); errPayload == nil || errPayload.Code != "io_failed" {
			t.Fatalf("bad snap %+v: got %+v, want io_failed", s, errPayload)
		}
	}

	// Cancelled context -> io_failed.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, errPayload := tap.CaptureFrame(cctx, "raw"); errPayload == nil || errPayload.Code != "io_failed" {
		t.Fatalf("canceled: got %+v, want io_failed", errPayload)
	}
}

func TestCaptureFrameConcurrentSetDisplay(t *testing.T) {
	src := &fakeSource{fn: func(context.Context) (SourceSnapshot, error) {
		return SourceSnapshot{Format: "rgb24", Width: 1, Height: 1, Stride: 3, Sequence: 3, Pixels: []byte{9, 8, 7}}, nil
	}}
	tap := New(Config{Display: src})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _, _ = tap.CaptureFrame(context.Background(), "auto")
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if j%2 == 0 {
					tap.SetDisplay(nil)
				} else {
					tap.SetDisplay(src)
				}
			}
		}()
	}
	wg.Wait()
}
