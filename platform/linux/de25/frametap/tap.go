// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package frametap implements de25engine.FrameCapturer over swappable raw and
// display frame sources with torn-frame retry and BGRX8888->RGB24 conversion
// (ADR 0019 Stage 2c).
package frametap

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"golang.org/x/sys/unix"
)

const (
	// MaxFramePixels bounds frame capture allocation (1920x1080).
	MaxFramePixels = 1920 * 1080

	defaultRetryDelay = 500 * time.Microsecond
	defaultMaxRetries = 64
)

// ErrTornFrame indicates that the source slot changed mid-copy and the caller
// should retry the snapshot.
var ErrTornFrame = errors.New("frametap: torn frame")

// SourceSnapshot holds one frame copied from a raw or display source.
// Format must be "rgb24" or "bgrx8888".
type SourceSnapshot struct {
	Format   string
	Width    uint32
	Height   uint32
	Stride   uint32
	Sequence uint32
	Pixels   []byte
}

// FrameSource reads a single snapshot from a capture backend (such as a mapped
// DE25 scanout slot). Implementations should return ErrTornFrame if the slot
// generation changed during the copy.
type FrameSource interface {
	Snapshot(ctx context.Context) (SourceSnapshot, error)
}

// Config configures a Tap instance.
type Config struct {
	Raw         FrameSource
	Display     FrameSource
	MonotonicNS func() uint64
	RetryDelay  time.Duration
	MaxRetries  int
}

// Tap satisfies de25engine.FrameCapturer by reading from Raw/Display sources,
// retrying torn snapshots, and returning tightly packed RGB24 frames.
type Tap struct {
	mu          sync.RWMutex
	raw         FrameSource
	display     FrameSource
	monotonicNS func() uint64
	retryDelay  time.Duration
	maxRetries  int
}

var _ de25engine.FrameCapturer = (*Tap)(nil)

func readMonotonicNS() uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0
	}
	if n := ts.Nano(); n > 0 {
		return uint64(n)
	}
	return 0
}

// New constructs a Tap with safe defaults for CLOCK_MONOTONIC timestamps and
// torn-frame retries.
func New(cfg Config) *Tap {
	mono := cfg.MonotonicNS
	if mono == nil {
		mono = readMonotonicNS
	}
	delay := cfg.RetryDelay
	if delay <= 0 {
		delay = defaultRetryDelay
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = defaultMaxRetries
	}
	return &Tap{
		raw:         cfg.Raw,
		display:     cfg.Display,
		monotonicNS: mono,
		retryDelay:  delay,
		maxRetries:  retries,
	}
}

// SetRaw installs or clears the raw capture source safely.
func (t *Tap) SetRaw(src FrameSource) {
	t.mu.Lock()
	t.raw = src
	t.mu.Unlock()
}

// SetDisplay installs or clears the display capture source safely.
func (t *Tap) SetDisplay(src FrameSource) {
	t.mu.Lock()
	t.display = src
	t.mu.Unlock()
}

// BGRX8888ToRGB24 converts a height-by-width BGRX8888 buffer with byte stride
// srcStride into tightly packed RGB24 bytes in dst.
func BGRX8888ToRGB24(dst, src []byte, width, height, srcStride uint32) error {
	pixels := uint64(width) * uint64(height)
	if width == 0 || height == 0 || pixels > MaxFramePixels {
		return fmt.Errorf("invalid frame dimensions %dx%d", width, height)
	}
	minStride := uint64(width) * 4
	if uint64(srcStride) < minStride {
		return fmt.Errorf("bgrx8888 stride %d smaller than row width %d", srcStride, minStride)
	}
	if uint64(len(src)) < uint64(srcStride)*uint64(height) {
		return fmt.Errorf("bgrx8888 buffer too small: %d < %d", len(src), uint64(srcStride)*uint64(height))
	}
	wantDst := pixels * 3
	if uint64(len(dst)) < wantDst {
		return fmt.Errorf("rgb24 destination too small: %d < %d", len(dst), wantDst)
	}
	out := 0
	for y := uint64(0); y < uint64(height); y++ {
		row := src[y*uint64(srcStride):]
		for x := uint64(0); x < uint64(width); x++ {
			off := x * 4
			dst[out] = row[off+2]   // R
			dst[out+1] = row[off+1] // G
			dst[out+2] = row[off]   // B
			out += 3
		}
	}
	return nil
}

func packRGB24(snap SourceSnapshot) ([]byte, error) {
	pixels := uint64(snap.Width) * uint64(snap.Height)
	if snap.Width == 0 || snap.Height == 0 || pixels > MaxFramePixels {
		return nil, fmt.Errorf("invalid frame dimensions %dx%d", snap.Width, snap.Height)
	}
	dst := make([]byte, pixels*3)
	switch snap.Format {
	case "bgrx8888":
		if err := BGRX8888ToRGB24(dst, snap.Pixels, snap.Width, snap.Height, snap.Stride); err != nil {
			return nil, err
		}
		return dst, nil
	case "rgb24":
		rowBytes := uint64(snap.Width) * 3
		if uint64(snap.Stride) < rowBytes {
			return nil, fmt.Errorf("rgb24 stride %d smaller than row width %d", snap.Stride, rowBytes)
		}
		if uint64(len(snap.Pixels)) < uint64(snap.Stride)*uint64(snap.Height) {
			return nil, fmt.Errorf("rgb24 buffer too small: %d < %d", len(snap.Pixels), uint64(snap.Stride)*uint64(snap.Height))
		}
		for y := uint64(0); y < uint64(snap.Height); y++ {
			srcOff := y * uint64(snap.Stride)
			dstOff := y * rowBytes
			copy(dst[dstOff:dstOff+rowBytes], snap.Pixels[srcOff:srcOff+rowBytes])
		}
		return dst, nil
	default:
		return nil, fmt.Errorf("unsupported capture format %q", snap.Format)
	}
}

func (t *Tap) selectSource(source string) (string, FrameSource, *de25engine.ErrorPayload) {
	t.mu.RLock()
	raw, display := t.raw, t.display
	t.mu.RUnlock()

	switch source {
	case "", "auto":
		if raw != nil {
			return "raw", raw, nil
		}
		if display != nil {
			return "display", display, nil
		}
		return "", nil, &de25engine.ErrorPayload{
			Code:    "unsupported_target",
			Message: "no frame capture source is available",
			Phase:   "capture",
		}
	case "raw":
		if raw == nil {
			return "", nil, &de25engine.ErrorPayload{
				Code:    "unsupported_target",
				Message: "raw frame capture source is unavailable",
				Phase:   "capture",
			}
		}
		return "raw", raw, nil
	case "display":
		if display == nil {
			return "", nil, &de25engine.ErrorPayload{
				Code:    "unsupported_target",
				Message: "display frame capture source is unavailable",
				Phase:   "capture",
			}
		}
		return "display", display, nil
	default:
		return "", nil, &de25engine.ErrorPayload{
			Code:    "invalid_request",
			Message: "capture_frame source must be auto, raw, or display",
			Phase:   "request",
		}
	}
}

// CaptureFrame captures one frame from the selected source, retrying torn
// snapshots up to MaxRetries or ctx cancellation, and returns RGB24 bytes.
func (t *Tap) CaptureFrame(ctx context.Context, source string) (de25engine.FrameCapture, []byte, *de25engine.ErrorPayload) {
	chosen, src, selErr := t.selectSource(source)
	if selErr != nil {
		return de25engine.FrameCapture{}, nil, selErr
	}
	if err := ctx.Err(); err != nil {
		return de25engine.FrameCapture{}, nil, &de25engine.ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("frame capture canceled: %v", err),
			Phase:   "capture",
		}
	}

	var (
		snap SourceSnapshot
		err  error
	)
	for attempt := 0; attempt <= t.maxRetries; attempt++ {
		snap, err = src.Snapshot(ctx)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrTornFrame) {
			return de25engine.FrameCapture{}, nil, &de25engine.ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("frame capture failed: %v", err),
				Phase:   "capture",
			}
		}
		if attempt == t.maxRetries {
			return de25engine.FrameCapture{}, nil, &de25engine.ErrorPayload{
				Code:    "io_failed",
				Message: "display picture kept changing during capture",
				Phase:   "capture",
			}
		}
		timer := time.NewTimer(t.retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return de25engine.FrameCapture{}, nil, &de25engine.ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("frame capture canceled: %v", ctx.Err()),
				Phase:   "capture",
			}
		case <-timer.C:
		}
	}

	rgb24, convErr := packRGB24(snap)
	if convErr != nil {
		return de25engine.FrameCapture{}, nil, &de25engine.ErrorPayload{
			Code:    "io_failed",
			Message: convErr.Error(),
			Phase:   "capture",
		}
	}
	return de25engine.FrameCapture{
		Source:        chosen,
		CaptureFormat: snap.Format,
		PixelFormat:   "rgb24",
		Width:         snap.Width,
		Height:        snap.Height,
		Stride:        snap.Width * 3,
		ByteCount:     len(rgb24),
		Sequence:      snap.Sequence,
		MonotonicNS:   t.monotonicNS(),
	}, rgb24, nil
}
