// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"image"
	"image/color"
	"testing"
	"time"
)

func TestFrameCapturePublishAndPaused(t *testing.T) {
	fc := NewFrameCapture()
	src := image.NewRGBA(image.Rect(0, 0, 8, 6))
	src.SetRGBA(2, 3, color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff})

	// Paused path returns immediately without Publish.
	fc.SetLoopPaused(true, func() (*image.RGBA, string) {
		return src, "paused-direct"
	})
	got, source, err := fc.Capture(context.Background())
	if err != nil {
		t.Fatalf("paused Capture: %v", err)
	}
	if source != "paused-direct" || got.RGBAAt(2, 3) != (color.RGBA{0x11, 0x22, 0x33, 0xff}) {
		t.Fatalf("unexpected paused capture: source=%q px=%v", source, got.RGBAAt(2, 3))
	}
	// Mutate original to confirm defensive copy.
	src.SetRGBA(2, 3, color.RGBA{R: 0xff, G: 0, B: 0, A: 0xff})
	if got.RGBAAt(2, 3).R != 0x11 {
		t.Fatalf("captured image was aliased to source buffer")
	}

	// Async Publish path.
	fc.SetLoopPaused(false, nil)
	done := make(chan struct{})
	var asyncImg *image.RGBA
	var asyncSrc string
	var asyncErr error
	go func() {
		defer close(done)
		asyncImg, asyncSrc, asyncErr = fc.Capture(context.Background())
	}()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !fc.want.Load() {
		time.Sleep(time.Millisecond)
	}
	if !fc.want.Load() {
		t.Fatal("expected want flag to be set while waiter is active")
	}
	fc.Publish(src, "tenfoot-live")
	<-done
	if asyncErr != nil || asyncSrc != "tenfoot-live" || asyncImg.RGBAAt(2, 3).R != 0xff {
		t.Fatalf("unexpected async capture: err=%v src=%q px=%v", asyncErr, asyncSrc, asyncImg.RGBAAt(2, 3))
	}
}

func TestFrameCaptureWithSequenceMonotonic(t *testing.T) {
	fc := NewFrameCapture()
	src := image.NewRGBA(image.Rect(0, 0, 2, 2))

	fc.Publish(src, "tenfoot")
	fc.Publish(src, "tenfoot")

	var seq1, seq2 uint32
	done := make(chan error, 1)
	go func() {
		_, _, s, err := fc.CaptureWithSequence(context.Background())
		seq1 = s
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !fc.want.Load() {
		time.Sleep(time.Millisecond)
	}
	fc.Publish(src, "tenfoot")
	if err := <-done; err != nil {
		t.Fatalf("first CaptureWithSequence: %v", err)
	}

	go func() {
		_, _, s, err := fc.CaptureWithSequence(context.Background())
		seq2 = s
		done <- err
	}()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !fc.want.Load() {
		time.Sleep(time.Millisecond)
	}
	fc.Publish(src, "tenfoot")
	if err := <-done; err != nil {
		t.Fatalf("second CaptureWithSequence: %v", err)
	}
	if seq1 != 3 || seq2 != 4 {
		t.Fatalf("expected sequences 3 and 4, got %d and %d", seq1, seq2)
	}

	var mono1, mono2 uint64
	go func() {
		_, _, _, m, err := fc.CaptureWithMeta(context.Background())
		mono1 = m
		done <- err
	}()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !fc.want.Load() {
		time.Sleep(time.Millisecond)
	}
	fc.Publish(src, "tenfoot")
	if err := <-done; err != nil {
		t.Fatalf("first CaptureWithMeta: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	go func() {
		_, _, _, m, err := fc.CaptureWithMeta(context.Background())
		mono2 = m
		done <- err
	}()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !fc.want.Load() {
		time.Sleep(time.Millisecond)
	}
	fc.Publish(src, "tenfoot")
	if err := <-done; err != nil {
		t.Fatalf("second CaptureWithMeta: %v", err)
	}
	if mono1 == 0 || mono2 <= mono1 {
		t.Fatalf("expected strictly increasing monoNS, got %d and %d", mono1, mono2)
	}
}
