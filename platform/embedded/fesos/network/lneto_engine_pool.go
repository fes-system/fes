// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"net"
	"runtime"
	"sync"
	"time"

	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/x/xnet"
)

// connLease pins an accepted *tcp.Conn so lneto's TCPPool cannot reuse the
// slot until both lneto's PutTCP and the *lnetoConn wrapper are done with it.
type connLease struct {
	pool         *pinnedTCPPool
	conn         *tcp.Conn
	mu           sync.Mutex
	activeOps    int
	poolReturned bool
	wrapperDone  bool
	released     bool
}

type poolSlot struct {
	acquiredAt int64
	closingAt  int64
	aborted    bool
}

type pinnedTCPPool struct {
	inner        *xnet.TCPPool
	nanotime     func() int64
	mu           sync.Mutex
	leases       map[*tcp.Conn]*connLease
	acquired     map[*tcp.Conn]*poolSlot
	rtoInstalled map[*tcp.Conn]struct{}
}

func newPinnedTCPPool(inner *xnet.TCPPool, nanotime func() int64) *pinnedTCPPool {
	return &pinnedTCPPool{
		inner:        inner,
		nanotime:     nanotime,
		leases:       make(map[*tcp.Conn]*connLease),
		acquired:     make(map[*tcp.Conn]*poolSlot),
		rtoInstalled: make(map[*tcp.Conn]struct{}),
	}
}

func (p *pinnedTCPPool) now() int64 {
	if p.nanotime != nil {
		return p.nanotime()
	}
	return time.Now().UnixNano()
}

func (p *pinnedTCPPool) GetTCP() (*tcp.Conn, any, tcp.Value) {
	conn, userData, iss := p.inner.GetTCP()
	if conn != nil {
		p.mu.Lock()
		p.acquired[conn] = &poolSlot{acquiredAt: p.now()}
		if p.nanotime != nil {
			if _, ok := p.rtoInstalled[conn]; !ok {
				conn.InternalHandler().SetLossRecovery(newLossRecovery(conn), p.nanotime)
				p.rtoInstalled[conn] = struct{}{}
			}
		}
		p.mu.Unlock()
	}
	return conn, userData, iss
}

func (p *pinnedTCPPool) pin(conn *tcp.Conn) *connLease {
	lease := &connLease{pool: p, conn: conn}
	p.mu.Lock()
	p.leases[conn] = lease
	p.mu.Unlock()
	return lease
}

func (p *pinnedTCPPool) PutTCP(conn *tcp.Conn) {
	p.mu.Lock()
	lease := p.leases[conn]
	p.mu.Unlock()
	if lease == nil {
		p.mu.Lock()
		delete(p.acquired, conn)
		p.mu.Unlock()
		p.inner.PutTCP(conn)
		return
	}
	// Abort immediately so any active Read/Write wakes up, while keeping
	// the pooled conn out of inner until the wrapper closes and drains ops.
	conn.Abort()
	lease.mu.Lock()
	lease.poolReturned = true
	shouldRelease := lease.wrapperDone && lease.activeOps == 0 && !lease.released
	if shouldRelease {
		lease.released = true
	}
	lease.mu.Unlock()
	if shouldRelease {
		p.release(lease)
	}
}

func (p *pinnedTCPPool) release(lease *connLease) {
	p.mu.Lock()
	if p.leases[lease.conn] == lease {
		delete(p.leases, lease.conn)
	}
	delete(p.acquired, lease.conn)
	p.mu.Unlock()
	p.inner.PutTCP(lease.conn)
}

func (l *connLease) isClosedAndIdle() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wrapperDone && l.activeOps == 0 && !l.poolReturned && !l.released
}

// checkTimeouts aborts abandoned pre-established handshakes and stuck closing
// listener slots after their respective timeouts. Active or TX-draining
// accepted wrappers are never aborted. Callers must hold lnetoEngine.mu so
// conn.Abort is serialized with ingress and egress.
func (p *pinnedTCPPool) checkTimeouts(now int64, estbTimeout, closingTimeout time.Duration) bool {
	var toAbort []*tcp.Conn
	p.mu.Lock()
	for conn, slot := range p.acquired {
		if slot.aborted {
			continue
		}
		lease := p.leases[conn]
		st := conn.State()
		if lease == nil {
			if st.IsPreestablished() && time.Duration(now-slot.acquiredAt) > estbTimeout {
				slot.aborted = true
				toAbort = append(toAbort, conn)
			} else if (st.IsClosed() || st.IsClosing()) && time.Duration(now-slot.acquiredAt) > closingTimeout {
				slot.aborted = true
				toAbort = append(toAbort, conn)
			}
			continue
		}
		if !lease.isClosedAndIdle() {
			continue
		}
		if slot.closingAt == 0 {
			slot.closingAt = now
		} else if time.Duration(now-slot.closingAt) > closingTimeout {
			slot.aborted = true
			toAbort = append(toAbort, conn)
		}
	}
	p.mu.Unlock()
	for _, conn := range toAbort {
		conn.Abort()
	}
	return len(toAbort) > 0
}

func (l *connLease) beginOp() bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wrapperDone || l.poolReturned {
		return false
	}
	l.activeOps++
	return true
}

func (l *connLease) endOp() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.activeOps--
	shouldRelease := l.wrapperDone && l.poolReturned && l.activeOps == 0 && !l.released
	if shouldRelease {
		l.released = true
	}
	l.mu.Unlock()
	if shouldRelease {
		l.pool.release(l)
	}
}

func (l *connLease) beginClose() (alreadyReturned bool) {
	if l == nil {
		return false
	}
	l.mu.Lock()
	l.wrapperDone = true
	if l.poolReturned {
		shouldRelease := l.activeOps == 0 && !l.released
		if shouldRelease {
			l.released = true
		}
		l.mu.Unlock()
		if shouldRelease {
			l.pool.release(l)
		}
		return true
	}
	l.activeOps++
	l.mu.Unlock()
	return false
}

func (e *lnetoEngine) tryAccept(ln *tcp.Listener, pool *pinnedTCPPool) (*tcp.Conn, uint64, net.Addr, *connLease, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ln.NumberOfReadyToAccept() == 0 {
		return nil, 0, nil, nil, nil
	}
	c, _, err := ln.TryAccept()
	if err != nil {
		return nil, 0, nil, nil, err
	}
	var connID uint64
	if idPtr := c.ConnectionID(); idPtr != nil {
		connID = *idPtr
	}
	remoteAddr := &net.TCPAddr{
		IP:   append([]byte(nil), c.RemoteAddr()...),
		Port: int(c.RemotePort()),
	}
	var lease *connLease
	if pool != nil {
		lease = pool.pin(c)
	}
	return c, connID, remoteAddr, lease, nil
}

func (e *lnetoEngine) hasPendingTx(conn *tcp.Conn, want uint64) bool {
	if conn == nil || e.stopped.Load() {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if want != 0 {
		idPtr := conn.ConnectionID()
		if idPtr == nil || *idPtr != want {
			return false
		}
	}
	if !conn.State().TxDataOpen() {
		return false
	}
	return conn.FreeOutput() < e.tcpBufSize
}

func (e *lnetoEngine) waitTxDrained(conn *tcp.Conn, want uint64, timeout time.Duration) {
	if conn == nil || timeout <= 0 || !e.hasPendingTx(conn, want) {
		return
	}
	e.interruptBackoff()
	deadline := time.Now().Add(timeout)
	for step := 0; time.Now().Before(deadline); step++ {
		if !e.hasPendingTx(conn, want) {
			return
		}
		if step < 4 {
			runtime.Gosched()
		} else {
			time.Sleep(2 * time.Millisecond)
		}
	}
}

func (e *lnetoEngine) canCloseConn(conn *tcp.Conn, want uint64) bool {
	if conn == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if want != 0 {
		idPtr := conn.ConnectionID()
		if idPtr == nil || *idPtr != want {
			return false
		}
	}
	return conn.State().TxDataOpen()
}
