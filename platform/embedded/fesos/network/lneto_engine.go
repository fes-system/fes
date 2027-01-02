// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/ethernet"
	"github.com/soypat/lneto/ipv4"
	"github.com/soypat/lneto/tcp"
	"github.com/soypat/lneto/x/xnet"
	gnet "github.com/usbarmory/go-net"
)

const (
	lnetoARPRetryInterval = 250 * time.Millisecond
	lnetoDialTimeout      = 4 * time.Second
	lnetoEstablishedTO     = 4 * time.Second
	lnetoClosingTO         = 2 * time.Second
	lnetoCloseDrainTimeout = 8 * time.Second
	lnetoPoolCheckInterval = 250 * time.Millisecond
	lnetoRequeueInterval   = 400 * time.Millisecond
	lnetoMaxPortRetries   = 8
	lnetoGatewayTimeout   = 4 * time.Second
	lnetoGatewayRetries   = 3
	lnetoDefaultMaxPorts  = 16
	lnetoDefaultMaxConns  = 32
	lnetoDefaultTCPQueue  = 8
	lnetoDefaultTCPBufMul = 3
)

var errDialAwaitingSyn = errors.New("network: tcp dial awaiting syn")

type tcpPeer struct {
	ip  [4]byte
	mac [6]byte
}

// lnetoEngine owns an xnet.StackAsync and serializes every stack mutation,
// ingress/egress step, listener close, and connection abort behind one mutex.
type lnetoEngine struct {
	mu sync.Mutex

	hostname         string
	maxTCPPorts      uint16
	maxListenerConns uint16
	tcpBufSize       int
	tcpQueueSize     int
	rawBackoff       lneto.BackoffStrategy
	tcpBackoff       func() lneto.BackoffStrategy
	backoffIRQ       chan struct{}

	stack        xnet.StackAsync
	subnet       netip.Prefix
	tcpPeers     []tcpPeer
	probes       probeResponder
	pools        map[*tcp.Listener]*pinnedTCPPool
	plcfg        xnet.TCPPoolConfig
	ephemeralOff uint32
	monoEpoch    time.Time
	stopped      atomic.Bool
	notify       atomic.Pointer[func([]byte)]
	goroutineID  atomic.Uint32
	totalSent    atomic.Uint64
}

var _ gnet.Stack = (*lnetoEngine)(nil)

func newLnetoEngine(cfg *gnet.LnetoConfig) *lnetoEngine {
	defaults := gnet.DefaultLnetoStackConfig()
	if cfg == nil {
		cfg = defaults
	}
	hostname := cfg.Hostname
	if hostname == "" {
		hostname = defaults.Hostname
		if hostname == "" {
			hostname = "gonet-lneto"
		}
	}
	maxTCPPorts := cfg.MaxActiveTCPPorts
	if maxTCPPorts == 0 {
		maxTCPPorts = defaults.MaxActiveTCPPorts
		if maxTCPPorts == 0 {
			maxTCPPorts = lnetoDefaultMaxPorts
		}
	}
	maxListenerConns := cfg.MaxListenerConns
	if maxListenerConns == 0 {
		maxListenerConns = defaults.MaxListenerConns
		if maxListenerConns == 0 {
			maxListenerConns = lnetoDefaultMaxConns
		}
	}
	tcpBufSize := cfg.TCPBufferSize
	if tcpBufSize <= 0 {
		tcpBufSize = defaults.TCPBufferSize
		if tcpBufSize <= 0 {
			tcpBufSize = lnetoDefaultTCPBufMul * (gnet.MTU - 40)
		}
	}
	tcpQueueSize := cfg.TCPQueueSize
	if tcpQueueSize <= 0 {
		tcpQueueSize = defaults.TCPQueueSize
		if tcpQueueSize <= 0 {
			tcpQueueSize = lnetoDefaultTCPQueue
		}
	}
	stackBackoff := cfg.BackoffStack
	if stackBackoff == nil {
		if runtime.GOMAXPROCS(0) == 1 {
			stackBackoff = lnetoYieldBackoff
		} else {
			stackBackoff = lnetoDefaultStackBackoff
		}
	}
	tcpBackoff := cfg.NewBackoffTCP
	if tcpBackoff == nil {
		if runtime.GOMAXPROCS(0) == 1 {
			tcpBackoff = func() lneto.BackoffStrategy { return lnetoYieldBackoff }
		} else {
			tcpBackoff = lnetoDefaultNewTCPBackoff
		}
	}
	return &lnetoEngine{
		hostname:         hostname,
		maxTCPPorts:      maxTCPPorts,
		maxListenerConns: maxListenerConns,
		tcpBufSize:       tcpBufSize,
		tcpQueueSize:     tcpQueueSize,
		rawBackoff:       stackBackoff,
		tcpBackoff:       tcpBackoff,
		monoEpoch:        time.Now(),
		backoffIRQ:       make(chan struct{}, 1),
	}
}

func (e *lnetoEngine) Configure(mac net.HardwareAddr, ip netip.Prefix, gw netip.Addr) error {
	if len(mac) != 6 {
		return errors.New("network: only 6-byte MAC address supported")
	}
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return fmt.Errorf("network: seed stack PRNG: %w", err)
	}
	cfg := xnet.StackConfig{
		RandSeed:          int64(binary.LittleEndian.Uint64(rnd)),
		MaxActiveTCPPorts: e.maxTCPPorts,
		Hostname:          e.hostname,
		HardwareAddress:   [6]byte(mac),
		MTU:               uint16(gnet.MTU),
		ICMPQueueLimit:    32,
	}
	if ip.Addr().Is4() {
		cfg.StaticAddress4 = ip.Addr().As4()
	} else if ip.Addr().Is6() {
		cfg.StaticAddress6 = ip.Addr().As16()
		cfg.IPv6Stack = xnet.DefaultStack6()
	}

	var hostCtl xnet.DHCPResults
	hostCtl.Subnet = ip

	e.mu.Lock()
	err := e.stack.Reset(cfg)
	if err == nil {
		err = e.stack.AssimilateDHCPResults(&hostCtl)
	}
	if err == nil {
		e.subnet = ip
		e.tcpPeers = make([]tcpPeer, e.maxListenerConns)
		e.probes = probeResponder{}
		e.pools = make(map[*tcp.Listener]*pinnedTCPPool)
		e.ephemeralOff = e.stack.Prand32() % 16384
	}
	e.plcfg = xnet.TCPPoolConfig{
		PoolSize:           e.maxListenerConns,
		QueueSize:          e.tcpQueueSize,
		TxBufSize:          e.tcpBufSize,
		RxBufSize:          e.tcpBufSize,
		NanoTime:           e.nanotime,
		EstablishedTimeout: lnetoEstablishedTO,
		ClosingTimeout:     lnetoClosingTO,
		NewBackoff:         e.tcpBackoff,
	}
	e.mu.Unlock()
	if err != nil {
		return fmt.Errorf("network: configure lneto stack: %w", err)
	}

	e.stopped.Store(false)
	id := e.goroutineID.Add(1)
	e.interruptBackoff()
	go e.lifetimeGoroutine(id)
	if gw.IsValid() && gw.Is4() {
		go e.resolveSetGateway(id, gw)
	}
	return nil
}

func (e *lnetoEngine) nanotime() int64 {
	return int64(time.Since(e.monoEpoch)) + 1
}

func (e *lnetoEngine) stop() {
	e.stopped.Store(true)
	e.goroutineID.Add(1)
	e.interruptBackoff()
}

func (e *lnetoEngine) HardwareAddress() (net.HardwareAddr, error) {
	e.mu.Lock()
	hw := e.stack.HardwareAddr()
	e.mu.Unlock()
	return hw[:], nil
}

func (e *lnetoEngine) EnableICMP() error {
	e.mu.Lock()
	err := e.stack.EnableICMP(true)
	e.mu.Unlock()
	return err
}

func (e *lnetoEngine) SetWriteNotify(cb func(auxbuf []byte)) {
	if cb == nil {
		e.notify.Store(nil)
		return
	}
	e.notify.Store(&cb)
}

func (e *lnetoEngine) WriteOutboundPacket(buf []byte) (int, error) {
	e.mu.Lock()
	n, err := e.probes.next(buf), error(nil)
	if n == 0 {
		n, err = e.stack.EgressEthernet(buf)
		if n > 0 {
			e.routeTCPReply(buf[:n])
			e.probes.noteSent(buf[:n])
		}
	}
	e.mu.Unlock()
	if n == 0 && (errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed)) {
		// lneto's tcp.Handler.Send returns io.EOF (after h.Abort) when a closing
		// listener connection already terminated, and tcp.Listener.Encapsulate
		// only suppresses net.ErrClosed. Treat per-connection close/EOF as benign
		// so one closed socket cannot fail the entire Link.
		e.interruptBackoff()
		return 0, nil
	}
	if n > 0 {
		e.totalSent.Add(1)
		// Only wake lifetimeGoroutine when a packet was actually dequeued so
		// idle polls back off cleanly under GOMAXPROCS=1 cooperative scheduling.
		e.interruptBackoff()
	}
	return n, err
}

func (e *lnetoEngine) RecvInboundPacket(buf []byte) error {
	e.mu.Lock()
	err := e.stack.IngressEthernet(buf)
	if err == nil {
		e.learnTCPPeer(buf)
		e.probes.noteReceived(buf)
	}
	e.mu.Unlock()
	e.interruptBackoff()
	return err
}

func tcpIPv4Frame(b []byte) (ethernet.Frame, ipv4.Frame, bool) {
	eth, err := ethernet.NewFrame(b)
	if err != nil || eth.EtherTypeOrSize() != ethernet.TypeIPv4 {
		return eth, ipv4.Frame{}, false
	}
	ip, err := ipv4.NewFrame(eth.Payload())
	return eth, ip, err == nil && ip.Protocol() == lneto.IPProtoTCP
}

// lneto gives listener replies the gateway MAC, initially broadcast. Its
// passive table never evicts old clients. Remember recently accepted on-link
// TCP traffic so a new host can still connect after the listener pool turns over.
func (e *lnetoEngine) learnTCPPeer(frame []byte) {
	eth, ip, ok := tcpIPv4Frame(frame)
	if !ok || netip.AddrFrom4(*ip.DestinationAddr()) != e.subnet.Addr() {
		return
	}
	source := netip.AddrFrom4(*ip.SourceAddr())
	mac := *eth.SourceHardwareAddr()
	if !e.subnet.Contains(source) || !usableHost(e.subnet, source) || mac == ([6]byte{}) || mac[0]&1 != 0 {
		return
	}
	peer := tcpPeer{ip: *ip.SourceAddr(), mac: mac}
	for i, old := range e.tcpPeers {
		if old.ip == peer.ip || old.ip == ([4]byte{}) || i == len(e.tcpPeers)-1 {
			copy(e.tcpPeers[1:i+1], e.tcpPeers[:i])
			e.tcpPeers[0] = peer
			return
		}
	}
}

func (e *lnetoEngine) routeTCPReply(frame []byte) {
	eth, ip, ok := tcpIPv4Frame(frame)
	if !ok || *eth.DestinationHardwareAddr() != e.stack.GatewayHardwareAddr() {
		return
	}
	for _, peer := range e.tcpPeers {
		if peer.ip == *ip.DestinationAddr() {
			*eth.DestinationHardwareAddr() = peer.mac
			return
		}
	}
}

func (e *lnetoEngine) closeListener(inner *tcp.Listener) error {
	e.mu.Lock()
	delete(e.pools, inner)
	err := inner.Close()
	e.mu.Unlock()
	return err
}

func (e *lnetoEngine) checkListenerPoolTimeouts() bool {
	e.mu.Lock()
	if len(e.pools) == 0 {
		e.mu.Unlock()
		return false
	}
	now := e.nanotime()
	aborted := false
	for _, pool := range e.pools {
		if pool.checkTimeouts(now, lnetoEstablishedTO, lnetoClosingTO) {
			aborted = true
		}
	}
	e.mu.Unlock()
	if aborted {
		e.interruptBackoff()
	}
	return aborted
}

func (e *lnetoEngine) abortConnIfID(conn *tcp.Conn, want uint64) {
	if conn == nil {
		return
	}
	e.mu.Lock()
	if want == 0 {
		conn.Abort()
	} else if idPtr := conn.ConnectionID(); idPtr != nil && *idPtr == want {
		conn.Abort()
	}
	e.mu.Unlock()
	e.interruptBackoff()
}
