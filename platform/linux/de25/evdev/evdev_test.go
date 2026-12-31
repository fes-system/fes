// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package evdev

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEncodeDecodeEvent(t *testing.T) {
	in := Event{Sec: 123, Usec: 456789, Type: EvKey, Code: BtnA, Value: 1}
	buf := EncodeEvent(in)
	if len(buf) != EventSize {
		t.Fatalf("encoded size=%d, want %d", len(buf), EventSize)
	}
	out, err := DecodeEvent(buf)
	if err != nil {
		t.Fatalf("DecodeEvent: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}
	if _, err := DecodeEvent(buf[:EventSize-1]); !errors.Is(err, ErrShortEvent) {
		t.Fatalf("expected ErrShortEvent, got %v", err)
	}
}

func TestTranslateGamepad(t *testing.T) {
	cases := []struct {
		ev   Event
		ctrl GamepadControl
		val  int32
		ok   bool
	}{
		{Event{Type: EvSyn, Code: SynReport, Value: 0}, ControlSync, 0, true},
		{Event{Type: EvSyn, Code: SynReport, Value: 1}, 0, 0, false},
		{Event{Type: EvKey, Code: BtnDpadUp, Value: 1}, ControlUp, 1, true},
		{Event{Type: EvKey, Code: BtnDpadDown, Value: 0}, ControlDown, 0, true},
		{Event{Type: EvKey, Code: BtnDpadLeft, Value: 1}, ControlLeft, 1, true},
		{Event{Type: EvKey, Code: BtnDpadRight, Value: 1}, ControlRight, 1, true},
		{Event{Type: EvKey, Code: BtnA, Value: 1}, ControlA, 1, true},
		{Event{Type: EvKey, Code: BtnB, Value: 1}, ControlB, 1, true},
		{Event{Type: EvKey, Code: BtnC, Value: 1}, ControlC, 1, true},
		{Event{Type: EvKey, Code: BtnX, Value: 1}, ControlX, 1, true},
		{Event{Type: EvKey, Code: BtnY, Value: 1}, ControlY, 1, true},
		{Event{Type: EvKey, Code: BtnTL, Value: 1}, ControlL, 1, true},
		{Event{Type: EvKey, Code: BtnTR, Value: 1}, ControlR, 1, true},
		{Event{Type: EvKey, Code: BtnSelect, Value: 1}, ControlSelect, 1, true},
		{Event{Type: EvKey, Code: BtnStart, Value: 1}, ControlStart, 1, true},
		{Event{Type: EvKey, Code: BtnA, Value: 2}, 0, 0, false},
		{Event{Type: EvKey, Code: 0x999, Value: 1}, 0, 0, false},
		{Event{Type: EvAbs, Code: AbsX, Value: -32768}, ControlHorizontal, -32768, true},
		{Event{Type: EvAbs, Code: AbsY, Value: 32767}, ControlVertical, 32767, true},
		{Event{Type: EvAbs, Code: AbsX, Value: 32768}, 0, 0, false},
		{Event{Type: EvRel, Code: 0, Value: 1}, 0, 0, false},
	}
	for _, tc := range cases {
		ctrl, val, ok := TranslateGamepad(tc.ev)
		if ctrl != tc.ctrl || val != tc.val || ok != tc.ok {
			t.Errorf("TranslateGamepad(%+v)=(%v,%d,%v), want (%v,%d,%v)",
				tc.ev, ctrl, val, ok, tc.ctrl, tc.val, tc.ok)
		}
	}
}

func TestReaderPipeCancelEOFAndShort(t *testing.T) {
	if _, err := Open("/nonexistent/fes-input-event"); err == nil {
		t.Fatal("expected error opening nonexistent evdev node")
	}

	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(fds[0])
	defer func() {
		_ = reader.Close()
	}()

	// Context cancellation wakes ReadEvent cleanly.
	ctxTimeout, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := reader.ReadEvent(ctxTimeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	// Write a full event and read it back.
	want := Event{Sec: 5, Usec: 10, Type: EvKey, Code: BtnStart, Value: 1}
	if _, err := unix.Write(fds[1], EncodeEvent(want)); err != nil {
		t.Fatal(err)
	}
	got, err := reader.ReadEvent(context.Background())
	if err != nil || got != want {
		t.Fatalf("ReadEvent()=(%+v,%v), want %+v", got, err, want)
	}

	// Short read returns ErrShortEvent.
	if _, err := unix.Write(fds[1], []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadEvent(context.Background()); !errors.Is(err, ErrShortEvent) {
		t.Fatalf("expected ErrShortEvent, got %v", err)
	}

	// Closing write end yields EOF.
	_ = unix.Close(fds[1])
	if _, err := reader.ReadEvent(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}

	if err := reader.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := reader.ReadEvent(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}
