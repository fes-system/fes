// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package evdev reads and translates Linux /dev/input/event* records without cgo.
package evdev

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Standard Linux evdev event types and codes matching native/linux/input.cpp.
const (
	EvSyn uint16 = 0x00
	EvKey uint16 = 0x01
	EvRel uint16 = 0x02
	EvAbs uint16 = 0x03

	SynReport uint16 = 0

	AbsX uint16 = 0x00
	AbsY uint16 = 0x01

	BtnA         uint16 = 0x130
	BtnB         uint16 = 0x131
	BtnC         uint16 = 0x132
	BtnX         uint16 = 0x133
	BtnY         uint16 = 0x134
	BtnTL        uint16 = 0x136
	BtnTR        uint16 = 0x137
	BtnSelect    uint16 = 0x13a
	BtnStart     uint16 = 0x13b
	BtnDpadUp    uint16 = 0x220
	BtnDpadDown  uint16 = 0x221
	BtnDpadLeft  uint16 = 0x222
	BtnDpadRight uint16 = 0x223

	pollTimeoutMS = 25
)

// rawInputEvent matches Linux struct input_event (24 bytes on 64-bit, 16 bytes on 32-bit).
type rawInputEvent struct {
	Time  unix.Timeval
	Type  uint16
	Code  uint16
	Value int32
}

// EventSize is the byte size of one struct input_event for the current GOARCH.
const EventSize = int(unsafe.Sizeof(rawInputEvent{}))

// Event is the decoded representation of a Linux input_event record.
type Event struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

// GamepadControl identifies the logical control produced by TranslateGamepad.
type GamepadControl int

const (
	ControlSync GamepadControl = iota
	ControlUp
	ControlDown
	ControlLeft
	ControlRight
	ControlA
	ControlB
	ControlC
	ControlX
	ControlY
	ControlL
	ControlR
	ControlSelect
	ControlStart
	ControlHorizontal
	ControlVertical
)

var (
	// ErrClosed reports use of a closed Reader.
	ErrClosed = errors.New("evdev: reader is closed")
	// ErrShortEvent reports a truncated input_event byte slice or read.
	ErrShortEvent = errors.New("evdev: incomplete input_event record")
)

// EncodeEvent serializes ev into a native-endian struct input_event buffer.
func EncodeEvent(ev Event) []byte {
	buf := make([]byte, EventSize)
	timeSize := EventSize - 8
	if timeSize == 16 {
		binary.LittleEndian.PutUint64(buf[0:8], uint64(ev.Sec))
		binary.LittleEndian.PutUint64(buf[8:16], uint64(ev.Usec))
	} else {
		binary.LittleEndian.PutUint32(buf[0:4], uint32(ev.Sec))
		binary.LittleEndian.PutUint32(buf[4:8], uint32(ev.Usec))
	}
	binary.LittleEndian.PutUint16(buf[timeSize:timeSize+2], ev.Type)
	binary.LittleEndian.PutUint16(buf[timeSize+2:timeSize+4], ev.Code)
	binary.LittleEndian.PutUint32(buf[timeSize+4:timeSize+8], uint32(ev.Value))
	return buf
}

// DecodeEvent decodes a single native-endian struct input_event buffer.
func DecodeEvent(b []byte) (Event, error) {
	if len(b) < EventSize {
		return Event{}, fmt.Errorf("%w: got %d bytes, want %d", ErrShortEvent, len(b), EventSize)
	}
	timeSize := EventSize - 8
	var sec, usec int64
	if timeSize == 16 {
		sec = int64(binary.LittleEndian.Uint64(b[0:8]))
		usec = int64(binary.LittleEndian.Uint64(b[8:16]))
	} else {
		sec = int64(int32(binary.LittleEndian.Uint32(b[0:4])))
		usec = int64(int32(binary.LittleEndian.Uint32(b[4:8])))
	}
	return Event{
		Sec:   sec,
		Usec:  usec,
		Type:  binary.LittleEndian.Uint16(b[timeSize : timeSize+2]),
		Code:  binary.LittleEndian.Uint16(b[timeSize+2 : timeSize+4]),
		Value: int32(binary.LittleEndian.Uint32(b[timeSize+4 : timeSize+8])),
	}, nil
}

// TranslateGamepad maps ev into a GamepadControl and value, matching native/linux/input.cpp.
// Unsupported event codes or out-of-range values return ok=false.
func TranslateGamepad(ev Event) (ctrl GamepadControl, value int32, ok bool) {
	if ev.Type == EvSyn && ev.Code == SynReport && ev.Value == 0 {
		return ControlSync, 0, true
	}
	if ev.Type == EvKey {
		if ev.Value != 0 && ev.Value != 1 {
			return 0, 0, false
		}
		switch ev.Code {
		case BtnDpadUp:
			return ControlUp, ev.Value, true
		case BtnDpadDown:
			return ControlDown, ev.Value, true
		case BtnDpadLeft:
			return ControlLeft, ev.Value, true
		case BtnDpadRight:
			return ControlRight, ev.Value, true
		case BtnA:
			return ControlA, ev.Value, true
		case BtnB:
			return ControlB, ev.Value, true
		case BtnC:
			return ControlC, ev.Value, true
		case BtnX:
			return ControlX, ev.Value, true
		case BtnY:
			return ControlY, ev.Value, true
		case BtnTL:
			return ControlL, ev.Value, true
		case BtnTR:
			return ControlR, ev.Value, true
		case BtnSelect:
			return ControlSelect, ev.Value, true
		case BtnStart:
			return ControlStart, ev.Value, true
		default:
			return 0, 0, false
		}
	}
	if ev.Type == EvAbs && (ev.Code == AbsX || ev.Code == AbsY) {
		if ev.Value < -32768 || ev.Value > 32767 {
			return 0, 0, false
		}
		if ev.Code == AbsX {
			return ControlHorizontal, ev.Value, true
		}
		return ControlVertical, ev.Value, true
	}
	return 0, 0, false
}

// Reader reads non-blocking Linux input_event records with context cancellation.
type Reader struct {
	mu sync.Mutex
	fd int
}

// Open opens path non-blocking and close-on-exec for reading evdev events.
func Open(path string) (*Reader, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("evdev: open %s: %w", path, err)
	}
	return &Reader{fd: fd}, nil
}

// NewReader wraps an already-open non-blocking file descriptor (used in tests and adoption).
func NewReader(fd int) *Reader {
	return &Reader{fd: fd}
}

// ReadEvent polls until one input_event is available or ctx is cancelled.
func (r *Reader) ReadEvent(ctx context.Context) (Event, error) {
	buf := make([]byte, EventSize)
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return Event{}, err
			}
		}
		r.mu.Lock()
		fd := r.fd
		r.mu.Unlock()
		if fd < 0 {
			return Event{}, ErrClosed
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, pollTimeoutMS)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return Event{}, fmt.Errorf("evdev: poll: %w", err)
		}
		if n == 0 {
			continue
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return Event{}, fmt.Errorf("evdev: device poll error (%#x)", fds[0].Revents)
		}
		readN, err := unix.Read(fd, buf)
		if err != nil {
			if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
				continue
			}
			return Event{}, fmt.Errorf("evdev: read: %w", err)
		}
		if readN == 0 {
			return Event{}, io.EOF
		}
		if readN != EventSize {
			return Event{}, fmt.Errorf("%w: got %d bytes, want %d", ErrShortEvent, readN, EventSize)
		}
		return DecodeEvent(buf)
	}
}

// Close closes the underlying descriptor (idempotent).
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fd < 0 {
		return nil
	}
	fd := r.fd
	r.fd = -1
	return unix.Close(fd)
}
