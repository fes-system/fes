// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/monoclock"
)

// FrameCapture lets shell commands grab a thread-safe RGBA snapshot from the
// active Tenfoot/display presenter without allocating or locking on normal frames.
type FrameCapture struct {
	want atomic.Bool
	seq  atomic.Uint32

	mu       sync.Mutex
	paused   bool
	directFn func() (*image.RGBA, string)
	waiters  []chan captureResult
}

type captureResult struct {
	img    *image.RGBA
	source string
	seq    uint32
	monoNS uint64
}

// NewFrameCapture constructs an idle FrameCapture coordinator.
func NewFrameCapture() *FrameCapture {
	return &FrameCapture{}
}

// SetLoopPaused marks whether the owning UI loop is currently paused inside the
// calling goroutine (for example while the blocking UART local shell is active).
// When paused, Capture invokes directFn synchronously instead of waiting for Publish.
func (c *FrameCapture) SetLoopPaused(paused bool, directFn func() (*image.RGBA, string)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.paused = paused
	c.directFn = directFn
	c.mu.Unlock()
}

// Publish supplies a completed frame from the UI render loop. It is a single
// atomic load when no screenshot request is pending.
func (c *FrameCapture) Publish(src *image.RGBA, source string) {
	if c == nil || src == nil {
		return
	}
	seq := c.seq.Add(1)
	if !c.want.Load() {
		return
	}
	c.mu.Lock()
	if len(c.waiters) == 0 {
		c.want.Store(false)
		c.mu.Unlock()
		return
	}
	waiters := c.waiters
	c.waiters = nil
	c.want.Store(false)
	c.mu.Unlock()

	clone := cloneRGBA(src)
	res := captureResult{img: clone, source: source, seq: seq, monoNS: monoclock.NowNS()}
	for _, ch := range waiters {
		ch <- res
		close(ch)
	}
}

// Capture returns a cloned RGBA snapshot from the active framebuffer, either
// immediately when the UI loop is paused or by waiting for the next Publish.
func (c *FrameCapture) Capture(ctx context.Context) (*image.RGBA, string, error) {
	img, source, _, err := c.CaptureWithSequence(ctx)
	return img, source, err
}

// CaptureWithSequence returns a cloned RGBA snapshot together with the
// monotonically increasing Publish sequence number.
func (c *FrameCapture) CaptureWithSequence(ctx context.Context) (*image.RGBA, string, uint32, error) {
	img, source, seq, _, err := c.CaptureWithMeta(ctx)
	return img, source, seq, err
}

// CaptureWithMeta returns a cloned RGBA snapshot together with its Publish
// sequence number and capture-time monotonic nanosecond timestamp.
func (c *FrameCapture) CaptureWithMeta(ctx context.Context) (*image.RGBA, string, uint32, uint64, error) {
	if c == nil {
		return nil, "", 0, 0, errors.New("screenshot capture unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	if c.paused && c.directFn != nil {
		fn := c.directFn
		seq := c.seq.Load()
		c.mu.Unlock()
		src, source := fn()
		if src == nil {
			return nil, "", 0, 0, errors.New("framebuffer unavailable")
		}
		return cloneRGBA(src), source, seq, monoclock.NowNS(), nil
	}
	ch := make(chan captureResult, 1)
	c.waiters = append(c.waiters, ch)
	c.want.Store(true)
	c.mu.Unlock()

	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	select {
	case res := <-ch:
		if res.img == nil {
			return nil, "", 0, 0, errors.New("empty framebuffer captured")
		}
		return res.img, res.source, res.seq, res.monoNS, nil
	case <-waitCtx.Done():
		c.mu.Lock()
		for i, w := range c.waiters {
			if w == ch {
				c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
				break
			}
		}
		if len(c.waiters) == 0 {
			c.want.Store(false)
		}
		c.mu.Unlock()
		return nil, "", 0, 0, waitCtx.Err()
	}
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		sOff := src.PixOffset(b.Min.X, b.Min.Y+y)
		dOff := dst.PixOffset(0, y)
		copy(dst.Pix[dOff:dOff+b.Dx()*4], src.Pix[sOff:sOff+b.Dx()*4])
	}
	return dst
}
