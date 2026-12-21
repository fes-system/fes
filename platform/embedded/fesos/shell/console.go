// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"io"
	"time"
)

// UARTConsoleRW adapts nonblocking byte-at-a-time UART RX and direct TX hooks
// to an io.ReadWriter suitable for Session.RunInteractive.
type UARTConsoleRW struct {
	ctx   context.Context
	read  func() (byte, bool)
	ready <-chan struct{}
	write func([]byte) error
}

// NewUARTConsoleRW constructs a UARTConsoleRW bound to ctx. When ready is nil,
// Read polls at a short bounded interval.
func NewUARTConsoleRW(ctx context.Context, read func() (byte, bool), ready <-chan struct{}, write func([]byte) error) *UARTConsoleRW {
	if ctx == nil {
		ctx = context.Background()
	}
	return &UARTConsoleRW{
		ctx:   ctx,
		read:  read,
		ready: ready,
		write: write,
	}
}

func (u *UARTConsoleRW) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if u.read == nil {
		return 0, io.EOF
	}
	for {
		if u.ctx.Err() != nil {
			return 0, io.EOF
		}
		if b, ok := u.read(); ok {
			p[0] = b
			n := 1
			for n < len(p) {
				next, more := u.read()
				if !more {
					break
				}
				p[n] = next
				n++
			}
			return n, nil
		}
		timer := time.NewTimer(5 * time.Millisecond)
		if u.ready != nil {
			select {
			case <-u.ctx.Done():
				timer.Stop()
				return 0, io.EOF
			case <-u.ready:
				timer.Stop()
			case <-timer.C:
			}
		} else {
			select {
			case <-u.ctx.Done():
				timer.Stop()
				return 0, io.EOF
			case <-timer.C:
			}
		}
	}
}

func (u *UARTConsoleRW) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if u.write == nil {
		return len(p), nil
	}
	if err := u.write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// WaitForEscape waits up to timeout for escape to be read from read.
// It returns true as soon as escape is seen, or false on timeout or cancellation.
func WaitForEscape(ctx context.Context, timeout time.Duration, escape byte, read func() (byte, bool), ready <-chan struct{}) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if read == nil || timeout <= 0 {
		return false
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		for n := 0; n < 64; n++ {
			b, ok := read()
			if !ok {
				break
			}
			if b == escape {
				return true
			}
		}
		poll := time.NewTimer(5 * time.Millisecond)
		if ready != nil {
			select {
			case <-ctx.Done():
				poll.Stop()
				return false
			case <-deadline.C:
				poll.Stop()
				return false
			case <-ready:
				poll.Stop()
			case <-poll.C:
			}
		} else {
			select {
			case <-ctx.Done():
				poll.Stop()
				return false
			case <-deadline.C:
				poll.Stop()
				return false
			case <-poll.C:
			}
		}
	}
}
