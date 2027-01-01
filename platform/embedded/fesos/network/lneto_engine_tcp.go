// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"syscall"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/x/xnet"
	gnet "github.com/usbarmory/go-net"
)

func (e *lnetoEngine) nextEphemeralPortLocked() uint16 {
	port := uint16(49152 + e.ephemeralOff)
	e.ephemeralOff = (e.ephemeralOff + 1) % 16384
	return port
}

func (e *lnetoEngine) listenTCP(port uint16) (*tcp.Listener, *pinnedTCPPool, netip.AddrPort, error) {
	e.mu.Lock()
	plcfg := e.plcfg
	e.mu.Unlock()

	pool, err := xnet.NewTCPPool(plcfg)
	if err != nil {
		return nil, nil, netip.AddrPort{}, err
	}
	pinned := newPinnedTCPPool(pool, e.nanotime)
	ln := new(tcp.Listener)

	e.mu.Lock()
	if port == 0 {
		port = e.nextEphemeralPortLocked()
	}
	err = ln.Reset(port, pinned)
	if err == nil {
		err = e.stack.RegisterListenerTCP(ln)
	}
	if err == nil {
		if e.pools == nil {
			e.pools = make(map[*tcp.Listener]*pinnedTCPPool)
		}
		e.pools[ln] = pinned
	}
	ip4 := netip.AddrFrom4(e.stack.Addr4())
	e.mu.Unlock()
	if err != nil {
		return nil, nil, netip.AddrPort{}, err
	}
	e.interruptBackoff()
	return ln, pinned, netip.AddrPortFrom(ip4, port), nil
}

func (e *lnetoEngine) dialTCP(ctx context.Context, remote netip.AddrPort, requestedLocalPort uint16) (*tcp.Conn, netip.AddrPort, uint64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, netip.AddrPort{}, 0, err
	}
	e.mu.Lock()
	plcfg := e.plcfg
	e.mu.Unlock()

	deadline := time.Now().Add(lnetoDialTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	for time.Now().Before(deadline) && ctx.Err() == nil {
		conn := new(tcp.Conn)
		err := conn.Configure(tcp.ConnConfig{
			TxBuf:             make([]byte, plcfg.TxBufSize),
			RxBuf:             make([]byte, plcfg.RxBufSize),
			TxPacketQueueSize: plcfg.QueueSize,
			RWBackoff:         plcfg.NewBackoff(),
			LossRecovery:      newLossRecovery(conn),
			Nanotime:          e.nanotime,
		})
		if err != nil {
			return nil, netip.AddrPort{}, 0, err
		}

		localPort := requestedLocalPort
		var localIP netip.Addr
		var connID uint64
		e.mu.Lock()
		localIP = netip.AddrFrom4(e.stack.Addr4())
		if requestedLocalPort == 0 {
			for attempt := 0; attempt < lnetoMaxPortRetries; attempt++ {
				localPort = e.nextEphemeralPortLocked()
				err = e.stack.DialTCP(conn, localPort, remote)
				if err == nil || !errors.Is(err, lneto.ErrAlreadyRegistered) {
					break
				}
			}
		} else {
			err = e.stack.DialTCP(conn, localPort, remote)
		}
		if err == nil {
			if idPtr := conn.ConnectionID(); idPtr != nil {
				connID = *idPtr
			}
		}
		e.mu.Unlock()
		if err != nil {
			return nil, netip.AddrPort{}, 0, err
		}
		e.interruptBackoff()

		err = e.waitDialTCP(ctx, conn, deadline)
		if err == nil {
			return conn, netip.AddrPortFrom(localIP, localPort), connID, nil
		}
		if errors.Is(err, errDialAwaitingSyn) {
			e.mu.Lock()
			if connID == 0 {
				conn.Abort()
			} else if idPtr := conn.ConnectionID(); idPtr != nil && *idPtr == connID {
				conn.Abort()
			}
			if _, arpErr := e.stack.ResultResolveHardwareAddress6(remote.Addr()); arpErr != nil {
				_ = e.stack.DiscardResolveHardwareAddress6(remote.Addr())
			}
			e.mu.Unlock()
			e.interruptBackoff()
			continue
		}
		e.abortConnIfID(conn, connID)
		return nil, netip.AddrPort{}, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, netip.AddrPort{}, 0, err
	}
	return nil, netip.AddrPort{}, 0, context.DeadlineExceeded
}

func (e *lnetoEngine) waitDialTCP(ctx context.Context, conn *tcp.Conn, deadline time.Time) error {
	attemptStart := time.Now()
	lastRequeue := attemptStart
	synSent := false
	for step := uint(0); ; step++ {
		// Read AwaitingSynSend before State so a concurrent initial SYN emission
		// cannot flip AwaitingSynSend false while state still holds StateClosed.
		awaitingSyn := conn.AwaitingSynSend()
		state := conn.State()
		switch {
		case state == tcp.StateEstablished || state == tcp.StateCloseWait:
			return nil
		case state == tcp.StateSynSent || state == tcp.StateSynRcvd:
			synSent = true
		case !synSent && awaitingSyn:
			if time.Since(attemptStart) >= lnetoARPRetryInterval && time.Now().Before(deadline) {
				return errDialAwaitingSyn
			}
		default:
			return fmt.Errorf("network: tcp failed to connect (state=%s awaiting=%v)", state, awaitingSyn)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		if time.Since(lastRequeue) >= lnetoRequeueInterval {
			if conn.IsAwaitingControl() {
				conn.RequeueControl()
				e.interruptBackoff()
			}
			lastRequeue = time.Now()
		}
		if err := e.waitDialStep(ctx, step, deadline); err != nil {
			return err
		}
	}
}

func (e *lnetoEngine) waitDialStep(ctx context.Context, step uint, deadline time.Time) error {
	if !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := e.rawBackoff(step)
	switch d {
	case lneto.BackoffFlagGosched:
		runtime.Gosched()
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	case lneto.BackoffFlagNop:
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	default:
		if d > 5*time.Millisecond {
			d = 5 * time.Millisecond
		}
		if rem := time.Until(deadline); rem < d {
			d = rem
		}
		if d <= 0 {
			return context.DeadlineExceeded
		}
		timer := time.NewTimer(d)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-e.backoffIRQ:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil
		case <-timer.C:
			return nil
		}
	}
}

func (e *lnetoEngine) Socket(ctx context.Context, network string, family, sotype int, laddr, raddr net.Addr) (any, error) {
	if family != syscall.AF_INET || sotype != syscall.SOCK_STREAM {
		return nil, lneto.ErrUnsupported
	}
	switch network {
	case "tcp", "tcp4":
	default:
		return nil, lneto.ErrUnsupported
	}
	var localPort uint16
	if laddr != nil {
		local, ok := tcpAddrPort(laddr)
		if !ok {
			return nil, lneto.ErrInvalidAddr
		}
		localPort = local.Port()
	}

	if raddr != nil {
		remote, ok := tcpAddrPort(raddr)
		if !ok {
			return nil, lneto.ErrInvalidAddr
		}
		if remote.IsValid() && !remote.Addr().IsUnspecified() {
			conn, local, connID, err := e.dialTCP(ctx, remote, localPort)
			if err != nil {
				return nil, err
			}
			return &lnetoConn{
				Conn:       conn,
				localAddr:  net.TCPAddrFromAddrPort(local),
				remoteAddr: net.TCPAddrFromAddrPort(remote),
				engine:     e,
				connID:     connID,
			}, nil
		}
	}

	ln, pool, local, err := e.listenTCP(localPort)
	if err != nil {
		return nil, err
	}
	return &lnetoListener{
		inner:     ln,
		pool:      pool,
		localAddr: net.TCPAddrFromAddrPort(local),
		engine:    e,
		closeCh:   make(chan struct{}),
	}, nil
}

func tcpAddrPort(addr net.Addr) (netip.AddrPort, bool) {
	ta, ok := addr.(*net.TCPAddr)
	if !ok || ta == nil {
		return netip.AddrPort{}, false
	}
	if ta.Port < 0 || ta.Port > 65535 {
		return netip.AddrPort{}, false
	}
	if len(ta.IP) == 0 {
		return netip.AddrPortFrom(netip.IPv4Unspecified(), uint16(ta.Port)), true
	}
	ip, ok := netip.AddrFromSlice(ta.IP)
	if !ok {
		return netip.AddrPort{}, false
	}
	ip = ip.Unmap()
	if !ip.Is4() {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, uint16(ta.Port)), true
}

func (e *lnetoEngine) interruptBackoff() {
	select {
	case e.backoffIRQ <- struct{}{}:
	default:
	}
}

func (e *lnetoEngine) waitBackoff(consecutive uint) {
	d := e.rawBackoff(consecutive)
	switch d {
	case lneto.BackoffFlagGosched:
		runtime.Gosched()
	case lneto.BackoffFlagNop:
	default:
		timer := time.NewTimer(d)
		select {
		case <-e.backoffIRQ:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (e *lnetoEngine) lifetimeGoroutine(id uint32) {
	writeBuf := make([]byte, gnet.MTU+gnet.EthernetMaximumSize)
	var backoffs uint
	lastPoolCheck := time.Now()
	for id == e.goroutineID.Load() {
		before := e.totalSent.Load()
		reclaimed := false
		if time.Since(lastPoolCheck) >= lnetoPoolCheckInterval {
			lastPoolCheck = time.Now()
			reclaimed = e.checkListenerPoolTimeouts()
		}
		if cb := e.notify.Load(); cb != nil && *cb != nil && id == e.goroutineID.Load() {
			(*cb)(writeBuf)
		}
		if id != e.goroutineID.Load() {
			break
		}
		if reclaimed || e.totalSent.Load() != before {
			backoffs = 0
			runtime.Gosched()
			continue
		}
		e.waitBackoff(backoffs)
		backoffs++
	}
}

func (e *lnetoEngine) resolveSetGateway(id uint32, gw netip.Addr) {
	for attempt := 0; attempt < lnetoGatewayRetries && id == e.goroutineID.Load(); attempt++ {
		e.mu.Lock()
		err := e.stack.StartResolveHardwareAddress6(gw)
		e.mu.Unlock()
		if err != nil {
			e.waitBackoff(uint(attempt))
			continue
		}
		e.interruptBackoff()
		deadline := time.Now().Add(lnetoGatewayTimeout)
		var backoffs uint
		for time.Now().Before(deadline) && id == e.goroutineID.Load() {
			e.mu.Lock()
			hw, resErr := e.stack.ResultResolveHardwareAddress6(gw)
			if resErr == nil {
				e.stack.SetGatewayHardwareAddr(hw)
				_ = e.stack.DiscardResolveHardwareAddress6(gw)
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			e.waitBackoff(backoffs)
			backoffs++
		}
		e.mu.Lock()
		_ = e.stack.DiscardResolveHardwareAddress6(gw)
		e.mu.Unlock()
	}
}

func lnetoDefaultStackBackoff(consecutive uint) time.Duration {
	if consecutive == 0 {
		return lneto.BackoffFlagGosched
	}
	return min(time.Duration(consecutive)*time.Millisecond, 25*time.Millisecond)
}

func lnetoDefaultNewTCPBackoff() lneto.BackoffStrategy {
	return func(consecutive uint) time.Duration {
		if consecutive < 4 {
			return lneto.BackoffFlagGosched
		}
		return min(time.Duration(consecutive-3)*time.Millisecond, 10*time.Millisecond)
	}
}

func lnetoYieldBackoff(uint) time.Duration {
	return lneto.BackoffFlagGosched
}
