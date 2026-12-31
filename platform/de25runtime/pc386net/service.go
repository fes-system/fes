// SPDX-License-Identifier: GPL-3.0-or-later

package pc386net

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	serviceTickInterval = time.Millisecond
	maxUdpFlows         = 64
	maxTcpFlows         = 32
	maxTcpBufBytes      = 65536
	maxIcmpFlows        = 8
	maxRxQueue          = 64
	udpFlowTimeoutMs    = uint64(60000)
	tcpIdleTimeoutMs    = uint64(300000)
	reapIntervalMs      = uint64(5000)
	ipxRegRetryMs       = uint64(2000)
	tcpDialTimeout      = 5 * time.Second
	icmpExchangeTimeout = 5 * time.Second
	udpSendTimeout      = 500 * time.Millisecond
)

var nextGeneration atomic.Uint32

func allocGeneration() uint16 {
	for {
		v := uint16(nextGeneration.Add(1))
		if v != 0 {
			return v
		}
	}
}

// UDPSocket is the non-blocking UDP socket contract used by Service.
type UDPSocket interface {
	LocalPort() uint16
	TryReadFrom() (netip.AddrPort, []byte, bool)
	SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error
	Close() error
}

// ErrNetworkPaused is returned by HostNet UDP sends while the host IP stack is paused.
var ErrNetworkPaused = errors.New("pc386net: host network paused")

// HostNet abstracts the host IP stack for Service (real *network.Interface on
// DE25 FesOS, or an in-memory fake in unit tests).
type HostNet interface {
	OpenUDP(localPort uint16) (UDPSocket, error)
	DialTCP(ctx context.Context, addr netip.AddrPort) (net.Conn, error)
	ResolveIPv4(ctx context.Context, host string) ([]netip.Addr, error)
	DNSServers() []netip.Addr
	ExchangeICMP(ctx context.Context, target netip.Addr, id, seq uint16, payload []byte) ([]byte, bool, error)
}

type resolveResult struct {
	ip   IPv4Addr
	port uint16
	ok   bool
}

type icmpResult struct {
	srcIP   IPv4Addr
	id      uint16
	seq     uint16
	payload []byte
	ok      bool
}

type udpFlow struct {
	sock         UDPSocket
	dstIP        IPv4Addr
	srcPort      uint16
	dstPort      uint16
	isDNS        bool
	lastActiveMs uint64
}

type tcpFlowState struct {
	mu              sync.Mutex
	key             TcpKey
	conn            net.Conn
	connecting      bool
	connected       bool
	synEmitted      bool
	failed          bool
	remoteEOF       bool
	remoteFinSent   bool
	txBuf           []byte
	rxBuf           []byte
	writing         bool
	guestFinPending bool
	guestFinSent    bool
	lastActiveMs    uint64
	closed          bool
	wakeTx          chan struct{}
	wakeRx          chan struct{}
}

func (f *tcpFlowState) signalTx() {
	select {
	case f.wakeTx <- struct{}{}:
	default:
	}
}

func (f *tcpFlowState) signalRx() {
	select {
	case f.wakeRx <- struct{}{}:
	default:
	}
}

func (f *tcpFlowState) closeConn() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	conn := f.conn
	f.conn = nil
	f.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	f.signalTx()
	f.signalRx()
}

// Service runs the fes.fabric.pc386-net frame ring protocol on a background goroutine.
type Service struct {
	region regionMem
	window Window
	cfg    protocol.NetSettings
	host   HostNet
	mac    MacAddr
	dnsIP  IPv4Addr

	ctx    context.Context
	cancel context.CancelFunc
	stopCh chan struct{}
	done   chan struct{}

	mu              sync.Mutex
	running         bool
	boundListenPort uint16
	cachedStats     Stats

	// Worker-owned state.
	udpSock         UDPSocket
	hasRemote       bool
	remoteEP        IpxEndpoint
	resolveCh       chan resolveResult
	ipxRegistered   bool
	ipxAssignedNode MacAddr
	nextIpxRegMs    uint64
	ipxCodec        IpxEthernetCodec
	ipxHub          DosboxIpxHub
	nat             *UserNetStack
	guestRxQueue    [][]byte
	udpFlows        []*udpFlow
	tcpFlows        []*tcpFlowState
	icmpInFlight    atomic.Int32
	icmpReplyCh     chan icmpResult
	startTime       time.Time
}

// OpenFromWindow maps the PC386 net region from win and starts Service.
// Returns (nil, nil) when normalized cfg.Mode is "off".
func OpenFromWindow(win *hpswindow.Window, cfg protocol.NetSettings, host HostNet) (*Service, error) {
	norm, err := cfg.Normalized()
	if err != nil {
		return nil, err
	}
	if norm.Mode == "off" {
		return nil, nil
	}
	if win == nil {
		return nil, hpswindow.ErrPoisoned
	}
	slice, err := win.GrantSlice(uint64(cg.FesPc386NetWindowOffset), uint64(cg.FesPc386NetWindowBytes))
	if err != nil {
		return nil, err
	}
	return Open(slice, win.Barrier, norm, host)
}

// Open initializes the pc386-net control page on region and starts the worker goroutine.
// Returns (nil, nil) when normalized cfg.Mode is "off".
func Open(region []byte, barrier func(), cfg protocol.NetSettings, host HostNet) (*Service, error) {
	norm, err := cfg.Normalized()
	if err != nil {
		return nil, err
	}
	if norm.Mode == "off" {
		return nil, nil
	}
	if host == nil {
		return nil, errors.New("pc386net: host network unavailable")
	}
	reg, err := newRegionMem(region, barrier)
	if err != nil {
		return nil, err
	}

	mac := DefaultMac(norm.Mode + ":" + norm.Remote + ":" + strconv.Itoa(int(norm.ListenPort)))
	if norm.Mac != "" {
		parsed, ok := ParseMacAddress(norm.Mac)
		if !ok {
			return nil, errors.New("pc386net: invalid mac address")
		}
		mac = parsed
	}

	var udpSock UDPSocket
	var boundPort uint16
	switch norm.Mode {
	case "ipx_server", "udp_l2":
		udpSock, err = host.OpenUDP(norm.ListenPort)
		if err != nil {
			return nil, fmt.Errorf("pc386net: open UDP port %d: %w", norm.ListenPort, err)
		}
		boundPort = udpSock.LocalPort()
	case "ipx_client":
		udpSock, err = host.OpenUDP(0)
		if err != nil {
			return nil, fmt.Errorf("pc386net: open ephemeral UDP socket: %w", err)
		}
		boundPort = udpSock.LocalPort()
	}

	var hasRemote bool
	var remoteEP IpxEndpoint
	var resolveHost string
	var resolvePort uint16
	if norm.Mode == "ipx_client" || norm.Mode == "udp_l2" {
		h, p, ok := ParseHostPort(norm.Remote, 0)
		if !ok {
			if udpSock != nil {
				_ = udpSock.Close()
			}
			return nil, errors.New("pc386net: invalid remote host:port")
		}
		if addr, parseErr := netip.ParseAddr(h); parseErr == nil && addr.Is4() {
			hasRemote = true
			remoteEP = IpxEndpoint{IP: addr.As4(), Port: p}
		} else {
			resolveHost = h
			resolvePort = p
		}
	}

	dnsIP := IPv4Addr{1, 1, 1, 1}
	for _, s := range host.DNSServers() {
		if s.IsValid() && s.Is4() {
			dnsIP = s.As4()
			break
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	svc := &Service{
		region:          reg,
		cfg:             norm,
		host:            host,
		mac:             mac,
		dnsIP:           dnsIP,
		ctx:             ctx,
		cancel:          cancel,
		stopCh:          make(chan struct{}),
		done:            make(chan struct{}),
		running:         true,
		boundListenPort: boundPort,
		udpSock:         udpSock,
		hasRemote:       hasRemote,
		remoteEP:        remoteEP,
		ipxHub:          NewDosboxIpxHub(),
		icmpReplyCh:     make(chan icmpResult, maxIcmpFlows),
		startTime:       time.Now(),
	}
	if norm.Mode == "ipx_server" {
		svc.ipxHub.SetLocalNode(mac)
	}
	if norm.Mode == "nat" {
		svc.nat = NewUserNetStack(mac, NatCallbacks{
			EmitFrame: func(frame []byte) {
				svc.queueGuestRx(frame)
			},
			OnUdpTx: func(dstIP IPv4Addr, srcPort, dstPort uint16, payload []byte) {
				svc.handleNatUdpTx(dstIP, srcPort, dstPort, payload, false, svc.nowMs())
			},
			OnDnsQuery: func(srcPort uint16, payload []byte) {
				svc.handleNatUdpTx(svc.dnsIP, srcPort, 53, payload, true, svc.nowMs())
			},
			OnIcmpEcho: func(dstIP IPv4Addr, id, seq uint16, payload []byte) {
				svc.handleNatIcmpEcho(dstIP, id, seq, payload)
			},
			OnTcpSyn: func(key TcpKey) {
				svc.handleNatTcpSyn(key, svc.nowMs())
			},
			OnTcpData: func(key TcpKey, data []byte) (int, uint16) {
				return svc.handleNatTcpData(key, data, svc.nowMs())
			},
			OnTcpFin: func(key TcpKey) {
				svc.handleNatTcpFin(key)
			},
			OnTcpRst: func(key TcpKey) {
				svc.handleNatTcpRst(key)
			},
		})
	}

	initialLink := norm.Mode == "nat" || norm.Mode == "ipx_server" || (norm.Mode == "udp_l2" && hasRemote)
	gen := allocGeneration()
	if err := svc.window.Init(reg, gen, mac, initialLink); err != nil {
		if udpSock != nil {
			_ = udpSock.Close()
		}
		cancel()
		return nil, err
	}
	svc.cachedStats = svc.window.Stats()

	if resolveHost != "" {
		svc.resolveCh = make(chan resolveResult, 1)
		go svc.resolveRemote(resolveHost, resolvePort)
	}

	go svc.workerMain()
	return svc, nil
}

func (s *Service) nowMs() uint64 {
	return uint64(time.Since(s.startTime).Milliseconds())
}

func (s *Service) resolveRemote(host string, port uint16) {
	ctx, cancel := context.WithTimeout(s.ctx, tcpDialTimeout)
	defer cancel()
	addrs, err := s.host.ResolveIPv4(ctx, host)
	if err == nil {
		for _, a := range addrs {
			if a.IsValid() && a.Is4() {
				select {
				case s.resolveCh <- resolveResult{ip: a.As4(), port: port, ok: true}:
				default:
				}
				return
			}
		}
	}
	select {
	case s.resolveCh <- resolveResult{ok: false}:
	default:
	}
}

// Stop terminates the worker goroutine, closes all sockets/flows, and clears HostCtl.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	close(s.stopCh)
	s.cancel()
	s.mu.Unlock()

	<-s.done
	s.closeAllSockets()
	s.window.Shutdown()

	s.mu.Lock()
	s.boundListenPort = 0
	s.guestRxQueue = nil
	s.nat = nil
	s.cachedStats = Stats{}
	s.mu.Unlock()
}

// Running reports whether the background service is active.
func (s *Service) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// BoundListenPort returns the active local UDP port for ipx_server, udp_l2, or ipx_client.
func (s *Service) BoundListenPort() uint16 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundListenPort
}

// Stats returns the latest transport statistics snapshot.
func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cachedStats
}

func (s *Service) closeAllSockets() {
	if s.udpSock != nil {
		_ = s.udpSock.Close()
		s.udpSock = nil
	}
	for _, f := range s.udpFlows {
		if f.sock != nil {
			_ = f.sock.Close()
		}
	}
	s.udpFlows = nil
	for _, f := range s.tcpFlows {
		f.closeConn()
	}
	s.tcpFlows = nil
}

func (s *Service) queueGuestRx(frame []byte) {
	if len(s.guestRxQueue) >= maxRxQueue {
		return
	}
	s.guestRxQueue = append(s.guestRxQueue, append([]byte(nil), frame...))
}

func (s *Service) flushGuestRx() {
	for len(s.guestRxQueue) > 0 && s.window.RxSpace() > 0 {
		if !s.window.PushRxFrame(s.guestRxQueue[0]) {
			break
		}
		s.guestRxQueue = s.guestRxQueue[1:]
	}
}

func (s *Service) sendUDPTo(sock UDPSocket, to IpxEndpoint, data []byte) {
	if sock == nil || len(data) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, udpSendTimeout)
	err := sock.SendTo(ctx, netip.AddrPortFrom(netip.AddrFrom4(to.IP), to.Port), data)
	cancel()
	if errors.Is(err, ErrNetworkPaused) {
		return
	}
}

func (s *Service) handleGuestTx(frame []byte, nowMs uint64) {
	switch s.cfg.Mode {
	case "nat":
		if s.nat != nil {
			s.nat.OnGuestFrame(frame, nowMs)
		}
	case "udp_l2":
		if s.hasRemote && s.udpSock != nil {
			s.sendUDPTo(s.udpSock, s.remoteEP, frame)
		}
	case "ipx_client":
		if !s.hasRemote || !s.ipxRegistered || s.udpSock == nil {
			return
		}
		if ipx, ok := s.ipxCodec.Unwrap(frame, s.mac, s.ipxAssignedNode); ok {
			s.sendUDPTo(s.udpSock, s.remoteEP, ipx)
		}
	case "ipx_server":
		if ipx, ok := s.ipxCodec.Unwrap(frame, s.mac, s.ipxHub.LocalNode()); ok {
			for _, dg := range s.ipxHub.OnLocalIpx(ipx, nowMs) {
				s.sendUDPTo(s.udpSock, dg.To, dg.Payload)
			}
		}
	}
}

func (s *Service) handleNatUdpTx(dstIP IPv4Addr, srcPort, dstPort uint16, payload []byte, isDNS bool, nowMs uint64) {
	var flow *udpFlow
	for _, f := range s.udpFlows {
		if f.srcPort == srcPort && f.dstIP == dstIP && f.dstPort == dstPort && f.isDNS == isDNS {
			flow = f
			break
		}
	}
	if flow == nil {
		if len(s.udpFlows) >= maxUdpFlows {
			s.reapExpiredFlows(nowMs)
			if len(s.udpFlows) >= maxUdpFlows {
				return
			}
		}
		sock, err := s.host.OpenUDP(0)
		if err != nil {
			return
		}
		flow = &udpFlow{
			sock:         sock,
			dstIP:        dstIP,
			srcPort:      srcPort,
			dstPort:      dstPort,
			isDNS:        isDNS,
			lastActiveMs: nowMs,
		}
		s.udpFlows = append(s.udpFlows, flow)
	}
	flow.lastActiveMs = nowMs
	s.sendUDPTo(flow.sock, IpxEndpoint{IP: dstIP, Port: dstPort}, payload)
}

func (s *Service) handleNatIcmpEcho(dstIP IPv4Addr, id, seq uint16, payload []byte) {
	if s.icmpInFlight.Load() >= maxIcmpFlows {
		return
	}
	s.icmpInFlight.Add(1)
	body := append([]byte(nil), payload...)
	go func() {
		defer s.icmpInFlight.Add(-1)
		ctx, cancel := context.WithTimeout(s.ctx, icmpExchangeTimeout)
		defer cancel()
		reply, ok, err := s.host.ExchangeICMP(ctx, netip.AddrFrom4(dstIP), id, seq, body)
		if err != nil || !ok {
			return
		}
		select {
		case s.icmpReplyCh <- icmpResult{srcIP: dstIP, id: id, seq: seq, payload: reply, ok: true}:
		default:
		}
	}()
}

func (s *Service) handleNatTcpSyn(key TcpKey, nowMs uint64) {
	for i, f := range s.tcpFlows {
		if f.key == key {
			f.closeConn()
			s.tcpFlows = append(s.tcpFlows[:i], s.tcpFlows[i+1:]...)
			break
		}
	}
	if len(s.tcpFlows) >= maxTcpFlows {
		if s.nat != nil {
			s.nat.InjectTcpRst(key)
		}
		return
	}
	f := &tcpFlowState{
		key:          key,
		connecting:   true,
		lastActiveMs: nowMs,
		wakeTx:       make(chan struct{}, 1),
		wakeRx:       make(chan struct{}, 1),
	}
	s.tcpFlows = append(s.tcpFlows, f)
	go s.runTcpFlow(f)
}

func (s *Service) runTcpFlow(f *tcpFlowState) {
	dialCtx, cancel := context.WithTimeout(s.ctx, tcpDialTimeout)
	conn, err := s.host.DialTCP(dialCtx, netip.AddrPortFrom(netip.AddrFrom4(f.key.DstIP), f.key.DstPort))
	cancel()
	if err != nil {
		f.mu.Lock()
		f.connecting = false
		f.failed = true
		f.mu.Unlock()
		return
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		_ = conn.Close()
		return
	}
	f.conn = conn
	f.connecting = false
	f.connected = true
	f.mu.Unlock()

	// Writer goroutine drains txBuf to host TCP conn.
	go func() {
		for {
			f.mu.Lock()
			if f.closed {
				f.mu.Unlock()
				return
			}
			var chunk []byte
			if len(f.txBuf) > 0 {
				chunk = append([]byte(nil), f.txBuf...)
				f.txBuf = f.txBuf[:0]
				f.writing = true
			}
			doFin := len(chunk) == 0 && f.guestFinPending && !f.guestFinSent
			if doFin {
				f.guestFinPending = false
				f.writing = true
			}
			f.mu.Unlock()

			if len(chunk) > 0 {
				_, werr := conn.Write(chunk)
				f.mu.Lock()
				f.writing = false
				if werr != nil {
					f.failed = true
					f.mu.Unlock()
					f.closeConn()
					return
				}
				f.lastActiveMs = s.nowMs()
				f.mu.Unlock()
				continue
			}
			if doFin {
				if cw, ok := conn.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				}
				f.mu.Lock()
				f.guestFinSent = true
				f.writing = false
				f.mu.Unlock()
			}
			select {
			case <-f.wakeTx:
			case <-s.stopCh:
				return
			}
		}
	}()

	// Reader goroutine reads host TCP data into bounded rxBuf with backpressure.
	buf := make([]byte, 1400)
	for {
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			return
		}
		room := maxTcpBufBytes - len(f.rxBuf)
		f.mu.Unlock()
		if room <= 0 {
			select {
			case <-f.wakeRx:
			case <-s.stopCh:
				return
			}
			continue
		}
		maxRead := len(buf)
		if room < maxRead {
			maxRead = room
		}
		n, rerr := conn.Read(buf[:maxRead])
		if n > 0 {
			f.mu.Lock()
			f.rxBuf = append(f.rxBuf, buf[:n]...)
			f.lastActiveMs = s.nowMs()
			f.mu.Unlock()
		}
		if rerr != nil {
			f.mu.Lock()
			if errors.Is(rerr, io.EOF) {
				f.remoteEOF = true
			} else if !f.closed {
				f.failed = true
			}
			f.mu.Unlock()
			return
		}
	}
}

func (s *Service) handleNatTcpData(key TcpKey, data []byte, nowMs uint64) (int, uint16) {
	for _, f := range s.tcpFlows {
		if f.key == key {
			f.mu.Lock()
			f.lastActiveMs = nowMs
			room := maxTcpBufBytes - len(f.txBuf)
			if room < 0 {
				room = 0
			}
			accepted := len(data)
			if accepted > room {
				accepted = room
			}
			if accepted > 0 {
				f.txBuf = append(f.txBuf, data[:accepted]...)
			}
			rem := maxTcpBufBytes - len(f.txBuf)
			if rem > 65535 {
				rem = 65535
			}
			f.mu.Unlock()
			if accepted > 0 {
				f.signalTx()
			}
			return accepted, uint16(rem)
		}
	}
	return 0, 0
}

func (s *Service) handleNatTcpFin(key TcpKey) {
	for _, f := range s.tcpFlows {
		if f.key == key {
			f.mu.Lock()
			f.guestFinPending = true
			f.mu.Unlock()
			f.signalTx()
			return
		}
	}
}

func (s *Service) handleNatTcpRst(key TcpKey) {
	for i, f := range s.tcpFlows {
		if f.key == key {
			f.closeConn()
			s.tcpFlows = append(s.tcpFlows[:i], s.tcpFlows[i+1:]...)
			return
		}
	}
}

func (s *Service) reapExpiredFlows(nowMs uint64) {
	keptUDP := s.udpFlows[:0]
	for _, f := range s.udpFlows {
		if nowMs >= f.lastActiveMs && nowMs-f.lastActiveMs > udpFlowTimeoutMs {
			_ = f.sock.Close()
			continue
		}
		keptUDP = append(keptUDP, f)
	}
	s.udpFlows = keptUDP

	keptTCP := s.tcpFlows[:0]
	for _, f := range s.tcpFlows {
		f.mu.Lock()
		idle := nowMs >= f.lastActiveMs && nowMs-f.lastActiveMs > tcpIdleTimeoutMs
		f.mu.Unlock()
		if idle {
			f.closeConn()
			continue
		}
		keptTCP = append(keptTCP, f)
	}
	s.tcpFlows = keptTCP
}

func (s *Service) pollTcpFlows(nowMs uint64) {
	for i := len(s.tcpFlows) - 1; i >= 0; i-- {
		f := s.tcpFlows[i]
		f.mu.Lock()
		connected := f.connected
		synEmitted := f.synEmitted
		failed := f.failed
		remoteEOF := f.remoteEOF
		remoteFinSent := f.remoteFinSent
		txLen := len(f.txBuf)
		writing := f.writing
		guestFinPending := f.guestFinPending
		guestFinSent := f.guestFinSent
		var rxChunk []byte
		if connected && synEmitted && len(f.rxBuf) > 0 && s.nat != nil && len(s.guestRxQueue) < maxRxQueue/2 {
			inSpace := s.nat.TcpInboundSpace(f.key)
			if inSpace > 0 {
				n := len(f.rxBuf)
				if n > inSpace {
					n = inSpace
				}
				rxChunk = append([]byte(nil), f.rxBuf[:n]...)
				f.rxBuf = append(f.rxBuf[:0], f.rxBuf[n:]...)
			}
		}
		f.mu.Unlock()

		closeFlow := false
		if failed {
			if s.nat != nil {
				s.nat.InjectTcpRst(f.key)
			}
			closeFlow = true
		} else if connected && !synEmitted {
			f.mu.Lock()
			f.synEmitted = true
			f.mu.Unlock()
			if s.nat != nil {
				s.nat.InjectTcpSynAck(f.key, nowMs)
			}
			f.signalTx()
		}
		if !closeFlow && connected && synEmitted && s.nat != nil {
			rem := maxTcpBufBytes - txLen
			if rem > 65535 {
				rem = 65535
			}
			s.nat.UpdateTcpLocalWindow(f.key, uint16(rem))
		}
		if !closeFlow && len(rxChunk) > 0 && s.nat != nil {
			_ = s.nat.InjectTcpData(f.key, rxChunk, nowMs)
			f.signalRx()
		}
		if !closeFlow && remoteEOF && !remoteFinSent {
			f.mu.Lock()
			remRx := len(f.rxBuf)
			if remRx == 0 {
				f.remoteFinSent = true
			}
			f.mu.Unlock()
			if remRx == 0 && s.nat != nil {
				s.nat.InjectTcpFin(f.key)
				remoteFinSent = true
			}
		}
		if !closeFlow && remoteFinSent && guestFinSent && txLen == 0 && !writing && !guestFinPending &&
			(s.nat == nil || !s.nat.TcpHasPendingInbound(f.key)) {
			closeFlow = true
		}
		if closeFlow {
			f.closeConn()
			s.tcpFlows = append(s.tcpFlows[:i], s.tcpFlows[i+1:]...)
		}
	}
}

func (s *Service) workerMain() {
	defer close(s.done)
	var txScratch []byte
	lastReapMs := s.nowMs()
	ticker := time.NewTicker(serviceTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		nowMs := s.nowMs()

		// Async hostname resolution completion.
		if s.resolveCh != nil {
			select {
			case res := <-s.resolveCh:
				s.resolveCh = nil
				if res.ok {
					s.remoteEP = IpxEndpoint{IP: res.ip, Port: res.port}
					s.hasRemote = true
					if s.cfg.Mode == "udp_l2" {
						s.window.SetLinkUp(true)
					}
				}
			default:
			}
		}

		// DOSBox IPXNET periodic registration.
		if s.cfg.Mode == "ipx_client" && s.hasRemote && !s.ipxRegistered && s.udpSock != nil && nowMs >= s.nextIpxRegMs {
			req := BuildIpxRegistrationRequest()
			ctx, cancel := context.WithTimeout(s.ctx, udpSendTimeout)
			err := s.udpSock.SendTo(ctx, netip.AddrPortFrom(netip.AddrFrom4(s.remoteEP.IP), s.remoteEP.Port), req)
			cancel()
			if errors.Is(err, ErrNetworkPaused) {
				s.nextIpxRegMs = nowMs + 50
			} else {
				s.nextIpxRegMs = nowMs + ipxRegRetryMs
			}
		}

		// Poll up to 8 TX frames per tick.
		for i := 0; i < 8; i++ {
			frame, _, _, _, ok := s.window.PollTxFrame(txScratch)
			if !ok {
				break
			}
			txScratch = frame
			s.handleGuestTx(frame, nowMs)
		}

		// Inbound main UDP socket.
		if s.udpSock != nil {
			for n := 0; n < 16; n++ {
				from, payload, ok := s.udpSock.TryReadFrom()
				if !ok {
					break
				}
				ep := IpxEndpoint{IP: from.Addr().As4(), Port: from.Port()}
				switch s.cfg.Mode {
				case "udp_l2":
					if len(payload) >= minFrameLen && len(payload) <= maxEthFrame {
						s.queueGuestRx(payload)
					}
				case "ipx_client":
					if !s.ipxRegistered {
						if node, ok := ParseIpxRegistrationReply(payload); ok {
							s.ipxAssignedNode = node
							s.ipxRegistered = true
							s.window.SetLinkUp(true)
						}
					} else if eth, ok := s.ipxCodec.Wrap(payload, s.mac, s.ipxAssignedNode); ok {
						s.queueGuestRx(eth)
					}
				case "ipx_server":
					udpOut, localIPX := s.ipxHub.OnUdpDatagram(ep, payload, nowMs)
					for _, dg := range udpOut {
						s.sendUDPTo(s.udpSock, dg.To, dg.Payload)
					}
					if len(localIPX) > 0 {
						if eth, ok := s.ipxCodec.Wrap(localIPX, s.mac, s.ipxHub.LocalNode()); ok {
							s.queueGuestRx(eth)
						}
					}
				}
			}
		}

		// NAT UDP flows.
		if s.nat != nil {
			for _, f := range s.udpFlows {
				for n := 0; n < 4; n++ {
					from, payload, ok := f.sock.TryReadFrom()
					if !ok {
						break
					}
					f.lastActiveMs = nowMs
					if len(payload) > 1472 {
						payload = payload[:1472]
					}
					if f.isDNS {
						s.nat.InjectDnsReply(f.srcPort, payload)
					} else {
						s.nat.InjectUdpRx(from.Addr().As4(), from.Port(), f.srcPort, payload)
					}
				}
			}
			// NAT ICMP replies.
			for n := 0; n < maxIcmpFlows; n++ {
				select {
				case r := <-s.icmpReplyCh:
					if r.ok {
						s.nat.InjectIcmpEchoReply(r.srcIP, r.id, r.seq, r.payload)
					}
				default:
					n = maxIcmpFlows
				}
			}
			// NAT TCP flows.
			s.pollTcpFlows(nowMs)
			if budget := maxRxQueue - len(s.guestRxQueue); budget > 0 {
				s.nat.TickTcp(nowMs, budget)
			}
		}

		s.flushGuestRx()
		if nowMs >= lastReapMs && nowMs-lastReapMs > reapIntervalMs {
			s.reapExpiredFlows(nowMs)
			lastReapMs = nowMs
		}

		s.mu.Lock()
		s.cachedStats = s.window.Stats()
		s.mu.Unlock()

		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}
	}
}
