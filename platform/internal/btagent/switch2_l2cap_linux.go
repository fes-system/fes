//go:build linux

package btagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	btSecurityOpt     = 4
	btSecurityLow     = 1
	switch2DialWait   = 1500 * time.Millisecond
	switch2MaxPDUSize = 512
)

type switch2L2CAPConn struct {
	fd      int
	wakeR   int
	wakeW   int
	closeMu sync.Mutex
	closed  bool
	writeMu sync.Mutex
}

func dialSwitch2L2CAP(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
	if timeout <= 0 {
		timeout = switch2DialWait
	}
	order := []struct {
		name string
		code uint8
	}{
		{"public", switch2AddrTypeLEPub},
		{"random", switch2AddrTypeLERnd},
	}
	if stringsEqualFold(addrType, "random") {
		order[0], order[1] = order[1], order[0]
	}
	var errs []string
	per := max(timeout/2, 200*time.Millisecond)
	for _, cand := range order {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		conn, err := dialSwitch2Once(ctx, adapterMAC, deviceMAC, cand.code, per)
		if err == nil {
			return conn, cand.name, nil
		}
		errs = append(errs, cand.name+": "+err.Error())
	}
	return nil, "", errors.New(stringsJoin(errs, "; "))
}

func dialSwitch2Once(ctx context.Context, adapterMAC, deviceMAC string, targetType uint8, timeout time.Duration) (*switch2L2CAPConn, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.BTPROTO_L2CAP)
	if err != nil {
		return nil, err
	}
	cleanupFD := true
	defer func() {
		if cleanupFD {
			_ = unix.Close(fd)
		}
	}()

	sec := [2]byte{btSecurityLow, 0}
	if _, _, errno := unix.Syscall6(
		unix.SYS_SETSOCKOPT,
		uintptr(fd),
		uintptr(unix.SOL_BLUETOOTH),
		uintptr(btSecurityOpt),
		uintptr(unsafe.Pointer(&sec[0])),
		uintptr(len(sec)),
		0,
	); errno != 0 {
		return nil, fmt.Errorf("BT_SECURITY_LOW: %w", errno)
	}

	if adapterMAC != "" {
		localLE, err := macToLEBytes(adapterMAC)
		if err != nil {
			return nil, err
		}
		if err := unix.Bind(fd, &unix.SockaddrL2{
			CID:      switch2ATTCID,
			Addr:     localLE,
			AddrType: switch2AddrTypeLEPub,
		}); err != nil {
			return nil, fmt.Errorf("bind l2cap: %w", err)
		}
	}

	remoteLE, err := macToLEBytes(deviceMAC)
	if err != nil {
		return nil, err
	}
	err = unix.Connect(fd, &unix.SockaddrL2{
		CID:      switch2ATTCID,
		Addr:     remoteLE,
		AddrType: targetType,
	})
	if err != nil {
		if err != unix.EINPROGRESS && err != unix.EAGAIN {
			return nil, err
		}
		if err := waitSwitch2Connect(ctx, fd, timeout); err != nil {
			return nil, err
		}
	}

	var pipeFDs [2]int
	if err := unix.Pipe2(pipeFDs[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		return nil, err
	}
	cleanupFD = false
	return &switch2L2CAPConn{fd: fd, wakeR: pipeFDs[0], wakeW: pipeFDs[1]}, nil
}

func waitSwitch2Connect(ctx context.Context, fd int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return context.DeadlineExceeded
		}
		ms := int(min(rem, 150*time.Millisecond).Milliseconds())
		if ms < 1 {
			ms = 1
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		n, err := unix.Poll(fds, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		soErr, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
		if err != nil {
			return err
		}
		if soErr != 0 {
			return unix.Errno(soErr)
		}
		return nil
	}
}

func (c *switch2L2CAPConn) ReadPacket(ctx context.Context) ([]byte, error) {
	stopCancel := context.AfterFunc(ctx, func() {
		c.signalWake()
	})
	defer stopCancel()

	buf := make([]byte, switch2MaxPDUSize)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c.closeMu.Lock()
		closed := c.closed
		fd := c.fd
		wakeR := c.wakeR
		c.closeMu.Unlock()
		if closed || fd < 0 {
			return nil, io.EOF
		}

		fds := []unix.PollFd{
			{Fd: int32(fd), Events: unix.POLLIN},
			{Fd: int32(wakeR), Events: unix.POLLIN},
		}
		n, err := unix.Poll(fds, -1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n <= 0 {
			continue
		}
		if fds[1].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, io.EOF
		}
		nr, err := unix.Read(fd, buf)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err != nil || nr <= 0 {
			return nil, io.EOF
		}
		return append([]byte(nil), buf[:nr]...), nil
	}
}

func (c *switch2L2CAPConn) WritePacket(pdu []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.closeMu.Lock()
	closed := c.closed
	fd := c.fd
	c.closeMu.Unlock()
	if closed || fd < 0 {
		return io.ErrClosedPipe
	}
	n, err := unix.Write(fd, pdu)
	if err != nil {
		return err
	}
	if n != len(pdu) {
		return io.ErrShortWrite
	}
	return nil
}

func (c *switch2L2CAPConn) signalWake() {
	c.closeMu.Lock()
	w := c.wakeW
	c.closeMu.Unlock()
	if w >= 0 {
		var b [1]byte
		_, _ = unix.Write(w, b[:])
	}
}

func (c *switch2L2CAPConn) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	fd := c.fd
	wakeR := c.wakeR
	wakeW := c.wakeW
	c.fd = -1
	c.wakeR = -1
	c.wakeW = -1
	c.closeMu.Unlock()

	if wakeW >= 0 {
		_ = unix.Close(wakeW)
	}
	if wakeR >= 0 {
		_ = unix.Close(wakeR)
	}
	if fd >= 0 {
		return unix.Close(fd)
	}
	return nil
}

func stringsEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func stringsJoin(items []string, sep string) string {
	if len(items) == 0 {
		return ""
	}
	out := items[0]
	for _, s := range items[1:] {
		out += sep + s
	}
	return out
}
